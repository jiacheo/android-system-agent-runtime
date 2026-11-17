//go:build linux

package main

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// Graphical session. Per environment: one private X display (Xvfb, no TCP, no abstract socket, cookie auth)
// and one maintained desktop-class browser (Debian chromium, setuid sandbox kept), both run as the environment's
// GUI user in their own filesystem view that shares only the environment's network and the Agent's files.
// The Agent never talks to X directly: it sees frames and injects input through the contract, which is how
// takeover, pause and revoke can block Agent input (FR-GUI-10, FR-GUI-19).

type Gui struct {
	SessionID string `json:"sessionId"`
	State     string `json:"state"` // starting | running | display-session-crashed | browser-crashed | stopped
	Reason    string `json:"reason,omitempty"`
	Takeover  bool   `json:"userControlled"`
	Width     int    `json:"width"`
	Height    int    `json:"height"`
	Started   int64  `json:"started"`
	Browser   string `json:"browser"`
	Display   bool   `json:"displayAlive"`
	BrowserUp bool   `json:"browserAlive"`

	anchor    *proc
	anchorPid int
	xvfb      *proc
	browser   *proc
	stopping  bool
	freeKC    []string
}

const guiDisplay = ":1"

func (e *Env) guiSnapshot() *Gui {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.gui == nil {
		return nil
	}
	g := *e.gui
	g.Display = e.gui.xvfb != nil && !e.gui.xvfb.exited()
	g.BrowserUp = e.gui.browser != nil && !e.gui.browser.exited()
	return &g
}

func (e *Env) guiEnv() []string {
	return []string{"HOME=/run/sar-gui", "USER=sargui", "LOGNAME=sargui", "DISPLAY=" + guiDisplay,
		"XAUTHORITY=/run/sar-gui/Xauthority", "PATH=/usr/local/bin:/usr/bin:/bin", "LANG=en_US.UTF-8",
		"LANGUAGE=en_US:zh_CN", "TMPDIR=/tmp", "XDG_CONFIG_HOME=/run/sar-gui/config", "XDG_CACHE_HOME=/run/sar-gui/cache"}
}

// runGui runs a short command in the graphical view as the GUI user and returns its output.
func (e *Env) runGui(timeout time.Duration, stdin []byte, argv ...string) ([]byte, []byte, int, error) {
	outR, outW, _ := os.Pipe()
	errR, errW, _ := os.Pipe()
	var inR *os.File
	var inW *os.File
	if stdin != nil {
		inR, inW, _ = os.Pipe()
	}
	p, err := e.start(runOpts{kind: "gui", argv: argv, stdin: inR, stdout: outW, stderr: errW, extraEnv: e.guiEnv(), nproc: 4096})
	outW.Close()
	errW.Close()
	if inR != nil {
		inR.Close()
	}
	if err != nil {
		outR.Close()
		errR.Close()
		if inW != nil {
			inW.Close()
		}
		return nil, nil, -1, err
	}
	if inW != nil {
		go func() { inW.Write(stdin); inW.Close() }()
	}
	var ob, eb bytes.Buffer
	done := make(chan struct{}, 2)
	go func() { io.Copy(&ob, io.LimitReader(outR, 64<<20)); outR.Close(); done <- struct{}{} }()
	go func() { io.Copy(&eb, io.LimitReader(errR, 1<<20)); errR.Close(); done <- struct{}{} }()
	if !p.wait(timeout) {
		syscall.Kill(-p.pid, syscall.SIGKILL)
		syscall.Kill(p.pid, syscall.SIGKILL)
		p.wait(0)
	}
	<-done
	<-done
	return ob.Bytes(), eb.Bytes(), p.status.ExitStatus(), nil
}

