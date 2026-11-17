#!/bin/bash
# Build the acceptance-test apps into out:
#   probe-a, probe-b   compatible Agent apps (two different apps, same test key)
#   probe-a-rekeyed    probe-a's package signed with a different key (signing-identity change, A-UNIN)
#   probe-plain        an ordinary app that does not declare the runtime contract (A-COMPAT)
#   probe-vpn          a test VPN (A-VPN)
set -euo pipefail
SYS=$(cd "$(dirname "$0")/.." && pwd)
B=$SYS/tools/build-apk.sh
M=$SYS/probe/AndroidManifest.xml
SRC=(--src "$SYS/probe/src" --src "$SYS/sdk/java")
"$B" --manifest "$M" "${SRC[@]}" --out "$SYS/out/probe-a.apk" --debug-key --package org.sar.probe.a --label "Probe A" >/dev/null
"$B" --manifest "$M" "${SRC[@]}" --out "$SYS/out/probe-b.apk" --debug-key --package org.sar.probe.b --label "Probe B" >/dev/null
"$B" --manifest "$M" "${SRC[@]}" --out "$SYS/out/probe-a-rekeyed.apk" --test-key other --package org.sar.probe.a --label "Probe A" >/dev/null
PLAIN=$(mktemp -d)/AndroidManifest.xml
grep -v 'org.sar.permission.USE_AGENT_RUNTIME' "$M" > "$PLAIN"
"$B" --manifest "$PLAIN" "${SRC[@]}" --out "$SYS/out/probe-plain.apk" --debug-key --package org.sar.probe.plain --label "Plain App" >/dev/null
# a real Android VPN for A-VPN (routes, allowed apps and DNS under test control)
"$B" --manifest "$SYS/probe-vpn/AndroidManifest.xml" --src "$SYS/probe-vpn/src" --out "$SYS/out/probe-vpn.apk" --debug-key >/dev/null
ls -1 "$SYS"/out/probe-*.apk
