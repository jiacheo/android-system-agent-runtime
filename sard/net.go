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
// environment only through the contract (connect / expose), never through a shared loopback. Nothing on the phone
// sends into an environment either (OUTPUT drop to sar interfaces, except the ICMP errors a router owes its
// clients). Environments are IPv4 only: IPv6 is off on both ends of every pair and dropped on sar interfaces, so
// the link-local addresses the kernel would otherwise give them open no second path around these rules.

const sarNet = "10.88.0.0/16"

func ipt(args ...string) error {
	_, err := run(10*time.Second, append([]string{"/system/bin/iptables", "-w"}, args...)...)
	return err
}

func ip6t(args ...string) error {
	_, err := run(10*time.Second, append([]string{"/system/bin/ip6tables", "-w"}, args...)...)
	return err
}

// netGuards are the jumps from the built-in chains into sard's own. keepNetGuards puts back any that something else
// on the device removed (netd rebuilding its rules when tethering or a firewall mode changes), and forwarding with
// them; housekeeping calls it, so isolation does not depend on nobody touching the tables after boot.
var netGuards = []struct {
	v6    bool
	table string
	chain string
	jump  string
}{
	{false, "filter", "FORWARD", "sar_fwd"}, {false, "filter", "INPUT", "sar_in"}, {false, "filter", "OUTPUT", "sar_out"},
	{false, "nat", "POSTROUTING", "sar_nat"},
	{true, "filter", "FORWARD", "sar6"}, {true, "filter", "INPUT", "sar6"}, {true, "filter", "OUTPUT", "sar6"},
}

func keepNetGuards() {
	if b, _ := os.ReadFile("/proc/sys/net/ipv4/ip_forward"); strings.TrimSpace(string(b)) != "1" {
		os.WriteFile("/proc/sys/net/ipv4/ip_forward", []byte("1"), 0644)
	}
	// sard's own chains still hold their rules (a firewall tool that flushed everything leaves the jumps and
	// empties the chains): the last rule of each is the test
	if ipt("-C", "sar_fwd", "-i", "sarh+", "-j", "ACCEPT") != nil || ipt("-C", "sar_in", "-i", "sarh+", "-j", "DROP") != nil ||
		ipt("-C", "sar_out", "-o", "sarh+", "-j", "DROP") != nil || ip6t("-C", "sar6", "-o", "sarh+", "-j", "DROP") != nil ||
		ipt("-t", "nat", "-C", "sar_nat", "-s", sarNet, "!", "-d", sarNet, "-j", "MASQUERADE") != nil {
		logf("network guards: sard's chains were changed; writing them again")
		fillNetChains()
	}
	// The jump from each built-in chain is its first rule. A rule something else put in front of it (an ACCEPT in
	// INPUT or FORWARD) would be read first, so a jump found anywhere else is moved back to the top.
	for _, g := range netGuards {
		bin, f := "/system/bin/iptables", ipt
		if g.v6 {
			bin, f = "/system/bin/ip6tables", ip6t
		}
		out, err := run(10*time.Second, bin, "-w", "-t", g.table, "-S", g.chain)
		if err != nil {
			continue
		}
		at := guardPositions(out, g.chain, g.jump)
		if len(at) == 1 && at[0] == 1 {
			continue
		}
		// first put the jump on top, then remove the copies below it (from the bottom, so the numbers hold):
		// the chain is never without it
		shift := 0
		if len(at) == 0 || at[0] != 1 {
			if err := f("-t", g.table, "-I", g.chain, "1", "-j", g.jump); err != nil {
				logf("network guard %s -> %s: %v", g.chain, g.jump, err)
				continue
			}
			shift = 1
			logf("network guard %s -> %s put back at the top", g.chain, g.jump)
		}
		for i := len(at) - 1; i >= 0; i-- {
			if n := at[i] + shift; n > 1 {
				f("-t", g.table, "-D", g.chain, strconv.Itoa(n))
			}
		}
	}
}

// guardPositions gives the rule numbers (1 is the first rule) at which chain jumps to jump, from `iptables -S`.
func guardPositions(listing, chain, jump string) []int {
	var at []int
	n := 0
	for _, l := range strings.Split(listing, "\n") {
		l = strings.TrimSpace(l)
		if !strings.HasPrefix(l, "-A "+chain+" ") {
			continue
		}
		n++
		if l == "-A "+chain+" -j "+jump {
			at = append(at, n)
		}
	}
	return at
}

func setupGlobalNet() error {
	os.WriteFile("/proc/sys/net/ipv4/ip_forward", []byte("1"), 0644)
	fillNetChains()
	keepNetGuards()
	return setupGlobalRoutes()
}

