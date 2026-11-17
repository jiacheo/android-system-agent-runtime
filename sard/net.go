//go:build linux

package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Network model. Every environment has its own network namespace (own loopback, own ports). If the app
// holds INTERNET, a veth pair 10.88.<idx>.1 (host) / .2 (environment) is NATed out through the current
// default network. Environments cannot reach each other (FORWARD drop between sar interfaces) or the phone's
// own local services (INPUT drop from sar interfaces). The owning app reaches services inside its own
// environment only through the contract (connect / expose), never through a shared loopback.

const sarNet = "10.88.0.0/16"

func ipt(args ...string) error {
	_, err := run(10*time.Second, append([]string{"/system/bin/iptables", "-w"}, args...)...)
	return err
}

func setupGlobalNet() error {
	os.WriteFile("/proc/sys/net/ipv4/ip_forward", []byte("1"), 0644)
	for _, c := range [][]string{{"-N", "sar_fwd"}, {"-N", "sar_in"}, {"-t", "nat", "-N", "sar_nat"}} {
		ipt(c...)
	}
	ipt("-F", "sar_fwd")
	ipt("-F", "sar_in")
	ipt("-t", "nat", "-F", "sar_nat")
	// environment <-> environment: never
	ipt("-A", "sar_fwd", "-s", sarNet, "-d", sarNet, "-j", "DROP")
	ipt("-A", "sar_fwd", "-o", "sarh+", "-m", "state", "--state", "ESTABLISHED,RELATED", "-j", "ACCEPT")
	ipt("-A", "sar_fwd", "-o", "sarh+", "-j", "DROP")
	ipt("-A", "sar_fwd", "-i", "sarh+", "-d", "127.0.0.0/8", "-j", "DROP")
	ipt("-A", "sar_fwd", "-i", "sarh+", "-j", "ACCEPT")
	// environment -> this phone's own addresses and services: never
	ipt("-A", "sar_in", "-i", "sarh+", "-j", "DROP")
	ipt("-t", "nat", "-A", "sar_nat", "-s", sarNet, "!", "-d", sarNet, "-j", "MASQUERADE")
	if ipt("-C", "FORWARD", "-j", "sar_fwd") != nil {
		ipt("-I", "FORWARD", "1", "-j", "sar_fwd")
	}
	if ipt("-C", "INPUT", "-j", "sar_in") != nil {
		ipt("-I", "INPUT", "1", "-j", "sar_in")
	}
	if ipt("-t", "nat", "-C", "POSTROUTING", "-j", "sar_nat") != nil {
		ipt("-t", "nat", "-I", "POSTROUTING", "1", "-j", "sar_nat")
	}
	// Android routes by policy rules; send replies to environments through main (connected routes) and their
	// outbound traffic through the default network's table.
	run(5*time.Second, "/system/bin/ip", "rule", "del", "pref", "17998")
	run(5*time.Second, "/system/bin/ip", "rule", "add", "pref", "17998", "to", sarNet, "lookup", "main")
	refreshWan()
	return nil
}

var wanMu sync.Mutex
var wanTable string

var defRe = regexp.MustCompile(`^default via \S+ dev (\S+) table (\S+)`)

// refreshWan points environment traffic at the current default network's routing table.
func refreshWan() {
	out, _ := run(5*time.Second, "/system/bin/ip", "route", "show", "table", "all")
	best, bestRank := "", 99
	for _, l := range strings.Split(out, "\n") {
		m := defRe.FindStringSubmatch(strings.TrimSpace(l))
		if m == nil {
			continue
		}
		dev, table := m[1], m[2]
		rank := 5
		switch {
		case strings.HasPrefix(dev, "wlan"):
			rank = 1
		case strings.HasPrefix(dev, "eth"):
			rank = 2
		case strings.HasPrefix(dev, "rmnet"), strings.HasPrefix(dev, "ccmni"):
			rank = 3
		case strings.HasPrefix(dev, "sarh"), dev == "lo", strings.HasPrefix(dev, "dummy"):
			continue
		}
		if rank < bestRank {
			best, bestRank = table, rank
		}
	}
	wanMu.Lock()
	defer wanMu.Unlock()
	if best == wanTable {
		return
	}
	run(5*time.Second, "/system/bin/ip", "rule", "del", "pref", "17999")
	if best != "" {
		run(5*time.Second, "/system/bin/ip", "rule", "add", "pref", "17999", "from", sarNet, "lookup", best)
		logf("environment traffic now uses routing table %s", best)
	}
	wanTable = best
}

