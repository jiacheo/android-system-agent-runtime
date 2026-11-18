//go:build linux

package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

var (
	dataDir    = envOr("SARD_DATA", "/data/sar")
	execHelper = envOr("SARD_EXEC", "/system/bin/sar-exec")
	selfBin    = envOr("SARD_SELF", "/system/bin/sard")
)

const (
	systemUID     = 1000
	maxEnvsPerUsr = 8
	revokeBound   = 5 * time.Second // FR-REV-01: documented stop bound
)

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

// ---- logging (bounded) ----

var logMu sync.Mutex
var logFile *RingLog

func logf(format string, a ...any) {
	line := fmt.Sprintf("%s %s\n", time.Now().Format("2006-01-02 15:04:05.000"), fmt.Sprintf(format, a...))
	logMu.Lock()
	defer logMu.Unlock()
	if logFile != nil {
		logFile.Write([]byte(line))
	} else {
		os.Stderr.WriteString(line)
	}
}

// ---- operation errors: the contract's distinguishable conditions (PRD section 9) ----

type opErr struct {
	Code string
	Msg  string
}

func (e *opErr) Error() string { return e.Code + ": " + e.Msg }
func oe(code, f string, a ...any) *opErr {
	return &opErr{Code: code, Msg: fmt.Sprintf(f, a...)}
}

// ---- daemon state ----

type D struct {
	mu      sync.Mutex
	reg     *Registry
	regPath string
	envs    map[string]*Env // runtime state by agent id
	base    *BaseInfo
	sys     *SysChannel
	waiters map[string][]chan struct{} // consent / delete decisions
	pending map[string]*pendingDelete
	bootID  string
}

type pendingDelete struct {
	ch chan bool
}

var d *D

func daemonMain() {
	syscall.Umask(022) // init starts services with 077; environment files must be world-readable inside the view
	os.MkdirAll(dataDir, 0711)
	os.MkdirAll(filepath.Join(dataDir, "run"), 0711)
	os.MkdirAll(filepath.Join(dataDir, "mnt"), 0711)
	label(dataDir)
	logFile, _ = openRingLog(filepath.Join(dataDir, "sard.log"), 2<<20)
	logf("sard %s starting (contract %s)", Version, ContractVersion)
	startReaper()
	d = &D{
		regPath: filepath.Join(dataDir, "registry.json"),
		envs:    map[string]*Env{},
		waiters: map[string][]chan struct{}{},
		pending: map[string]*pendingDelete{},
	}
	d.reg = loadRegistry(d.regPath)
	b, _ := os.ReadFile("/proc/sys/kernel/random/boot_id")
	d.bootID = strings.TrimSpace(string(b))
	d.base = findBase()
	installEnvBin()
	cleanupLeftovers()
	if err := setupGlobalNet(); err != nil {
		logf("network setup: %v", err)
	}
	d.sys = newSysChannel()
	// shutdown (init sends SIGTERM): flush environment volumes and the registry before the device goes down
	term := make(chan os.Signal, 1)
	signal.Notify(term, syscall.SIGTERM)
	go func() {
		<-term
		logf("shutdown: syncing environment data")
		d.mu.Lock()
		d.save()
		d.mu.Unlock()
		syscall.Sync()
		os.Exit(0)
	}()
	// diagnostics: SIGUSR1 writes every goroutine's stack to sard-stacks.txt and keeps running
	usr1 := make(chan os.Signal, 1)
	signal.Notify(usr1, syscall.SIGUSR1)
	go func() {
		for range usr1 {
			buf := make([]byte, 8<<20)
			n := runtime.Stack(buf, true)
			os.WriteFile(filepath.Join(dataDir, "sard-stacks.txt"), buf[:n], 0600)
			logf("goroutine stacks written (%d bytes)", n)
		}
	}()
	d.recoverAfterStart()
	go d.housekeeping()

	ln, err := listenAppSocket()
	if err != nil {
		logf("socket: %v", err)
		os.Exit(1)
	}
	logf("listening on %s", ln.Addr())
	for {
		c, err := ln.Accept()
		if err != nil {
			logf("accept: %v", err)
			time.Sleep(100 * time.Millisecond)
			continue
		}
		go d.serve(c.(*net.UnixConn), nil)
	}
}

