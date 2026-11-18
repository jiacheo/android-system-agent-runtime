//go:build linux

package main

import "testing"

func TestUIUIDFrom(t *testing.T) {
	priv := "com.android.shell 2000 0 /data/user_de/0/com.android.shell platform:privapp:targetSdkVersion=34 3002,3003\n" +
		"org.sar.system 10234 0 /data/user/0/org.sar.system default:privapp:targetSdkVersion=34 3003\n"
	if got := uiUIDFrom(priv); got != 10234 {
		t.Errorf("privileged system app: got %d", got)
	}
	// an ordinary app cannot be trusted, whatever its name
	if got := uiUIDFrom("org.sar.system 10300 0 /data/user/0/org.sar.system default:targetSdkVersion=34 3003\n"); got != -1 {
		t.Errorf("non-privileged app trusted: %d", got)
	}
	if got := uiUIDFrom("org.example.other 10301 0 /data/x default:privapp:targetSdkVersion=34 none\n"); got != -1 {
		t.Errorf("missing app: %d", got)
	}
}