func resolvConf() string {
	out, _ := run(10*time.Second, "/system/bin/dumpsys", "connectivity")
	var servers []string
	seen := map[string]bool{}
	re := regexp.MustCompile(`DnsAddresses: \[([^\]]*)\]`)
	for _, m := range re.FindAllStringSubmatch(out, -1) {
		for _, s := range strings.Split(m[1], ",") {
			s = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(s), "/"))
			if ip := net.ParseIP(s); ip != nil && ip.To4() != nil && !seen[s] {
				seen[s] = true
				servers = append(servers, s)
			}
		}
	}
	servers = append(servers, "8.8.8.8", "223.5.5.5")
	var b strings.Builder
	for i, s := range servers {
		if i >= 3 {
			break
		}
		fmt.Fprintf(&b, "nameserver %s\n", s)
	}
	b.WriteString("options timeout:3 attempts:3\n")
	return b.String()
}

// nsIP runs Android's ip(8) inside the environment's network namespace: the child is forked from an OS thread
// that has joined it.
func nsIP(pid int, args ...string) error {
	return inNetns(pid, func() error {
		_, err := run(10*time.Second, append([]string{"/system/bin/ip"}, args...)...)
		return err
	})
}

func envNetUp(a *Agent, pid int) error {
	if err := nsIP(pid, "link", "set", "lo", "up"); err != nil {
		return err
	}
	if !a.Net {
		return nil
	}
	h, p := fmt.Sprintf("sarh%d", a.Idx), fmt.Sprintf("sarp%d", a.Idx)
	run(5*time.Second, "/system/bin/ip", "link", "del", h)
	if _, err := run(5*time.Second, "/system/bin/ip", "link", "add", h, "type", "veth", "peer", "name", p); err != nil {
		return err
	}
	if _, err := run(5*time.Second, "/system/bin/ip", "link", "set", p, "netns", strconv.Itoa(pid)); err != nil {
		return err
	}
	run(5*time.Second, "/system/bin/ip", "addr", "add", fmt.Sprintf("10.88.%d.1/30", a.Idx), "dev", h)
	run(5*time.Second, "/system/bin/ip", "link", "set", h, "up")
	nsIP(pid, "link", "set", p, "name", "eth0")
	nsIP(pid, "addr", "add", fmt.Sprintf("10.88.%d.2/30", a.Idx), "dev", "eth0")
	nsIP(pid, "link", "set", "eth0", "up")
	return nsIP(pid, "route", "add", "default", "via", fmt.Sprintf("10.88.%d.1", a.Idx))
}

func envNetDown(a *Agent) {
	if a.Idx > 0 {
		run(5*time.Second, "/system/bin/ip", "link", "del", fmt.Sprintf("sarh%d", a.Idx))
	}
}

// inNetns runs fn on an OS thread that has joined the namespace of pid. The thread is discarded afterwards.
func inNetns(pid int, fn func() error) error {
	done := make(chan error, 1)
	go func() {
		runtime.LockOSThread() // never unlocked: the thread exits with the goroutine
		f, err := os.Open(fmt.Sprintf("/proc/%d/ns/net", pid))
		if err != nil {
			done <- err
			return
		}
		defer f.Close()
		const SYS_SETNS = 268 // arm64
		if _, _, e := syscall.RawSyscall(SYS_SETNS, f.Fd(), syscall.CLONE_NEWNET, 0); e != 0 {
			done <- e
			return
		}
		done <- fn()
	}()
	return <-done
}

func validPort(p int) bool { return p > 0 && p < 65536 }

