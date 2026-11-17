//go:build linux

package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"sort"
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
	// Android routes by policy rules; send replies to environments through main (connected routes). Outbound
	// traffic follows each environment's app (routeEnvs). Rules of earlier runtimes are removed first.
	run(5*time.Second, "/system/bin/ip", "rule", "del", "pref", "17998")
	run(5*time.Second, "/system/bin/ip", "rule", "add", "pref", "17998", "to", sarNet, "lookup", "main")
	out, _ := run(5*time.Second, "/system/bin/ip", "rule", "show")
	for _, l := range strings.Split(out, "\n") {
		pref, rest, ok := strings.Cut(strings.TrimSpace(l), ":")
		if p, err := strconv.Atoi(pref); ok && err == nil && p >= mirrorPrefBase && p <= 17999 && p != 17998 {
			run(5*time.Second, append([]string{"/system/bin/ip", "rule", "del", "pref", pref}, strings.Fields(rest)...)...)
		}
	}
	return nil
}

// ---- egress: an environment's traffic goes where its app's own traffic goes ----
//
// Android routes app traffic with policy rules keyed on the sending socket's UID (a VPN that covers the app, a
// per-app default network) and then on the device's default network. Forwarded packets from an environment carry no
// app UID, so those rules never match them. For each environment sard copies, in Android's own order, the rules that
// apply to unmarked traffic from the owning app's UID, keyed on the environment's subnet instead. Whatever network
// or VPN (full or split tunnel) the app uses, its Agent uses, and DNS comes from those same networks. The copy is
// refreshed when the system app reports a network change (sys.netchanged) and every 15 s as a fallback.
// persist.sar.net_mode=default follows only the device's default network (no per-app rules).

const mirrorPrefBase = 17900 // copies take 17900..17997, just before Android's own fallback rules

var routeMu sync.Mutex
var envDNS = map[int]string{} // environment index -> resolv.conf written

// appUID is the owning app's Linux UID in its Android user (the owner of its device-encrypted data directory).
func appUID(a *Agent) int {
	st, err := os.Stat(fmt.Sprintf("/data/user_de/%d/%s", a.User, a.Pkg))
	if err != nil {
		return -1
	}
	return int(st.Sys().(*syscall.Stat_t).Uid)
}

// appRouteActions lists, in priority order, the actions of the rules Android applies to an unmarked packet that a
// process of uid sends: "lookup <table>", "unreachable", "prohibit" or "blackhole". Rules for explicitly marked
// sockets, pinned output interfaces or other selectors are not the app's ordinary traffic and are skipped.
func appRouteActions(rules string, uid int, perApp bool) []string {
	type hit struct {
		pref   int
		action string
	}
	var hits []hit
	for _, l := range strings.Split(rules, "\n") {
		prefS, rest, ok := strings.Cut(strings.TrimSpace(l), ":")
		pref, err := strconv.Atoi(prefS)
		if !ok || err != nil {
			continue
		}
		f := strings.Fields(rest)
		kv, action, odd := map[string]string{}, "", false
		for i := 0; i < len(f); i++ {
			switch f[i] {
			case "from", "to", "iif", "oif", "fwmark", "uidrange":
				if i+1 < len(f) {
					kv[f[i]] = f[i+1]
					i++
				}
			case "lookup":
				if i+1 < len(f) {
					action = "lookup " + f[i+1]
					i++
				}
			case "unreachable", "prohibit", "blackhole":
				action = f[i]
			default:
				odd = true // not, ipproto, ports, suppress_*: not a plain per-UID routing rule
			}
		}
		if odd || action == "" || kv["from"] != "all" || kv["to"] != "" || kv["iif"] != "lo" || kv["oif"] != "" {
			continue
		}
		if m := kv["fwmark"]; m != "" {
			v, _, _ := strings.Cut(m, "/")
			if n, err := strconv.ParseUint(strings.TrimPrefix(v, "0x"), 16, 64); err != nil || n != 0 {
				continue // only sockets that chose a network explicitly carry a non-zero mark
			}
		}
		if r := kv["uidrange"]; r != "" {
			lo, hi, _ := strings.Cut(r, "-")
			l, e1 := strconv.Atoi(lo)
			h, e2 := strconv.Atoi(hi)
			if !perApp || e1 != nil || e2 != nil || uid < l || uid > h {
				continue
			}
		}
		hits = append(hits, hit{pref, action})
	}
	sort.SliceStable(hits, func(i, j int) bool { return hits[i].pref < hits[j].pref })
	out := make([]string, 0, len(hits))
	for _, h := range hits {
		out = append(out, h.action)
	}
	return out
}

