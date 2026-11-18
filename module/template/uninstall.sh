#!/system/bin/sh
# System Agent Runtime: run by the root framework when the module is removed. Stops the runtime. Agent workspaces
# and the base image stay in /data/sar (and /data/misc_ce/<user>/sar) so that reinstalling keeps them; the install
# guide says how to delete them for good.
pkill -f "/system/bin/sard daemon" 2>/dev/null
exit 0