// connect: the socket becomes a byte pipe to 127.0.0.1:<port> inside the caller's own environment.
func (e *Env) connect(c *Conn, req Req) error {
	if _, err := e.ensureUp(); err != nil {
		return err
	}
	port := int(req.num("port", 0))
	if !validPort(port) {
		return oe("bad-request", "port")
	}
	pid, err := e.anchorPid("agent")
	if err != nil {
		return err
	}
	var up net.Conn
	err = inNetns(pid, func() error {
		var err error
		up, err = net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), 5*time.Second)
		return err
	})
	if err != nil {
		return oe("failed", "connect %d: %v", port, err)
	}
	c.send(map[string]any{"id": req["id"], "ok": true, "connected": port})
	pipe(c, up)
	return errRaw
}

func pipe(c *Conn, up net.Conn) {
	done := make(chan struct{}, 2)
	go func() {
		io.Copy(up, c.r)
		if tc, ok := up.(*net.TCPConn); ok {
			tc.CloseWrite()
		}
		done <- struct{}{}
	}()
	go func() {
		c.c.SetWriteDeadline(time.Time{})
		io.Copy(c.c, up)
		c.c.CloseWrite()
		done <- struct{}{}
	}()
	<-done
	<-done
	up.Close()
}

type exposeRec struct {
	ln      net.Listener
	ctl     *Conn
	mu      sync.Mutex
	next    int
	pending map[int]net.Conn
}

// expose: listen on 127.0.0.1:<port> inside the environment; each incoming connection is announced on this
// control connection and the app claims it with `accept`. Used by the app to offer its own local service to its
// own Agent (for example an app's phone-control server), never to other environments.
func (e *Env) expose(c *Conn, req Req) error {
	if _, err := e.ensureUp(); err != nil {
		return err
	}
	port := int(req.num("port", 0))
	if !validPort(port) {
		return oe("bad-request", "port")
	}
	pid, err := e.anchorPid("agent")
	if err != nil {
		return err
	}
	e.mu.Lock()
	if e.exposes == nil {
		e.exposes = map[int]*exposeRec{}
	}
	if old := e.exposes[port]; old != nil {
		old.ln.Close()
		delete(e.exposes, port)
	}
	e.mu.Unlock()
	var ln net.Listener
	err = inNetns(pid, func() error {
		var err error
		ln, err = net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
		return err
	})
	if err != nil {
		return oe("failed", "listen %d: %v", port, err)
	}
	x := &exposeRec{ln: ln, ctl: c, pending: map[int]net.Conn{}}
	e.mu.Lock()
	e.exposes[port] = x
	e.mu.Unlock()
	c.send(map[string]any{"id": req["id"], "ok": true, "exposed": port})
	go func() {
		// the control connection closing ends the exposure
		io.Copy(io.Discard, c.r)
		ln.Close()
	}()
	for {
		in, err := ln.Accept()
		if err != nil {
			break
		}
		x.mu.Lock()
		x.next++
		id := x.next
		x.pending[id] = in
		x.mu.Unlock()
		go func() {
			time.Sleep(15 * time.Second)
			x.mu.Lock()
			if cn := x.pending[id]; cn != nil {
				cn.Close()
				delete(x.pending, id)
			}
			x.mu.Unlock()
		}()
		if c.send(map[string]any{"event": "incoming", "port": port, "conn": id}) != nil {
			break
		}
	}
	e.mu.Lock()
	if e.exposes[port] == x {
		delete(e.exposes, port)
	}
	e.mu.Unlock()
	return errRaw
}

func (e *Env) accept(c *Conn, req Req) error {
	port, id := int(req.num("port", 0)), int(req.num("conn", 0))
	e.mu.Lock()
	x := e.exposes[port]
	e.mu.Unlock()
	if x == nil {
		return oe("not-found", "port %d is not exposed", port)
	}
	x.mu.Lock()
	in := x.pending[id]
	delete(x.pending, id)
	x.mu.Unlock()
	if in == nil {
		return oe("not-found", "connection %d expired", id)
	}
	c.send(map[string]any{"id": req["id"], "ok": true, "accepted": id})
	pipe(c, in)
	return errRaw
}

func mustJSON(v any) string { b, _ := json.Marshal(v); return string(b) }
