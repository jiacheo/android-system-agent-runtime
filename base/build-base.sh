#!/bin/bash
# Build the read-only System Agent Runtime base partition (sar-base.img) on a rooted arm64 build emulator.
#
#   base/build-base.sh <adb-serial> <debian-rootfs.tar.xz> <node-linux-arm64.tar.xz> <out-dir>
#
# The base is the shared, read-only lower layer of every Agent environment: Debian 13 userland, Bash, Node 22,
# the graphical session (Xvfb, xdotool, ImageMagick) and a maintained desktop-class browser (Debian chromium, with
# its setuid sandbox kept) plus Chinese and English fonts. Nothing here is per-Agent and nothing is downloaded on
# the device at first use: the image ships with the system (PRD FR-UX-02, FR-GUI-01).
# It runs on the emulator because macOS cannot keep Linux ownership, setuid bits and device nodes.
set -euo pipefail
SER=$1; ROOTFS=$2; NODE=$3; OUT=$4
HERE=$(cd "$(dirname "$0")" && pwd)
A() { adb -s "$SER" "$@"; }
mkdir -p "$OUT"
A root >/dev/null; sleep 2
W=/data/local/tmp/sarbuild
if [ "${RESUME:-0}" = 1 ] && A shell "test -x $W/root/usr/bin/chromium"; then
  echo "resuming with the existing chroot"
else
A shell "umount -l $W/root/proc $W/root/dev/pts $W/root/dev $W/root/sys 2>/dev/null; rm -rf $W; mkdir -p $W/root"
# Android has no xz: unpack the archives to plain tar on the host first
T=$(mktemp -d); trap 'rm -rf "$T"' EXIT
xz -dc "$ROOTFS" > "$T/rootfs.tar"; xz -dc "$NODE" > "$T/node.tar"
A push "$T/rootfs.tar" $W/rootfs.tar >/dev/null
A push "$T/node.tar" $W/node.tar >/dev/null
# toybox tar keeps owners and modes as root
A shell "cd $W/root && tar -xpf ../rootfs.tar && mkdir -p opt/node && tar -xpf ../node.tar -C opt/node --strip-components=1 && rm ../rootfs.tar ../node.tar"
fi
A push "$HERE/packages.txt" $W/packages.txt >/dev/null
A push "$HERE/inside.sh" $W/inside.sh >/dev/null
A shell "cp $W/packages.txt $W/inside.sh $W/root/root/ && rm -f $W/root/etc/resolv.conf && printf 'nameserver 10.0.2.3\nnameserver 8.8.8.8\noptions attempts:5 timeout:3\n' > $W/root/etc/resolv.conf"
# Emulator DNS can be unreliable (and host proxies may answer with fake IPs only they route): resolve the
# mirror on the host and pin it in the chroot.
MIRROR_IP=$( (dig +short deb.debian.org A 2>/dev/null || true) | grep -E '^[0-9.]+$' | tail -1)
[ -n "$MIRROR_IP" ] && A shell "printf '127.0.0.1 localhost\n$MIRROR_IP deb.debian.org\n' > $W/root/etc/hosts"
A shell "mount -t proc proc $W/root/proc && mount -o bind /dev $W/root/dev && mount -t devpts devpts $W/root/dev/pts -o newinstance,ptmxmode=0666 && mount -o bind /sys $W/root/sys"
set +e
A shell "chroot $W/root /usr/bin/env -i HOME=/root PATH=/usr/sbin:/usr/bin:/sbin:/bin LANG=C.UTF-8 /bin/bash /root/inside.sh"
RC=$?
set -e
A shell "umount -l $W/root/dev/pts; umount -l $W/root/dev; umount -l $W/root/proc; umount -l $W/root/sys" || true
[ $RC = 0 ] || { echo "inside.sh failed ($RC)"; exit $RC; }
# pack into an ext4 image labelled sarbase; size = used + 15%
KB=$(A shell "du -sk $W/root | cut -f1" | tr -d '\r')
MB=$(( KB * 115 / 100 / 1024 + 64 ))
A shell "rm -f $W/sar-base.img && truncate -s ${MB}M $W/sar-base.img && mke2fs -t ext4 -L sarbase -m 0 -O ^has_journal -q $W/sar-base.img"
# loop devices appear asynchronously on Android: retry the attach
A shell "mkdir -p $W/mnt && for i in 1 2 3 4 5 6; do LOOP=\$(losetup -f --show $W/sar-base.img 2>/dev/null) && mount -t ext4 \$LOOP $W/mnt && break; [ -n \"\$LOOP\" ] && losetup -d \$LOOP 2>/dev/null; LOOP=; sleep 1; done; [ -n \"\$LOOP\" ] && cp -a $W/root/. $W/mnt/ && sync && umount $W/mnt && { losetup -d \$LOOP 2>/dev/null; true; }"
A pull $W/sar-base.img "$OUT/sar-base.img" >/dev/null
A shell "cat $W/root/etc/sar-base-release" > "$OUT/sar-base.release"
A shell "rm -rf $W"
( cd "$OUT" && shasum -a 256 sar-base.img > sar-base.img.sha256 )
echo "$OUT/sar-base.img ($(du -h "$OUT/sar-base.img" | cut -f1))"
cat "$OUT/sar-base.release"