// init passes /dev/socket/sard as ANDROID_SOCKET_sard; outside init (tests) we create it.
func listenAppSocket() (net.Listener, error) {
	if v := os.Getenv("ANDROID_SOCKET_sard"); v != "" {
		fd, _ := strconv.Atoi(v)
		// init binds the socket; the service listens on it
		if err := syscall.Listen(fd, 128); err != nil {
			return nil, err
		}
		f := os.NewFile(uintptr(fd), "sard-socket")
		syscall.SetNonblock(fd, true)
		return net.FileListener(f)
	}
	p := envOr("SARD_SOCKET", "/dev/socket/sard")
	os.Remove(p)
	ln, err := net.Listen("unix", p)
	if err == nil {
		os.Chmod(p, 0666)
		// what init would do: label it so apps may connect (root-module install; harmless elsewhere)
		syscall.Setxattr(p, "security.selinux", []byte("u:object_r:sard_socket:s0\x00"), 0)
	}
	return ln, err
}

// installKind is how the runtime was installed: "system" (part of the system image, started by init) or "module"
// (a Magisk/KernelSU module on a rooted device, started by the module's service script, which sets SARD_INSTALL).
func installKind() string { return envOr("SARD_INSTALL", "system") }

// uiUID is the UID of the runtime's system UI app (org.sar.system) when it is not the system UID: a root module
// installs it as a privileged system app signed with the runtime's own key. It is trusted only as the package
// manager lists it, with the "privapp" or "platform" SELinux seinfo that only an app in the system partition gets;
// the package name of a system app cannot be taken by another app. -1 when there is none.
var uiCache struct {
	sync.Mutex
	uid int
	at  time.Time
}

func uiUID() int {
	uiCache.Lock()
	defer uiCache.Unlock()
	if !uiCache.at.IsZero() && time.Since(uiCache.at) < 30*time.Second {
		return uiCache.uid
	}
	uiCache.uid, uiCache.at = -1, time.Now()
	if b, err := os.ReadFile("/data/system/packages.list"); err == nil {
		uiCache.uid = uiUIDFrom(string(b))
	}
	return uiCache.uid
}

// uiUIDFrom reads packages.list ("<package> <uid> <debuggable> <data dir> <seinfo> <gids...>" per line).
func uiUIDFrom(list string) int {
	for _, l := range strings.Split(list, "\n") {
		f := strings.Fields(l)
		if len(f) >= 5 && f[0] == "org.sar.system" && (strings.Contains(f[4], "privapp") || strings.Contains(f[4], "platform")) {
			if u, err := strconv.Atoi(f[1]); err == nil && u >= 10000 {
				return u
			}
		}
	}
	return -1
}

func (d *D) save() {
	d.reg.BootID = d.bootID
	if err := d.reg.save(d.regPath); err != nil {
		logf("save registry: %v", err)
	}
}

// ---- callers ----

type Caller struct {
	Kind  string // app | system | env
	UID   int
	User  int
	App   *AppInfo
	Agent *Agent // env caller: the environment's agent
}

type AppInfo struct {
	Pkg        string `json:"pkg"`
	Cert       string `json:"cert"`
	Label      string `json:"label"`
	Compatible bool   `json:"compatible"`
	Internet   bool   `json:"internet"`
}

func peerUID(c *net.UnixConn) (int, error) {
	raw, err := c.SyscallConn()
	if err != nil {
		return -1, err
	}
	var cred *syscall.Ucred
	var serr error
	raw.Control(func(fd uintptr) {
		cred, serr = syscall.GetsockoptUcred(int(fd), syscall.SOL_SOCKET, syscall.SO_PEERCRED)
	})
	if serr != nil {
		return -1, serr
	}
	return int(cred.Uid), nil
}

type Req map[string]any

