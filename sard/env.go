//go:build linux

package main

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Env is the live (non-persistent) side of an Agent's environment.
type Env struct {
	a        *Agent
	opMu     sync.Mutex // serializes bring-up / teardown
	inMu     sync.Mutex // one input action, or one step of typing, in the graphical session at a time
	mu       sync.Mutex
	anchor   *proc
	anchorAt string // the anchor's start time (/proc/<pid>/stat), which tells it from a later process with its PID
	up       bool
	stopping bool // stopEverything is running: nothing new starts
	sockLn   net.Listener
	tasks    map[string]*Task
	sessions map[string]*Session
	gui      *Gui
	exposes  map[int]*exposeRec
}

type Task struct {
	rec      *TaskRec
	p        *proc
	log      *RingLog
	logPath  string
	stopping string
}

type Session struct {
	ID      string
	Name    string
	p       *proc
	master  *os.File
	out     *OutBuf
	Started int64
	once    sync.Once
}

// closeMaster releases the session's terminal (once).
func (s *Session) closeMaster() { s.once.Do(func() { s.master.Close() }) }

const maxSessions = 16 // live interactive sessions per environment; ended ones are kept for reading up to this many

func randID(prefix string) string {
	b := make([]byte, 6)
	rand.Read(b)
	return prefix + hex.EncodeToString(b)
}

// ---- paths ----

func runDir(a *Agent) string { return filepath.Join(dataDir, "run", a.ID) }
func mntDir(a *Agent) string { return filepath.Join(dataDir, "mnt", a.ID) }
func volImage(a *Agent) string {
	return filepath.Join(fmt.Sprintf("/data/misc_ce/%d/sar", a.User), a.ID+".img")
}
func cgroupDir(a *Agent) string { return "/sys/fs/cgroup/sar/" + a.ID }
func memcgDir(a *Agent) string  { return "/dev/memcg/sar/" + a.ID }

var ceCache sync.Map // user -> ceEntry

type ceEntry struct {
	ok bool
	at time.Time
}

// ceAvailable: the user's credential-encrypted storage is unlocked (FR-REC-02: never bypassed).
func ceAvailable(user int) bool {
	if os.Getenv("SARD_ASSUME_CE") == "1" {
		return true
	}
	if v, ok := ceCache.Load(user); ok && time.Since(v.(ceEntry).at) < 3*time.Second {
		return v.(ceEntry).ok
	}
	ok := false
	if _, err := os.Stat(fmt.Sprintf("/data/misc_ce/%d", user)); err == nil {
		out, _ := run(3*time.Second, "/system/bin/getprop", fmt.Sprintf("sys.user.%d.ce_available", user))
		ok = strings.TrimSpace(out) == "true"
	}
	ceCache.Store(user, ceEntry{ok, time.Now()})
	return ok
}

func maxEnvs() int {
	n, err := strconv.Atoi(sysprop("persist.sar.max_envs", strconv.Itoa(maxEnvsPerUsr)))
	if err != nil || n < 1 {
		return maxEnvsPerUsr
	}
	return n
}

func sysprop(name, def string) string {
	out, _ := run(3*time.Second, "/system/bin/getprop", name)
	if v := strings.TrimSpace(out); v != "" {
		return v
	}
	return def
}

// ---- bring-up ----

