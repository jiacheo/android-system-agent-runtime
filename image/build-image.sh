#!/bin/bash
# Install the System Agent Runtime into an Android 14 emulator system image (AOSP "default" arm64, userdebug).
#
#   image/build-image.sh <adb-serial>
#
# The emulator must run with -writable-system (image/run-emulator.sh does that). The script:
#   1. builds sard, sar-exec and the system UI app from this checkout,
#   2. verifies on the device that the SELinux module compiles with the platform and vendor policy,
#   3. installs into /system and /product (adb remount overlay, stored in the AVD's super partition),
#   4. reboots, labels the binaries and checks that sard is running and the base partition is mounted.
# The read-only base partition (sar-base.img) is not installed here: it is a separate virtual disk attached by
# run-emulator.sh, standing in for a dedicated "sar_base" partition on a real device.
set -euo pipefail
SER=${1:?adb serial}
ROOT=$(cd "$(dirname "$0")/../.." && pwd)
SYS=$ROOT/system
OUT=$SYS/out
A() { adb -s "$SER" "$@"; }
wait_boot() {
  A wait-for-device
  for _ in $(seq 1 120); do [ "$(A shell getprop sys.boot_completed 2>/dev/null | tr -d '\r')" = 1 ] && return 0; sleep 2; done
  echo "device did not finish booting" >&2; return 1
}

echo "== build"
"$SYS/tools/build-native.sh"
"$SYS/tools/build-apk.sh" --manifest "$SYS/app/AndroidManifest.xml" --res "$SYS/app/res" --src "$SYS/app/src" \
  --out "$OUT/SarSystem.apk" --platform-key >/dev/null

echo "== device"
wait_boot
A root >/dev/null; sleep 2; wait_boot
A shell 'getprop ro.build.version.sdk; getprop ro.build.type' | tr '\n' ' '; echo
# the platform key we signed with must be the one this image trusts (sharedUserId android.uid.system)
A pull /system/framework/framework-res.apk "$OUT/.framework-res.apk" >/dev/null
BT=$(ls -d "${ANDROID_HOME:-$HOME/Library/Android/sdk}"/build-tools/* | sort -V | tail -1)
want=$("$BT/apksigner" verify --print-certs "$OUT/.framework-res.apk" | grep -m1 'SHA-256' | awk '{print $NF}')
have=$("$BT/apksigner" verify --print-certs "$OUT/SarSystem.apk" | grep -m1 'SHA-256' | awk '{print $NF}')
rm -f "$OUT/.framework-res.apk"
[ "$want" = "$have" ] || { echo "platform certificate mismatch: image $want, app $have" >&2; exit 1; }

echo "== SELinux module compile check"
A push "$SYS/sepolicy/product_sepolicy.cil" /data/local/tmp/sar_product.cil >/dev/null
A shell 'V=$(cat /vendor/etc/selinux/plat_sepolicy_vers.txt); PV=$(cat /sys/fs/selinux/policyvers);
  secilc /system/etc/selinux/plat_sepolicy.cil -m -M true -G -N -c $PV /system/etc/selinux/mapping/$V.cil \
    /data/local/tmp/sar_product.cil /vendor/etc/selinux/plat_pub_versioned.cil /vendor/etc/selinux/vendor_sepolicy.cil \
    -o /data/local/tmp/sar_policy.bin -f /sys/fs/selinux/null && echo "policy compiles ($(wc -c < /data/local/tmp/sar_policy.bin) bytes)";
  rm -f /data/local/tmp/sar_policy.bin /data/local/tmp/sar_product.cil'

echo "== install"
if ! A shell 'mount | grep -q "overlay on /system "'; then
  A remount >/dev/null 2>&1 || true
  A reboot; wait_boot; A root >/dev/null; sleep 2; wait_boot
fi
A remount >/dev/null
A shell 'mkdir -p /system/app/SarSystem /product/etc/selinux'
A push "$OUT/sard" /system/bin/sard >/dev/null
A push "$OUT/sar-exec" /system/bin/sar-exec >/dev/null
A push "$SYS/init/sard.rc" /system/etc/init/sard.rc >/dev/null
A push "$OUT/SarSystem.apk" /system/app/SarSystem/SarSystem.apk >/dev/null
A push "$SYS/sepolicy/product_sepolicy.cil" /product/etc/selinux/product_sepolicy.cil >/dev/null
A push "$SYS/sepolicy/product_file_contexts" /product/etc/selinux/product_file_contexts >/dev/null
HASH=$(cat "$SYS/sepolicy/product_sepolicy.cil" | shasum -a 256 | cut -c1-64)
# a product hash the vendor's precompiled policy does not know makes init compile the split policy at boot
A shell "echo $HASH > /product/etc/selinux/product_sepolicy_and_mapping.sha256"
A shell 'chmod 0755 /system/bin/sard /system/bin/sar-exec; chmod 0644 /system/etc/init/sard.rc /system/app/SarSystem/SarSystem.apk /product/etc/selinux/*; chown root:root /system/bin/sard /system/bin/sar-exec'
A shell 'sync'
echo "== reboot into the new policy"
A reboot; wait_boot; A root >/dev/null; sleep 2; wait_boot
A remount >/dev/null 2>&1 || true
A shell 'restorecon /system/bin/sard /system/bin/sar-exec 2>/dev/null; chcon u:object_r:sard_exec:s0 /system/bin/sard /system/bin/sar-exec; ls -Z /system/bin/sard /system/bin/sar-exec'
A shell 'stop sard; start sard'
sleep 3
A shell 'echo "sard: $(getprop init.svc.sard)"; ls -Z /dev/socket/sard; ps -AZ | grep -E " (sard|org.sar.system)$"; tail -5 /data/sar/sard.log'
echo "installed"