func (r Req) str(k string) string {
	if v, ok := r[k].(string); ok {
		return v
	}
	return ""
}
func (r Req) num(k string, def float64) float64 {
	if v, ok := r[k].(float64); ok {
		return v
	}
	return def
}
func (r Req) boolean(k string) bool { v, _ := r[k].(bool); return v }
func (r Req) strs(k string) []string {
	arr, _ := r[k].([]any)
	var out []string
	for _, x := range arr {
		if s, ok := x.(string); ok {
			out = append(out, s)
		}
	}
	return out
}
func (r Req) strmap(k string) map[string]string {
	m, _ := r[k].(map[string]any)
	out := map[string]string{}
	for kk, v := range m {
		if s, ok := v.(string); ok {
			out[kk] = s
		}
	}
	return out
}

type Conn struct {
	c  *net.UnixConn
	r  *bufio.Reader
	wm sync.Mutex
}

func (c *Conn) send(v any) error {
	b, _ := json.Marshal(v)
	c.wm.Lock()
	defer c.wm.Unlock()
	c.c.SetWriteDeadline(time.Now().Add(30 * time.Second))
	_, err := c.c.Write(append(b, '\n'))
	return err
}

// errRaw tells serve() the connection was handed over to a raw byte stream.
var errRaw = errors.New("raw")

// serve handles one connection. envAgent != nil for the per-environment socket.
func (d *D) serve(uc *net.UnixConn, envAgent *Agent) {
	defer uc.Close()
	uid, err := peerUID(uc)
	if err != nil {
		return
	}
	cl := &Caller{UID: uid, User: uid / 100000}
	switch {
	case envAgent != nil:
		if uid != envAgent.agentUID() && uid != 0 {
			return
		}
		cl.Kind, cl.Agent, cl.User = "env", envAgent, envAgent.User
	case uid == systemUID || uid == 0 || uid == uiUID():
		// the system UI app (the system UID in a system image; its own UID when installed by a root module), and root
		// (device maintenance and acceptance tooling: root already controls everything)
		cl.Kind = "system"
	default:
		cl.Kind = "app"
	}
	c := &Conn{c: uc, r: bufio.NewReaderSize(uc, 64<<10)}
	for {
		line, err := c.r.ReadBytes('\n')
		if len(line) == 0 && err != nil {
			return
		}
		var req Req
		if json.Unmarshal(line, &req) != nil {
			c.send(map[string]any{"ok": false, "error": "bad-request", "message": "not JSON"})
			continue
		}
		id := req["id"]
		res, err := d.handle(cl, c, req)
		if err == errRaw {
			return
		}
		if err != nil {
			var e *opErr
			if !errors.As(err, &e) {
				e = &opErr{Code: "failed", Msg: err.Error()}
			}
			c.send(map[string]any{"id": id, "ok": false, "error": e.Code, "message": e.Msg})
			continue
		}
		if res == nil {
			res = map[string]any{}
		}
		res["id"] = id
		res["ok"] = true
		if c.send(res) != nil {
			return
		}
	}
}

// resolveApp asks the system channel who the calling UID is (package, signing certificate, compatibility).
func (d *D) resolveApp(cl *Caller) (*AppInfo, error) {
	if cl.App != nil {
		return cl.App, nil
	}
	info, err := d.sys.resolve(cl.UID)
	if err != nil {
		return nil, err
	}
	cl.App = info
	return info, nil
}

// agentFor finds (or, if create, registers) the caller's Agent with the given name. The identity is derived
// from the caller's UID only; a supplied id or another app's name never selects someone else's Agent.
func (d *D) agentFor(cl *Caller, req Req, create bool) (*Agent, error) {
	if cl.Kind == "env" {
		return cl.Agent, nil
	}
	if cl.Kind == "system" {
		id := req.str("agentId")
		d.mu.Lock()
		a := d.reg.Agents[id]
		d.mu.Unlock()
		if a == nil {
			return nil, oe("not-found", "no such agent")
		}
		return a, nil
	}
	app, err := d.resolveApp(cl)
	if err != nil {
		return nil, err
	}
	if !app.Compatible {
		return nil, oe("incompatible", "%s does not declare the System Agent Runtime contract", app.Pkg)
	}
	name := req.str("agent")
	if name == "" {
		name = "default"
	}
	if len(name) > 64 || strings.ContainsAny(name, "/\x00\n") {
		return nil, oe("bad-request", "invalid agent name")
	}
	id := agentID(cl.User, app.Pkg, app.Cert, name)
	d.mu.Lock()
	defer d.mu.Unlock()
	a := d.reg.Agents[id]
	if a == nil && !create {
		return nil, oe("denied", "agent %q is not registered", name)
	}
	if a == nil {
		a = &Agent{ID: id, User: cl.User, Pkg: app.Pkg, Cert: app.Cert, Name: name, AppLabel: app.Label,
			Consent: "pending", Net: app.Internet, Created: now()}
		d.reg.Agents[id] = a
		a.event("registered", "")
		d.save()
	} else if a.Orphaned && create {
		// the same verified app was reinstalled: no inherited Allow; the next consent may offer a restore
		a.Orphaned = false
		a.Consent = "pending"
		a.RestoreOffer = a.EnvCreated
		a.AppLabel = app.Label
		a.event("reinstalled", "consent required again")
		d.save()
	}
	a.Net = app.Internet
	a.AppLabel = app.Label // the system UI always shows the app's current name
	return a, nil
}

