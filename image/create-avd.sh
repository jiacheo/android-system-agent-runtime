#!/bin/bash
# Create an Android 14 AOSP ("default", arm64, userdebug) AVD to install the System Agent Runtime into.
#   image/create-avd.sh [NAME] [IMAGE_TAG]
#     NAME       default SAR_API34
#     IMAGE_TAG  system-images/android-34/<IMAGE_TAG>/arm64-v8a: the image from make-system-image.py
#                (default sar-v11), or "default" for the stock AOSP image (Google's sys-img2 repository,
#                arm64-v8a-34_r04.zip, sha1 d9f2011131919abe952814e041f16f317242c3fa; Android 15: arm64-v8a-35_r02.zip,
#                sha1 2026a06409db630b56711afdbffb457c1dbaed49)
#   SAR_API      Android API level of the image (default 34; 35 for Android 15)
# Runs with emulator 37.x (run-emulator.sh).
set -euo pipefail
NAME=${1:-SAR_API34}
TAG=${2:-sar-v11}
API=${SAR_API:-34}
SDK=${ANDROID_HOME:-$HOME/Library/Android/sdk}
IMG=$SDK/system-images/android-$API/$TAG/arm64-v8a
[ -f "$IMG/system.img" ] || { echo "missing $IMG" >&2; exit 1; }
AVD=$HOME/.android/avd/$NAME.avd
[ -e "$AVD" ] && { echo "$AVD already exists; pick another name" >&2; exit 1; }
mkdir -p "$AVD"
cat > "$HOME/.android/avd/$NAME.ini" <<EOF
avd.ini.encoding=UTF-8
path=$AVD
path.rel=avd/$NAME.avd
target=android-$API
EOF
cat > "$AVD/config.ini" <<EOF
AvdId=$NAME
avd.ini.displayname=$NAME
abi.type=arm64-v8a
hw.cpu.arch=arm64
hw.cpu.ncore=4
hw.ramSize=6144
disk.dataPartition.size=16G
hw.lcd.width=1080
hw.lcd.height=2340
hw.lcd.density=440
hw.gpu.enabled=yes
hw.gpu.mode=auto
hw.keyboard=yes
hw.battery=yes
hw.mainKeys=no
image.sysdir.1=system-images/android-$API/$TAG/arm64-v8a/
tag.id=$TAG
tag.display=$TAG
PlayStore.enabled=false
fastboot.forceColdBoot=yes
EOF
echo "$AVD"
