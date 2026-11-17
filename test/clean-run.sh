#!/bin/bash
# From a factory-fresh device to a full PRD acceptance run, on the System Agent Runtime system image:
# new AVD on system-images/android-$SAR_API/<IMAGE_TAG> (SAR_API defaults to 34) (make-system-image.py), first boot, factory reset (the runtime must
# survive: it is part of the system), then every acceptance scenario.
#   test/clean-run.sh AVD_NAME PORT [IMAGE_TAG]
# PORT is the emulator console port: use an even port from 5554 to 5584, the range adb watches for emulators.
set -uo pipefail
NAME=${1:?avd name}
PORT=${2:-5582}
TAG=${3:-sar-v11}
SER=emulator-$PORT
SYS=$(cd "$(dirname "$0")/.." && pwd)
LOG=$SYS/test/out/clean-run-$NAME.log
mkdir -p "$SYS/test/out"
exec > >(tee "$LOG") 2>&1
step() { echo; echo "=== $(date +%T) $*"; }
wait_boot() {
  local end=$((SECONDS + 600))
  until [ "$(adb -s "$SER" shell getprop sys.boot_completed 2>/dev/null | tr -d '\r')" = 1 ]; do
    [ $SECONDS -lt $end ] || { echo "device $SER did not boot within 600 s"; exit 3; }
    sleep 3
  done
}
# Stop this AVD's emulator and wait until its process is gone: a relaunch while the old one is still exiting fails
# ("multiple emulators with the same AVD").
stop_emulator() {
  adb -s "$SER" emu kill >/dev/null 2>&1
  local end=$((SECONDS + 90)) pid
  while pid=$(pgrep -f -- "-avd $NAME -port $PORT( |$)"); do
    if [ $SECONDS -ge $end ]; then echo "emulator $pid did not exit; stopping it"; kill -9 $pid; sleep 2; break; fi
    sleep 2
  done
}
check_runtime() {
  adb -s "$SER" root >/dev/null; sleep 3
  adb -s "$SER" shell 'echo "sard=$(getprop init.svc.sard) selinux=$(getenforce) overlays=$(mount | grep -c " overlay on /system")"; ls -Z /system/bin/sard /dev/socket/sard; ps -AZ | grep -E " (sard|org.sar.system)$"'
}

step "create AVD $NAME on $TAG"
"$SYS/image/create-avd.sh" "$NAME" "$TAG" || exit 1
step "first boot (factory state)"
"$SYS/image/run-emulator.sh" --avd "$NAME" --port "$PORT" > "$SYS/test/out/emu-$NAME.log" 2>&1 &
wait_boot
check_runtime
step "factory reset: wipe user data"
stop_emulator
"$SYS/image/run-emulator.sh" --avd "$NAME" --port "$PORT" --wipe-data > "$SYS/test/out/emu-$NAME.log" 2>&1 &
wait_boot
check_runtime
step "acceptance suite"
"$SYS/test/build-probes.sh" >/dev/null
cd "$SYS/test" && SAR_SERIAL=$SER SAR_AVD=$NAME SAR_PORT=$PORT python3 acceptance.py
RC=$?
step "done rc=$RC"
exit $RC