// requireAllowed gates every operation that would run, allocate or inject anything.
func (d *D) requireAllowed(a *Agent) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	switch {
	case a.Orphaned:
		return oe("denied", "the app was uninstalled")
	case a.Consent == "denied":
		return oe("denied", "the user denied this agent")
	case a.Consent == "revoked":
		return oe("denied", "permission was revoked")
	case a.Consent != "allowed":
		return oe("denied", "consent has not been given")
	case a.Paused:
		return oe("paused", "work is paused (%s)", a.PauseReason)
	}
	if d.base == nil {
		return oe("unavailable", "the runtime base image is not available")
	}
	if !ceAvailable(a.User) {
		return oe("unavailable", "user data is locked until the device is unlocked")
	}
	return nil
}

func (d *D) env(a *Agent) *Env {
	d.mu.Lock()
	defer d.mu.Unlock()
	e := d.envs[a.ID]
	if e == nil {
		e = &Env{a: a, tasks: map[string]*Task{}, sessions: map[string]*Session{}}
		d.envs[a.ID] = e
	}
	return e
}

func (d *D) stateOf(a *Agent) string {
	d.mu.Lock()
	e := d.envs[a.ID]
	d.mu.Unlock()
	switch {
	case a.Orphaned:
		return "uninstalled"
	case a.Consent == "pending":
		return "consent-pending"
	case a.Consent == "denied":
		return "denied"
	case a.Consent == "revoked":
		return "revoked"
	case a.EnvCreated && !ceAvailable(a.User):
		return "unavailable"
	case a.Paused:
		return "paused"
	}
	if e != nil {
		if g := e.guiSnapshot(); g != nil && g.Takeover {
			return "user-controlled"
		}
	}
	if a.Limited != nil && now()-a.Limited.At < 60_000 {
		return "resource-limited"
	}
	if e != nil && e.busy() {
		return "running"
	}
	if a.Interrupted != nil {
		return "interrupted"
	}
	return "ready"
}

func (d *D) agentView(a *Agent, full bool) map[string]any {
	st := d.stateOf(a)
	m := map[string]any{
		"agentId": a.ID, "agent": a.Name, "pkg": a.Pkg, "appLabel": a.AppLabel, "user": a.User,
		"state": st, "consent": a.Consent, "envCreated": a.EnvCreated, "network": a.Net,
	}
	if a.Paused {
		m["pauseReason"] = a.PauseReason
	}
	if a.Interrupted != nil {
		m["interrupted"] = a.Interrupted
	}
	if a.Limited != nil {
		m["limited"] = a.Limited
	}
	if a.RestoreOffer {
		m["restoreOffer"] = true
	}
	if a.Retained {
		m["retained"] = true
	}
	d.mu.Lock()
	e := d.envs[a.ID]
	d.mu.Unlock()
	if e != nil {
		m["tasks"] = e.taskViews()
		m["sessions"] = e.sessionViews()
		if g := e.guiSnapshot(); g != nil {
			m["gui"] = g
		}
	} else if len(a.Tasks) > 0 {
		var tv []any
		for _, t := range a.Tasks {
			tv = append(tv, t)
		}
		m["tasks"] = tv
	}
	if full {
		m["events"] = a.Events
		if a.EnvCreated {
			m["storage"] = volumeUsage(a)
		}
		m["cert"] = a.Cert
	}
	return m
}

