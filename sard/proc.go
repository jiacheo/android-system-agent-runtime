//go:build linux

package main

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

// Every child of sard is started with spawn() and reaped by one reaper (sard is a child subreaper, so
// processes an Agent daemonizes are reaped here too). Nothing uses os/exec's Wait, which would race.

type proc struct {
	pid    int
	done   chan struct{}
	status syscall.WaitStatus
}

func (p *proc) exited() bool {
	select {
	case <-p.done:
		return true
	default:
		return false
	}
}

func (p *proc) wait(d time.Duration) bool {
	if d <= 0 {
		<-p.done
		return true
	}
	select {
	case <-p.done:
		return true
	case <-time.After(d):
		return false
	}
}

var procs = struct {
	sync.Mutex
	m map[int]*proc
}{m: map[int]*proc{}}

var devNull *os.File

func startReaper() {
	devNull, _ = os.OpenFile("/dev/null", os.O_RDWR, 0)
	const PR_SET_CHILD_SUBREAPER = 36
	syscall.RawSyscall(syscall.SYS_PRCTL, PR_SET_CHILD_SUBREAPER, 1, 0)
	ch := make(chan os.Signal, 128)
	signal.Notify(ch, syscall.SIGCHLD)
	go func() {
		t := time.NewTicker(2 * time.Second)
		for {
			select {
			case <-ch:
			case <-t.C:
			}
			for {
				var ws syscall.WaitStatus
				pid, err := syscall.Wait4(-1, &ws, syscall.WNOHANG, nil)
				if pid <= 0 || err != nil {
					break
				}
				procs.Lock()
				if p, ok := procs.m[pid]; ok {
					delete(procs.m, pid)
					p.status = ws
					close(p.done)
				}
				procs.Unlock()
			}
		}
	}()
}

// spawn starts argv with the given stdio (nil = /dev/null). The registry lock is held across fork so the
// reaper cannot miss a fast exit.
func spawn(argv []string, env []string, stdin, stdout, stderr *os.File, extra ...*os.File) (*proc, error) {
	f := func(x *os.File) uintptr {
		if x == nil {
			return devNull.Fd()
		}
		return x.Fd()
	}
	fds := []uintptr{f(stdin), f(stdout), f(stderr)}
	for _, e := range extra {
		fds = append(fds, f(e))
	}
	procs.Lock()
	defer procs.Unlock()
	pid, err := syscall.ForkExec(argv[0], argv, &syscall.ProcAttr{Env: env, Files: fds})
	if err != nil {
		return nil, err
	}
	p := &proc{pid: pid, done: make(chan struct{})}
	procs.m[pid] = p
	return p, nil
}

var hostEnv = []string{"PATH=/system/bin:/system/xbin:/vendor/bin", "ANDROID_DATA=/data", "ANDROID_ROOT=/system"}

// run executes a host (Android) command and returns its combined output.
func run(timeout time.Duration, argv ...string) (string, error) {
	r, w, err := os.Pipe()
	if err != nil {
		return "", err
	}
	p, err := spawn(argv, hostEnv, nil, w, w)
	w.Close()
	if err != nil {
		r.Close()
		return "", err
	}
	out := make(chan []byte, 1)
	go func() { b, _ := io.ReadAll(io.LimitReader(r, 1<<20)); io.Copy(io.Discard, r); r.Close(); out <- b }()
	if !p.wait(timeout) {
		syscall.Kill(p.pid, syscall.SIGKILL)
		p.wait(0)
		return string(<-out), fmt.Errorf("%s: timeout", argv[0])
	}
	b := <-out
	if p.status.ExitStatus() != 0 || p.status.Signaled() {
		return string(b), fmt.Errorf("%s exited %d: %s", strings.Join(argv, " "), p.status.ExitStatus(), strings.TrimSpace(string(b)))
	}
	return string(b), nil
}

// capped collects up to max bytes and counts the rest.
type capped struct {
	buf     bytes.Buffer
	max     int
	dropped int64
}

func (c *capped) Write(b []byte) (int, error) {
	room := c.max - c.buf.Len()
	if room > 0 {
		if len(b) <= room {
			c.buf.Write(b)
		} else {
			c.buf.Write(b[:room])
			c.dropped += int64(len(b) - room)
		}
	} else {
		c.dropped += int64(len(b))
	}
	return len(b), nil
}

// RingLog is a bounded on-disk log: when the live file passes max it rotates to .1 (the old .1 is dropped and
// counted), so a task can never fill the device with output (FR-REC-08).
type RingLog struct {
	mu      sync.Mutex
	path    string
	f       *os.File
	size    int64
	max     int64
	Total   int64
	Dropped int64
}

func openRingLog(path string, max int64) (*RingLog, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		return nil, err
	}
	st, _ := f.Stat()
	l := &RingLog{path: path, f: f, size: st.Size(), max: max, Total: st.Size()}
	if st1, err := os.Stat(path + ".1"); err == nil {
		l.Total += st1.Size()
	}
	if b, err := os.ReadFile(path + ".dropped"); err == nil {
		fmt.Sscan(string(b), &l.Dropped)
	}
	return l, nil
}