func (e *Env) guiStart(req Req) (map[string]any, error) {
	if _, err := e.ensureUp(); err != nil {
		return nil, err
	}
	if d.base.Browser == "" {
		return nil, oe("unsupported", "this system image has no browser")
	}
	e.opMu.Lock()
	defer e.opMu.Unlock()
	a := e.a
	e.mu.Lock()
	g := e.gui
	if g != nil && g.State == "running" && g.xvfb != nil && !g.xvfb.exited() && g.browser != nil && !g.browser.exited() {
		e.mu.Unlock()
		return map[string]any{"gui": e.guiSnapshotLocked(), "existing": true}, nil
	}
	e.mu.Unlock()

	w, h := int(req.num("width", 1280)), int(req.num("height", 800))
	if w < 320 || w > 3840 || h < 240 || h > 2160 {
		return nil, oe("bad-request", "size out of range")
	}
	displayAlive := g != nil && g.xvfb != nil && !g.xvfb.exited() && g.anchor != nil && !g.anchor.exited()
	if !displayAlive {
		if g != nil && g.anchor != nil {
			syscall.Kill(g.anchor.pid, syscall.SIGKILL)
		}
		e.mu.Lock()
		agentPid := e.anchor.pid
		e.mu.Unlock()
		root := filepath.Join(runDir(a), "gui-root")
		os.MkdirAll(root, 0755)
		gp, gpid, err := startAnchor("gui", a, root, agentPid)
		if err != nil {
			return nil, err
		}
		g = &Gui{SessionID: randID("g-"), State: "starting", Width: w, Height: h, Started: now(), Browser: d.base.Browser,
			anchor: gp, anchorPid: gpid}
		e.mu.Lock()
		e.gui = g
		e.mu.Unlock()
		// X authority cookie, readable only by the GUI user
		cookie := make([]byte, 16)
		rand.Read(cookie)
		gs := filepath.Join(mntDir(a), "gui")
		for _, sub := range []string{"config", "cache", "profile"} {
			os.MkdirAll(filepath.Join(gs, sub), 0700)
			os.Chown(filepath.Join(gs, sub), a.guiUID(), a.guiUID())
		}
		if _, eb, code, err := e.runGui(10*time.Second, nil, "/usr/bin/xauth", "-q", "-f", "/run/sar-gui/Xauthority", "add", guiDisplay, ".", hex.EncodeToString(cookie)); err != nil || code != 0 {
			return nil, oe("display-session-crashed", "xauth: %v %s", err, eb)
		}
		lg, _ := openRingLog(filepath.Join(mntDir(a), "logs", "gui-display.log"), 512<<10)
		xp, err := e.start(runOpts{kind: "gui", argv: []string{"/usr/bin/Xvfb", guiDisplay, "-screen", "0", fmt.Sprintf("%dx%dx24", w, h),
			"-nolisten", "tcp", "-nolisten", "local", "-auth", "/run/sar-gui/Xauthority", "-noreset", "+extension", "XTEST"},
			extraEnv: e.guiEnv(), stdout: logFileOf(lg), stderr: logFileOf(lg), nproc: 4096})
		if err != nil {
			return nil, oe("display-session-crashed", "%v", err)
		}
		e.mu.Lock()
		g.xvfb = xp
		e.mu.Unlock()
		sock := fmt.Sprintf("/proc/%d/root/tmp/.X11-unix/X1", gpid)
		ok := false
		for i := 0; i < 100; i++ {
			if _, err := os.Stat(sock); err == nil {
				ok = true
				break
			}
			if xp.exited() {
				break
			}
			time.Sleep(100 * time.Millisecond)
		}
		if !ok {
			return nil, oe("display-session-crashed", "the display did not start")
		}
		go e.watchDisplay(g, xp)
	}
	if err := e.launchBrowser(g, req.str("url")); err != nil {
		return nil, err
	}
	e.mu.Lock()
	g.State, g.Reason = "running", ""
	e.mu.Unlock()
	d.mu.Lock()
	a.GuiWasRunning = true
	a.Interrupted = nil
	d.save()
	d.mu.Unlock()
	updateWakelock()
	return map[string]any{"gui": e.guiSnapshot(), "existing": false}, nil
}

func (e *Env) guiSnapshotLocked() *Gui {
	g := *e.gui
	g.Display = e.gui.xvfb != nil && !e.gui.xvfb.exited()
	g.BrowserUp = e.gui.browser != nil && !e.gui.browser.exited()
	return &g
}

// logFileOf turns a RingLog into a pipe writer for a child process.
func logFileOf(l *RingLog) *os.File {
	if l == nil {
		return nil
	}
	r, w, _ := os.Pipe()
	go func() { io.Copy(l, r); r.Close() }()
	go func() { time.Sleep(2 * time.Second); w.Close() }() // the child keeps its own copy
	return w
}

