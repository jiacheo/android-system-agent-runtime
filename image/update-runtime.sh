#!/bin/bash
# Developer loop: push freshly built sard / sar-exec / system UI app into an emulator that already has the runtime
# installed (build-image.sh), and restart them. Policy changes still need build-image.sh (they need a reboot).
#   image/update-runtime.sh <adb-serial> [--app]
set -euo pipefail
SER=${1:?adb serial}
SYS=$(cd "$(dirname "$0")/.." && pwd)
A() { adb -s "$SER" "$@"; }
"$SYS/tools/build-native.sh" >/dev/null
A root >/dev/null; sleep 1
A remount >/dev/null 2>&1 || true
A push "$SYS/out/sard" /system/bin/sard >/dev/null
A push "$SYS/out/sar-exec" /system/bin/sar-exec >/dev/null
A shell 'chcon u:object_r:sard_exec:s0 /system/bin/sard /system/bin/sar-exec'
if [ "${2:-}" = --app ]; then
  "$SYS/tools/build-apk.sh" --manifest "$SYS/app/AndroidManifest.xml" --res "$SYS/app/res" --src "$SYS/app/src" \
    --out "$SYS/out/SarSystem.apk" --platform-key >/dev/null
  A push "$SYS/out/SarSystem.apk" /system/app/SarSystem/SarSystem.apk >/dev/null
  A shell 'stop; start'   # restarts the framework, which restarts the persistent system UI app
  A wait-for-device
  until [ "$(A shell getprop sys.boot_completed | tr -d '\r')" = 1 ]; do sleep 2; done
fi
A shell 'stop sard; start sard'
sleep 2
A shell 'echo "sard: $(getprop init.svc.sard)"; tail -3 /data/sar/sard.log'
