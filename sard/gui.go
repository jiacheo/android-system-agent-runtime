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
	anchorAt  string // the anchor's start time, see Env.anchorAt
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
	startURL := "about:blank"
	if s := req.str("url"); s != "" {
		u, err := browserURL(s)
		if err != nil {
			return nil, err
		}
		startURL = u
	}
	if e.userControlled() {
		return nil, errUserControlled()
	}
	e.opMu.Lock()
	defer e.opMu.Unlock()
	a := e.a
	e.mu.Lock()
	g := e.gui
	if g != nil && g.State == "running" && g.xvfb != nil && !g.xvfb.exited() && g.browser != nil && !g.browser.exited() {
		snap := e.guiSnapshotLocked()
		e.mu.Unlock()
		return map[string]any{"gui": snap, "existing": true}, nil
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
			anchor: gp, anchorPid: gpid, anchorAt: procStart(gpid)}
		if !homeNoSymFollow(gpid) {
			logf("env %s: this kernel does not mount the browser's view of the Agent's home with nosymfollow (Linux 5.10); the browser can follow the Agent's links", a.ID)
		}
		e.mu.Lock()
		e.gui = g
		e.mu.Unlock()
		// X authority cookie, readable only by the GUI user
		cookie := make([]byte, 16)
		rand.Read(cookie)
		gs := filepath.Join(mntDir(a), "gui")
		// the GUI user owns gs: these entries are never followed (ownDir)
		for _, sub := range []string{"config", "cache", "profile"} {
			if err := ownDir(filepath.Join(gs, sub), a.guiUID(), a.guiUID(), 0700); err != nil {
				return nil, oe("failed", "browser state: %v", err)
			}
		}
		if _, eb, code, err := e.runGui(10*time.Second, nil, "/usr/bin/xauth", "-q", "-f", "/run/sar-gui/Xauthority", "add", guiDisplay, ".", hex.EncodeToString(cookie)); err != nil || code != 0 {
			return nil, oe("display-session-crashed", "xauth: %v %s", err, eb)
		}
		lg, _ := openRingLog(filepath.Join(mntDir(a), "logs", "gui-display.log"), 512<<10)
		lw := logPipe(lg)
		xp, err := e.start(runOpts{kind: "gui", argv: []string{"/usr/bin/Xvfb", guiDisplay, "-screen", "0", fmt.Sprintf("%dx%dx24", w, h),
			"-nolisten", "tcp", "-nolisten", "local", "-auth", "/run/sar-gui/Xauthority", "-noreset", "+extension", "XTEST"},
			extraEnv: e.guiEnv(), stdout: lw, stderr: lw, nproc: 4096})
		if lw != nil {
			lw.Close() // the child has its copy
		}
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
	if err := e.launchBrowser(g, startURL); err != nil {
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

// homeNoSymFollow tells whether the graphical view held by process pid has the Agent's home mounted nosymfollow.
func homeNoSymFollow(pid int) bool {
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/mountinfo", pid))
	if err != nil {
		return false
	}
	for _, l := range strings.Split(string(b), "\n") {
		f := strings.Fields(l)
		if len(f) > 5 && f[4] == "/home/agent" {
			return strings.Contains(","+f[5]+",", ",nosymfollow,")
		}
	}
	return false
}

// logPipe gives a child process a pipe into a RingLog. The caller closes the returned file once the child has its
// copy; the log file is closed when the last writer (the child and whatever it started) is gone.
func logPipe(l *RingLog) *os.File {
	if l == nil {
		return nil
	}
	r, w, err := os.Pipe()
	if err != nil {
		l.Close()
		return nil
	}
	go func() { io.Copy(l, r); r.Close(); l.Close() }()
	return w
}

func browserArgs(w, h int) []string {
	return []string{"/usr/bin/chromium", "--user-data-dir=/run/sar-gui/profile", "--no-first-run",
		"--no-default-browser-check", "--password-store=basic", "--disable-gpu", "--disable-features=Translate,MediaRouter",
		fmt.Sprintf("--window-size=%d,%d", w, h), "--window-position=0,0", "--disable-session-crashed-bubble",
		"--hide-crash-restore-bubble", "--lang=en-US"}
}

// launchBrowser starts Chromium on url, which the caller has passed through browserURL. The address follows "--",
// after which Chromium reads no more switches.
func (e *Env) launchBrowser(g *Gui, url string) error {
	lg, _ := openRingLog(filepath.Join(mntDir(e.a), "logs", "gui-browser.log"), 1<<20)
	args := append(browserArgs(g.Width, g.Height), "--", url)
	lw := logPipe(lg)
	bp, err := e.start(runOpts{kind: "gui", argv: args, extraEnv: e.guiEnv(), stdout: lw, stderr: lw, nproc: 4096})
	if lw != nil {
		lw.Close() // the child has its copy
	}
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

// userControlled: the person has taken control of the graphical session. Until hand-back the Agent neither acts on
// it nor looks at it: what the person types and sees then (a password, a one-time code) is theirs.
func (e *Env) userControlled() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.gui != nil && e.gui.State != "stopped" && e.gui.Takeover
}

func errUserControlled() error {
	return oe("user-controlled", "the user has taken control; wait for hand-back")
}

// guiWindows lists the windows (with their titles) for the Agent; refused while the person is in control.
func (e *Env) guiWindows() (map[string]any, error) {
	if _, err := e.guiLive(); err != nil {
		return nil, err
	}
	if e.userControlled() {
		return nil, errUserControlled()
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
	wins := []any{} // an empty list, not null, when no window is up yet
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

// guiCapture is the Agent's screenshot; refused while the person is in control (the system viewer, which shows the
// person their own session, uses captureBytes directly).
func (e *Env) guiCapture(req Req) (map[string]any, error) {
	if e.userControlled() {
		return nil, errUserControlled()
	}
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
	// Every number below becomes an xdotool argument: each is held to its range first (a negative one would be
	// read as an option, a huge repeat count would keep the pointer busy for as long as the request may run).
	xi := func(k string) string { return strconv.Itoa(int(req.num(k, 0))) }
	inRange := func(x, y float64) bool { return x >= 0 && y >= 0 && x < float64(g.Width) && y < float64(g.Height) }
	bn := req.num("button", 1)
	if !(bn >= 1 && bn <= 9) {
		return nil, oe("bad-request", "button must be 1 to 9")
	}
	button := strconv.Itoa(int(bn))
	var args []string
	switch action {
	case "move":
		if !inRange(req.num("x", -1), req.num("y", -1)) {
			return nil, oe("bad-request", "point outside the screen")
		}
		args = []string{"mousemove", "--sync", xi("x"), xi("y")}
	case "click":
		if !inRange(req.num("x", -1), req.num("y", -1)) {
			return nil, oe("bad-request", "point outside the screen")
		}
		cn := req.num("count", 1)
		if !(cn >= 1 && cn <= 20) {
			return nil, oe("bad-request", "count must be 1 to 20")
		}
		args = []string{"mousemove", "--sync", xi("x"), xi("y"), "click"}
		if n := int(cn); n > 1 {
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
		fy, fx := req.num("dy", 0), req.num("dx", 0)
		if !(fy >= -1000 && fy <= 1000 && fx >= -1000 && fx <= 1000) {
			return nil, oe("bad-request", "dy and dx must be -1000 to 1000")
		}
		dy, dx := int(fy), int(fx)
		if req["x"] != nil || req["y"] != nil {
			if !inRange(req.num("x", -1), req.num("y", -1)) {
				return nil, oe("bad-request", "point outside the screen")
			}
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
		keys, err := keyArgs(req.str("keys"))
		if err != nil {
			return nil, err
		}
		args = append([]string{"key", "--clearmodifiers"}, keys...)
	case "type":
		text := req.str("text")
		if text == "" {
			return nil, oe("bad-request", "text required")
		}
		if len(text) > 20000 {
			return nil, oe("bad-request", "text too long")
		}
		if err := e.typeText(text, principal); err != nil {
			return nil, err
		}
		return map[string]any{"action": action, "done": true}, nil
	default:
		return nil, oe("bad-request", "action must be move, click, drag, scroll, key or type")
	}
	e.inMu.Lock()
	defer e.inMu.Unlock()
	if principal == "agent" && e.userControlled() {
		return nil, errUserControlled() // the person took control while this request waited its turn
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
//
// The text is sent in steps of at most typeStep characters, each under inMu, and before each step of the Agent's
// typing the takeover is checked again: when the person takes control, typing the Agent began earlier stops within
// a step instead of running on into whatever the person focuses next (a password field).
func (e *Env) typeText(text, principal string) error {
	step := func(f func() error) error {
		e.inMu.Lock()
		defer e.inMu.Unlock()
		if principal == "agent" && e.userControlled() {
			return errUserControlled()
		}
		return f()
	}
	// The text goes to the tools on standard input, never as arguments: a process's arguments can be read by
	// others on the device (ps, a bug report), and what is typed may be the person's password during takeover.
	// For the same reason a tool's error output, which may echo its input, is not reported.
	xin := func(stdin string, argv ...string) error {
		_, _, code, err := e.runGui(60*time.Second, []byte(stdin), argv...)
		if err != nil {
			return err
		}
		if code != 0 {
			return oe("failed", "input failed (%s exited %d)", filepath.Base(argv[0]), code)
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
			for j < len(runes) && runes[j] < 128 && j-i < typeStep {
				j++
			}
			part := string(runes[i:j])
			if err := step(func() error {
				return xin(part, "/usr/bin/xdotool", "type", "--delay", "12", "--file", "-")
			}); err != nil {
				return err
			}
			i = j
			continue
		}
		// a chunk of non-ASCII characters using at most len(free) distinct keycodes
		code := map[rune]string{}
		j := i
		for j < len(runes) && runes[j] >= 128 && j-i < typeStep {
			if _, ok := code[runes[j]]; !ok {
				if len(code) == len(free) {
					break
				}
				code[runes[j]] = free[len(code)]
			}
			j++
		}
		var mapping, unmapping, keys strings.Builder
		for r, kc := range code {
			fmt.Fprintf(&mapping, "keycode %s = U%04X\n", kc, r)
			fmt.Fprintf(&unmapping, "keycode %s =\n", kc)
		}
		keys.WriteString("key --delay 25")
		for _, r := range runes[i:j] {
			fmt.Fprintf(&keys, " U%04X", r)
		}
		keys.WriteString("\n")
		// one step: map, type, unmap (the keycodes are never left mapped when a step is refused)
		if err := step(func() error {
			if err := xin(mapping.String(), "/usr/bin/xmodmap", "-"); err != nil {
				return err
			}
			time.Sleep(150 * time.Millisecond)
			err := xin(keys.String(), "/usr/bin/xdotool", "-") // a script on standard input
			time.Sleep(100 * time.Millisecond)
			xin(unmapping.String(), "/usr/bin/xmodmap", "-")
			return err
		}); err != nil {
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
	url, err := browserURL(req.str("url"))
	if err != nil {
		return nil, err
	}
	e.inMu.Lock()
	defer e.inMu.Unlock()
	if e.userControlled() {
		return nil, errUserControlled()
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
	_, eb, code, err := e.runGui(20*time.Second, nil, append(browserArgs(g.Width, g.Height), "--", url)...)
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
	e.killUID(e.a.guiUID()) // helpers the browser left behind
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
	if e.gui == nil || e.gui.State == "stopped" {
		e.mu.Unlock()
		return oe("unavailable", "no graphical session")
	}
	e.gui.Takeover = on
	e.mu.Unlock()
	if on {
		// Input the Agent already had under way ends before the person is told they are in control. Every input
		// action, and every step of typing, checks the takeover under inMu: once this lock has been held, none of
		// the Agent's is running and none will start.
		e.inMu.Lock()
		e.inMu.Unlock()
	}
	return nil
}

// typeStep is how many characters one step of typing sends (about a second of typing).
const typeStep = 64
