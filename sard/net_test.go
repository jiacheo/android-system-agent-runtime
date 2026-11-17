//go:build linux

package main

import (
	"reflect"
	"strings"
	"testing"
)

// Rules captured on the Android 15 emulator with a split-tunnel test VPN (routes 203.0.113.0/24) that allows only
// the app with UID 10153 (probe-vpn).
const vpnRules = `0:	from all lookup local
10000:	from all fwmark 0xc0000/0xd0000 lookup legacy_system
11000:	from all iif lo oif dummy0 uidrange 0-0 lookup dummy0
11000:	from all iif lo oif eth0 uidrange 0-0 lookup eth0
11000:	from all iif lo oif wlan0 uidrange 0-0 lookup wlan0
12000:	from all iif tun0 lookup local_network
13000:	from all fwmark 0x0/0x20000 iif lo uidrange 10153-10153 lookup tun0
13000:	from all fwmark 0x0/0x20000 iif lo uidrange 20153-20153 lookup tun0
13000:	from all fwmark 0xc0066/0xcffff lookup tun0
16000:	from all fwmark 0x10063/0x1ffff iif lo lookup local_network
16000:	from all fwmark 0x10064/0x1ffff iif lo lookup eth0
16000:	from all fwmark 0x10065/0x1ffff iif lo lookup wlan0
16000:	from all fwmark 0x10066/0x1ffff iif lo uidrange 10153-10153 lookup tun0
16000:	from all fwmark 0x10066/0x1ffff iif lo uidrange 20153-20153 lookup tun0
16000:	from all fwmark 0x10066/0x1ffff iif lo uidrange 0-0 lookup tun0
17000:	from all iif lo oif dummy0 lookup dummy0
17000:	from all iif lo oif eth0 lookup eth0
17000:	from all iif lo oif wlan0 lookup wlan0
17000:	from all iif lo oif tun0 uidrange 10153-10153 lookup tun0
17000:	from all iif lo oif tun0 uidrange 20153-20153 lookup tun0
17900:	from 10.88.4.0/30 lookup wlan0
17998:	from all to 10.88.0.0/16 lookup main
18000:	from all fwmark 0x0/0x10000 lookup legacy_system
19000:	from all fwmark 0x0/0x10000 lookup legacy_network
20000:	from all fwmark 0x0/0x10000 lookup local_network
23000:	from all fwmark 0x64/0x1ffff iif lo lookup eth0
23000:	from all fwmark 0x65/0x1ffff iif lo lookup wlan0
26000:	from all fwmark 0x0/0x10000 iif lo lookup wlan0_local
28000:	from all fwmark 0x66/0xffff lookup wlan0
31000:	from all fwmark 0x0/0xffff iif lo lookup wlan0
32000:	from all unreachable
`

func TestAppRouteActions(t *testing.T) {
	cases := []struct {
		uid    int
		perApp bool
		want   []string
	}{
		{10153, true, []string{"lookup tun0", "lookup wlan0_local", "lookup wlan0"}}, // the VPN's app: VPN first
		{10151, true, []string{"lookup wlan0_local", "lookup wlan0"}},               // another app: default network
		{10153, false, []string{"lookup wlan0_local", "lookup wlan0"}},              // net_mode=default
	}
	for _, c := range cases {
		if got := appRouteActions(vpnRules, c.uid, c.perApp); !reflect.DeepEqual(got, c.want) {
			t.Errorf("uid %d perApp %v: got %v, want %v", c.uid, c.perApp, got, c.want)
		}
	}
	lockdown := vpnRules + "12500:	from all fwmark 0x0/0x20000 iif lo uidrange 10151-10151 prohibit\n"
	if got := appRouteActions(lockdown, 10151, true); len(got) == 0 || got[0] != "prohibit" {
		t.Errorf("a prohibit rule for the app must be copied first, got %v", got)
	}
}

func TestEnvRuleSet(t *testing.T) {
	// a VPN restarted: the rule added as "lookup tun0" now shows the old table number
	live := vpnRules + "17900:	from 10.88.2.0/30 lookup 1022 \n17901:	from 10.88.2.0/30 lookup wlan0_local \n"
	got := envRuleSet(live, "10.88.2.0/30")
	want := []string{"17900 lookup 1022", "17901 lookup wlan0_local"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
	if other := envRuleSet(live, "10.88.4.0/30"); !reflect.DeepEqual(other, []string{"17900 lookup wlan0"}) {
		t.Errorf("other subnet: %v", other)
	}
}

func TestResolvFor(t *testing.T) {
	dns := map[string][]string{"wlan0": {"10.0.2.3"}, "tun0": {"198.18.0.53"}}
	vpn := resolvFor([]string{"lookup tun0", "lookup wlan0_local", "lookup wlan0"}, dns)
	if !strings.HasPrefix(vpn, "nameserver 198.18.0.53\nnameserver 10.0.2.3\n") {
		t.Errorf("VPN DNS must come first:\n%s", vpn)
	}
	direct := resolvFor([]string{"lookup wlan0_local", "lookup wlan0"}, dns)
	if !strings.HasPrefix(direct, "nameserver 10.0.2.3\n") || strings.Contains(direct, "198.18.0.53") {
		t.Errorf("an app outside the VPN must not get its DNS:\n%s", direct)
	}
}