// ensureUp makes the environment usable: volume mounted, namespaces anchored, network configured, contract
// socket listening. It is idempotent; created reports whether a new environment was allocated.
func (e *Env) ensureUp() (created bool, err error) {
	e.opMu.Lock()
	defer e.opMu.Unlock()
	a := e.a
	e.mu.Lock()
	if e.up && e.anchor != nil && !e.anchor.exited() {
		e.mu.Unlock()
		return false, nil
	}
	e.mu.Unlock()
	foreign := uidsInUse()
	d.mu.Lock()
	// The caller checked the Allow before queueing here, and a revoke, delete or uninstall may have run since
	// (stopEverything holds the same opMu): never bring an environment back up for an Agent that lost it.
	if d.reg.Agents[a.ID] != a || a.Consent != "allowed" || a.Orphaned {
		d.mu.Unlock()
		return false, oe("denied", "this agent is not allowed to run")
	}
	if a.Paused {
		// paused while this request was on its way: an environment brought up now would not be frozen
		reason := a.PauseReason
		d.mu.Unlock()
		return false, oe("paused", "work is paused (%s)", reason)
	}
	if a.Idx == 0 {
		used := d.reg.usedIdx()
		count := 0
		for _, x := range d.reg.Agents {
			if x.User == a.User && x.Idx > 0 && !x.Retained {
				count++
			}
		}
		if limit := maxEnvs(); count >= limit {
			a.Limited = &Event{At: now(), Kind: "resource-limited", Reason: "environment limit reached"}
			d.mu.Unlock()
			return false, oe("resource-limited", "at most %d environments per user", limit)
		}
		for i := 1; i < 250; i++ {
			// skip a slot whose UIDs something else on this device already runs as (a vendor daemon)
			if u := a.User*100000 + uidBase() + i*2; !used[i] && !foreign[u] && !foreign[u+1] {
				a.Idx = i
				break
			}
		}
		if a.Idx == 0 {
			d.mu.Unlock()
			return false, oe("resource-limited", "no free environment slot")
		}
		d.save()
	}
	d.mu.Unlock()
	// An environment is isolated by its UIDs alone. If a process outside the runtime already runs as one of them,
	// the Agent could signal and trace it: refuse rather than share an identity.
	if foreign[a.agentUID()] || foreign[a.guiUID()] {
		logf("env %s: uid %d or %d is used by another process on this device; set persist.sar.uid_base to a free block", a.ID, a.agentUID(), a.guiUID())
		return false, oe("unavailable", "this device already uses the environment's user IDs (%d, %d) for something else", a.agentUID(), a.guiUID())
	}

	if !a.EnvCreated {
		if err := createVolume(a); err != nil {
			return false, oe("failed", "create volume: %v", err)
		}
		created = true
	}
	if err := mountVolume(a); err != nil {
		return false, oe("unavailable", "mount volume: %v", err)
	}
	if created {
		d.mu.Lock()
		a.EnvCreated = true
		a.event("environment-created", "")
		d.save()
		d.mu.Unlock()
	}
	if err := writeRunFiles(a); err != nil {
		return false, err
	}
	memMB, _ := strconv.Atoi(sysprop("persist.sar.env_memory_mb", "3072"))
	// A hard ceiling: without this, Android's zram absorbs the excess and the environment just slows down
	// instead of reaching a visible resource-limited state.
	limit := []byte(strconv.Itoa(memMB << 20))
	if memcgV1() {
		os.MkdirAll(cgroupDir(a), 0755)
		os.MkdirAll(memcgDir(a), 0755)
		os.WriteFile(memcgDir(a)+"/memory.swappiness", []byte("0"), 0644)
		os.WriteFile(memcgDir(a)+"/memory.limit_in_bytes", limit, 0644)
		os.WriteFile(memcgDir(a)+"/memory.memsw.limit_in_bytes", limit, 0644) // where the kernel accounts swap
	} else {
		// cgroup v2 (Android 16+): the environment's own cgroup carries the limit; no swap, so it stays hard.
		os.WriteFile(cgroupRoot+"/cgroup.subtree_control", []byte("+memory"), 0644)
		os.MkdirAll(cgroupDir(a), 0755)
		os.WriteFile(cgroupDir(a)+"/memory.max", limit, 0644)
		os.WriteFile(cgroupDir(a)+"/memory.swap.max", []byte("0"), 0644)
	}

	root := filepath.Join(runDir(a), "agent-root")
	os.MkdirAll(root, 0755)
	p, pid, err := startAnchor("agent", a, root, 0)
	if err != nil {
		return false, err
	}
	startedAt := procStart(pid)
	if err := envNetUp(a, pid); err != nil {
		syscall.Kill(p.pid, syscall.SIGKILL)
		return false, oe("failed", "network: %v", err)
	}
	ln, err := listenEnvSocket(a)
	if err != nil {
		syscall.Kill(p.pid, syscall.SIGKILL)
		return false, err
	}
	e.mu.Lock()
	e.anchor, e.anchorAt, e.up, e.sockLn = p, startedAt, true, ln
	e.mu.Unlock()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go d.serve(c.(*net.UnixConn), a)
		}
	}()
	go func() {
		p.wait(0)
		e.mu.Lock()
		if e.anchor == p {
			e.up = false
		}
		e.mu.Unlock()
		ln.Close()
	}()
	logf("env %s up (uid %d, ip 10.88.%d.2)", a.ID, a.agentUID(), a.Idx)
	return created, nil
}

func startAnchor(kind string, a *Agent, root string, netPid int) (*proc, int, error) {
	args := []string{execHelper, "anchor", "--kind", kind, "--root", root, "--base", d.base.Mount,
		"--home", filepath.Join(mntDir(a), "home"), "--run", runDir(a), "--hostname", "sar-" + a.Name}
	if kind == "gui" {
		args = append(args, "--gui-state", filepath.Join(mntDir(a), "gui"), "--netns-pid", strconv.Itoa(netPid))
	}
	r, w, _ := os.Pipe()
	errR, errW, _ := os.Pipe()
	p, err := spawn(args, hostEnv, nil, w, errW)
	w.Close()
	errW.Close()
	if err != nil {
		r.Close()
		errR.Close()
		return nil, 0, err
	}
	lineCh := make(chan string, 1)
	go func() {
		s := bufio.NewScanner(r)
		if s.Scan() {
			lineCh <- s.Text()
		} else {
			lineCh <- ""
		}
		io.Copy(io.Discard, r)
		r.Close()
	}()
	errCh := make(chan string, 1) // what the helper wrote before it failed (it closes the pipe once it is ready)
	go func() {
		b, _ := io.ReadAll(io.LimitReader(errR, 8192))
		errCh <- string(b)
		io.Copy(io.Discard, errR)
		errR.Close()
	}()
	select {
	case line := <-lineCh:
		var pid int
		if _, err := fmt.Sscanf(line, "READY %d", &pid); err != nil {
			syscall.Kill(p.pid, syscall.SIGKILL)
			p.wait(time.Second)
			msg := ""
			select {
			case msg = <-errCh:
			case <-time.After(time.Second):
			}
			return nil, 0, oe("failed", "%s view: %s", kind, strings.TrimSpace(msg))
		}
		return p, pid, nil
	case <-time.After(15 * time.Second):
		syscall.Kill(p.pid, syscall.SIGKILL)
		return nil, 0, oe("failed", "%s view did not start", kind)
	}
}

func writeRunFiles(a *Agent) error {
	rd := runDir(a)
	os.MkdirAll(rd, 0755)
	os.Chmod(rd, 0755)
	// The contract socket's directory (the environment's /run/sar) stays root's: the Agent's group may enter it,
	// nobody but sard creates names in it. sard changes the socket's owner by path, which is only safe there.
	if err := ownDir(filepath.Join(rd, "sock"), 0, a.agentUID(), 0750); err != nil {
		return err
	}
	if _, err := os.Lstat(filepath.Join(rd, "bin")); err != nil {
		os.Symlink(filepath.Join(dataDir, "envbin"), filepath.Join(rd, "bin"))
	}
	u, g := a.agentUID(), a.guiUID()
	passwd := fmt.Sprintf("root:x:0:0:root:/root:/usr/sbin/nologin\nagent:x:%d:%d:Agent:/home/agent:/bin/bash\nsargui:x:%d:%d:Graphical session:/run/sar-gui:/usr/sbin/nologin\nnobody:x:65534:65534:nobody:/nonexistent:/usr/sbin/nologin\n", u, u, g, g)
	group := fmt.Sprintf("root:x:0:\nagent:x:%d:sargui\nsargui:x:%d:\ninet:x:3003:agent,sargui\nnogroup:x:65534:\n", u, g)
	hosts := "127.0.0.1 localhost\n::1 localhost ip6-localhost\n127.0.1.1 sar-" + a.Name + "\n"
	profile := `# System Agent Runtime environment (generated by sard)
PATH="/sar/bin:$HOME/.local/bin:/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"
export PATH
if [ "${PS1-}" ] && [ "${BASH-}" ] && [ "$BASH" != "/bin/sh" ] && [ -f /etc/bash.bashrc ]; then . /etc/bash.bashrc; fi
if [ -d /etc/profile.d ]; then for i in /etc/profile.d/*.sh; do [ -r "$i" ] && . "$i"; done; unset i; fi
`
	for name, body := range map[string]string{"passwd": passwd, "group": group, "hosts": hosts, "resolv.conf": resolvConf(), "profile": profile} {
		if err := os.WriteFile(filepath.Join(rd, name), []byte(body), 0644); err != nil {
			return err
		}
		os.Chmod(filepath.Join(rd, name), 0644)
	}
	return writeBrowserPolicy(rd)
}

