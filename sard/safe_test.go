//go:build linux

package main

import (
	"bufio"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestKeyArgs(t *testing.T) {
	for _, ok := range []string{"Return", "ctrl+l", "ctrl+shift+Tab Tab", "U4E2D", "KP_Enter", "super+a  b", "XF86Back"} {
		if _, err := keyArgs(ok); err != nil {
			t.Errorf("keyArgs(%q) refused: %v", ok, err)
		}
	}
	// each of these would run another xdotool command, pass it an option, or leave the key list
	for _, bad := range []string{"", "Return exec /bin/sh", "Return exec", "a EXEC b", "key", "type hello", "sleep 100",
		"--window 1", "a -b", "ctrl+", "+a", "a;b", "a|b", "$(id)", "a\tsearch", "windowkill", "getwindowpid",
		"mousemove 1 1", "set_desktop 2", "behave_screen_edge", "a/b", "Help", strings.Repeat("a ", 40), strings.Repeat("a", 65)} {
		if a, err := keyArgs(bad); err == nil {
			t.Errorf("keyArgs(%q) accepted: %q", bad, a)
		}
	}
}

func TestBrowserURL(t *testing.T) {
	good := map[string]string{
		"about:blank":                                        "about:blank",
		"http://127.0.0.1:8000/cjk.html":                     "http://127.0.0.1:8000/cjk.html",
		"https://example.com/a?b=c#d":                        "https://example.com/a?b=c#d",
		"example.com":                                        "http://example.com",
		"localhost:8000/x":                                   "http://localhost:8000/x",
		"127.0.0.1:8000":                                     "http://127.0.0.1:8000",
		"file:///home/agent/site/a.html":                     "file:///home/agent/site/a.html",
		"file:///home/agent/a/../b.html":                     "file:///home/agent/b.html",
		"file://localhost/home/agent/report.pdf":             "file:///home/agent/report.pdf",
		"data:text/html;charset=utf-8,<title>only-A</title>": "data:text/html;charset=utf-8,<title>only-A</title>",
	}
	for in, want := range good {
		if got, err := browserURL(in); err != nil || got != want {
			t.Errorf("browserURL(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, bad := range []string{"", "--remote-debugging-port=9222", "--no-sandbox", "-x", "--load-extension=/home/agent/ext",
		"--browser-subprocess-path=/home/agent/pwn", "chrome://settings", "javascript:alert(1)", "data:text/html,<p>a b",
		"view-source:http://example.com", "file:///etc/passwd", "file:///run/sar-gui/Xauthority", "file:///tmp/x.html", "file:///home/agent",
		"file:///home/agent/../../run/sar-gui/profile/Default/Cookies", "file://evil/home/agent/x", "http://",
		"http://a b", "example.com --no-sandbox", "about:blank --no-sandbox", "ftp://example.com/x", "http://x\n--no-sandbox"} {
		if got, err := browserURL(bad); err == nil {
			t.Errorf("browserURL(%q) accepted as %q", bad, got)
		}
	}
}

func TestDenyCooldown(t *testing.T) {
	want := map[int]int64{0: 0, 1: 0, 2: 30_000, 3: 60_000, 4: 120_000, 30: 3_600_000}
	for n, w := range want {
		if got := denyCooldown(n); got != w {
			t.Errorf("denyCooldown(%d) = %d, want %d", n, got, w)
		}
	}
}

// Refusals count against the app, whatever Agent name each prompt was for.
func TestNagIsPerApp(t *testing.T) {
	dm := &D{nags: map[string]*nag{}}
	a1 := &Agent{User: 0, Pkg: "com.example.app", Name: "one"}
	a2 := &Agent{User: 0, Pkg: "com.example.app", Name: "two"}
	a3 := &Agent{User: 0, Pkg: "com.example.app", Name: "three"}
	other := &Agent{User: 0, Pkg: "com.example.other", Name: "one"}
	sameAppOtherUser := &Agent{User: 10, Pkg: "com.example.app", Name: "one"}
	dm.refused(a1)
	if left := dm.nagLeft(a2); left > 0 {
		t.Errorf("one refusal already makes the app wait %d ms", left)
	}
	dm.refused(a2)
	if left := dm.nagLeft(a3); left <= 0 || left > 30_000 {
		t.Errorf("after two refusals under two names a third name waits %d ms, want up to 30 s", left)
	}
	if dm.nagLeft(other) != 0 || dm.nagLeft(sameAppOtherUser) != 0 {
		t.Error("another app, or the app in another Android user, was made to wait")
	}
	dm.nags[appKey(a1)].at -= 25 * 3600_000 // a day later the count starts again
	if dm.nagLeft(a1) != 0 || dm.nags[appKey(a1)] != nil {
		t.Error("refusals older than a day still count")
	}
}

func TestFrontOf(t *testing.T) {
	procs := func(p ...procSeen) []procSeen { return p }
	cases := []struct {
		name      string
		procs     []procSeen
		topCpuset bool
		want      bool
	}{
		{"top app", procs(procSeen{uid: 10100, top: true, adj: 0, adjOK: true}), true, true},
		{"one of its processes is the top app", procs(procSeen{uid: 10100, adj: 500, adjOK: true}, procSeen{uid: 10100, top: true}), true, true},
		{"visible only (overlay, picture in picture, bound service)", procs(procSeen{uid: 10100, adj: 100, adjOK: true}), true, false},
		{"background", procs(procSeen{uid: 10100, adj: 900, adjOK: true}), true, false},
		{"screen off: nothing is the top app", procs(procSeen{uid: 10100, adj: 0, adjOK: true}), true, false},
		{"another app is the top app", procs(procSeen{uid: 10200, top: true}), true, false},
		{"no process", nil, true, false},
		{"no top-app cpuset: foreground by oom_score_adj", procs(procSeen{uid: 10100, adj: 0, adjOK: true}), false, true},
		{"no top-app cpuset: visible is not enough", procs(procSeen{uid: 10100, adj: 100, adjOK: true}), false, false},
		{"no top-app cpuset: unreadable", procs(procSeen{uid: 10100}), false, false},
	}
	for _, c := range cases {
		if got := frontOf(10100, c.procs, c.topCpuset); got != c.want {
			t.Errorf("%s: frontOf = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestGuardPositions(t *testing.T) {
	listing := "-P INPUT ACCEPT\n-A INPUT -j ACCEPT\n-A INPUT -j sar_in\n-A INPUT -i lo -j bw_INPUT\n-A INPUT -j sar_in\n"
	if at := guardPositions(listing, "INPUT", "sar_in"); len(at) != 2 || at[0] != 2 || at[1] != 4 {
		t.Errorf("positions %v, want [2 4]", at)
	}
	if at := guardPositions("-P INPUT ACCEPT\n-A INPUT -j sar_in\n-A INPUT -j bw_INPUT\n", "INPUT", "sar_in"); len(at) != 1 || at[0] != 1 {
		t.Errorf("positions %v, want [1]", at)
	}
	if at := guardPositions("-P INPUT ACCEPT\n-A INPUT -j sar_in6\n", "INPUT", "sar_in"); len(at) != 0 {
		t.Errorf("a chain with a longer name counted: %v", at)
	}
}

func TestSlotOK(t *testing.T) {
	for s, want := range map[string]bool{"_a": true, "_b": true, "": false, "a": false, "_": false, "_ab": false, "/x": false, "_A": false, "..": false} {
		if slotOK(s) != want {
			t.Errorf("slotOK(%q) = %v", s, !want)
		}
	}
}

// A link planted where sard expects a directory must never lead its chown and chmod to the link's target.
func TestOwnDirNeverFollowsLinks(t *testing.T) {
	dir := t.TempDir()
	victim := filepath.Join(dir, "victim")
	if err := os.Mkdir(victim, 0700); err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(dir, "home")
	os.Mkdir(home, 0755)
	link := filepath.Join(home, "Downloads")
	if err := os.Symlink(victim, link); err != nil {
		t.Fatal(err)
	}
	if err := ownDir(link, os.Getuid(), os.Getgid(), 0770); err != nil {
		t.Fatalf("ownDir: %v", err)
	}
	fi, err := os.Lstat(link)
	if err != nil || !fi.IsDir() || fi.Mode()&os.ModeSymlink != 0 || fi.Mode().Perm() != 0770 {
		t.Errorf("Downloads is not a real 0770 directory: %v %v", fi, err)
	}
	if vi, _ := os.Stat(victim); vi == nil || vi.Mode().Perm() != 0700 {
		t.Errorf("the link's target was changed: %v", vi)
	}
	// a file in its place is replaced too, and an existing directory is kept with its contents
	file := filepath.Join(home, "gui")
	os.WriteFile(file, []byte("x"), 0644)
	if err := ownDir(file, os.Getuid(), os.Getgid(), 0700); err != nil {
		t.Fatalf("ownDir over a file: %v", err)
	}
	os.WriteFile(filepath.Join(link, "kept"), []byte("x"), 0644)
	if err := ownDir(link, os.Getuid(), os.Getgid(), 0750); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(link, "kept")); err != nil {
		t.Errorf("an existing directory lost its contents: %v", err)
	}
}

func TestChmodNoFollow(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "target")
	os.WriteFile(target, []byte("x"), 0600)
	link := filepath.Join(dir, "link")
	os.Symlink(target, link)
	if err := chmodNoFollow(link, 0777); err != nil {
		t.Fatalf("chmodNoFollow on a link: %v", err)
	}
	if fi, _ := os.Stat(target); fi.Mode().Perm() != 0600 {
		t.Errorf("the link's target was changed to %v", fi.Mode())
	}
	if err := chmodNoFollow(target, 0640); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(target); fi.Mode().Perm() != 0640 {
		t.Errorf("mode not set: %v", fi.Mode())
	}
}

func testConn(t *testing.T) (*Conn, *net.UnixConn) {
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM, 0)
	if err != nil {
		t.Fatal(err)
	}
	mk := func(fd int) *net.UnixConn {
		f := os.NewFile(uintptr(fd), "pair")
		defer f.Close()
		c, err := net.FileConn(f)
		if err != nil {
			t.Fatal(err)
		}
		return c.(*net.UnixConn)
	}
	a, b := mk(fds[0]), mk(fds[1])
	t.Cleanup(func() { a.Close(); b.Close() })
	return &Conn{c: a, r: bufio.NewReaderSize(a, 4096)}, b
}

func TestReadLineBounds(t *testing.T) {
	c, peer := testConn(t)
	go func() {
		peer.Write([]byte("{\"op\":\"hello\"}\n"))
		peer.Write([]byte(strings.Repeat("x", 100_000) + "\n"))
	}()
	line, err := c.readLine(1<<20, nil)
	if err != nil || string(line) != "{\"op\":\"hello\"}\n" {
		t.Fatalf("first line: %q %v", line, err)
	}
	asked := 0
	line, err = c.readLine(1<<20, func() bool { asked++; return true })
	if err != nil || len(line) != 100_001 || asked != 1 {
		t.Fatalf("large line: %d bytes, %v, reserve asked %d times", len(line), err, asked)
	}
	// a line longer than the limit ends the read without buffering it all
	go peer.Write([]byte(strings.Repeat("y", 300_000)))
	if _, err := c.readLine(200_000, nil); err != errLineTooLong {
		t.Fatalf("over-long line: %v", err)
	}
}

func TestReadLineRefusedReservation(t *testing.T) {
	c, peer := testConn(t)
	go peer.Write([]byte(strings.Repeat("z", 200_000) + "\n"))
	if _, err := c.readLine(1<<20, func() bool { return false }); err != errLineBusy {
		t.Fatalf("got %v, want errLineBusy", err)
	}
}

func TestConnAndMemoryLimits(t *testing.T) {
	for i := 0; i < maxConnsUnknown; i++ {
		if !connEnter("app:test", maxConnsUnknown) {
			t.Fatalf("connection %d refused", i)
		}
	}
	if connEnter("app:test", maxConnsUnknown) {
		t.Error("one connection too many was admitted")
	}
	if !connEnter("app:other", maxConnsUnknown) {
		t.Error("another caller was refused")
	}
	connLeave("app:other")
	for i := 0; i < maxConnsUnknown; i++ {
		connLeave("app:test")
	}
	var rel []func()
	for i := 0; i < lineMemPerUID/maxLine; i++ {
		r, ok := memEnter(4242, maxLine)
		if !ok {
			t.Fatalf("reservation %d refused", i)
		}
		rel = append(rel, r)
	}
	if _, ok := memEnter(4242, maxLine); ok {
		t.Error("a caller reserved more than its share")
	}
	if r, ok := memEnter(4243, maxLine); !ok {
		t.Error("another caller was refused")
	} else {
		r()
	}
	for _, r := range rel {
		r()
		r() // releasing twice is harmless
	}
	if r, ok := memEnter(4242, maxLine); !ok {
		t.Error("memory was not released")
	} else {
		r()
	}
}

func TestReadLineTimeoutClears(t *testing.T) {
	c, peer := testConn(t)
	go func() {
		time.Sleep(50 * time.Millisecond)
		peer.Write([]byte("late\n"))
	}()
	if line, err := c.readLine(1024, nil); err != nil || string(line) != "late\n" {
		t.Fatalf("an idle connection must wait for the next line: %q %v", line, err)
	}
}