// ---- dispatch ----

func (d *D) handle(cl *Caller, c *Conn, req Req) (map[string]any, error) {
	op := req.str("op")
	if strings.HasPrefix(op, "sys.") {
		if cl.Kind != "system" {
			return nil, oe("denied", "system operation")
		}
		return d.handleSys(cl, c, req)
	}
	if op == "hello" {
		return d.hello(cl), nil
	}
	if cl.Kind == "env" && !envAllowedOps[op] {
		return nil, oe("denied", "%s is not available inside the environment", op)
	}
	switch op {
	case "register":
		a, err := d.agentFor(cl, req, true)
		if err != nil {
			return nil, err
		}
		return map[string]any{"agentId": a.ID, "state": d.stateOf(a)}, nil
	case "consent.request":
		a, err := d.agentFor(cl, req, true)
		if err != nil {
			return nil, err
		}
		return d.requestConsent(a, time.Duration(req.num("waitMs", 120000))*time.Millisecond)
	}
	a, err := d.agentFor(cl, req, false)
	if err != nil {
		return nil, err
	}
	switch op {
	case "status":
		return d.agentView(a, cl.Kind != "env"), nil
	case "delete":
		return d.appDelete(a, time.Duration(req.num("waitMs", 120000))*time.Millisecond)
	}
	if err := d.requireAllowed(a); err != nil {
		return nil, err
	}
	// an app acting again clears a previous Force stop hold
	if cl.Kind == "app" && a.StoppedByUser {
		d.mu.Lock()
		a.StoppedByUser = false
		d.save()
		d.mu.Unlock()
	}
	e := d.env(a)
	switch op {
	case "env.create":
		created, err := e.ensureUp()
		if err != nil {
			return nil, err
		}
		return map[string]any{"agentId": a.ID, "created": created, "state": d.stateOf(a)}, nil
	case "exec":
		return e.exec(c, req)
	case "task.start":
		return e.taskStart(req)
	case "task.list":
		return map[string]any{"tasks": e.taskViews()}, nil
	case "task.logs":
		return e.taskLogs(req)
	case "task.cancel", "cancel":
		return e.taskCancel(req)
	case "session.open":
		return e.sessionOpen(req)
	case "session.write":
		return e.sessionWrite(req)
	case "session.read":
		return e.sessionRead(req)
	case "session.resize":
		return e.sessionResize(req)
	case "session.close":
		return e.sessionClose(req)
	case "gui.start":
		return e.guiStart(req)
	case "gui.status":
		return map[string]any{"gui": e.guiSnapshot()}, nil
	case "gui.windows":
		return e.guiWindows()
	case "gui.capture":
		return e.guiCapture(req)
	case "gui.input":
		return e.guiInput(req, "agent")
	case "gui.open":
		return e.guiOpen(req)
	case "gui.stop":
		return e.guiStop("stopped by agent")
	case "connect":
		return nil, e.connect(c, req)
	case "expose":
		return nil, e.expose(c, req)
	case "accept":
		return nil, e.accept(c, req)
	}
	return nil, oe("bad-request", "unknown op %q", op)
}

var envAllowedOps = map[string]bool{
	"status": true, "task.start": true, "task.list": true, "task.logs": true, "task.cancel": true, "cancel": true,
	"gui.start": true, "gui.status": true, "gui.windows": true, "gui.capture": true, "gui.input": true,
	"gui.open": true, "gui.stop": true,
}

func (d *D) hello(cl *Caller) map[string]any {
	m := map[string]any{
		"runtime": "sard/" + Version, "contract": ContractVersion, "supported": true, "install": installKind(),
		"deviceSupported": d.base != nil,
		"capabilities":    []string{"bash", "tasks", "sessions", "files", "connect", "expose", "gui", "browser"},
	}
	gui := map[string]any{"available": d.base != nil && d.base.Browser != ""}
	if d.base != nil {
		gui["browser"] = d.base.Browser
		m["base"] = d.base.Release
	}
	m["gui"] = gui
	if cl.Kind == "app" {
		if app, err := d.resolveApp(cl); err == nil {
			m["compatible"] = app.Compatible
			m["pkg"] = app.Pkg
		} else {
			m["compatible"] = false
			m["compatibleError"] = err.Error()
		}
	}
	return m
}