// browserFiles is the policy that keeps the browser's file:// addresses inside the Agent's home. The Agent drives
// the browser's address bar, so checking the addresses it passes to gui.open is not enough: typed there,
// file:///run/sar-gui/... would show the browser's own profile (cookies) and X authority.
const browserFiles = `{
  "URLBlocklist": ["file://*"],
  "URLAllowlist": ["file:///home/agent/"]
}
`

// writeBrowserPolicy prepares the directory the graphical view mounts over the browser's managed-policy directory:
// the base image's own policy files plus browserFiles. Root owns it; the view mounts it read-only.
func writeBrowserPolicy(rd string) error {
	dir := filepath.Join(rd, "browser-policy")
	if err := ownDir(dir, 0, 0, 0755); err != nil {
		return err
	}
	src := filepath.Join(d.base.Mount, "etc/chromium/policies/managed")
	entries, _ := os.ReadDir(src)
	for _, en := range entries {
		if !en.Type().IsRegular() || !strings.HasSuffix(en.Name(), ".json") || en.Name() == "zz-sar-files.json" {
			continue
		}
		if b, err := os.ReadFile(filepath.Join(src, en.Name())); err == nil && len(b) < 1<<20 {
			os.WriteFile(filepath.Join(dir, en.Name()), b, 0644)
			os.Chmod(filepath.Join(dir, en.Name()), 0644)
		}
	}
	p := filepath.Join(dir, "zz-sar-files.json")
	if err := os.WriteFile(p, []byte(browserFiles), 0644); err != nil {
		return err
	}
	return os.Chmod(p, 0644)
}

func installEnvBin() {
	dir := filepath.Join(dataDir, "envbin")
	os.MkdirAll(dir, 0755)
	os.Chmod(dir, 0755)
	b, err := os.ReadFile(selfBin)
	if err != nil {
		logf("envbin: %v", err)
		return
	}
	os.WriteFile(filepath.Join(dir, "sar.tmp"), b, 0755)
	os.Chmod(filepath.Join(dir, "sar.tmp"), 0755)
	os.Rename(filepath.Join(dir, "sar.tmp"), filepath.Join(dir, "sar"))
}

func listenEnvSocket(a *Agent) (net.Listener, error) {
	p := filepath.Join(runDir(a), "sock", "sar.sock")
	os.Remove(p)
	ln, err := net.Listen("unix", p)
	if err != nil {
		return nil, err
	}
	os.Chown(p, a.agentUID(), a.agentUID())
	os.Chmod(p, 0600)
	return ln, nil
}

// ---- volume: a per-Agent ext4 image in the user's credential-encrypted storage ----

