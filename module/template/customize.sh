# System Agent Runtime: install-time checks (sourced by Magisk / KernelSU / APatch while installing the module).
# Refuses on a device that cannot run the runtime, rather than installing something that half works.

SKIPUNZIP=0

fail() { ui_print "! $1"; abort "! System Agent Runtime was not installed."; }

ui_print "- System Agent Runtime $(grep_prop version "$MODPATH/module.prop")"

api=$(getprop ro.build.version.sdk)
[ "${api%%.*}" -ge 34 ] 2>/dev/null || fail "Android 14 (API 34) or later is required; this device is API $api."
abi=$(getprop ro.product.cpu.abi)
[ "$abi" = "arm64-v8a" ] || fail "an arm64 device is required; this one is $abi."

# kernel: namespaces, veth, loop devices, NAT, memory cgroups, cgroup v2 freezer and cgroup.kill (5.14+)
kmaj=$(uname -r | cut -d. -f1); kmin=$(uname -r | cut -d. -f2)
[ "$kmaj" -gt 5 ] || { [ "$kmaj" -eq 5 ] && [ "$kmin" -ge 14 ]; } || fail "kernel 5.14 or later is required (cgroup.kill); this one is $(uname -r)."
if [ -r /proc/config.gz ]; then
  missing=""
  for o in NET_NS UTS_NS VETH BLK_DEV_LOOP MEMCG IP_NF_NAT NETFILTER_XT_TARGET_MASQUERADE; do
    zcat /proc/config.gz | grep -q "^CONFIG_$o=y" || missing="$missing $o"
  done
  [ -z "$missing" ] || fail "the kernel lacks:$missing"
  zcat /proc/config.gz | grep -q "^CONFIG_PID_NS=y" || ui_print "- note: no PID namespaces in this kernel; isolation uses separate users, as on GKI"
else
  ui_print "- note: /proc/config.gz is not readable; kernel features are checked at first start instead"
fi
[ -e /sys/fs/cgroup/cgroup.controllers ] || fail "cgroup v2 is not mounted at /sys/fs/cgroup."

# the base userland (Debian, Node.js, Chromium; about 2 GB): pushed beforehand, see the install guide
mkdir -p /data/sar
if [ ! -f /data/sar/sar-base.img ] && [ -f /data/local/tmp/sar-base.img ]; then
  ui_print "- moving the base image into /data/sar"
  mv /data/local/tmp/sar-base.img /data/sar/sar-base.img || fail "could not move /data/local/tmp/sar-base.img"
fi
# The base holds programs every Agent runs and the browser's set-user-ID sandbox helper. It arrives owned by adb's
# shell user (pushed to /data/local/tmp); from here on only root may touch it.
if [ -f /data/sar/sar-base.img ] && [ ! -L /data/sar/sar-base.img ]; then
  chown 0:0 /data/sar/sar-base.img && chmod 0600 /data/sar/sar-base.img || fail "could not protect /data/sar/sar-base.img"
fi
chown 0:0 /data/sar && chmod 0711 /data/sar
if [ -f /data/sar/sar-base.img ]; then
  ui_print "- base image: /data/sar/sar-base.img ($(($(stat -c %s /data/sar/sar-base.img) / 1048576)) MB)"
else
  ui_print "! no base image yet: push sar-base.img to /data/local/tmp/ and install again, or to /data/sar/ before"
  ui_print "! rebooting. Without it the runtime starts but reports that Agents cannot run."
fi
free=$(df -k /data | awk 'NR==2 {print $4}')
[ "${free:-0}" -ge 3145728 ] || ui_print "! less than 3 GB free on /data: Agent workspaces need room (8 GB each by default, used as needed)"

set_perm_recursive "$MODPATH" 0 0 0755 0644
set_perm "$MODPATH/system/bin/sard" 0 2000 0755
set_perm "$MODPATH/system/bin/sar-exec" 0 2000 0755
set_perm "$MODPATH/service.sh" 0 0 0755
set_perm "$MODPATH/uninstall.sh" 0 0 0755
ui_print "- installed; reboot to start the runtime"
