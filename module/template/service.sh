#!/system/bin/sh
# System Agent Runtime: started by Magisk / KernelSU / APatch late in boot (as root). Waits for the framework, then
# runs sard in its own SELinux domain the way init does in a system image, and restarts it if it exits.
MODDIR=${0%/*}

until [ "$(getprop sys.boot_completed)" = "1" ]; do sleep 2; done

# the runtime's system UI shows the "Agents working" notification
pm grant org.sar.system android.permission.POST_NOTIFICATIONS 2>/dev/null

(
  while true; do
    SARD_INSTALL=module runcon u:r:sard:s0 /system/bin/sard daemon >> /data/sar/sard.out 2>&1 \
      || SARD_INSTALL=module /system/bin/sard daemon >> /data/sar/sard.out 2>&1   # if the domain is missing
    sleep 3
  done
) &