func createVolume(a *Agent) error {
	img := volImage(a)
	if err := os.MkdirAll(filepath.Dir(img), 0700); err != nil {
		return err
	}
	label(filepath.Dir(img))
	if _, err := os.Stat(img); err == nil {
		return nil // already there (re-created record)
	}
	sizeMB, _ := strconv.Atoi(sysprop("persist.sar.env_size_mb", "8192"))
	f, err := os.OpenFile(img, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	f.Truncate(int64(sizeMB) << 20)
	f.Close()
	label(img)
	if _, err := run(120*time.Second, "/system/bin/mke2fs", "-t", "ext4", "-m", "0", "-q", "-L", "sar-"+a.ID[:8], img); err != nil {
		os.Remove(img)
		return err
	}
	return nil
}

func isMounted(dir string) bool {
	b, _ := os.ReadFile("/proc/self/mounts")
	for _, l := range strings.Split(string(b), "\n") {
		f := strings.Fields(l)
		if len(f) > 1 && f[1] == dir {
			return true
		}
	}
	return false
}

func mountVolume(a *Agent) error {
	m := mntDir(a)
	label(volImage(a))
	if !isMounted(m) {
		os.MkdirAll(m, 0711)
		if err := loopMount(volImage(a), m, syscall.MS_NOSUID|syscall.MS_NODEV|syscall.MS_NOATIME, false); err != nil {
			return err
		}
	}
	u, g := a.agentUID(), a.guiUID()
	reown(m, u, g)
	// root 0711 so the two environment users can reach their own subtrees only
	os.Chmod(m, 0711)
	// The Agent owns home and can put a link where Downloads belongs (the GUI user likewise under gui): ownDir never
	// follows one, so sard's root never changes the owner or mode of anything outside the volume.
	for _, x := range []struct {
		p        string
		uid, gid int
		perm     uint32
	}{
		{filepath.Join(m, "home"), u, u, 0750},               // Agent files; GUI user is in the agent group
		{filepath.Join(m, "home", "Downloads"), u, u, 02770}, // browser downloads land here, in the Agent's group
		{filepath.Join(m, "gui"), g, g, 0700},                // browser profile, X authority: GUI user only
		{filepath.Join(m, "logs"), 0, 0, 0700},               // hosted-task logs (read through the contract)
	} {
		if err := ownDir(x.p, x.uid, x.gid, x.perm); err != nil {
			return err
		}
	}
	os.RemoveAll(filepath.Join(m, "lost+found"))
	return nil
}

// reown moves a volume's files to the environment's current UIDs when they were created under other ones (runtime
// 1.0 used 70000+2n; persist.sar.uid_base may also have changed). The home directory's owner tells the old agent
// UID; the old GUI UID is the next one. Runs once: afterwards the home directory already has the current owner.
func reown(m string, u, g int) {
	st, err := os.Stat(filepath.Join(m, "home"))
	if err != nil {
		return
	}
	old := int(st.Sys().(*syscall.Stat_t).Uid)
	if old == u || old == 0 {
		return
	}
	n := 0
	filepath.Walk(m, func(p string, fi os.FileInfo, err error) error {
		if err != nil {
			return nil
		}
		sys := fi.Sys().(*syscall.Stat_t)
		fu, fg := int(sys.Uid), int(sys.Gid)
		nu, ng := fu, fg
		switch fu {
		case old:
			nu = u
		case old + 1:
			nu = g
		}
		switch fg {
		case old:
			ng = u
		case old + 1:
			ng = g
		}
		if nu != fu || ng != fg {
			if os.Lchown(p, nu, ng) == nil {
				n++
				if fi.Mode()&(os.ModeSetuid|os.ModeSetgid) != 0 && fi.Mode()&os.ModeSymlink == 0 {
					chmodNoFollow(p, fi.Mode()) // chown clears set-id bits; keep the file's own mode
				}
			}
		}
		return nil
	})
	logf("volume %s re-owned from uid %d/%d to %d/%d (%d entries)", m, old, old+1, u, g, n)
}

func unmountVolume(a *Agent) {
	m := mntDir(a)
	if !isMounted(m) {
		return
	}
	if err := syscall.Unmount(m, 0); err != nil {
		syscall.Unmount(m, syscall.MNT_DETACH)
	}
	// release the loop device bound to the image
	out, _ := run(5*time.Second, "/system/bin/losetup", "-a")
	for _, l := range strings.Split(out, "\n") {
		if strings.Contains(l, volImage(a)) {
			dev := strings.TrimSuffix(strings.Fields(l)[0], ":")
			run(5*time.Second, "/system/bin/losetup", "-d", dev)
		}
	}
}

func moveVolume(from, to *Agent) {
	os.Rename(volImage(from), volImage(to))
}

func volumeUsage(a *Agent) map[string]any {
	var st syscall.Statfs_t
	m := map[string]any{}
	if isMounted(mntDir(a)) && syscall.Statfs(mntDir(a), &st) == nil {
		total := int64(st.Blocks) * st.Bsize
		free := int64(st.Bavail) * st.Bsize
		m["totalBytes"], m["usedBytes"], m["freeBytes"] = total, total-free, free
	} else if fi, err := os.Stat(volImage(a)); err == nil {
		m["allocatedBytes"] = fi.Sys().(*syscall.Stat_t).Blocks * 512
	}
	return m
}

// ---- running things inside the environment ----

type runOpts struct {
	kind     string // agent | gui
	argv     []string
	env      map[string]string
	cwd      string
	stdin    *os.File
	stdout   *os.File
	stderr   *os.File
	ctty     bool
	nproc    int
	extraEnv []string
}

func (e *Env) agentEnv(extra map[string]string) []string {
	a := e.a
	base := map[string]string{
		"HOME": "/home/agent", "USER": "agent", "LOGNAME": "agent", "SHELL": "/bin/bash",
		"PATH": "/sar/bin:/home/agent/.local/bin:/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin",
		"LANG": "C.UTF-8", "TERM": "xterm-256color", "TMPDIR": "/tmp",
		"SAR_ENV": "1", "SAR_AGENT": a.Name, "SAR_AGENT_ID": a.ID, "SAR_SOCK": "/run/sar/sar.sock",
	}
	for k, v := range extra {
		base[k] = v
	}
	var out []string
	for k, v := range base {
		out = append(out, k+"="+v)
	}
	sort.Strings(out)
	return out
}

func (e *Env) anchorPid(kind string) (int, error) {
	pid, _, err := e.anchorRef(kind)
	return pid, err
}

// anchorRef names the process that holds a view's namespaces: its PID and its start time. Nothing starts while the
// environment is being stopped.
func (e *Env) anchorRef(kind string) (int, string, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.stopping {
		return 0, "", oe("unavailable", "environment is stopping")
	}
	if kind == "gui" {
		if e.gui == nil || e.gui.anchor == nil || e.gui.anchor.exited() {
			return 0, "", oe("display-session-crashed", "the graphical session is not running")
		}
		return e.gui.anchorPid, e.gui.anchorAt, nil
	}
	if !e.up || e.anchor == nil || e.anchor.exited() {
		return 0, "", oe("unavailable", "environment is not running")
	}
	return e.anchor.pid, e.anchorAt, nil
}

// procStart is a process's start time as the kernel reports it (field 22 of /proc/<pid>/stat), "" if it is gone.
func procStart(pid int) string {
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return ""
	}
	i := bytes.LastIndexByte(b, ')')
	if i < 0 {
		return ""
	}
	if f := strings.Fields(string(b[i+1:])); len(f) > 19 {
		return f[19]
	}
	return ""
}

// agentProcs tells whether any process of the Agent's own user is alive in the environment: also one that an exec
// or a task left behind in the background (nohup, setsid), which no task or session record shows.
func (e *Env) agentProcs() bool {
	return len(e.pidsOf(e.a.agentUID())) > 0
}