func browserArgs(w, h int) []string {
	return []string{"/usr/bin/chromium", "--user-data-dir=/run/sar-gui/profile", "--no-first-run",
		"--no-default-browser-check", "--password-store=basic", "--disable-gpu", "--disable-features=Translate,MediaRouter",
		fmt.Sprintf("--window-size=%d,%d", w, h), "--window-position=0,0", "--disable-session-crashed-bubble",
		"--hide-crash-restore-bubble", "--lang=en-US"}
}

func (e *Env) launchBrowser(g *Gui, url string) error {
	if url == "" {
		url = "about:blank"
	}
	lg, _ := openRingLog(filepath.Join(mntDir(e.a), "logs", "gui-browser.log"), 1<<20)
	args := append(browserArgs(g.Width, g.Height), url)
	bp, err := e.start(runOpts{kind: "gui", argv: args, extraEnv: e.guiEnv(), stdout: logFileOf(lg), stderr: logFileOf(lg), nproc: 4096})
	if err != nil {
		return oe("browser-crashed", "%v", err)
	}
	e.mu.Lock()
	g.browser = bp
	e.mu.Unlock()
	// wait for a browser window
	for i := 0; i < 150; i++ {
		out, _, _, _ := e.runGui(5*time.Second, nil, "/usr/bin/xdotool", "search", "--onlyvisible", "--class", "chromium")
		if strings.TrimSpace(string(out)) != "" {
			go e.watchBrowser(g, bp)
			return nil
		}
		if bp.exited() {
			return oe("browser-crashed", "the browser exited during start (see logs/gui-browser.log)")
		}
		time.Sleep(200 * time.Millisecond)
	}
	go e.watchBrowser(g, bp)
	return oe("browser-crashed", "the browser did not open a window")
}

// watchDisplay / watchBrowser turn unexpected exits into the two distinct visible crash states (FR-GUI-17).
// Nothing is restarted or replayed automatically (FR-GUI-18).
func (e *Env) watchDisplay(g *Gui, xp *proc) {
	xp.wait(0)
	e.mu.Lock()
	if e.gui != g || g.stopping {
		e.mu.Unlock()
		return
	}
	g.State, g.Reason, g.Takeover = "display-session-crashed", fmt.Sprintf("display exited (%s)", exitText(xp)), false
	bp := g.browser
	e.mu.Unlock()
	if bp != nil && !bp.exited() {
		syscall.Kill(-bp.pid, syscall.SIGKILL)
		syscall.Kill(bp.pid, syscall.SIGKILL)
	}
	d.mu.Lock()
	e.a.Interrupted = &Event{At: now(), Kind: "display-session-crashed", Reason: g.Reason}
	e.a.event("display-session-crashed", g.Reason)
	d.save()
	d.mu.Unlock()
	updateWakelock()
}

func (e *Env) watchBrowser(g *Gui, bp *proc) {
	bp.wait(0)
	e.mu.Lock()
	if e.gui != g || g.browser != bp || g.stopping || g.State != "running" {
		e.mu.Unlock()
		return
	}
	if g.xvfb == nil || g.xvfb.exited() {
		e.mu.Unlock()
		return // reported as a display crash
	}
	g.State, g.Reason = "browser-crashed", fmt.Sprintf("browser exited (%s)", exitText(bp))
	e.mu.Unlock()
	d.mu.Lock()
	e.a.Interrupted = &Event{At: now(), Kind: "browser-crashed", Reason: g.Reason}
	e.a.event("browser-crashed", g.Reason)
	d.save()
	d.mu.Unlock()
	updateWakelock()
}

func exitText(p *proc) string {
	if p.status.Signaled() {
		return "signal " + p.status.Signal().String()
	}
	return "exit " + strconv.Itoa(p.status.ExitStatus())
}

func (e *Env) guiLive() (*Gui, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	g := e.gui
	if g == nil || g.State == "stopped" {
		return nil, oe("unavailable", "no graphical session; call gui.start")
	}
	switch g.State {
	case "display-session-crashed":
		return nil, oe("display-session-crashed", "%s", g.Reason)
	}
	return g, nil
}

