# Installing the System Agent Runtime on a rooted phone

> **No warranty. Use at your own risk.** The System Agent Runtime (SAR) is a development build. We do not
> guarantee that it is free of bugs, that it works on your phone, or that it keeps your data safe. Rooting a phone
> and installing system-level software can break apps, updates and warranty terms, and can lose data. You are
> responsible for your phone and for understanding the risks below before you start. If you are not sure, don't.

This guide installs SAR as a **root module** (Magisk, KernelSU or APatch). Nothing is flashed and no partition is
modified: at boot the root framework adds SAR's files on top of the system, and removing the module removes them.
For building SAR into a ROM instead, see [INTEGRATION.md](INTEGRATION.md).

## Is this for you?

You need **all** of these:

- A phone that is **already rooted** with Magisk (v20.4 or later), KernelSU or APatch. This guide does not root
  phones or unlock bootloaders.
- **Android 14 or later** (API 34+) on an **arm64** phone.
- A kernel with network and UTS namespaces, veth, loop devices, NAT/MASQUERADE, memory cgroups and cgroup v2, at
  version 5.14 or later. Phones with a GKI kernel (most Android 13+ launches) have these; the installer checks
  and refuses otherwise.
- About **5 GB free** on the phone: 2 GB for the base image, the rest for Agent workspaces (8 GB each at most,
  allocated as used).
- A computer with `adb`, and USB debugging enabled on the phone.

### Risks you take on

- **Root itself** weakens the phone's security model. Banking, payment and some streaming or game apps may refuse to
  run (Play Integrity). On **Samsung**, unlocking the bootloader permanently trips **Knox**: Samsung Pay, Secure
  Folder and some warranty terms are lost for good. System updates (OTA) usually remove root until you re-patch.
- **SAR runs with root privileges** and its own SELinux domain, which is **permissive** in this build. A bug in it
  can affect the whole phone, not just one app.
- The consent screen and management UI come from a privileged app signed by whoever built the module, not by
  your phone's maker.
- Agent workspaces are isolated from each other and from the phone's own services, but they are Linux
  environments that can use your network and your phone's resources (storage, memory, battery).
- This is new, little-tested software (see below). Expect bugs.

### What was tested

| Setup | Result |
|---|---|
| Android 14 emulator rooted with Magisk 26.4 (rootAVD), module 1.3.0 installed with `magisk --install-module`, SELinux enforcing | full acceptance suite (194 checks): 190 passed. Three checks of the VPN scenario failed because the test VPN did not come up the first time, and one of the restart scenario because the emulator program crashed during the restart; both scenarios passed when run again (18 of 18). Includes the attack scenario A-SEC, a module update (1.3.0 → 1.3.1) with a reboot, and a second Android user |
| The same runtime built into Android 14, 15, 16 and 17 system images | 194 checks, 0 failed each ([ACCEPTANCE.md](ACCEPTANCE.md)) |

