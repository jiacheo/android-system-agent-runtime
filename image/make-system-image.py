#!/usr/bin/env python3
"""Build the System Agent Runtime system image from the stock AOSP Android 14 emulator image.

  image/make-system-image.py [--stock DIR] [--out DIR]

The stock image directory (system-images/android-34/default/arm64-v8a) is cloned; in the clone's system.img (a GPT
disk with one dynamic "super" partition) the runtime is written straight into the ext4 file systems of the
logical partitions `system` and `product`, with owners, modes and SELinux labels, using debugfs (e2fsprogs).
The partitions are dm-linear on this image (no dm-verity hashtree), and the files fit in their free blocks, so
no partition is resized. The result is an ordinary system-image directory the emulator boots like any other: the
runtime is part of the system and survives a factory reset.

Inputs are built first by tools/build-native.sh and build-apk.sh (image/build-image.sh does both).
"""
import argparse
import os
import shutil
import struct
import subprocess
import sys
import tempfile

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
SDK = os.environ.get("ANDROID_HOME", os.path.expanduser("~/Library/Android/sdk"))
DEBUGFS = os.environ.get("DEBUGFS", "/opt/homebrew/opt/e2fsprogs/sbin/debugfs")
E2FSCK = os.environ.get("E2FSCK", "/opt/homebrew/opt/e2fsprogs/sbin/e2fsck")
SECTOR = 512

# (partition, path inside the partition's file system, local source or None for a directory, mode, uid, gid, label)
def layout(sard=None):
    out = os.path.join(ROOT, "out")
    se = os.path.join(ROOT, "sepolicy")
    sha = tempfile.NamedTemporaryFile("w", delete=False, suffix=".sha256")
    import hashlib
    sha.write(hashlib.sha256(open(os.path.join(se, "product_sepolicy.cil"), "rb").read()).hexdigest() + "\n")
    sha.close()
    sysfile, execl = "u:object_r:system_file:s0", "u:object_r:sard_exec:s0"
    return [
        ("system", "/system/bin/sard", sard or os.path.join(out, "sard"), 0o755, 0, 2000, execl),
        ("system", "/system/bin/sar-exec", os.path.join(out, "sar-exec"), 0o755, 0, 2000, execl),
        ("system", "/system/etc/init/sard.rc", os.path.join(ROOT, "init", "sard.rc"), 0o644, 0, 0, sysfile),
        ("system", "/system/app/SarSystem", None, 0o755, 0, 0, sysfile),
        ("system", "/system/app/SarSystem/SarSystem.apk", os.path.join(out, "SarSystem.apk"), 0o644, 0, 0, sysfile),
        ("product", "/etc/selinux", None, 0o755, 0, 0, sysfile),
        ("product", "/etc/selinux/product_sepolicy.cil", os.path.join(se, "product_sepolicy.cil"), 0o644, 0, 0, sysfile),
        ("product", "/etc/selinux/product_file_contexts", os.path.join(se, "product_file_contexts"), 0o644, 0, 0, sysfile),
        # a product hash the vendor's precompiled policy does not know: init compiles the split policy at boot
        ("product", "/etc/selinux/product_sepolicy_and_mapping.sha256", sha.name, 0o644, 0, 0, sysfile),
    ]


def gpt_super(f):
    f.seek(SECTOR)
    hdr = f.read(92)
    assert hdr[:8] == b"EFI PART", "not a GPT disk"
    entries_lba, n, size = struct.unpack_from("<QII", hdr, 72)
    f.seek(entries_lba * SECTOR)
    for _ in range(n):
        e = f.read(size)
        first, last = struct.unpack_from("<QQ", e, 32)
        name = e[56:128].decode("utf-16le").rstrip("\x00")
        if name == "super" or (first and name == ""):
            return first * SECTOR, (last - first + 1) * SECTOR
    raise SystemExit("no super partition in the GPT")


def lp_partitions(f, base):
    f.seek(base + 4096)
    magic, = struct.unpack("<I", f.read(4))
    assert magic == 0x616C4467, "no LP geometry"
    f.seek(base + 4096 + 2 * 4096)  # primary metadata, slot 0
    h = f.read(256)
    magic, major, minor, header_size = struct.unpack_from("<IHHI", h, 0)
    assert magic == 0x414C5030, "no LP metadata header"
    # tables: partitions, extents, groups, block_devices (offset, num_entries, entry_size) after two checksums
    pos = 4 + 2 + 2 + 4 + 32 + 4 + 32
    parts_d = struct.unpack_from("<III", h, pos)
    ext_d = struct.unpack_from("<III", h, pos + 12)
    f.seek(base + 4096 + 2 * 4096 + header_size)
    tables = f.read(1 << 20)
    exts = []
    for i in range(ext_d[1]):
        num, ttype, data, src = struct.unpack_from("<QIQI", tables, ext_d[0] + i * ext_d[2])
        exts.append((num, ttype, data, src))
    parts = {}
    for i in range(parts_d[1]):
        e = tables[parts_d[0] + i * parts_d[2]:][:parts_d[2]]
        name = e[:36].rstrip(b"\x00").decode()
        first, count = struct.unpack_from("<II", e, 40)
        parts[name] = exts[first:first + count]
    return parts


# Files the stock image may already have (Android 16 product partition): ours is appended to theirs.
MERGED = {"product_sepolicy.cil", "product_file_contexts"}


def read_file(img, path):
    """Contents of a file or directory marker in an ext4 image, or None if the path does not exist."""
    p = subprocess.run([DEBUGFS, "-R", "stat %s" % path, img], capture_output=True)
    if p.returncode != 0 or b"not found" in p.stderr.lower() or b"Inode:" not in p.stdout:
        return None
    if b"Type: directory" in p.stdout:
        return b""
    return subprocess.run([DEBUGFS, "-R", "cat %s" % path, img], capture_output=True).stdout


