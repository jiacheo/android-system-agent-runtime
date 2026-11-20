//go:build linux

package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Guards for the places where sard, which runs as root, handles something an environment or an app controls:
// paths inside an Agent's volume, text that becomes a command line, and request lines of any size.

// ---- paths an environment user can write ----

// ownDir makes p a real directory owned by uid:gid with exactly perm. p's parent may belong to an environment
// user, who can put a symbolic link (or a file) where the directory is expected; a path-based chown or chmod
// would then change whatever the link points at, anywhere on the device. The entry is opened without following
// links and changed through the descriptor; a link or file found there is removed and the directory recreated.
func ownDir(p string, uid, gid int, perm uint32) error {
	for try := 0; try < 4; try++ {
		if err := syscall.Mkdir(p, perm&0777); err != nil && err != syscall.EEXIST {
			return fmt.Errorf("mkdir %s: %v", p, err)
		}
		fd, err := syscall.Open(p, syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
		if err == syscall.ELOOP || err == syscall.ENOTDIR {
			if err := syscall.Unlink(p); err != nil && err != syscall.ENOENT {
				return fmt.Errorf("replace %s: %v", p, err)
			}
			logf("removed a link or file found in place of the directory %s", p)
			continue
		}
		if err != nil {
			return fmt.Errorf("open %s: %v", p, err)
		}
		err = syscall.Fchown(fd, uid, gid)
		if err == nil {
			err = syscall.Fchmod(fd, perm)
		}
		syscall.Close(fd)
		return err
	}
	return fmt.Errorf("%s: cannot be made a directory", p)
}

const oPath = 0x200000 // O_PATH (not in package syscall)

// chmodNoFollow sets mode on p unless p is a symbolic link (chmod(2) follows links, and Linux has no lchmod).
func chmodNoFollow(p string, mode os.FileMode) error {
	fd, err := syscall.Open(p, oPath|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	defer syscall.Close(fd)
	var st syscall.Stat_t
	if err := syscall.Fstat(fd, &st); err != nil {
		return err
	}
	if st.Mode&syscall.S_IFMT == syscall.S_IFLNK {
		return nil
	}
	return os.Chmod("/proc/self/fd/"+strconv.Itoa(fd), mode)
}

// ---- text that becomes a command line ----

// xdotool chains commands on one command line: "key Return exec /bin/sh" presses Return and then runs a shell.
// Its command names are matched without regard to case.
var xdotoolCommands = map[string]bool{}

func init() {
	for _, c := range strings.Fields(`windowactivate windowclose windowfocus windowkill windowlower windowmap
		windowminimize windowmove windowquit windowraise windowreparent windowsize windowstate windowunmap set_window
		getwindowfocus getwindowname getwindowclassname getwindowpid getwindowgeometry getdisplaygeometry
		getactivewindow getmouselocation search selectwindow behave behave_screen_edge click key keydown keyup
		mousedown mouseup mousemove mousemove_relative type exec sleep help version set_num_desktops get_num_desktops
		set_desktop get_desktop set_desktop_for_window get_desktop_for_window set_desktop_viewport
		get_desktop_viewport`) {
		xdotoolCommands[c] = true
	}
}

// keyArgs turns the "keys" of a gui.input key action ("ctrl+l", "Return", "shift+Tab Tab") into xdotool key
// arguments. Every word must be a keystroke: key names joined by "+", made of letters, digits and "_". A word that
// is (or looks like) an xdotool command is refused, so the list can never continue into another command.
func keyArgs(keys string) ([]string, error) {
	f := strings.Fields(keys)
	if len(f) == 0 {
		return nil, oe("bad-request", "keys required, for example ctrl+l or Return")
	}
	if len(f) > 32 {
		return nil, oe("bad-request", "too many keystrokes in one request")
	}
	for _, t := range f {
		if !keystrokeOK(t) {
			return nil, oe("bad-request", "not a keystroke: %q (use key names joined by +, for example ctrl+l)", t)
		}
	}
	return f, nil
}

func keystrokeOK(t string) bool {
	if len(t) > 64 {
		return false
	}
	for _, part := range strings.Split(t, "+") {
		if part == "" {
			return false
		}
		for _, r := range part {
			if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_') {
				return false
			}
		}
	}
	l := strings.ToLower(t)
	if xdotoolCommands[l] {
		return false
	}
	for _, p := range []string{"window", "getwindow", "set_", "get_", "behave", "mousemove", "mousedown", "mouseup"} {
		if strings.HasPrefix(l, p) {
			return false
		}
	}
	return true
}

// browserURL checks an address the Agent asks the browser to open, and returns it in the form given to Chromium.
// The address ends a Chromium command line, so anything that could be read as a switch ("--remote-debugging-port",
// "--no-sandbox", "--load-extension") is refused, as are schemes other than http, https, data, about:blank and
// files under the Agent's home (no chrome://, javascript:, view-source:). A bare "host[:port][/path]" means http.
// The check on a file address is on its text only. What keeps the browser inside the Agent's files is elsewhere:
// the graphical view mounts the home without following links, and the browser's policy refuses other file
// addresses however they are entered (sar-exec, browserPolicy).
func browserURL(raw string) (string, error) {
	u := strings.TrimSpace(raw)
	bad := func() (string, error) {
		return "", oe("bad-request", "url must be http(s)://…, data:…, about:blank or a file under /home/agent")
	}
	if u == "" || len(u) > 8192 || strings.HasPrefix(u, "-") {
		return bad()
	}
	for i := 0; i < len(u); i++ {
		if u[i] <= 0x20 || u[i] == 0x7f {
			return bad()
		}
	}
	if u == "about:blank" {
		return u, nil
	}
	if len(u) > 5 && strings.EqualFold(u[:5], "data:") {
		return u, nil // a page the Agent wrote itself: no file or network access comes with it
	}
	if p, err := url.Parse(u); err == nil {
		switch strings.ToLower(p.Scheme) {
		case "http", "https":
			if p.Host != "" {
				return u, nil
			}
			return bad()
		case "file":
			c := path.Clean("/" + p.Path)
			if (p.Host == "" || p.Host == "localhost") && strings.HasPrefix(c, "/home/agent/") {
				return "file://" + (&url.URL{Path: c}).EscapedPath(), nil
			}
			return bad()
		}
	}
	if !strings.Contains(u, "://") {
		if p, err := url.Parse("http://" + u); err == nil && p.Host != "" && p.Hostname() != "" {
			return "http://" + u, nil
		}
	}
	return bad()
}

// ---- request lines ----

const (
	maxLine         = 8 << 20          // one request line from a caller the user has allowed
	maxLineUnknown  = 64 << 10         // from an app with no allowed Agent: its requests are small
	lineTimeout     = 60 * time.Second // a line that has begun must end within this
	maxConnsUnknown = 16               // connections of one app UID with no allowed Agent
	maxConnsApp     = 256              // of one app UID with an allowed Agent, or of one environment
	maxConnsTotal   = 2048
	lineMemPerUID   = 64 << 20  // request bytes one UID may have in memory at a time (beyond small lines)
	lineMemTotal    = 256 << 20 // the same for all callers together
	smallLine       = 64 << 10
)

var errLineTooLong = errors.New("request line too long")
var errLineBusy = errors.New("too many large requests in progress")

// readLine reads one request line of at most max bytes. A connection may sit idle between requests for as long
// as it likes, but a line that has begun must end within lineTimeout, so a caller cannot hold memory with lines
// it never finishes. reserve (may be nil) is asked once, when the line outgrows smallLine, whether the caller may
// hold a large request in memory now.
func (c *Conn) readLine(max int, reserve func() bool) ([]byte, error) {
	c.c.SetReadDeadline(time.Time{})
	if _, err := c.r.Peek(1); err != nil {
		return nil, err
	}
	c.c.SetReadDeadline(time.Now().Add(lineTimeout))
	defer c.c.SetReadDeadline(time.Time{})
	var line []byte
	for {
		frag, err := c.r.ReadSlice('\n')
		if len(line)+len(frag) > max {
			return nil, errLineTooLong
		}
		if reserve != nil && len(line) <= smallLine && len(line)+len(frag) > smallLine && !reserve() {
			return nil, errLineBusy
		}
		line = append(line, frag...)
		if err == nil {
			return line, nil
		}
		if err == bufio.ErrBufferFull {
			continue
		}
		if err == io.EOF && len(line) > 0 {
			return line, nil // a last line without a newline
		}
		return nil, err
	}
}

// limits counts connections and large request lines per caller.
var limits = struct {
	sync.Mutex
	conns map[string]int
	total int
	mem   map[int]int64
	memT  int64
}{conns: map[string]int{}, mem: map[int]int64{}}

// connEnter admits a connection of a caller (key: kind and UID) up to max per key; connLeave ends it.
func connEnter(key string, max int) bool {
	limits.Lock()
	defer limits.Unlock()
	if limits.total >= maxConnsTotal || (max > 0 && limits.conns[key] >= max) {
		return false
	}
	limits.conns[key]++
	limits.total++
	return true
}

func connLeave(key string) {
	limits.Lock()
	defer limits.Unlock()
	limits.total--
	if limits.conns[key]--; limits.conns[key] <= 0 {
		delete(limits.conns, key)
	}
}

// memEnter reserves n bytes for a large request of uid until the returned function is called; ok is false when
// that caller, or all callers together, already hold too much.
func memEnter(uid int, n int) (release func(), ok bool) {
	limits.Lock()
	defer limits.Unlock()
	if limits.mem[uid]+int64(n) > lineMemPerUID || limits.memT+int64(n) > lineMemTotal {
		return nil, false
	}
	limits.mem[uid] += int64(n)
	limits.memT += int64(n)
	var once sync.Once
	return func() {
		once.Do(func() {
			limits.Lock()
			limits.memT -= int64(n)
			if limits.mem[uid] -= int64(n); limits.mem[uid] <= 0 {
				delete(limits.mem, uid)
			}
			limits.Unlock()
		})
	}, true
}

// ---- who is on screen ----

// uidInFront tells whether an app UID is in front of the person right now: one of its processes is the top app
// (Android keeps those, and only those, in the top-app cpuset). A system dialog asked for by an app in the
// background could pop up over whatever the person is doing and catch a tap meant for something else. A merely
// visible process is not enough: an overlay, a picture-in-picture window or a bound service is "visible" too.
// With the screen off nothing is the top app, and the request is refused. On a kernel without that cpuset the
// test is oom_score_adj 0 (the foreground app). persist.sar.consent_foreground=0 turns the check off.
func uidInFront(uid int) bool {
	if sysprop("persist.sar.consent_foreground", "1") == "0" {
		return true
	}
	// Android marks an app as the top app a moment after bringing it to the front: look a few times
	for i := 0; i < 5; i++ {
		if i > 0 {
			time.Sleep(300 * time.Millisecond)
		}
		if uidInFrontNow(uid) {
			return true
		}
	}
	return false
}

// procSeen is what uidInFront reads about one process.
type procSeen struct {
	uid   int
	top   bool // in the top-app cpuset
	adj   int  // oom_score_adj
	adjOK bool
}

// frontOf decides from the process table whether uid is in front. topCpuset: the device has a top-app cpuset.
func frontOf(uid int, procs []procSeen, topCpuset bool) bool {
	for _, p := range procs {
		if p.uid != uid {
			continue
		}
		if topCpuset {
			if p.top {
				return true
			}
		} else if p.adjOK && p.adj == 0 {
			return true
		}
	}
	return false
}

func uidInFrontNow(uid int) bool {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return false
	}
	_, err = os.Stat("/dev/cpuset/top-app")
	topCpuset := err == nil
	var procs []procSeen
	for _, e := range entries {
		pid := e.Name()
		if pid[0] < '0' || pid[0] > '9' {
			continue
		}
		fi, err := os.Stat("/proc/" + pid)
		if err != nil || int(fi.Sys().(*syscall.Stat_t).Uid) != uid {
			continue
		}
		p := procSeen{uid: uid}
		if b, err := os.ReadFile("/proc/" + pid + "/cpuset"); err == nil {
			p.top = strings.TrimSpace(string(b)) == "/top-app"
		}
		p.adj, p.adjOK = readInt("/proc/" + pid + "/oom_score_adj")
		procs = append(procs, p)
	}
	return frontOf(uid, procs, topCpuset)
}

// uidsInUse lists the UIDs of every process that is not inside an environment of this runtime.
func uidsInUse() map[int]bool {
	m := map[int]bool{}
	entries, _ := os.ReadDir("/proc")
	for _, e := range entries {
		pid := e.Name()
		if pid[0] < '0' || pid[0] > '9' {
			continue
		}
		fi, err := os.Stat("/proc/" + pid)
		if err != nil {
			continue
		}
		uid := int(fi.Sys().(*syscall.Stat_t).Uid)
		if m[uid] {
			continue
		}
		if b, err := os.ReadFile("/proc/" + pid + "/cgroup"); err == nil && strings.Contains(string(b), ":/sar/") {
			continue
		}
		m[uid] = true
	}
	return m
}