// linkDNS maps interface names to their IPv4 DNS servers, as the framework sees them (asked through the system
// app: sard cannot read ConnectivityService itself, system_server may not write into sard's pipes). Empty when the
// system app is not attached.
func linkDNS() map[string][]string {
	m := map[string][]string{}
	if d == nil || d.sys == nil {
		return m
	}
	res, err := d.sys.call(map[string]any{"req": "dns"}, 5*time.Second)
	if err != nil {
		return m
	}
	links, _ := res["links"].(map[string]any)
	for iface, v := range links {
		list, _ := v.([]any)
		for _, x := range list {
			if s, ok := x.(string); ok {
				if ip := net.ParseIP(s); ip != nil && ip.To4() != nil {
					m[iface] = append(m[iface], s)
				}
			}
		}
	}
	return m
}

// envRuleSet lists the copied rules currently installed for a subnet ("<pref> <action...>"), from `ip rule show`.
// Read live each time: when a VPN restarts, Android gives its table a new number and a rule added by name keeps the
// old one ("lookup 1022"); comparing with the live list replaces it.
func envRuleSet(rules, subnet string) []string {
	var out []string
	for _, l := range strings.Split(rules, "\n") {
		pref, rest, ok := strings.Cut(strings.TrimSpace(l), ":")
		p, err := strconv.Atoi(pref)
		if !ok || err != nil || p < mirrorPrefBase || p > 17997 {
			continue
		}
		f := strings.Fields(rest)
		if len(f) >= 3 && f[0] == "from" && f[1] == subnet {
			out = append(out, pref+" "+strings.Join(f[2:], " "))
		}
	}
	return out
}

// resolvFor builds resolv.conf from the DNS servers of the networks in the environment's route, in route order
// (a VPN before the default network); any known server, then public resolvers, only when none of those has one.
func resolvFor(actions []string, dns map[string][]string) string {
	var servers []string
	seen := map[string]bool{}
	add := func(s string) {
		if !seen[s] {
			seen[s] = true
			servers = append(servers, s)
		}
	}
	for _, act := range actions {
		if t, ok := strings.CutPrefix(act, "lookup "); ok {
			for _, s := range dns[strings.TrimSuffix(t, "_local")] {
				add(s)
			}
		}
	}
	if len(servers) == 0 {
		for _, list := range dns {
			for _, s := range list {
				add(s)
			}
		}
	}
	if len(servers) == 0 {
		add("8.8.8.8")
		add("223.5.5.5")
	}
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

// resolvConf is the initial resolver before an environment's route is known.
func resolvConf() string { return resolvFor(nil, linkDNS()) }

func ipRule(verb, subnet, rule string) {
	p := strings.Fields(rule)
	run(5*time.Second, append([]string{"/system/bin/ip", "rule", verb, "pref", p[0], "from", subnet}, p[1:]...)...)
}

// routeEnvs brings every listed environment's route and resolver in line with its app.
func routeEnvs(as []*Agent) {
	if len(as) == 0 {
		return
	}
	rules, _ := run(5*time.Second, "/system/bin/ip", "rule", "show")
	dns := linkDNS()
	perApp := sysprop("persist.sar.net_mode", "app") != "default"
	routeMu.Lock()
	defer routeMu.Unlock()
	for _, a := range as {
		uid := appUID(a)
		if uid < 0 || a.Idx <= 0 {
			continue
		}
		actions := appRouteActions(rules, uid, perApp)
		if len(actions) > 97 {
			actions = actions[:97]
		}
		subnet := fmt.Sprintf("10.88.%d.0/30", a.Idx)
		var want []string
		for i, act := range actions {
			want = append(want, fmt.Sprintf("%d %s", mirrorPrefBase+i, act))
		}
		if have := envRuleSet(rules, subnet); strings.Join(want, "|") != strings.Join(have, "|") {
			for _, r := range have {
				ipRule("del", subnet, r)
			}
			for _, r := range want {
				ipRule("add", subnet, r)
			}
			logf("env %s routes like uid %d: %s", a.ID, uid, strings.Join(actions, ", "))
		}
		if rc := resolvFor(actions, dns); rc != envDNS[a.Idx] {
			// in place: the file is bind-mounted as the environment's /etc/resolv.conf
			if os.WriteFile(filepath.Join(runDir(a), "resolv.conf"), []byte(rc), 0644) == nil {
				envDNS[a.Idx] = rc
				logf("env %s resolvers: %s", a.ID, strings.Join(strings.Fields(strings.ReplaceAll(rc, "nameserver", "")), " "))
			}
		}
	}
}

// unrouteEnv removes an environment's copied rules.
func unrouteEnv(a *Agent) {
	routeMu.Lock()
	defer routeMu.Unlock()
	subnet := fmt.Sprintf("10.88.%d.0/30", a.Idx)
	rules, _ := run(5*time.Second, "/system/bin/ip", "rule", "show")
	for _, r := range envRuleSet(rules, subnet) {
		ipRule("del", subnet, r)
	}
	delete(envDNS, a.Idx)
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
	if err := nsIP(pid, "route", "add", "default", "via", fmt.Sprintf("10.88.%d.1", a.Idx)); err != nil {
		return err
	}
	routeEnvs([]*Agent{a})
	return nil
}

func envNetDown(a *Agent) {
	if a.Idx > 0 {
		unrouteEnv(a)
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