// fillNetChains (re)writes sard's own chains.
func fillNetChains() {
	for _, c := range [][]string{{"-N", "sar_fwd"}, {"-N", "sar_in"}, {"-N", "sar_out"}, {"-t", "nat", "-N", "sar_nat"}} {
		ipt(c...)
	}
	ipt("-F", "sar_fwd")
	ipt("-F", "sar_in")
	ipt("-F", "sar_out")
	ipt("-t", "nat", "-F", "sar_nat")
	// this phone -> an environment: never. Apps reach their own environment through the contract, which enters its
	// network namespace; a packet routed to 10.88.x.2 would come from any app on the phone. The phone still owes
	// environments the ICMP errors of the router it is for them (path MTU, unreachable).
	ipt("-A", "sar_out", "-o", "sarh+", "-p", "icmp", "--icmp-type", "destination-unreachable", "-j", "ACCEPT")
	ipt("-A", "sar_out", "-o", "sarh+", "-p", "icmp", "--icmp-type", "time-exceeded", "-j", "ACCEPT")
	ipt("-A", "sar_out", "-o", "sarh+", "-j", "DROP")
	// IPv6 on environment interfaces: none, in any direction
	ip6t("-N", "sar6")
	ip6t("-F", "sar6")
	ip6t("-A", "sar6", "-i", "sarh+", "-j", "DROP")
	ip6t("-A", "sar6", "-o", "sarh+", "-j", "DROP")
	// environment <-> environment: never
	ipt("-A", "sar_fwd", "-s", sarNet, "-d", sarNet, "-j", "DROP")
	ipt("-A", "sar_fwd", "-o", "sarh+", "-m", "state", "--state", "ESTABLISHED,RELATED", "-j", "ACCEPT")
	ipt("-A", "sar_fwd", "-o", "sarh+", "-j", "DROP")
	ipt("-A", "sar_fwd", "-i", "sarh+", "-d", "127.0.0.0/8", "-j", "DROP")
	ipt("-A", "sar_fwd", "-i", "sarh+", "-j", "ACCEPT")
	// environment -> this phone's own addresses and services: never
	ipt("-A", "sar_in", "-i", "sarh+", "-j", "DROP")
	ipt("-t", "nat", "-A", "sar_nat", "-s", sarNet, "!", "-d", sarNet, "-j", "MASQUERADE")
}

func setupGlobalRoutes() error {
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
			// New rules go in before old ones come out, and a rule that stays is not touched: there is no
			// moment in which the environment has no rules and falls through to the default network (past a
			// VPN its app must use, or a "prohibit" that blocks the app).
			keep := map[string]int{}
			for _, r := range have {
				keep[r]++
			}
			var add []string
			for _, r := range want {
				if keep[r] > 0 {
					keep[r]--
				} else {
					add = append(add, r)
				}
			}
			for _, r := range add {
				ipRule("add", subnet, r)
			}
			for r, n := range keep {
				for ; n > 0; n-- {
					ipRule("del", subnet, r)
				}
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
	// No IPv6 on the pair. On the phone's end before it comes up; in the environment through the namespace's default
	// (set before the interface arrives: an interface takes it when it is registered there) and again on eth0. The
	// environment's loopback keeps ::1. The Agent cannot turn it back on: these files are root's.
	if err := os.WriteFile("/proc/sys/net/ipv6/conf/"+h+"/disable_ipv6", []byte("1"), 0644); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("disable IPv6 on %s: %v", h, err)
	}
	if err := inNetns(pid, func() error {
		err := os.WriteFile("/proc/sys/net/ipv6/conf/default/disable_ipv6", []byte("1"), 0644)
		if os.IsNotExist(err) {
			return nil // a kernel without IPv6
		}
		return err
	}); err != nil {
		return fmt.Errorf("disable IPv6 in the environment: %v", err)
	}
	if _, err := run(5*time.Second, "/system/bin/ip", "link", "set", p, "netns", strconv.Itoa(pid)); err != nil {
		return err
	}
	run(5*time.Second, "/system/bin/ip", "addr", "add", fmt.Sprintf("10.88.%d.1/30", a.Idx), "dev", h)
	run(5*time.Second, "/system/bin/ip", "link", "set", h, "up")
	nsIP(pid, "link", "set", p, "name", "eth0")
	inNetns(pid, func() error {
		return os.WriteFile("/proc/sys/net/ipv6/conf/eth0/disable_ipv6", []byte("1"), 0644)
	})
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
		if _, _, e := syscall.RawSyscall(syscall.SYS_SETNS, f.Fd(), syscall.CLONE_NEWNET, 0); e != 0 {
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
	// The app offers this port to its Agent. The browser shares the environment's loopback, and a web page it
	// opens could otherwise talk to the app's service too (a form post, a WebSocket, DNS rebinding): connections
	// from the graphical session's user to this port are refused, unless the app says the browser may use it.
	guard := !req.boolean("browser")
	if guard {
		if err := exposeGuard(pid, "-I", port, e.a.guiUID()); err != nil {
			ln.Close()
			return oe("failed", "protect port %d: %v", port, err)
		}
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
	if guard {
		exposeGuard(pid, "-D", port, e.a.guiUID())
	}
	return errRaw
}

// exposeGuard adds (-I) or removes (-D), inside the environment's network namespace, the rule that refuses loopback
// connections to port from the graphical session's user.
func exposeGuard(pid int, verb string, port, guiUID int) error {
	return inNetns(pid, func() error {
		return ipt(verb, "OUTPUT", "-o", "lo", "-p", "tcp", "--dport", strconv.Itoa(port),
			"-m", "owner", "--uid-owner", strconv.Itoa(guiUID), "-j", "REJECT", "--reject-with", "tcp-reset")
	})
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