func (e *Env) guiWindows() (map[string]any, error) {
	if _, err := e.guiLive(); err != nil {
		return nil, err
	}
	script := `for w in $(xdotool search --onlyvisible --name '.*' 2>/dev/null); do
  eval "$(xdotool getwindowgeometry --shell "$w" 2>/dev/null)"
  printf '%s\t%s\t%s\t%s\t%s\t%s\n' "$w" "$X" "$Y" "$WIDTH" "$HEIGHT" "$(xdotool getwindowname "$w" 2>/dev/null)"
done
xdotool getactivewindow 2>/dev/null || true`
	out, _, _, err := e.runGui(10*time.Second, nil, "/bin/bash", "-c", script)
	if err != nil {
		return nil, err
	}
	var wins []any
	active := ""
	for _, l := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		f := strings.SplitN(l, "\t", 6)
		if len(f) == 1 && f[0] != "" {
			active = f[0]
			continue
		}
		if len(f) < 6 {
			continue
		}
		x, _ := strconv.Atoi(f[1])
		y, _ := strconv.Atoi(f[2])
		w, _ := strconv.Atoi(f[3])
		h, _ := strconv.Atoi(f[4])
		if w <= 1 || h <= 1 {
			continue
		}
		wins = append(wins, map[string]any{"window": f[0], "x": x, "y": y, "width": w, "height": h, "title": f[5]})
	}
	g := e.guiSnapshot()
	return map[string]any{"windows": wins, "active": active, "screen": map[string]any{"width": g.Width, "height": g.Height}}, nil
}

func pngSize(b []byte) (int, int) {
	if len(b) < 24 || string(b[1:4]) != "PNG" {
		return 0, 0
	}
	return int(binary.BigEndian.Uint32(b[16:20])), int(binary.BigEndian.Uint32(b[20:24]))
}

func (e *Env) captureBytes(window string, maxSide int) ([]byte, error) {
	if _, err := e.guiLive(); err != nil {
		return nil, err
	}
	target := "root"
	if window != "" {
		if _, err := strconv.ParseUint(window, 10, 64); err != nil {
			return nil, oe("bad-request", "window must be a window id")
		}
		target = window
	}
	args := []string{"/usr/bin/import", "-silent", "-display", guiDisplay, "-window", target}
	if maxSide > 0 {
		args = append(args, "-resize", fmt.Sprintf("%dx%d>", maxSide, maxSide))
	}
	args = append(args, "png:-")
	out, eb, code, err := e.runGui(20*time.Second, nil, args...)
	if err != nil {
		return nil, err
	}
	if code != 0 || len(out) == 0 {
		return nil, oe("failed", "capture failed: %s", strings.TrimSpace(string(eb)))
	}
	return out, nil
}

func (e *Env) guiCapture(req Req) (map[string]any, error) {
	b, err := e.captureBytes(req.str("window"), int(req.num("maxSide", 0)))
	if err != nil {
		return nil, err
	}
	w, h := pngSize(b)
	g := e.guiSnapshot()
	return map[string]any{"format": "png", "width": w, "height": h, "pngB64": base64.StdEncoding.EncodeToString(b),
		"screen": map[string]any{"width": g.Width, "height": g.Height}, "browser": g.State}, nil
}

