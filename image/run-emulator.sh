#!/bin/bash
# Boot the System Agent Runtime emulator.
#
#   image/run-emulator.sh [--avd NAME] [--port 5580] [--window] [--wipe-data] [--writable] [--base PATH/sar-base.img] [--no-base]
#
# Attaches sar-base.img (the read-only Linux userland, browser and fonts) as an extra virtio disk; sard finds it
# by its ext4 label "sarbase". The runtime itself is part of the system image (make-system-image.py).
# --writable: developer mode (adb remount overlay) for build-image.sh / update-runtime.sh on a stock or custom image.
# --wipe-data gives a factory-fresh user data partition with the same system: the A-NEW starting point.
set -euo pipefail
AVD=SAR_API34 PORT=5580 WINDOW=0 WIPE=0 WRITABLE=0 NOBASE=0
BASE=${SAR_BASE_IMG:-$HOME/Library/Android/sar-images/sar-base.img}
EMU=${SAR_EMULATOR:-$HOME/Library/Android/sar-emulator/emulator/emulator}
while [ $# -gt 0 ]; do
  case $1 in
    --avd) AVD=$2; shift 2;;
    --port) PORT=$2; shift 2;;
    --window) WINDOW=1; shift;;
    --wipe-data) WIPE=1; shift;;
    --writable) WRITABLE=1; shift;;
    --base) BASE=$2; shift 2;;
    --no-base) NOBASE=1; shift;;   # root-module test: the base image is a file in /data/sar instead
    *) echo "unknown argument $1" >&2; exit 2;;
  esac
done
[ $NOBASE = 1 ] || [ -f "$BASE" ] || { echo "missing $BASE (build it with base/build-base.sh)" >&2; exit 1; }
export ANDROID_SDK_ROOT=${ANDROID_SDK_ROOT:-$HOME/Library/Android/sdk} ANDROID_HOME=${ANDROID_HOME:-$HOME/Library/Android/sdk}
ARGS=(-avd "$AVD" -port "$PORT" -no-snapshot -no-boot-anim -gpu swiftshader_indirect -no-audio)
[ $WRITABLE = 1 ] && ARGS+=(-writable-system)
[ $WINDOW = 1 ] || ARGS+=(-no-window)
[ $WIPE = 1 ] && ARGS+=(-wipe-data)
# The base partition rides on the emulator's legacy "cache" disk (Android 14 does not mount /cache on this
# image), so it appears as its own virtio block device; sard finds it by the ext4 label "sarbase". Extra
# -qemu -drive disks are not accepted by the emulator's QEMU.
[ $NOBASE = 1 ] && exec "$EMU" "${ARGS[@]}"
exec "$EMU" "${ARGS[@]}" -cache "$BASE"
