#!/system/bin/sh
# System Agent Runtime: started by Magisk / KernelSU / APatch late in boot (as root). Waits for the framework, then
# runs sard in its own SELinux domain the way init does in a system image, and restarts it if it exits.
MODDIR=${0%/*}

until [ "$(getprop sys.boot_completed)" = "1" ]; do sleep 2; done

# the runtime's system UI shows the "Agents working" notification
pm grant org.sar.system android.permission.POST_NOTIFICATIONS 2>/dev/null

# Decided once: does the root framework know sard's domain (it loaded sepolicy.rule)? If it does, sard always runs
# in it. Falling back each time sard exits would put a sard that merely crashed outside its domain, where apps
# cannot reach it. Without the domain (an old root framework) it runs in the service script's own.
if runcon u:r:sard:s0 /system/bin/sard version >/dev/null 2>&1; then IN_DOMAIN=1; else IN_DOMAIN=0; fi

(
  while true; do
    # sard.out only holds what sard prints before its own log opens: keep the last part
    if [ "$(stat -c %s /data/sar/sard.out 2>/dev/null || echo 0)" -gt 1048576 ]; then
      tail -c 262144 /data/sar/sard.out > /data/sar/sard.out.1 && mv /data/sar/sard.out.1 /data/sar/sard.out
    fi
    # root frameworks run this script with umask 0: the file is root's only
    touch /data/sar/sard.out && chmod 0600 /data/sar/sard.out
    if [ $IN_DOMAIN = 1 ]; then
      SARD_INSTALL=module runcon u:r:sard:s0 /system/bin/sard daemon >> /data/sar/sard.out 2>&1
    else
      SARD_INSTALL=module /system/bin/sard daemon >> /data/sar/sard.out 2>&1
    fi
    sleep 3
  done
) &