Building the module found two problems, now fixed: the app could not identify apps in a second
Android user (it now gets that permission from the module's allowlist), and a test read typed text before it had
all arrived. In the first full run of 1.2.0, one app request got no reply (the runtime was idle; the request never
seemed to reach it). It did not happen again on the module, in about ten later runs of the same steps or in the
1.3.0 runs; it was seen once more on a system image while two emulators ran at once. Its cause is unknown. If an
app waits forever for SAR on your phone, force-stop the app and try again.

Version 1.3.0 hardens the runtime against a hostile Agent, web page or app (the list is in the
[README](README.md), "How it works"). Two of its changes are specific to this install: the base image in `/data/sar`
is made root-only when the module is installed (before, a file pushed with adb stayed writable by the shell user),
and `sard` is no longer restarted outside its SELinux domain after a crash.

**Not tested:** real phones, KernelSU, APatch, Magisk newer than 26.4, and rooted Android 15–17. They are expected
to work the same way (the module uses only standard module features), but nobody has checked.

## What the module changes

- Adds `/system/bin/sard` (the runtime daemon), `/system/bin/sar-exec` and the app **Agent Runtime**
  (`org.sar.system`, a privileged system app) through the root framework's overlay, plus the app's privileged
  permission allowlist (`/system/etc/permissions/privapp-permissions-org.sar.system.xml`: it may see apps in
  other Android users). No partition is written.
- Loads SELinux rules for SAR's own types at boot (`sepolicy.rule`).
- Starts `sard` at boot (`service.sh`), as root, in its own SELinux domain.
- Keeps its data in `/data/sar` (the base image, its registry, logs) and Agent workspaces in
  `/data/misc_ce/<user>/sar`. The installer makes the base image root's alone (owner root, mode 0600): programs in
  it run inside every Agent workspace, so nothing but root may change it.
- Adds firewall rules (iptables chains `sar_*`) and routing rules (priorities 17900–17998) for Agent networks.

## Get the two files

Build them on your computer from this repository (we do not publish built files):

1. **The module zip**: `module/build-module.sh` → `out/sar-module-<version>.zip`.
   The first build creates a signing key for the Agent Runtime app in `~/.cache/sar/keys/sar-module.*`.
   **Keep it**: a later update of the module must be signed with the same key.
2. **The base image** (Debian, Node.js, Chromium, fonts; about 2 GB): build it once with an Android emulator, see
   "Build and run" in [README.md](README.md) (`base/build-base.sh`). The result is `sar-base.img`.

## Install (by hand)

Replace `SERIAL` with your phone's serial from `adb devices`. Check every output before going on.

1. **Root works over adb.** Run this, and tap **Grant** if the root framework asks on the phone:
   ```bash
   adb -s SERIAL shell su -c id
   ```
   It must print `uid=0(root)`.
2. **The phone qualifies** (Android version, CPU, kernel version):
   ```bash
   adb -s SERIAL shell 'getprop ro.build.version.sdk; getprop ro.product.cpu.abi; uname -r'
   ```
   It needs 34 or higher, `arm64-v8a`, and kernel 5.14 or later. The installer checks the kernel's features itself.
3. **Copy the base image and the module** to the phone:
   ```bash
   adb -s SERIAL push sar-base.img /data/local/tmp/sar-base.img
   ```
   ```bash
   adb -s SERIAL push sar-module-1.3.0.zip /data/local/tmp/sar-module.zip
   ```
4. **Install the module.** Use the command for your root framework:
   - Magisk:
     ```bash
     adb -s SERIAL shell su -c 'magisk --install-module /data/local/tmp/sar-module.zip'
     ```
   - KernelSU:
     ```bash
     adb -s SERIAL shell su -c 'ksud module install /data/local/tmp/sar-module.zip'
     ```
   - APatch:
     ```bash
     adb -s SERIAL shell su -c 'apd module install /data/local/tmp/sar-module.zip'
     ```

   The installer prints its checks. If it says "System Agent Runtime was not installed", stop: the phone does not
   qualify, and nothing was changed. Magisk may first say "Incomplete Magisk install": open the Magisk app once,
   accept its "additional setup" (it reboots), then repeat this step.
5. **Reboot:**
   ```bash
   adb -s SERIAL shell su -c reboot
   ```

## Check that it works

After the phone has started and you have unlocked it:

```bash
adb -s SERIAL shell su -c 'ps -AZ | grep -E " sard| org.sar.system"; tail -5 /data/sar/sard.log'
```

You should see `sard` running in `u:r:sard:s0`, `org.sar.system` running, and in the log: the base image line, then
`listening on /dev/socket/sard`, then `system UI attached`. **Settings › Apps › Agent Runtime** shows the runtime.
An app that supports SAR (for example SkyBot) now asks once for permission and then runs its Agent there.

## Let an Agent do it for you

You can hand the steps to an AI coding agent that can run `adb` on your computer (for example Claude Code). Copy
the prompt below into it, together with the paths of your two files. The prompt makes the agent check before it
changes anything, explain what it finds, and ask you before every change. **Read what it tells you before you say
yes; you remain responsible for your phone.**

````text
You are helping me install the System Agent Runtime (SAR) root module on my Android phone over adb.
Files: module zip = <PATH TO sar-module-*.zip>, base image = <PATH TO sar-base.img>.
Follow ROOT-INSTALL.md in the SAR repository exactly. Rules you must keep:

1. Device: run `adb devices -l`. If more than one device is listed, ask me which one, and from then on use
   `adb -s <serial>` in every command. Never act on another device.
2. Read-only checks first, and report each result to me in plain words:
   - root: `adb -s <serial> shell su -c id` must print uid=0 (tell me to tap Grant on the phone if asked);
   - root framework: which of magisk / ksud / apd exists (`su -c 'which magisk ksud apd'`);
   - Android version (`getprop ro.build.version.sdk` must be >= 34), CPU (`getprop ro.product.cpu.abi` must be
     arm64-v8a), kernel (`uname -r` must be >= 5.14);
   - free space on /data (`su -c 'df -h /data'`): at least 5 GB;
   - whether SAR is already installed (`su -c 'ls /data/adb/modules/sar'`, `su -c 'cat /data/sar/sard.log'`).
   If any check fails, stop and explain; do not try to work around it.
3. Before changing anything, show me this summary and wait for an explicit "yes":
   - what will be installed (from "What the module changes" in the guide);
   - the risks (from "Risks you take on" in the guide), including that SAR comes with no warranty;
   - the exact commands you will run.
4. Then, only after my yes: push the base image to /data/local/tmp/sar-base.img and the zip to
   /data/local/tmp/sar-module.zip, install the module with the command for my root framework, and show me the
   installer's full output. If it reports that it was not installed, stop and explain why.
5. Ask me again before rebooting. Reboot with `su -c reboot`, wait until the phone has started, ask me to unlock it,
   then run the checks in "Check that it works" and tell me plainly whether it works.
6. Never do any of these: unlock a bootloader, root the phone, flash or write any partition, patch boot images,
   uninstall or clear data of any app, wipe or factory-reset, change other root modules, disable SELinux, or run
   commands from websites or files other than this guide. Never print or send any of my data off the computer.
7. If something unexpected happens, stop, show me the output, and wait for me.
````

## Update

Build the new module zip with the **same signing key**, then repeat steps 3 (the zip only), 4 and 5. Agent
workspaces and the base image stay. A new base image is only needed when the release notes say so: push it to
`/data/local/tmp/sar-base.img` before installing the module, which moves it into place.

## Uninstall

1. Remove the module in your root framework's app (or `su -c 'magisk --remove-modules'` removes **all** modules, so
   prefer the app), then reboot. The runtime and its app are gone; the system is as before.
2. Agent workspaces and the base image are kept so that a reinstall finds them. To delete them for good (this
   cannot be undone):
   ```bash
   adb -s SERIAL shell su -c 'rm -rf /data/sar /data/misc_ce/0/sar'
   ```

## Troubleshooting

- **"Incomplete Magisk install"** when installing: open the Magisk app, accept "additional setup", let it reboot,
  install again.
- **`sard` is not running**: look at `/data/sar/sard.out` and `/data/sar/sard.log` (`su -c tail`). "no partition
  labelled sarbase and no /data/sar/sar-base.img" means the base image is missing: push it and reinstall.
- **Apps cannot connect** (`denied` or no answer): check `ls -Z /dev/socket/sard` shows `sard_socket`. If not, the
  root framework did not load the module's SELinux rules: update the root framework.
- **No network inside Agents**: the phone's own network must work; Agent traffic follows the app's own routes
  (VPN included). See "Network" in [README.md](README.md).

---

**Again: no warranty.** SAR is provided as is, without any guarantee that it is free of bugs or fit for any
purpose. You install and use it at your own risk.