func (l *RingLog) Write(b []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.size+int64(len(b)) > l.max {
		if st, err := os.Stat(l.path + ".1"); err == nil {
			l.Dropped += st.Size()
			os.WriteFile(l.path+".dropped", []byte(fmt.Sprint(l.Dropped)), 0600)
		}
		l.f.Close()
		os.Rename(l.path, l.path+".1")
		f, err := os.OpenFile(l.path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0600)
		if err != nil {
			return 0, err
		}
		l.f, l.size = f, 0
	}
	n, err := l.f.Write(b)
	l.size += int64(n)
	l.Total += int64(n)
	return n, err
}

func (l *RingLog) Close() { l.mu.Lock(); l.f.Close(); l.mu.Unlock() }

// Tail returns the last n bytes of the log (rotated part included) and the dropped byte count.
func readLogTail(path string, n int64) ([]byte, int64) {
	var dropped int64
	if b, err := os.ReadFile(path + ".dropped"); err == nil {
		fmt.Sscan(string(b), &dropped)
	}
	cur, _ := os.ReadFile(path)
	if int64(len(cur)) < n {
		old, _ := os.ReadFile(path + ".1")
		cur = append(old, cur...)
	}
	if int64(len(cur)) > n {
		dropped += 0
		cur = cur[int64(len(cur))-n:]
	}
	return cur, dropped
}

// ---- PTY ----

// openPTY opens a terminal pair in the devpts instance of the filesystem view rooted at root (an environment's
// /proc/<anchor>/root): the terminal then exists inside that environment, as /dev/pts/<n>, and uses none of the
// phone's own terminals.
func openPTY(root string) (master, slave *os.File, err error) {
	m, err := os.OpenFile(root+"/dev/pts/ptmx", os.O_RDWR|syscall.O_NOCTTY|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, nil, err
	}
	var n uint32
	if _, _, e := syscall.Syscall(syscall.SYS_IOCTL, m.Fd(), syscall.TIOCGPTN, uintptr(unsafe.Pointer(&n))); e != 0 {
		m.Close()
		return nil, nil, e
	}
	var unlock int32
	if _, _, e := syscall.Syscall(syscall.SYS_IOCTL, m.Fd(), syscall.TIOCSPTLCK, uintptr(unsafe.Pointer(&unlock))); e != 0 {
		m.Close()
		return nil, nil, e
	}
	sl, err := os.OpenFile(fmt.Sprintf("%s/dev/pts/%d", root, n), os.O_RDWR|syscall.O_NOCTTY|syscall.O_CLOEXEC, 0)
	if err != nil {
		m.Close()
		return nil, nil, err
	}
	return m, sl, nil
}

func setWinsize(f *os.File, cols, rows int) {
	ws := struct{ Row, Col, X, Y uint16 }{uint16(rows), uint16(cols), 0, 0}
	syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), syscall.TIOCSWINSZ, uintptr(unsafe.Pointer(&ws)))
}

// OutBuf is an in-memory, sequence-numbered output buffer for interactive sessions. Readers ask for data
// after a sequence number; if it has been dropped they are told how much.
type OutBuf struct {
	mu   sync.Mutex
	cond *sync.Cond
	data []byte
	base int64 // sequence number of data[0]
	max  int
	eof  bool
}

func newOutBuf(max int) *OutBuf {
	b := &OutBuf{max: max}
	b.cond = sync.NewCond(&b.mu)
	return b
}

func (b *OutBuf) Write(p []byte) (int, error) {
	b.mu.Lock()
	b.data = append(b.data, p...)
	if len(b.data) > b.max {
		cut := len(b.data) - b.max
		b.data = append([]byte(nil), b.data[cut:]...)
		b.base += int64(cut)
	}
	b.cond.Broadcast()
	b.mu.Unlock()
	return len(p), nil
}

func (b *OutBuf) close() { b.mu.Lock(); b.eof = true; b.cond.Broadcast(); b.mu.Unlock() }

// read returns data after seq `since`, waiting up to wait for new data.
func (b *OutBuf) read(since int64, wait time.Duration, limit int) (data []byte, next int64, dropped int64, eof bool) {
	deadline := time.Now().Add(wait)
	b.mu.Lock()
	defer b.mu.Unlock()
	for {
		end := b.base + int64(len(b.data))
		if since < end || b.eof || time.Now().After(deadline) {
			break
		}
		t := time.AfterFunc(time.Until(deadline), func() { b.mu.Lock(); b.cond.Broadcast(); b.mu.Unlock() })
		b.cond.Wait()
		t.Stop()
	}
	if since < b.base {
		dropped = b.base - since
		since = b.base
	}
	end := b.base + int64(len(b.data))
	if since > end {
		since = end
	}
	chunk := b.data[since-b.base:]
	if len(chunk) > limit {
		chunk = chunk[:limit]
	}
	return append([]byte(nil), chunk...), since + int64(len(chunk)), dropped, b.eof && since+int64(len(chunk)) >= end
}