// guiInput performs pointer and keyboard input. principal is "agent" or "user" (system viewer during takeover).
func (e *Env) guiInput(req Req, principal string) (map[string]any, error) {
	g, err := e.guiLive()
	if err != nil {
		return nil, err
	}
	e.mu.Lock()
	takeover := g.Takeover
	e.mu.Unlock()
	if principal == "agent" && takeover {
		return nil, oe("user-controlled", "the user has taken control; wait for hand-back")
	}
	if principal == "user" && !takeover {
		return nil, oe("bad-request", "take control first")
	}
	action := req.str("action")
	xi := func(k string) string { return strconv.Itoa(int(req.num(k, 0))) }
	inRange := func(x, y float64) bool { return x >= 0 && y >= 0 && x < float64(g.Width) && y < float64(g.Height) }
	button := strconv.Itoa(int(req.num("button", 1)))
	var args []string
	switch action {
	case "move":
		args = []string{"mousemove", "--sync", xi("x"), xi("y")}
	case "click":
		if !inRange(req.num("x", -1), req.num("y", -1)) {
			return nil, oe("bad-request", "point outside the screen")
		}
		args = []string{"mousemove", "--sync", xi("x"), xi("y"), "click"}
		if n := int(req.num("count", 1)); n > 1 {
			args = append(args, "--repeat", strconv.Itoa(n), "--delay", "80")
		}
		args = append(args, button)
	case "drag":
		if !inRange(req.num("x", -1), req.num("y", -1)) || !inRange(req.num("toX", -1), req.num("toY", -1)) {
			return nil, oe("bad-request", "point outside the screen")
		}
		args = []string{"mousemove", "--sync", xi("x"), xi("y"), "mousedown", button, "sleep", "0.1"}
		steps := 8
		x0, y0, x1, y1 := req.num("x", 0), req.num("y", 0), req.num("toX", 0), req.num("toY", 0)
		for i := 1; i <= steps; i++ {
			args = append(args, "mousemove", strconv.Itoa(int(x0+(x1-x0)*float64(i)/float64(steps))), strconv.Itoa(int(y0+(y1-y0)*float64(i)/float64(steps))), "sleep", "0.03")
		}
		args = append(args, "mouseup", button)
	case "scroll":
		dy := int(req.num("dy", 0))
		dx := int(req.num("dx", 0))
		if req["x"] != nil {
			args = []string{"mousemove", "--sync", xi("x"), xi("y")}
		}
		add := func(n int, pos, neg string) {
			b := pos
			if n < 0 {
				b, n = neg, -n
			}
			if n > 0 {
				if n > 50 {
					n = 50
				}
				args = append(args, "click", "--repeat", strconv.Itoa(n), "--delay", "30", b)
			}
		}
		add(dy, "5", "4")
		add(dx, "7", "6")
		if len(args) == 0 {
			return nil, oe("bad-request", "dy or dx required")
		}
	case "key":
		keys := req.str("keys")
		if keys == "" || strings.HasPrefix(keys, "-") {
			return nil, oe("bad-request", "keys required, for example ctrl+l or Return")
		}
		args = append([]string{"key", "--clearmodifiers"}, strings.Fields(keys)...)
	case "type":
		text := req.str("text")
		if text == "" {
			return nil, oe("bad-request", "text required")
		}
		if len(text) > 20000 {
			return nil, oe("bad-request", "text too long")
		}
		if err := e.typeText(text); err != nil {
			return nil, err
		}
		return map[string]any{"action": action, "done": true}, nil
	default:
		return nil, oe("bad-request", "action must be move, click, drag, scroll, key or type")
	}
	_, eb, code, err := e.runGui(60*time.Second, nil, append([]string{"/usr/bin/xdotool"}, args...)...)
	if err != nil {
		return nil, err
	}
	if code != 0 {
		return nil, oe("failed", "input failed: %s", strings.TrimSpace(string(eb)))
	}
	// typed text is never logged (FR-GUI-14)
	return map[string]any{"action": action, "done": true}, nil
}

// typeText types text into the focused window. ASCII goes through `xdotool type`. Other characters (Chinese,
// emoji) are not left to xdotool's single scratch keycode, which it remaps for every character: applications can
// read a key press before that remap settles and drop or repeat characters. Instead every distinct character of a
// chunk gets its own free keycode (xmodmap), the mapping settles once, the characters are sent by keysym, and the
// keycodes are freed again.
func (e *Env) typeText(text string) error {
	x := func(argv ...string) error {
		_, eb, code, err := e.runGui(60*time.Second, nil, argv...)
		if err != nil {
			return err
		}
		if code != 0 {
			return oe("failed", "input failed: %s", strings.TrimSpace(string(eb)))
		}
		return nil
	}
	free, err := e.freeKeycodes()
	if err != nil {
		return err
	}
	runes := []rune(text)
	for i := 0; i < len(runes); {
		if runes[i] < 128 {
			j := i
			for j < len(runes) && runes[j] < 128 {
				j++
			}
			if err := x("/usr/bin/xdotool", "type", "--delay", "12", "--", string(runes[i:j])); err != nil {
				return err
			}
			i = j
			continue
		}
		// a chunk of non-ASCII characters using at most len(free) distinct keycodes
		code := map[rune]string{}
		j := i
		for j < len(runes) && runes[j] >= 128 {
			if _, ok := code[runes[j]]; !ok {
				if len(code) == len(free) {
					break
				}
				code[runes[j]] = free[len(code)]
			}
			j++
		}
		mapArgs, unmapArgs := []string{"/usr/bin/xmodmap"}, []string{"/usr/bin/xmodmap"}
		for r, kc := range code {
			mapArgs = append(mapArgs, "-e", fmt.Sprintf("keycode %s = U%04X", kc, r))
			unmapArgs = append(unmapArgs, "-e", fmt.Sprintf("keycode %s =", kc))
		}
		if err := x(mapArgs...); err != nil {
			return err
		}
		time.Sleep(150 * time.Millisecond)
		keys := []string{"/usr/bin/xdotool", "key", "--delay", "25"}
		for _, r := range runes[i:j] {
			keys = append(keys, fmt.Sprintf("U%04X", r))
		}
		err := x(keys...)
		time.Sleep(100 * time.Millisecond)
		x(unmapArgs...)
		if err != nil {
			return err
		}
		i = j
	}
	return nil
}