// ---- consent ----

func (d *D) requestConsent(a *Agent, wait time.Duration) (map[string]any, error) {
	d.mu.Lock()
	if a.Consent == "allowed" {
		d.mu.Unlock()
		return map[string]any{"agentId": a.ID, "state": d.stateOf(a), "decision": "allowed"}, nil
	}
	if a.Consent != "pending" {
		// asking again after Deny or revoke shows the system prompt again
		a.Consent = "pending"
		a.event("consent-requested-again", "")
		d.save()
	}
	ch := make(chan struct{}, 1)
	d.waiters[a.ID] = append(d.waiters[a.ID], ch)
	restore := a.RestoreOffer
	d.mu.Unlock()
	if err := d.sys.notify(map[string]any{"evt": "consent", "agentId": a.ID, "pkg": a.Pkg, "appLabel": a.AppLabel,
		"agent": a.Name, "restoreOffer": restore, "user": a.User}); err != nil {
		return nil, err
	}
	select {
	case <-ch:
	case <-time.After(wait):
	}
	d.mu.Lock()
	dec := a.Consent
	d.mu.Unlock()
	return map[string]any{"agentId": a.ID, "state": d.stateOf(a), "decision": dec}, nil
}

func (d *D) wake(id string) {
	for _, ch := range d.waiters[id] {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
	delete(d.waiters, id)
}

// decide is called from the system UI.
func (d *D) decide(a *Agent, allow, restore bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if !allow {
		a.Consent = "denied"
		a.RestoreOffer = false
		a.event("denied", "user chose Deny")
		d.save()
		d.wake(a.ID)
		return
	}
	if a.RestoreOffer && !restore {
		// keep the old environment as a separate retained record the user can delete later
		old := *a
		old.ID = a.ID + "-r" + strconv.FormatInt(now()/1000, 36)
		old.Orphaned, old.Retained, old.RestoreOffer, old.Consent = true, true, false, "revoked"
		old.Tasks = nil
		d.reg.Agents[old.ID] = &old
		// the old volume may still be mounted at this Agent's mount point: unmount it first, or the fresh
		// environment would reuse that mount and see the retained data
		unmountVolume(a)
		os.RemoveAll(runDir(a))
		moveVolume(a, &old)
		a.Idx, a.EnvCreated, a.Tasks, a.GuiWasRunning = 0, false, nil, false
	}
	a.RestoreOffer = false
	a.Consent = "allowed"
	a.Interrupted = nil
	a.event("allowed", "user chose Allow")
	d.save()
	d.wake(a.ID)
}

func (d *D) appDelete(a *Agent, wait time.Duration) (map[string]any, error) {
	pd := &pendingDelete{ch: make(chan bool, 1)}
	d.mu.Lock()
	d.pending[a.ID] = pd
	d.mu.Unlock()
	if err := d.sys.notify(map[string]any{"evt": "confirm-delete", "agentId": a.ID, "pkg": a.Pkg, "appLabel": a.AppLabel, "agent": a.Name}); err != nil {
		return nil, err
	}
	select {
	case ok := <-pd.ch:
		if !ok {
			return map[string]any{"deleted": false, "state": d.stateOf(a)}, nil
		}
		return map[string]any{"deleted": true, "state": "deleted"}, nil
	case <-time.After(wait):
		return map[string]any{"deleted": false, "state": d.stateOf(a), "message": "waiting for the user's confirmation"}, nil
	}
}

// stopAll stops every hosted process of an Agent (tasks, sessions, graphical session) and keeps all data.
// It returns once nothing of the Agent is running or the bound elapsed.
func (d *D) stopAll(a *Agent, reason string) time.Duration {
	d.mu.Lock()
	e := d.envs[a.ID]
	d.mu.Unlock()
	start := time.Now()
	if e != nil {
		e.stopEverything(reason)
	}
	return time.Since(start)
}

func copyRaw(dst io.Writer, src io.Reader) { io.Copy(dst, src) }