// pidsOf lists the environment's processes (its cgroup) that run as uid.
func (e *Env) pidsOf(uid int) []int {
	b, _ := os.ReadFile(cgroupDir(e.a) + "/cgroup.procs")
	var out []int
	for _, f := range strings.Fields(string(b)) {
		pid, err := strconv.Atoi(f)
		if err != nil {
			continue
		}
		if fi, err := os.Stat("/proc/" + f); err == nil && int(fi.Sys().(*syscall.Stat_t).Uid) == uid {
			out = append(out, pid)
		}
	}
	return out
}

// killUID kills the environment's processes that run as uid.
func (e *Env) killUID(uid int) {
	for i := 0; i < 20; i++ {
		pids := e.pidsOf(uid)
		if len(pids) == 0 {
			return
		}
		for _, pid := range pids {
			syscall.Kill(pid, syscall.SIGKILL)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// start launches a process inside the environment as the environment's agent or GUI user.
func (e *Env) start(o runOpts) (*proc, error) {
	a := e.a
	pid, startedAt, err := e.anchorRef(o.kind)
	if err != nil {
		return nil, err
	}
	uid := a.agentUID()
	groups := []string{}
	if o.kind == "gui" {
		uid = a.guiUID()
		groups = append(groups, strconv.Itoa(a.agentUID()))
	}
	if a.Net {
		groups = append(groups, "3003")
	}
	nproc := o.nproc
	if nproc == 0 {
		nproc = 1024
	}
	args := []string{execHelper, "enter", "--pid", strconv.Itoa(pid), "--pid-start", startedAt, "--env-fd", "3",
		"--uid", strconv.Itoa(uid), "--gid", strconv.Itoa(uid),
		"--groups", strings.Join(groups, ","), "--cgroup", cgroupDir(a),
		"--nproc", strconv.Itoa(nproc), "--oom", "200", "--setsid"}
	if memcgV1() {
		args = append(args, "--memcg", memcgDir(a)) // on cgroup v2 the --cgroup directory carries memory too
	}
	if o.kind != "gui" {
		args = append(args, "--restrict")
	}
	if o.ctty {
		args = append(args, "--ctty")
	}
	if o.cwd != "" {
		args = append(args, "--cwd", o.cwd)
	}
	args = append(args, "--")
	args = append(args, o.argv...)
	env := o.extraEnv
	if env == nil {
		env = e.agentEnv(o.env)
	}
	// The process's environment is the caller's to choose, so the helper, which starts as root, does not run with
	// it: it reads it from descriptor 3 once it has given up its privileges.
	envR, envW, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	p, err := spawn(args, hostEnv, o.stdin, o.stdout, o.stderr, envR)
	envR.Close()
	if err != nil {
		envW.Close()
		return nil, err
	}
	go func() {
		var b bytes.Buffer
		for _, kv := range env {
			if strings.IndexByte(kv, 0) < 0 {
				b.WriteString(kv)
				b.WriteByte(0)
			}
		}
		envW.SetWriteDeadline(time.Now().Add(30 * time.Second))
		envW.Write(b.Bytes())
		envW.Close()
	}()
	return p, nil
}

func argvFrom(req Req) ([]string, error) {
	if argv := req.strs("argv"); len(argv) > 0 {
		return argv, nil
	}
	if cmd := req.str("cmd"); cmd != "" {
		return []string{"/bin/bash", "-lc", cmd}, nil
	}
	return nil, oe("bad-request", "argv or cmd required")
}

// exec runs a command to completion. stdin may be given inline (stdinB64) or, with stream:true, sent as raw
// bytes after the OK line until the client half-closes; the result then follows as one JSON line.
func (e *Env) exec(c *Conn, req Req) (map[string]any, error) {
	if _, err := e.ensureUp(); err != nil {
		return nil, err
	}
	argv, err := argvFrom(req)
	if err != nil {
		return nil, err
	}
	timeout := time.Duration(req.num("timeoutMs", 120000)) * time.Millisecond
	if timeout > 6*time.Hour {
		timeout = 6 * time.Hour
	}
	maxOut := int(req.num("maxOutput", 1<<20))
	if maxOut > 8<<20 {
		maxOut = 8 << 20
	}
	inR, inW, _ := os.Pipe()
	outR, outW, _ := os.Pipe()
	errR, errW, _ := os.Pipe()
	p, err := e.start(runOpts{kind: "agent", argv: argv, env: req.strmap("env"), cwd: req.str("cwd"), stdin: inR, stdout: outW, stderr: errW})
	inR.Close()
	outW.Close()
	errW.Close()
	if err != nil {
		inW.Close()
		outR.Close()
		errR.Close()
		return nil, err
	}
	stdout, stderr := &capped{max: maxOut}, &capped{max: maxOut}
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { io.Copy(stdout, outR); outR.Close(); wg.Done() }()
	go func() { io.Copy(stderr, errR); errR.Close(); wg.Done() }()
	stream := req.boolean("stream")
	if stream {
		c.send(map[string]any{"id": req["id"], "ok": true, "streaming": true})
		go func() { io.Copy(inW, c.r); inW.Close() }()
	} else {
		go func() {
			if s := req.str("stdinB64"); s != "" {
				b, _ := base64.StdEncoding.DecodeString(s)
				inW.Write(b)
			} else if s := req.str("stdin"); s != "" {
				inW.Write([]byte(s))
			}
			inW.Close()
		}()
	}
	timedOut := false
	if !p.wait(timeout) {
		timedOut = true
		syscall.Kill(-p.pid, syscall.SIGKILL)
		syscall.Kill(p.pid, syscall.SIGKILL)
		p.wait(0)
	}
	wg.Wait()
	res := map[string]any{
		"exit": p.status.ExitStatus(), "stdout": stdout.buf.String(), "stderr": stderr.buf.String(),
		"truncated": stdout.dropped > 0 || stderr.dropped > 0, "droppedBytes": stdout.dropped + stderr.dropped,
	}
	if p.status.Signaled() {
		res["signal"] = p.status.Signal().String()
		res["exit"] = 128 + int(p.status.Signal())
	}
	if timedOut {
		res["timedOut"] = true
	}
	if stream {
		res["id"], res["ok"] = req["id"], true
		c.send(res)
		return nil, errRaw
	}
	return res, nil
}

// ---- hosted tasks ----

func (e *Env) taskStart(req Req) (map[string]any, error) {
	if _, err := e.ensureUp(); err != nil {
		return nil, err
	}
	argv, err := argvFrom(req)
	if err != nil {
		return nil, err
	}
	key := req.str("key")
	recovery := req.str("recovery")
	if recovery == "" {
		recovery = "none"
	}
	if recovery != "none" && recovery != "rearm" {
		return nil, oe("bad-request", "recovery must be none or rearm")
	}
	if key != "" {
		// FR-REC-06: the same key never starts a second in-flight execution
		e.mu.Lock()
		for _, t := range e.tasks {
			if t.rec.Key == key && t.rec.State == "running" {
				e.mu.Unlock()
				return map[string]any{"taskId": t.rec.ID, "existing": true, "task": t.rec}, nil
			}
		}
		e.mu.Unlock()
	}
	rec := &TaskRec{ID: randID("t-"), Name: req.str("name"), Argv: argv, Cwd: req.str("cwd"), Env: req.strmap("env"),
		Recovery: recovery, Key: key}
	if rec.Name == "" {
		rec.Name = filepath.Base(argv[0])
	}
	if err := e.launchTask(rec, false); err != nil {
		return nil, err
	}
	return map[string]any{"taskId": rec.ID, "existing": false, "task": rec}, nil
}

func (e *Env) launchTask(rec *TaskRec, resumed bool) error {
	a := e.a
	logPath := filepath.Join(mntDir(a), "logs", rec.ID+".log")
	lg, err := openRingLog(logPath, 2<<20)
	if err != nil {
		return err
	}
	r, w, _ := os.Pipe()
	env := map[string]string{"SAR_TASK_ID": rec.ID, "SAR_TASK_KEY": rec.Key}
	for k, v := range rec.Env {
		env[k] = v
	}
	if resumed {
		env["SAR_TASK_RESUMED"] = "1"
	}
	p, err := e.start(runOpts{kind: "agent", argv: rec.Argv, env: env, cwd: rec.Cwd, stdout: w, stderr: w})
	w.Close()
	if err != nil {
		r.Close()
		lg.Close()
		return err
	}
	go func() { io.Copy(lg, r); r.Close() }()
	t := &Task{rec: rec, p: p, log: lg, logPath: logPath}
	d.mu.Lock()
	rec.State, rec.Started, rec.Ended, rec.Exit, rec.Signal, rec.Reason = "running", now(), 0, nil, "", ""
	rec.Runs++
	if a.task(rec.ID) == nil {
		a.Tasks = append(a.Tasks, rec)
	}
	a.pruneTasks()
	a.Interrupted = nil
	d.save()
	d.mu.Unlock()
	e.mu.Lock()
	e.tasks[rec.ID] = t
	e.mu.Unlock()
	updateWakelock()
	go func() {
		p.wait(0)
		lg.Close()
		e.mu.Lock()
		stopping := t.stopping
		e.mu.Unlock()
		d.mu.Lock()
		rec.Ended = now()
		code := p.status.ExitStatus()
		switch {
		case stopping != "":
			rec.State, rec.Reason = "stopped", stopping
			if stopping == "cancelled" {
				rec.State = "cancelled"
			}
		case p.status.Signaled():
			rec.State, rec.Signal = "exited", p.status.Signal().String()
			code = 128 + int(p.status.Signal())
			if p.status.Signal() == syscall.SIGKILL && oomHappened(a) {
				rec.Reason = "memory limit"
				a.Limited = &Event{At: now(), Kind: "resource-limited", Reason: "memory limit reached"}
				a.event("resource-limited", "task "+rec.Name+" killed at the memory limit")
			}
		default:
			rec.State = "exited"
		}
		rec.Exit = &code
		d.save()
		d.mu.Unlock()
		updateWakelock()
	}()
	return nil
}

func oomHappened(a *Agent) bool {
	if !memcgV1() {
		// memory.events: "max N" counts the times the limit was hit (the v1 failcnt), "oom_kill N" the kills
		b, _ := os.ReadFile(cgroupDir(a) + "/memory.events")
		for _, l := range strings.Split(string(b), "\n") {
			f := strings.Fields(l)
			if len(f) == 2 && (f[0] == "max" || f[0] == "oom_kill") && f[1] != "0" {
				return true
			}
		}
		return false
	}
	b, _ := os.ReadFile(memcgDir(a) + "/memory.failcnt")
	n, _ := strconv.Atoi(strings.TrimSpace(string(b)))
	return n > 0
}

// memcgV1 tells whether the memory controller is the cgroup v1 hierarchy at /dev/memcg (Android 14, 15). Android
// 16 moved it into the cgroup v2 hierarchy at /sys/fs/cgroup; /dev/memcg then is a plain directory.
var memcgV1 = sync.OnceValue(func() bool {
	b, _ := os.ReadFile("/proc/mounts")
	for _, l := range strings.Split(string(b), "\n") {
		f := strings.Fields(l)
		if len(f) >= 4 && f[1] == "/dev/memcg" && f[2] == "cgroup" && strings.Contains(","+f[3]+",", ",memory,") {
			return true
		}
	}
	return false
})

const cgroupRoot = "/sys/fs/cgroup/sar"

func (e *Env) taskViews() []any {
	d.mu.Lock()
	defer d.mu.Unlock()
	var out []any
	for _, t := range e.a.Tasks {
		v := map[string]any{"taskId": t.ID, "name": t.Name, "state": t.State, "recovery": t.Recovery, "key": t.Key,
			"started": t.Started, "runs": t.Runs}
		if t.Ended > 0 {
			v["ended"] = t.Ended
		}
		if t.Exit != nil {
			v["exit"] = *t.Exit
		}
		if t.Signal != "" {
			v["signal"] = t.Signal
		}
		if t.Reason != "" {
			v["reason"] = t.Reason
		}
		out = append(out, v)
	}
	return out
}

func (e *Env) taskLogs(req Req) (map[string]any, error) {
	id := req.str("taskId")
	d.mu.Lock()
	rec := e.a.task(id)
	d.mu.Unlock()
	if rec == nil {
		return nil, oe("not-found", "no such task")
	}
	tail := int64(req.num("tail", 65536))
	if tail > 2<<20 {
		tail = 2 << 20
	}
	b, dropped := readLogTail(filepath.Join(mntDir(e.a), "logs", id+".log"), tail)
	return map[string]any{"taskId": id, "output": string(b), "droppedBytes": dropped, "state": rec.State}, nil
}

func (e *Env) taskCancel(req Req) (map[string]any, error) {
	id := req.str("taskId")
	if id == "" {
		id = req.str("sessionId")
		if id != "" {
			return e.sessionClose(req)
		}
	}
	e.mu.Lock()
	t := e.tasks[id]
	if t != nil && !t.p.exited() {
		t.stopping = "cancelled"
	}
	e.mu.Unlock()
	if t == nil || t.p.exited() {
		return nil, oe("not-found", "no running task %s", id)
	}
	syscall.Kill(-t.p.pid, syscall.SIGTERM)
	syscall.Kill(t.p.pid, syscall.SIGTERM)
	if !t.p.wait(5 * time.Second) {
		syscall.Kill(-t.p.pid, syscall.SIGKILL)
		syscall.Kill(t.p.pid, syscall.SIGKILL)
		t.p.wait(2 * time.Second)
	}
	return map[string]any{"taskId": id, "state": "cancelled"}, nil
}

// ---- interactive sessions ----

func (e *Env) sessionOpen(req Req) (map[string]any, error) {
	if _, err := e.ensureUp(); err != nil {
		return nil, err
	}
	name := req.str("name")
	if name == "" {
		name = "main"
	}
	e.mu.Lock()
	live := 0
	for _, s := range e.sessions {
		if s.Name == name && !s.p.exited() {
			e.mu.Unlock()
			return map[string]any{"sessionId": s.ID, "existing": true}, nil
		}
		if !s.p.exited() {
			live++
		}
	}
	if live >= maxSessions {
		e.mu.Unlock()
		return nil, oe("resource-limited", "at most %d interactive sessions per environment", maxSessions)
	}
	// ended sessions stay readable, oldest dropped first, so the list cannot grow without bound
	for len(e.sessions) >= maxSessions {
		var oldest *Session
		for _, s := range e.sessions {
			if s.p.exited() && (oldest == nil || s.Started < oldest.Started) {
				oldest = s
			}
		}
		if oldest == nil {
			break
		}
		oldest.closeMaster()
		delete(e.sessions, oldest.ID)
	}
	e.mu.Unlock()
	pid, err := e.anchorPid("agent")
	if err != nil {
		return nil, err
	}
	// the terminal comes from the environment's own devpts instance, not from the phone's
	m, sl, err := openPTY(fmt.Sprintf("/proc/%d/root", pid))
	if err != nil {
		return nil, err
	}
	sl.Chown(e.a.agentUID(), e.a.agentUID())
	setWinsize(m, int(req.num("cols", 120)), int(req.num("rows", 40)))
	argv, _ := argvFrom(req)
	if argv == nil {
		argv = []string{"/bin/bash", "-l"}
	}
	p, err := e.start(runOpts{kind: "agent", argv: argv, cwd: req.str("cwd"), stdin: sl, stdout: sl, stderr: sl, ctty: true})
	sl.Close()
	if err != nil {
		m.Close()
		return nil, err
	}
	s := &Session{ID: randID("s-"), Name: name, p: p, master: m, out: newOutBuf(256 << 10), Started: now()}
	drained := make(chan struct{})
	go func() { io.Copy(s.out, m); s.out.close(); close(drained) }()
	go func() {
		p.wait(0)
		// what the shell printed last is still read, then the terminal is released (a job it left in the
		// background loses its terminal, as when a terminal window closes)
		select {
		case <-drained:
		case <-time.After(2 * time.Second):
		}
		s.closeMaster()
		s.out.close()
		updateWakelock()
	}()
	e.mu.Lock()
	e.sessions[s.ID] = s
	e.mu.Unlock()
	updateWakelock()
	return map[string]any{"sessionId": s.ID, "existing": false}, nil
}

func (e *Env) session(req Req) (*Session, error) {
	id := req.str("sessionId")
	e.mu.Lock()
	defer e.mu.Unlock()
	if s := e.sessions[id]; s != nil {
		return s, nil
	}
	for _, s := range e.sessions {
		if s.Name == req.str("name") && req.str("name") != "" {
			return s, nil
		}
	}
	return nil, oe("not-found", "no such session")
}

func (e *Env) sessionWrite(req Req) (map[string]any, error) {
	s, err := e.session(req)
	if err != nil {
		return nil, err
	}
	if s.p.exited() {
		return nil, oe("interrupted", "session has ended")
	}
	var b []byte
	if v := req.str("dataB64"); v != "" {
		b, _ = base64.StdEncoding.DecodeString(v)
	} else {
		b = []byte(req.str("data"))
	}
	_, err = s.master.Write(b)
	return map[string]any{"written": len(b)}, err
}

func (e *Env) sessionRead(req Req) (map[string]any, error) {
	s, err := e.session(req)
	if err != nil {
		return nil, err
	}
	wait := time.Duration(req.num("waitMs", 0)) * time.Millisecond
	if wait > 30*time.Second {
		wait = 30 * time.Second
	}
	data, next, dropped, eof := s.out.read(int64(req.num("since", 0)), wait, 1<<20)
	res := map[string]any{"sessionId": s.ID, "data": string(data), "next": next, "droppedBytes": dropped, "ended": eof && s.p.exited()}
	if s.p.exited() {
		res["exit"] = s.p.status.ExitStatus()
	}
	return res, nil
}

func (e *Env) sessionResize(req Req) (map[string]any, error) {
	s, err := e.session(req)
	if err != nil {
		return nil, err
	}
	setWinsize(s.master, int(req.num("cols", 120)), int(req.num("rows", 40)))
	return map[string]any{}, nil
}

func (e *Env) sessionClose(req Req) (map[string]any, error) {
	s, err := e.session(req)
	if err != nil {
		return nil, err
	}
	syscall.Kill(-s.p.pid, syscall.SIGHUP)
	syscall.Kill(s.p.pid, syscall.SIGHUP)
	if !s.p.wait(3 * time.Second) {
		syscall.Kill(-s.p.pid, syscall.SIGKILL)
		syscall.Kill(s.p.pid, syscall.SIGKILL)
	}
	s.closeMaster()
	e.mu.Lock()
	delete(e.sessions, s.ID)
	e.mu.Unlock()
	return map[string]any{"sessionId": s.ID, "state": "closed"}, nil
}

func (e *Env) sessionViews() []any {
	e.mu.Lock()
	defer e.mu.Unlock()
	var out []any
	for _, s := range e.sessions {
		v := map[string]any{"sessionId": s.ID, "name": s.Name, "started": s.Started, "running": !s.p.exited()}
		out = append(out, v)
	}
	return out
}

// busy: hosted work is live. That is every task, session and graphical session sard started, and any other process
// of the Agent's user still alive in the environment: work left in the background counts, is shown as running, holds
// the wake lock, and is stopped by Force stop and by the power policy like the rest.
func (e *Env) busy() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, t := range e.tasks {
		if !t.p.exited() {
			return true
		}
	}
	for _, s := range e.sessions {
		if !s.p.exited() {
			return true
		}
	}
	if e.gui != nil && e.gui.State == "running" {
		return true
	}
	return e.agentProcs()
}

// stopEverything kills every process of the environment (cgroup.kill), marks running tasks with reason, and
// tears the namespaces down. Data stays.
func (e *Env) stopEverything(reason string) {
	e.opMu.Lock()
	defer e.opMu.Unlock()
	a := e.a
	e.mu.Lock()
	e.stopping = true // from here start() refuses (anchorRef)
	for _, t := range e.tasks {
		if !t.p.exited() {
			t.stopping = reason
		}
	}
	if e.gui != nil {
		e.gui.stopping = true
	}
	e.mu.Unlock()
	cg := cgroupDir(a)
	os.WriteFile(cg+"/cgroup.freeze", []byte("0"), 0644)
	os.WriteFile(cg+"/cgroup.kill", []byte("1"), 0644)
	deadline := time.Now().Add(revokeBound)
	for time.Now().Before(deadline) {
		b, _ := os.ReadFile(cg + "/cgroup.procs")
		if strings.TrimSpace(string(b)) == "" {
			break
		}
		for _, l := range strings.Fields(string(b)) {
			pid, _ := strconv.Atoi(l)
			syscall.Kill(pid, syscall.SIGKILL)
		}
		time.Sleep(50 * time.Millisecond)
	}
	e.mu.Lock()
	for _, t := range e.tasks {
		t.p.wait(time.Second)
	}
	for id, s := range e.sessions {
		s.closeMaster()
		delete(e.sessions, id)
	}
	if e.gui != nil {
		if e.gui.anchor != nil {
			syscall.Kill(e.gui.anchor.pid, syscall.SIGKILL)
		}
		e.gui.State = "stopped"
		e.gui.Reason = reason
		e.gui.Takeover = false
	}
	for port, x := range e.exposes {
		x.ln.Close()
		delete(e.exposes, port)
	}
	anchor := e.anchor
	e.up = false
	e.mu.Unlock()
	if anchor != nil {
		syscall.Kill(anchor.pid, syscall.SIGKILL)
		anchor.wait(2 * time.Second)
	}
	// A process whose start was already under way joins the cgroup a moment later. The namespaces are gone now, so
	// a later one cannot enter at all; one that got in before they went is in the cgroup and is killed here.
	quiet := 0
	for i := 0; i < 40 && quiet < 3; i++ {
		os.WriteFile(cg+"/cgroup.kill", []byte("1"), 0644)
		if b, _ := os.ReadFile(cg + "/cgroup.procs"); strings.TrimSpace(string(b)) == "" {
			quiet++
		} else {
			quiet = 0
		}
		time.Sleep(50 * time.Millisecond)
	}
	e.mu.Lock()
	e.stopping = false
	e.mu.Unlock()
	envNetDown(a)
	updateWakelock()
}

func (e *Env) setFrozen(frozen bool) {
	v := "0"
	if frozen {
		v = "1"
	}
	os.WriteFile(cgroupDir(e.a)+"/cgroup.freeze", []byte(v), 0644)
}

// loopMount attaches img to a free loop device and mounts it. Loop device nodes appear asynchronously on
// Android, so the attach is retried.
func loopMount(img, dir string, flags uintptr, ro bool) error {
	var last error
	for i := 0; i < 8; i++ {
		args := []string{"/system/bin/losetup", "-f", "--show"}
		if ro {
			args = append(args, "-r")
		}
		out, err := run(10*time.Second, append(args, img)...)
		if err != nil {
			last = err
			time.Sleep(500 * time.Millisecond)
			continue
		}
		loop := strings.TrimSpace(out)
		if err := syscall.Mount(loop, dir, "ext4", flags, ""); err != nil {
			last = err
			run(5*time.Second, "/system/bin/losetup", "-d", loop)
			time.Sleep(500 * time.Millisecond)
			continue
		}
		return nil
	}
	return last
}

// label gives runtime storage the sard_data_file SELinux type: the kernel's loop worker may read it, and
// nothing else in the system policy may.
func label(path string) {
	syscall.Setxattr(path, "security.selinux", []byte("u:object_r:sard_data_file:s0\x00"), 0)
}