// freeKeycodes lists keycodes with no symbols in the display's keymap (cached per graphical session).
func (e *Env) freeKeycodes() ([]string, error) {
	e.mu.Lock()
	g := e.gui
	if g != nil && len(g.freeKC) > 0 {
		kc := g.freeKC
		e.mu.Unlock()
		return kc, nil
	}
	e.mu.Unlock()
	out, _, code, err := e.runGui(10*time.Second, nil, "/usr/bin/xmodmap", "-pke")
	if err != nil || code != 0 {
		return nil, oe("failed", "keymap unavailable")
	}
	var free []string
	for _, l := range strings.Split(string(out), "\n") {
		f := strings.Fields(l)
		if len(f) == 3 && f[0] == "keycode" && f[2] == "=" {
			if n, _ := strconv.Atoi(f[1]); n >= 100 {
				free = append(free, f[1])
			}
		}
	}
	if len(free) > 64 {
		free = free[:64]
	}
	if len(free) == 0 {
		return nil, oe("failed", "no free keycodes for text input")
	}
	e.mu.Lock()
	if e.gui != nil {
		e.gui.freeKC = free
	}
	e.mu.Unlock()
	return free, nil
}

func (e *Env) guiOpen(req Req) (map[string]any, error) {
	g, err := e.guiLive()
	if err != nil {
		return nil, err
	}
	e.mu.Lock()
	takeover := g.Takeover
	e.mu.Unlock()
	if takeover {
		return nil, oe("user-controlled", "the user has taken control; wait for hand-back")
	}
	url := req.str("url")
	if url == "" || strings.HasPrefix(url, "-") {
		return nil, oe("bad-request", "url required")
	}
	if g.State == "browser-crashed" || g.browser == nil || g.browser.exited() {
		if err := e.launchBrowser(g, url); err != nil {
			return nil, err
		}
		e.mu.Lock()
		g.State, g.Reason = "running", ""
		e.mu.Unlock()
		return map[string]any{"opened": url, "browserRestarted": true}, nil
	}
	_, eb, code, err := e.runGui(20*time.Second, nil, append(browserArgs(g.Width, g.Height), url)...)
	if err != nil {
		return nil, err
	}
	if code != 0 {
		return nil, oe("failed", "open failed: %s", strings.TrimSpace(string(eb)))
	}
	return map[string]any{"opened": url}, nil
}

func (e *Env) guiStop(reason string) (map[string]any, error) {
	e.mu.Lock()
	g := e.gui
	if g == nil {
		e.mu.Unlock()
		return map[string]any{"state": "stopped"}, nil
	}
	g.stopping = true
	e.mu.Unlock()
	for _, p := range []*proc{g.browser, g.xvfb} {
		if p != nil && !p.exited() {
			syscall.Kill(-p.pid, syscall.SIGTERM)
			syscall.Kill(p.pid, syscall.SIGTERM)
			if !p.wait(3 * time.Second) {
				syscall.Kill(-p.pid, syscall.SIGKILL)
				syscall.Kill(p.pid, syscall.SIGKILL)
			}
		}
	}
	if g.anchor != nil {
		syscall.Kill(g.anchor.pid, syscall.SIGKILL)
	}
	e.mu.Lock()
	g.State, g.Reason, g.Takeover = "stopped", reason, false
	e.mu.Unlock()
	d.mu.Lock()
	e.a.GuiWasRunning = false
	d.save()
	d.mu.Unlock()
	updateWakelock()
	return map[string]any{"state": "stopped"}, nil
}

func (e *Env) setTakeover(on bool) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.gui == nil || e.gui.State == "stopped" {
		return oe("unavailable", "no graphical session")
	}
	e.gui.Takeover = on
	return nil
}
