# Building the System Agent Runtime into an Android ROM

> **No warranty. Use at your own risk.** The System Agent Runtime (SAR) is a development build, accepted on the
> Android emulator only. We do not guarantee that it is free of bugs, secure, or fit for any device or purpose.
> If you ship it, you are responsible for reviewing it, testing it on your hardware, completing the work listed
> under "Before you ship", and for your users' safety and data.

This guide is for **ROM builders**: phone makers, custom-ROM projects, and anyone who builds and signs their own
Android system image. For rooted phones without a ROM build, see [ROOT-INSTALL.md](ROOT-INSTALL.md). How SAR works
is in [README.md](README.md); what was tested is in [ACCEPTANCE.md](ACCEPTANCE.md).

## What you are adding

SAR lets an app run its AI Agent in a private, system-hosted Linux workspace with its own browser and screen,
after one system consent prompt, and keeps the person in control from **Settings › Apps › Agent Runtime**.

| Component | Source | Installed as |
|---|---|---|
| Daemon | `sard/` (Go, static, linux/arm64) | `/system/bin/sard`, init service `sard` (`init/sard.rc`), runs as root in SELinux domain `sard` |
| Namespace helper | `native/sar-exec.c` (NDK, static) | `/system/bin/sar-exec` (`sard_exec`) |
| System UI | `app/` (Java, framework only) | `/system/app/SarSystem/SarSystem.apk`, **platform-signed**, `sharedUserId=android.uid.system`, persistent |
| SELinux | `sepolicy/product_sepolicy.cil`, `sepolicy/product_file_contexts` (image patching) or `aosp/sepolicy/` (source tree) | product or system_ext policy |
| Base userland | `base/build-base.sh` → `sar-base.img` (ext4, label `sarbase`, ~2 GB: Debian 13, Node 22, Chromium, fonts) | a read-only `sar_base` partition (`/dev/block/by-name/sar_base` or `/dev/block/mapper/sar_base`; on an A/B device the name with the booted slot's suffix, `sar_base_a` / `sar_base_b`, is tried first), or `/system/sar/sar-base.img`. `sard` takes the base only from these places (and, for the root module, its own root-only file in `/data/sar`): it never searches removable or attached storage, because programs in the base run in every environment and the browser's sandbox helper in it runs set-user-ID root. Protect the partition with Verified Boot like the rest of the system |
| Client SDK | `sdk/java/org/sar/client/AgentRuntime.java` | copied into apps; not part of the ROM |

## Requirements

- **Android 14 to 17** (API 34–37). One SAR build passed the full acceptance suite on the AOSP emulator images of all
  four ([ACCEPTANCE.md](ACCEPTANCE.md)). Android 13 and older are not supported (the UI uses API 34 platform
  features; cgroup, netd and SELinux details were never checked there).
- **arm64.** x86_64 needs `sard` and `sar-exec` rebuilt (easy) and the base image rebuilt from x86_64 packages
  (not done).
- **Kernel** (`aosp/kernel/sar.config`). Required: `NET_NS`, `UTS_NS`, `VETH`, `BLK_DEV_LOOP`, `MEMCG`,
  `IP_NF_NAT`, `NETFILTER_XT_TARGET_MASQUERADE`, cgroup v2 with the freezer and `cgroup.kill` (5.14+). GKI 6.1, 6.6
  and 6.12 have them all. Recommended: `PID_NS` and `USER_NS` (stronger isolation, Chromium's namespace sandbox);
  no GKI kernel tested has them, and SAR works without them.
- **Storage:** about 2.7 GB for the base partition, plus Agent volumes in `/data` (8 GB each at most, sparse).

## Route A: patch an existing image

`image/make-system-image.py` writes the runtime into an image's `system` and `product` partitions (ext4, inside the
dynamic `super` partition) with owners, modes and SELinux labels, then checks both file systems with `e2fsck`. It
was built for the AOSP emulator images and handles their layouts for Android 14–17 (including merging into the
product policy files Android 16+ ships). For a device image with dm-verity or AVB-signed partitions, you must
re-sign (vbmeta) after patching; the script does not. See "Build and run" in [README.md](README.md).

## Route B: the AOSP source tree

Place this directory at `vendor/sar` and inherit `vendor/sar/aosp/sar.mk` from your device product.
`Android.bp` declares `sar-exec`, the prebuilt `sard` (build it with `tools/build-native.sh`: AOSP has no target Go
toolchain), and `SarSystem` (`certificate: "platform"`). `aosp/sar.mk` adds the packages, the SELinux directory, the
`sar_base` partition sizing and the default properties. **This route has not been built or tested by us**; expect
to adapt it to your tree.

## Identity and signing

- **Sign `SarSystem` with your platform key.** It runs as the system UID; `sard` trusts it as the system UI because
  of that. Do not ship it signed with the AOSP test key.
- **Reserve the environment UID block.** Each Agent environment uses two Linux UIDs from Android's OEM-reserved
  system AID block, by default `5000 + 2n` (`persist.sar.uid_base`, accepted range 5000–9490; a value outside it is
  ignored and logged). If your vendor AIDs (`config.fs`) use 5000–5999, move SAR's block or reserve it. An
  environment is isolated from the rest of the device by its UIDs alone: an Agent that shared a UID with one of
  your daemons could signal and trace it. `sard` refuses an environment whose UIDs a running process already uses,
  but it cannot know about a UID you reserved for something that is not running. System UIDs are why netd's eBPF
  firewall (Doze, standby, Android 15's background chain) does not cut Agent traffic.

## Before you ship

These are not done in this repository and are your responsibility:

1. **An enforcing SELinux policy for `sard`.** The `sard` domain is **permissive** here. A permissive domain fails
   CTS, so a GMS device cannot ship it this way, and it is the main remaining security gap. Write the domain's rules
   (namespaces, mounts, loop devices, cgroups, iptables and ip rules, its sockets, the system channel) and a
   separate domain for processes inside environments.
2. **Root as a system caller.** UID 0 may use system operations (`sard` treats it like the system UI). Fine for
   userdebug and tests; review it for user builds.
3. **Test on your hardware.** Only emulators were tested. Power management, thermal limits, your vendor's task
   killers, and the 24-hour continuity target (A-24H) are unmeasured on real devices. Thermal and emergency-battery
   pauses are implemented but were never triggered in tests.
4. **Second-user consent UI.** Isolation between Android users is tested; showing the consent prompt in a
   secondary user is not.
5. **Distribution and licences.** The base image contains Debian, Node.js and Chromium under their own licences
   (source offers apply). Apps may ship their own Agent tools (for example SkyBot ships the Claude Code CLI); those
   come under their makers' terms, not SAR's.

## Network behaviour

An Agent's traffic is NAT-ed out through the phone's connection and follows **its app's own routing**: `sard`
copies the policy-routing rules Android applies to the app's UID (a VPN covering the app, full or split tunnel; a
per-app default network; then the default network) and keeps them current as networks change. Agents cannot reach
each other or the phone's own services, and nothing can connect into them. Known gaps: no per-app data-usage
accounting or Data Saver for Agent traffic, no Private DNS, IPv4 only, and Android 17's local-network permission is
not applied to Agents. Details: "Network" and "Deviations and residual risks" in [README.md](README.md).

## Configuration

| Property | Default | Meaning |
|---|---|---|
| `persist.sar.env_size_mb` | 8192 | Agent volume size (sparse) |
| `persist.sar.env_memory_mb` | 3072 | hard memory limit per Agent (no swap) |
| `persist.sar.max_envs` | 8 | Agent environments per Android user |
| `persist.sar.uid_base` | 5000 | first UID of the environment block |
| `persist.sar.net_mode` | `app` | `default`: Agents follow only the device's default network |

## Verify your build

The acceptance suite (`test/acceptance.py`, 33 scenarios, 194 checks) drives a device over adb with probe apps
and real taps on the system UI. It needs `adb root` (userdebug) and does not touch personal data, but it installs
test apps, creates Agents, changes the lock-screen PIN, toggles airplane mode and reboots: **run it only on a test
device**. `test/clean-run.sh` runs it on an emulator from a factory reset. For each Android version you support,
the suite should pass before you ship.

## Version notes

| Change | Affected | SAR handles it by |
|---|---|---|
| netd's `BACKGROUND` firewall chain | Android 15+ | environment UIDs from the system AID block |
| Memory controller moved to cgroup v2 only | Android 16+ | `memory.max` / `memory.swap.max` on the environment's cgroup |
| Product SELinux files shipped (empty) | Android 16+ | `make-system-image.py` merges into them |
| `ACCESS_LOCAL_NETWORK` granted to INTERNET apps; adbd logs shell commands | Android 17 | no runtime change (tests adjusted) |

Each Android release has changed something SAR depends on. Run the suite on every new release before updating.

---

**Again: no warranty.** SAR is provided as is, without any guarantee that it is free of bugs or fit for any
purpose. Building it into a ROM, shipping it and supporting it are at your own risk.