def debugfs(img, cmds):
    script = tempfile.NamedTemporaryFile("w", delete=False, suffix=".debugfs")
    script.write("\n".join(cmds) + "\n")
    script.close()
    p = subprocess.run([DEBUGFS, "-w", "-f", script.name, img], capture_output=True, text=True)
    os.unlink(script.name)
    # in -f mode debugfs echoes each command as "debugfs: <cmd>"; anything else (but its banner) is an error
    errs = [l for l in (p.stdout + p.stderr).splitlines()
            if l.strip() and not l.startswith(("debugfs: ", "debugfs 1.", "Allocated inode:"))]
    if p.returncode != 0 or errs:
        raise SystemExit("debugfs failed on %s:\n%s" % (img, "\n".join(errs) or p.stderr))


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--stock", default=os.path.join(SDK, "system-images/android-34/default/arm64-v8a"))
    ap.add_argument("--out", default=os.path.join(SDK, "system-images/android-34/sar/arm64-v8a"))
    ap.add_argument("--sard", help="use this sard binary (for example an update build)")
    a = ap.parse_args()
    for t in (DEBUGFS, E2FSCK):
        if not os.path.exists(t):
            raise SystemExit("need %s (brew install e2fsprogs)" % t)
    items = layout(a.sard)
    for _, _, src, *_ in items:
        if src and not os.path.exists(src):
            raise SystemExit("missing %s (run tools/build-native.sh and build-apk.sh)" % src)
    if os.path.exists(a.out):
        raise SystemExit("%s exists; choose another --out" % a.out)
    final = a.out
    # assemble in a private work directory; only a finished image is copied into the SDK
    work_dir = tempfile.mkdtemp(prefix="sar-image-")
    a.out = os.path.join(work_dir, "arm64-v8a")
    # APFS clone: cheap copy of the 1.6 GB stock image
    subprocess.run(["cp", "-cR", a.stock, a.out], check=True)
    sysimg = os.path.join(a.out, "system.img")
    with open(sysimg, "r+b") as f:
        base, size = gpt_super(f)
        parts = lp_partitions(f, base)
        for part in ("system", "product"):
            ext = parts[part]
            assert len(ext) == 1 and ext[0][1] == 0, "%s: expected one linear extent" % part
            num, _, data, _ = ext[0]
            off, length = base + data * SECTOR, num * SECTOR
            work = tempfile.NamedTemporaryFile(delete=False, suffix="-%s.ext4" % part)
            f.seek(off)
            left = length
            while left:
                chunk = f.read(min(left, 8 << 20))
                work.write(chunk)
                left -= len(chunk)
            work.close()
            cmds = []
            for p, path, src, mode, uid, gid, label in items:
                if p != part:
                    continue
                parent, name = os.path.split(path)
                existing = read_file(work.name, path)
                if src is None and existing is not None:
                    continue  # directory already in the stock image (Android 16 ships /etc/selinux in product)
                cmds.append("cd %s" % parent)
                if src is None:
                    cmds.append("mkdir %s" % name)
                    kind = 0o040000
                else:
                    if existing is not None:
                        # Android 16 ships (empty) product policy files; a device may ship real ones. Merge ours
                        # after theirs; the policy hash is replaced so init recompiles the split policy at boot.
                        if name in MERGED and existing.strip():
                            merged = tempfile.NamedTemporaryFile("wb", delete=False, suffix="-" + name)
                            merged.write(existing.rstrip(b"\n") + b"\n\n" + open(src, "rb").read())
                            merged.close()
                            src = merged.name
                        cmds.append("rm %s" % name)
                    cmds.append("write %s %s" % (src, name))
                    kind = 0o100000
                lab = tempfile.NamedTemporaryFile("wb", delete=False)
                lab.write(label.encode() + b"\x00")
                lab.close()
                cmds += ["set_inode_field %s mode 0%o" % (name, kind | mode), "set_inode_field %s uid %d" % (name, uid),
                         "set_inode_field %s gid %d" % (name, gid), "ea_set -f %s %s security.selinux" % (lab.name, name)]
            debugfs(work.name, cmds)
            fsck = subprocess.run([E2FSCK, "-fn", work.name], capture_output=True, text=True)
            if fsck.returncode != 0:  # read-only check: 0 = clean
                raise SystemExit("e2fsck (exit %d) found problems in %s:\n%s" % (fsck.returncode, part, (fsck.stdout + fsck.stderr)[-2000:]))
            print("%-8s e2fsck clean: %s" % (part, fsck.stdout.strip().splitlines()[-1]))
            with open(work.name, "rb") as w:
                f.seek(off)
                shutil.copyfileobj(w, f, 8 << 20)
            os.unlink(work.name)
            print("%-8s %d files written at super+%d (%d MB)" % (part, len([i for i in items if i[0] == part]), data * SECTOR, length >> 20))
    props = os.path.join(a.out, "source.properties")
    s = open(props).read()
    s = s.replace("SystemImage.TagId=default", "SystemImage.TagId=sar")
    s = s.replace("SystemImage.TagDisplay=Default Android System Image", "SystemImage.TagDisplay=System Agent Runtime")
    open(props, "w").write(s)
    os.makedirs(os.path.dirname(final), exist_ok=True)
    subprocess.run(["cp", "-cR", a.out, final], check=True)
    print(final)
    print("work copy left in %s (temporary directory)" % work_dir)


if __name__ == "__main__":
    main()
