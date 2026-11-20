//go:build linux

package main

import (
	"bufio"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// ---- system channel: the SAR system app (uid 1000) ----
//
// The app attaches one long-lived connection with {"op":"sys.attach"}. Over it sard asks who a UID is
// (package, signing certificate, compatibility, INTERNET) and pushes events the system UI must show
// (consent prompt, delete confirmation, state changes).

type SysChannel struct {
	mu      sync.Mutex
	c       *Conn
	rid     int
	waiting map[int]sysWait
	cache   map[int]cachedApp
	ready   chan struct{}
}

// sysWait is a request sent to the system app on connection c and not answered yet.
type sysWait struct {
	ch chan map[string]any
	c  *Conn
}

type cachedApp struct {
	info *AppInfo
	at   time.Time
}

func newSysChannel() *SysChannel {
	return &SysChannel{waiting: map[int]sysWait{}, cache: map[int]cachedApp{}, ready: make(chan struct{})}
}

func (s *SysChannel) attach(c *Conn) {
	s.mu.Lock()
	old := s.c
	s.c = c
	select {
	case <-s.ready:
	default:
		close(s.ready)
	}
	s.mu.Unlock()
	if old != nil {
		old.c.Close()
	}
	logf("system UI attached")
	for {
		line, err := c.r.ReadBytes('\n')
		if err != nil {
			break
		}
		var m map[string]any
		if json.Unmarshal(line, &m) != nil {
			continue
		}
		rid, _ := m["rid"].(float64)
		s.mu.Lock()
		w, ok := s.waiting[int(rid)]
		if ok && w.c == c {
			delete(s.waiting, int(rid))
		}
		s.mu.Unlock()
		if ok && w.c == c {
			w.ch <- m
		}
	}
	s.mu.Lock()
	if s.c == c {
		s.c = nil
		s.ready = make(chan struct{})
	}
	// requests sent on this connection will never be answered: end them now instead of at their timeouts
	for rid, w := range s.waiting {
		if w.c == c {
			delete(s.waiting, rid)
			w.ch <- map[string]any{"error": "the system runtime UI went away"}
		}
	}
	s.mu.Unlock()
	logf("system UI detached")
}

func (s *SysChannel) conn(wait time.Duration) (*Conn, error) {
	s.mu.Lock()
	c, ready := s.c, s.ready
	s.mu.Unlock()
	if c != nil {
		return c, nil
	}
	select {
	case <-ready:
	case <-time.After(wait):
		return nil, oe("unavailable", "the system runtime UI is not running yet")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.c == nil {
		return nil, oe("unavailable", "the system runtime UI is not running")
	}
	return s.c, nil
}

func (s *SysChannel) call(req map[string]any, timeout time.Duration) (map[string]any, error) {
	c, err := s.conn(15 * time.Second)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	s.rid++
	rid := s.rid
	ch := make(chan map[string]any, 1)
	s.waiting[rid] = sysWait{ch, c}
	s.mu.Unlock()
	req["rid"] = rid
	if err := c.send(req); err != nil {
		s.mu.Lock()
		delete(s.waiting, rid)
		s.mu.Unlock()
		return nil, oe("unavailable", "system UI: %v", err)
	}
	select {
	case m := <-ch:
		if e, _ := m["error"].(string); e != "" {
			return nil, oe("failed", "%s", e)
		}
		return m, nil
	case <-time.After(timeout):
		s.mu.Lock()
		delete(s.waiting, rid)
		s.mu.Unlock()
		return nil, oe("unavailable", "system UI did not answer")
	}
}

func (s *SysChannel) notify(evt map[string]any) error {
	c, err := s.conn(15 * time.Second)
	if err != nil {
		return err
	}
	return c.send(evt)
}

func (s *SysChannel) broadcast(evt map[string]any) {
	s.mu.Lock()
	c := s.c
	s.mu.Unlock()
	if c != nil {
		c.send(evt)
	}
}

func (s *SysChannel) resolve(uid int) (*AppInfo, error) {
	s.mu.Lock()
	if c, ok := s.cache[uid]; ok && time.Since(c.at) < 20*time.Second {
		s.mu.Unlock()
		return c.info, nil
	}
	s.mu.Unlock()
	m, err := s.call(map[string]any{"req": "resolve", "uid": uid}, 10*time.Second)
	if err != nil {
		return nil, err
	}
	info := &AppInfo{}
	b, _ := json.Marshal(m)
	json.Unmarshal(b, info)
	if info.Pkg == "" || info.Cert == "" {
		return nil, oe("incompatible", "the calling UID is not a single installed package")
	}
	s.mu.Lock()
	s.cache[uid] = cachedApp{info, time.Now()}
	s.mu.Unlock()
	return info, nil
}

func (s *SysChannel) forget() {
	s.mu.Lock()
	s.cache = map[int]cachedApp{}
	s.mu.Unlock()
}

// ---- system operations ----

func (d *D) handleSys(cl *Caller, c *Conn, req Req) (map[string]any, error) {
	op := req.str("op")
	switch op {
	case "sys.attach":
		c.send(map[string]any{"id": req["id"], "ok": true, "runtime": Version})
		d.sys.attach(c)
		return nil, errRaw
	case "sys.list":
		user := int(req.num("user", 0))
		d.mu.Lock()
		var as []*Agent
		for _, a := range d.reg.Agents {
			if a.User == user {
				as = append(as, a)
			}
		}
		d.mu.Unlock()
		sort.Slice(as, func(i, j int) bool { return as[i].Created < as[j].Created })
		var out []any
		for _, a := range as {
			out = append(out, d.agentView(a, true))
		}
		base := map[string]any{"available": d.base != nil}
		if d.base != nil {
			base["release"], base["browser"] = d.base.Release, d.base.Browser
		}
		return map[string]any{"agents": out, "base": base, "version": Version, "revokeBoundMs": revokeBound.Milliseconds()}, nil
	case "sys.netchanged":
		// the system app saw a network appear, go or change (Wi-Fi, cellular, a VPN): follow it now, and once more
		// shortly after, in case netd is still installing that network's rules
		go func() {
			routeEnvs(d.netUpAgents())
			time.Sleep(3 * time.Second)
			routeEnvs(d.netUpAgents())
		}()
		return map[string]any{}, nil
	case "sys.pkg":
		d.packageEvent(req.str("event"), req.str("pkg"), int(req.num("uid", -1)))
		return map[string]any{}, nil
	}
	a, err := d.agentFor(cl, req, false)
	if err != nil {
		return nil, err
	}
	switch op {
	case "sys.decide":
		// The answer to a prompt counts only while the request it answers is open. A prompt that is closed late (it
		// was left behind another window, or shown twice) must not turn an Agent the person has since allowed, or
		// revoked, into something else.
		d.mu.Lock()
		open := a.Consent == "pending"
		d.mu.Unlock()
		if !open {
			return map[string]any{"state": d.stateOf(a), "ignored": true}, nil
		}
		d.decide(a, req.boolean("allow"), req.boolean("restore"))
		d.sys.broadcast(map[string]any{"evt": "changed", "agentId": a.ID})
		return map[string]any{"state": d.stateOf(a)}, nil
	case "sys.allow": // "Allow again" from the management view
		d.mu.Lock()
		if a.Orphaned {
			d.mu.Unlock()
			return nil, oe("denied", "the app is uninstalled")
		}
		d.mu.Unlock()
		d.decide(a, true, true)
		return map[string]any{"state": d.stateOf(a)}, nil
	case "sys.pause":
		d.pause(a, "paused by user")
		return map[string]any{"state": d.stateOf(a)}, nil
	case "sys.resume":
		d.resume(a, "")
		return map[string]any{"state": d.stateOf(a)}, nil
	case "sys.revoke":
		took := d.revoke(a)
		return map[string]any{"state": d.stateOf(a), "stoppedInMs": took.Milliseconds(), "boundMs": revokeBound.Milliseconds()}, nil
	case "sys.delete":
		if !req.boolean("confirmed") {
			d.mu.Lock()
			d.deleteAnswered(a, false)
			d.mu.Unlock()
			return nil, oe("bad-request", "deletion needs the user's explicit confirmation")
		}
		d.deleteEnv(a)
		d.mu.Lock()
		d.deleteAnswered(a, true)
		d.mu.Unlock()
		return map[string]any{"state": "deleted"}, nil
	case "sys.takeover", "sys.handback":
		e := d.env(a)
		if err := e.setTakeover(op == "sys.takeover"); err != nil {
			return nil, err
		}
		d.mu.Lock()
		if op == "sys.takeover" {
			a.event("user-takeover", "")
		} else {
			a.event("hand-back", "")
		}
		d.save()
		d.mu.Unlock()
		return map[string]any{"gui": e.guiSnapshot(), "state": d.stateOf(a)}, nil
	case "sys.gui.capture":
		e := d.env(a)
		b, err := e.captureBytes("", int(req.num("maxSide", 0)))
		if err != nil {
			return nil, err
		}
		w, h := pngSize(b)
		return map[string]any{"pngB64": base64.StdEncoding.EncodeToString(b), "width": w, "height": h, "gui": e.guiSnapshot()}, nil
	case "sys.gui.input":
		if err := d.requireAllowed(a); err != nil {
			return nil, err
		}
		return d.env(a).guiInput(req, "user")
	case "sys.status":
		return d.agentView(a, true), nil
	}
	return nil, oe("bad-request", "unknown op %q", op)
}

func (d *D) pause(a *Agent, reason string) {
	d.mu.Lock()
	if a.Paused {
		d.mu.Unlock()
		return
	}
	a.Paused, a.PauseReason = true, reason
	a.event("paused", reason)
	d.save()
	e := d.envs[a.ID]
	d.mu.Unlock()
	if e != nil {
		e.setFrozen(true)
	}
	d.sys.broadcast(map[string]any{"evt": "changed", "agentId": a.ID})
}

// resume lifts a pause; with onlyReason set it only lifts a pause that had that reason (power policy).
func (d *D) resume(a *Agent, onlyReason string) {
	d.mu.Lock()
	if !a.Paused || (onlyReason != "" && a.PauseReason != onlyReason) {
		d.mu.Unlock()
		return
	}
	a.Paused, a.PauseReason = false, ""
	a.event("resumed", "")
	d.save()
	e := d.envs[a.ID]
	d.mu.Unlock()
	if e != nil {
		e.setFrozen(false)
	}
	d.sys.broadcast(map[string]any{"evt": "changed", "agentId": a.ID})
}

// revoke: further commands and input are refused at once (consent flips first), then everything running stops
// within revokeBound. Files and browser data are kept.
func (d *D) revoke(a *Agent) time.Duration {
	d.mu.Lock()
	a.Consent = "revoked"
	a.Paused = false
	d.save()
	d.mu.Unlock()
	took := d.stopAll(a, "revoked")
	d.mu.Lock()
	for _, t := range a.Tasks {
		if t.State == "running" {
			t.State, t.Reason, t.Ended = "stopped", "revoked", now()
		}
	}
	a.GuiWasRunning = false
	a.event("revoked", fmt.Sprintf("all work stopped in %d ms (bound %d ms)", took.Milliseconds(), revokeBound.Milliseconds()))
	d.save()
	d.mu.Unlock()
	d.sys.broadcast(map[string]any{"evt": "changed", "agentId": a.ID})
	return took
}

func (d *D) deleteEnv(a *Agent) {
	d.stopAll(a, "deleted")
	unmountVolume(a)
	os.Remove(volImage(a))
	os.RemoveAll(runDir(a))
	os.Remove(mntDir(a))
	os.Remove(cgroupDir(a))
	os.Remove(memcgDir(a))
	d.mu.Lock()
	logf("agent %s (%s/%s): environment deleted by the user", a.ID, a.Pkg, a.Name)
	delete(d.reg.Agents, a.ID)
	delete(d.envs, a.ID)
	d.save()
	d.mu.Unlock()
	d.sys.broadcast(map[string]any{"evt": "changed", "agentId": a.ID})
}

// packageEvent: force stop and uninstall, relayed by the system app from PackageManager broadcasts.
func (d *D) packageEvent(evt, pkg string, uid int) {
	d.sys.forget()
	user := uid / 100000
	d.mu.Lock()
	var as []*Agent
	for _, a := range d.reg.Agents {
		if a.Pkg == pkg && a.User == user && !a.Retained {
			as = append(as, a)
		}
	}
	d.mu.Unlock()
	for _, a := range as {
		switch evt {
		case "force-stop":
			// FR-RUN-07: an intentional stop. Files, profile and Allow stay; nothing restarts on its own.
			d.mu.Lock()
			running := d.envs[a.ID] != nil && d.envs[a.ID].busy()
			d.mu.Unlock()
			if !running {
				continue
			}
			d.stopAll(a, "force-stop")
			d.mu.Lock()
			a.StoppedByUser = true
			a.Interrupted = &Event{At: now(), Kind: "interrupted", Reason: "Force stop in Settings"}
			a.event("force-stop", "running work stopped; files and Allow kept")
			a.GuiWasRunning = false
			d.save()
			d.mu.Unlock()
		case "removed":
			// FR-UNIN-01: stop, withdraw the Allow, keep the data visible as belonging to an uninstalled app
			d.stopAll(a, "uninstalled")
			d.mu.Lock()
			a.Orphaned = true
			if a.Consent == "allowed" {
				a.Consent = "revoked"
			}
			a.GuiWasRunning = false
			for _, t := range a.Tasks {
				if t.State == "running" {
					t.State, t.Reason = "stopped", "uninstalled"
				}
			}
			a.event("uninstalled", "authorization withdrawn; data kept until the user deletes it")
			d.save()
			d.mu.Unlock()
		}
		d.sys.broadcast(map[string]any{"evt": "changed", "agentId": a.ID})
	}
}

// ---- start-up recovery (FR-REC-01..05) ----

func (d *D) recoverAfterStart() {
	reason := "device restart"
	if d.reg.BootID == d.bootID {
		reason = "runtime restart"
	}
	d.mu.Lock()
	var rearm []*Agent
	for _, a := range d.reg.Agents {
		hadLive := false
		for _, t := range a.Tasks {
			if t.State == "running" {
				hadLive = true
				if t.Recovery == "rearm" && !a.StoppedByUser && a.Consent == "allowed" && !a.Orphaned {
					t.State, t.Reason = "pending-rearm", reason
				} else {
					t.State, t.Reason, t.Ended = "interrupted", reason, now()
				}
			}
		}
		if a.GuiWasRunning {
			hadLive = true
			a.GuiWasRunning = false
		}
		if hadLive {
			a.Interrupted = &Event{At: now(), Kind: "interrupted", Reason: reason + ": live processes and pages are not restored"}
			a.event("interrupted", reason)
		}
		for _, t := range a.Tasks {
			if t.State == "pending-rearm" {
				rearm = append(rearm, a)
				break
			}
		}
	}
	d.save()
	d.mu.Unlock()
	for _, a := range rearm {
		go d.rearmWhenAvailable(a)
	}
}

// rearmWhenAvailable waits for the user's data to be unlocked, then starts registered recoverable tasks once,
// with SAR_TASK_RESUMED=1 and the same key, so the Agent can deduplicate external effects.
func (d *D) rearmWhenAvailable(a *Agent) {
	for !ceAvailable(a.User) || d.base == nil {
		time.Sleep(5 * time.Second)
	}
	if err := d.requireAllowed(a); err != nil {
		return
	}
	e := d.env(a)
	if _, err := e.ensureUp(); err != nil {
		logf("rearm %s: %v", a.ID, err)
		return
	}
	d.mu.Lock()
	var todo []*TaskRec
	for _, t := range a.Tasks {
		if t.State == "pending-rearm" {
			todo = append(todo, t)
		}
	}
	d.mu.Unlock()
	for _, t := range todo {
		if err := e.launchTask(t, true); err != nil {
			d.mu.Lock()
			t.State, t.Reason = "interrupted", "rearm failed: "+err.Error()
			d.save()
			d.mu.Unlock()
			continue
		}
		d.mu.Lock()
		a.event("task-rearmed", t.Name+" ("+t.Key+")")
		d.save()
		d.mu.Unlock()
	}
}

// cleanupLeftovers removes processes and interfaces from a previous run of sard in this boot.
func cleanupLeftovers() {
	entries, _ := os.ReadDir("/sys/fs/cgroup/sar")
	for _, e := range entries {
		if e.IsDir() {
			os.WriteFile(filepath.Join("/sys/fs/cgroup/sar", e.Name(), "cgroup.freeze"), []byte("0"), 0644)
			os.WriteFile(filepath.Join("/sys/fs/cgroup/sar", e.Name(), "cgroup.kill"), []byte("1"), 0644)
		}
	}
	os.MkdirAll(cgroupRoot, 0755)
	if memcgV1() {
		os.MkdirAll("/dev/memcg/sar", 0755)
	} else {
		os.WriteFile(cgroupRoot+"/cgroup.subtree_control", []byte("+memory"), 0644) // per-environment memory.max
	}
	out, _ := run(5*time.Second, "/system/bin/ip", "-o", "link", "show")
	for _, l := range strings.Split(out, "\n") {
		f := strings.Fields(l)
		if len(f) > 1 && strings.HasPrefix(f[1], "sarh") {
			name := strings.SplitN(strings.TrimSuffix(f[1], ":"), "@", 2)[0]
			run(5*time.Second, "/system/bin/ip", "link", "del", name)
		}
	}
	// stale anchors from a previous sard
	procDirs, _ := os.ReadDir("/proc")
	for _, p := range procDirs {
		pid, err := strconv.Atoi(p.Name())
		if err != nil || pid == os.Getpid() {
			continue
		}
		b, _ := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", pid))
		if strings.HasPrefix(string(b), execHelper+"\x00anchor\x00") {
			syscall.Kill(pid, syscall.SIGKILL)
		}
	}
}

// netUpAgents lists the Agents whose environment is up with a network.
func (d *D) netUpAgents() []*Agent {
	d.mu.Lock()
	var envs []*Env
	for _, e := range d.envs {
		envs = append(envs, e)
	}
	d.mu.Unlock()
	var out []*Agent
	for _, e := range envs {
		e.mu.Lock()
		if e.up && e.a.Net {
			out = append(out, e.a)
		}
		e.mu.Unlock()
	}
	return out
}

// ---- housekeeping: power policy, network changes, storage ceilings, wake lock ----

func (d *D) housekeeping() {
	t := time.NewTicker(15 * time.Second)
	for range t.C {
		keepNetGuards()
		routeEnvs(d.netUpAgents()) // fallback; the system app reports network changes as they happen
		d.powerPolicy()
		d.mu.Lock()
		var as []*Agent
		for _, a := range d.reg.Agents {
			if a.EnvCreated && isMounted(mntDir(a)) {
				as = append(as, a)
			}
		}
		d.mu.Unlock()
		for _, a := range as {
			u := volumeUsage(a)
			total, _ := u["totalBytes"].(int64)
			free, _ := u["freeBytes"].(int64)
			if total > 0 && free < total/50 {
				d.mu.Lock()
				if a.Limited == nil || now()-a.Limited.At > 60_000 {
					a.Limited = &Event{At: now(), Kind: "resource-limited", Reason: "storage nearly full"}
					a.event("resource-limited", "storage nearly full")
					d.save()
				}
				d.mu.Unlock()
			}
		}
		updateWakelock()
	}
}

func readInt(path string) (int, bool) {
	b, err := os.ReadFile(path)
	if err != nil {
		return 0, false
	}
	n, err := strconv.Atoi(strings.TrimSpace(string(b)))
	return n, err == nil
}

// powerPolicy: the system, not the user, owns power. Emergency low battery and overheating pause work
// visibly and resume it when the condition clears.
func (d *D) powerPolicy() {
	cap, okc := readInt("/sys/class/power_supply/battery/capacity")
	st, _ := os.ReadFile("/sys/class/power_supply/battery/status")
	charging := strings.Contains(string(st), "Charging") || strings.Contains(string(st), "Full")
	hot := false
	zones, _ := filepath.Glob("/sys/class/thermal/thermal_zone*/temp")
	for _, z := range zones {
		if v, ok := readInt(z); ok && v > 95000 {
			hot = true
		}
	}
	emergency := ""
	if okc && cap <= 2 && !charging {
		emergency = "emergency low battery"
	} else if hot {
		emergency = "device overheating"
	}
	d.mu.Lock()
	var as []*Agent
	for _, a := range d.reg.Agents {
		as = append(as, a)
	}
	d.mu.Unlock()
	for _, a := range as {
		if emergency != "" && !a.Paused && d.stateOf(a) == "running" {
			d.pause(a, emergency)
		}
		if emergency == "" {
			d.resume(a, "emergency low battery")
			d.resume(a, "device overheating")
		}
	}
}

var wlMu sync.Mutex
var wlHeld bool

// updateWakelock keeps the CPU running while any hosted work is live (FR-RUN-01/02: screen off is not a stop).
func updateWakelock() {
	if d == nil {
		return
	}
	busy := false
	d.mu.Lock()
	var envs []*Env
	for _, e := range d.envs {
		envs = append(envs, e)
	}
	d.mu.Unlock()
	for _, e := range envs {
		if e.busy() && !e.a.Paused {
			busy = true
			break
		}
	}
	wlMu.Lock()
	if busy && !wlHeld {
		os.WriteFile("/sys/power/wake_lock", []byte("sard"), 0644)
		wlHeld = true
		logf("wake lock held: hosted work running")
	} else if !busy && wlHeld {
		os.WriteFile("/sys/power/wake_unlock", []byte("sard"), 0644)
		wlHeld = false
		logf("wake lock released: idle")
	}
	wlMu.Unlock()
	// told to the system UI outside the lock: a UI that is slow to read must not hold up the next caller
	if d.sys != nil {
		n := 0
		for _, e := range envs {
			if e.busy() {
				n++
			}
		}
		d.sys.broadcast(map[string]any{"evt": "activity", "running": n})
	}
}

// ---- base image (read-only partition labelled "sarbase") ----

// claimBaseImage makes the image file in sard's data directory root's alone before it is used. The module installer
// moves it there from /data/local/tmp, where adb's shell user created it; left as it was, that user could rewrite
// the base (and the set-user-ID helper in it) at any time. A link or anything that is not a regular file is refused.
func claimBaseImage(img string) bool {
	fd, err := syscall.Open(img, syscall.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
	if err != nil {
		return false
	}
	defer syscall.Close(fd)
	var st syscall.Stat_t
	if syscall.Fstat(fd, &st) != nil || st.Mode&syscall.S_IFMT != syscall.S_IFREG {
		logf("base: %s is not a regular file; not used", img)
		return false
	}
	if st.Uid != 0 || st.Mode&0077 != 0 {
		logf("base: %s was owned by uid %d with mode %o; now root only", img, st.Uid, st.Mode&0777)
		if syscall.Fchown(fd, 0, 0) != nil || syscall.Fchmod(fd, 0600) != nil {
			return false
		}
	}
	return true
}

type BaseInfo struct {
	Mount   string `json:"mount"`
	Device  string `json:"device"`
	Release string `json:"release"`
	Browser string `json:"browser"`
}

func ext4Label(dev string) string {
	f, err := os.Open(dev)
	if err != nil {
		return ""
	}
	defer f.Close()
	b := make([]byte, 2048)
	if n, _ := f.ReadAt(b, 0); n < 2048 {
		return ""
	}
	if b[1024+56] != 0x53 || b[1024+57] != 0xEF {
		return ""
	}
	return strings.TrimRight(string(b[1024+120:1024+136]), "\x00")
}

// slotOK tells whether s is a boot slot suffix ("_a", "_b").
func slotOK(s string) bool {
	return len(s) == 2 && s[0] == '_' && s[1] >= 'a' && s[1] <= 'z'
}

// findBase mounts the base image. Programs in it run inside every environment, and the browser's sandbox helper in
// it runs set-user-ID root, so it is taken only from places the system itself controls, in this order: the device's
// own sar_base partition, an image file in the system image, the image file in sard's root-only data directory
// (root-module install). A removable or attached disk is never searched: a USB stick or SD card carrying an ext4
// file system labelled "sarbase" would otherwise become the base. The one exception is the Android emulator, whose
// virtual disks belong to whoever started it and which has no other way to attach the partition.
func findBase() *BaseInfo {
	mnt := filepath.Join(dataDir, "base")
	os.MkdirAll(mnt, 0755)
	dev := ""
	if !isMounted(mnt) {
		cands := []string{"/dev/block/by-name/sar_base", "/dev/block/mapper/sar_base"}
		// on an A/B device the partition carries the slot it was booted from (sar_base_a, sar_base_b)
		if slot := sysprop("ro.boot.slot_suffix", ""); slotOK(slot) {
			cands = append([]string{"/dev/block/by-name/sar_base" + slot, "/dev/block/mapper/sar_base" + slot}, cands...)
		}
		if sysprop("ro.boot.qemu", "") == "1" || sysprop("ro.kernel.qemu", "") == "1" {
			blocks, _ := os.ReadDir("/sys/block")
			for _, b := range blocks {
				if n := b.Name(); strings.HasPrefix(n, "vd") {
					cands = append(cands, "/dev/block/"+n)
				}
			}
		}
		for _, c := range cands {
			if ext4Label(c) == "sarbase" {
				dev = c
				break
			}
		}
		// an image file instead of a partition: in the system image, or (root-module install) in sard's data
		// directory, labelled so the kernel's loop worker may read it
		for _, img := range []string{"/system/sar/sar-base.img", filepath.Join(dataDir, "sar-base.img")} {
			if dev != "" {
				break
			}
			if strings.HasPrefix(img, dataDir) {
				if !claimBaseImage(img) {
					continue
				}
				label(img)
			} else if _, err := os.Stat(img); err != nil {
				continue
			}
			if out, err := run(10*time.Second, "/system/bin/losetup", "-r", "-f", "--show", img); err == nil {
				dev = strings.TrimSpace(out)
			}
		}
		if dev == "" {
			logf("base: no partition labelled sarbase and no %s; the runtime reports itself unavailable", filepath.Join(dataDir, "sar-base.img"))
			return nil
		}
		if err := syscall.Mount(dev, mnt, "ext4", syscall.MS_RDONLY|syscall.MS_NODEV, "noload"); err != nil {
			if err := syscall.Mount(dev, mnt, "ext4", syscall.MS_RDONLY|syscall.MS_NODEV, ""); err != nil {
				logf("base: mount %s: %v", dev, err)
				return nil
			}
		}
	}
	// a bad uid_base is ignored (registry.go); say so where the integrator will look
	if v := sysprop("persist.sar.uid_base", ""); v != "" && v != strconv.Itoa(uidBase()) {
		logf("persist.sar.uid_base=%s is outside 5000..9490 and is ignored; environments use %d+2n", v, uidBase())
	}
	info := &BaseInfo{Mount: mnt, Device: dev}
	if b, err := os.ReadFile(filepath.Join(mnt, "etc/sar-base-release")); err == nil {
		info.Release = strings.TrimSpace(string(b))
	}
	if _, err := os.Stat(filepath.Join(mnt, "usr/bin/chromium")); err == nil {
		info.Browser = "Chromium"
		if i := strings.Index(info.Release, "Chromium "); i >= 0 {
			f := strings.Fields(info.Release[i:])
			if len(f) > 1 {
				info.Browser = "Chromium " + f[1]
			}
		}
	}
	logf("base: %s on %s (%s)", info.Release, dev, info.Browser)
	return info
}

var _ = bufio.NewReader
