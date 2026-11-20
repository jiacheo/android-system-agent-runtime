# System Agent Runtime (SAR)

An Android 14–17 (AOSP) system capability that lets an app run an AI Agent in a private, persistent Linux workspace
hosted by the system. It ships two ways from the same source: **built into the ROM** (system image), or
**installed on a rooted phone as a root module** (Magisk, KernelSU, APatch). After one system prompt ("Allow *App*
to run an Agent?"), a compatible app gets:

- a Bash environment with its own Linux user, storage volume and network namespace;
- a private graphical session with a maintained desktop browser (Chromium), driven through screenshots, clicks and
  keys, never through the phone's own screen;
- work that keeps running when the person leaves the app, swipes it away, turns the screen off or restarts the phone;
- a person who stays in control: watch the Agent's screen, take over and hand back, pause, revoke or delete it from
  **Settings › Apps › Agent Runtime**.

> **Status: development build, tested on the emulator only.** The runtime's own SELinux domain is permissive, root
> counts as a system caller, the system app is signed with a test key (the public AOSP key in the system image, a
> key you create for the root module), and the stock emulator kernels lack PID and user namespaces (see
> [Deviations and residual risks](#deviations-and-residual-risks)). The root module can be installed on a real rooted
> phone, but nobody has done that yet. No warranty: do not put this on a phone you rely on.

Everything here was built and accepted on the Android emulator (37.2). Built into system images made from the AOSP
Android 14, 15, 16 and 17 arm64 `default` emulator images, one build passed the full acceptance suite, 194 checks
across 33 scenarios, on each, from a factory reset; there the runtime is part of the system image: it survives a
factory reset, the device stays SELinux-enforcing, and no developer overlay is involved. The same build installed
as a Magisk module on a rooted Android 14 emulator passed the suite too. Where it fits and what was tested is in
[Compatibility](#compatibility); the runs and their limits are in [ACCEPTANCE.md](ACCEPTANCE.md). Requirement IDs
such as `FR-RUN-03` refer to the product requirements the runtime was built against; that document is not
published here.

**Install guides** (no warranty; read the risks first): building SAR into a ROM, for ROM builders and phone
makers: [INTEGRATION.md](INTEGRATION.md). Installing it on a rooted phone as a Magisk/KernelSU/APatch module, with
a ready-made prompt for an AI agent to do it: [ROOT-INSTALL.md](ROOT-INSTALL.md).

[SkyBot](examples/skybot/) is the first app built on it: it runs its whole backend (a Node server and its bots) in
the environment and gives its bots a sandbox browser.

## Architecture

```mermaid
flowchart LR
  subgraph Android["Android 14–17 (system image shown; root module: see below)"]
    App["Compatible Agent app<br/>(any app using the SDK)<br/>org.sar.client SDK"]
    UI["SarSystem app (uid 1000, platform-signed, persistent)<br/>consent · management · viewer/takeover · notification<br/>Force stop / uninstall relay"]
    D["sard (init service, root)<br/>identity · lifecycle · tasks · sessions · GUI · network · power"]
    App -- "/dev/socket/sard<br/>JSON lines, caller = SO_PEERCRED uid" --> D
    UI -- "system channel" --> D
  end
  subgraph Env["One Agent environment (per registered Agent)"]
    V1["Agent view: uid 5000+2n (OEM system AID block)<br/>base ro+nosuid · /home/agent (own ext4 volume) · own /proc (hidepid) · /run/sar/sar.sock"]
    V2["GUI view: uid 5001+2n<br/>Xvfb (no TCP, no abstract socket, cookie) · Chromium (setuid sandbox)"]
    N["own network namespace<br/>10.88.n.2 → NAT out the app's own route (VPN included)<br/>no route to other environments or phone services"]
  end
  D --> V1 & V2
  V1 --- N
  V2 --- N
  Base[("sar_base partition (ro ext4)<br/>Debian 13 · Node 22 · Xvfb · xdotool · ImageMagick<br/>Chromium 156 · Noto CJK")] --> V1 & V2
```

**Installed as a root module**, the runtime itself is the same (`sard`, `sar-exec`, the environments, the contract);
only how it gets onto the device differs:

| | Built into the ROM | Root module |
|---|---|---|
| Files | written into the `system` and `product` partitions | added over `/system` by the root framework at boot; no partition is written |
| `sard` start | init service (`init/sard.rc`) | the module's `service.sh`, in the same `sard` SELinux domain (`runcon`), restarted if it exits |
| SELinux rules | CIL in the `product` partition | `sepolicy.rule`, loaded by the root framework |
| System UI app | system UID (`android.uid.system`), platform key | privileged app (`/system/priv-app`) with its own app UID, signed with the module key; `sard` trusts it by its `packages.list` entry; privileged permissions from `privapp-permissions-org.sar.system.xml` |
| Base image | `sar_base` partition | `/data/sar/sar-base.img`, loop-mounted read-only by `sard` |
| Update | a new system image | a new module zip signed with the same key, then a reboot |
| Removal | a new system image | remove the module and reboot; the base image and workspaces (`/data/sar`, `/data/misc_ce/<user>/sar`) stay until deleted |

The source tree:

| Part | Path | What it is |
|---|---|---|
| Daemon | `sard/` (Go, static linux/arm64, stdlib only) | Contract server, Agent registry, environments, hosted tasks with bounded logs, PTY sessions, graphical session, consent/revoke/delete/pause, Force stop and uninstall handling, restart recovery, power and resource policy; also the in-environment `sar` CLI |
| Namespace helper | `native/sar-exec.c` (NDK, static) | Builds the Agent and GUI filesystem views (mount/UTS ns, own `/dev`, `/dev/pts`, `/proc hidepid`, `pivot_root`), joins an environment's namespaces, drops to the environment UID (Agent: empty capability bounding set, `no_new_privs`) |
| System UI | `app/` (Java; platform-signed, `android.uid.system` in the system image, a privileged app in the root module) | Consent prompt (names app + Agent, discloses background/visual/resource use, hides overlays, obscured touches ignored, back = Don’t allow), Agent Runtime in Settings › Apps (list, per-Agent page), screen viewer with exclusive takeover, delete confirmation, "Agents working" notification, package-event relay. Material 3, see "System UI" below |
| Base partition | `base/` | `build-base.sh` builds `sar-base.img` (2.0 GB) on a rooted emulator: Debian 13.7, Node 22.23.5, Chromium 156, Noto CJK fonts, a no-password-manager browser policy |
| SELinux | `sepolicy/` (CIL, loaded by the emulator build), `aosp/sepolicy/` (.te form), `module/template/sepolicy.rule` (root module) | `sard`, `sard_exec`, `sard_socket` (MLS-trusted for apps), `sard_data_file` (loop worker access) |
| Init | `init/sard.rc` | Service with its own domain and the `/dev/socket/sard` socket, started at `sys.boot_completed` (the root module uses `module/template/service.sh` instead) |
| SDK | `sdk/java/org/sar/client/AgentRuntime.java` | One-file client for apps (detect, register, consent, exec, stream, tasks, sessions, GUI, connect, expose) |
| Root module | `module/` | `build-module.sh` packages the same binaries and UI app as a Magisk/KernelSU/APatch module (the UI as a privileged app, SELinux rules as `sepolicy.rule`, `sard` started by `service.sh`, the base image as `/data/sar/sar-base.img`); see [ROOT-INSTALL.md](ROOT-INSTALL.md) |
| Image build | `image/` | `make-system-image.py` writes the runtime into the `system` and `product` partitions of the stock AOSP image (a new system-image directory); `create-avd.sh`, `run-emulator.sh`; developer loop on a running emulator: `build-image.sh`, `update-runtime.sh` (writable-system overlay) |
| AOSP tree | `Android.bp`, `aosp/` | Soong modules, product makefile, kernel fragment for a real device build (not built here: AOSP needs a Linux x86_64 host) |
| Tests | `test/`, `probe/`, `probe-vpn/` | Probe apps and a test VPN (`probe-vpn`: a real `VpnService` with configurable routes, allowed apps and DNS), acceptance suite (`acceptance.py`), clean run from a factory reset (`clean-run.sh`), UI screenshots (`ui_tour.py`) |
| Example | `examples/skybot/` | End-to-end and demo-recording scripts for SkyBot, an app built on the runtime |

## How it works

- **Zero configuration (FR-UX-01..03, FR-GUI-01).** The userland, display server, browser and fonts ship in a read-only partition; first use downloads nothing and works offline. The only user step is the system prompt.
- **Identity (FR-ISO-03/05, FR-UNIN-03, FR-USER-01).** The daemon reads the caller's UID from the socket (`SO_PEERCRED`); the system app resolves it to package and signing-certificate SHA-256. Agent id = hash(user, package, certificate, agent name). A supplied id or name never selects another app's Agent. A new signer or another Android user is a different Agent.
- **Isolation (FR-ISO-*, FR-GUI-11).** Each environment has two Linux UIDs of its own (Agent, GUI; from the OEM-reserved system AID block, `persist.sar.uid_base`, default 5000, see [Compatibility](#compatibility)), its own ext4 volume (in the user's credential-encrypted storage), its own mount, UTS and network namespaces, its own `/dev/pts` and `/dev/shm`, and `/proc` mounted `hidepid=invisible`. Environments and the phone's own services are unreachable over the network (`FORWARD`/`INPUT` drop). The display listens only on a filesystem socket inside the GUI view, so Agents reach it only through the contract. That is how takeover, pause and revoke block Agent input. No binder, framebuffer, input, camera, audio or personal storage exists inside an environment.
- **Network: the same as the app's (FR-ENV-06).** An environment gets the network only if its app holds `INTERNET`.
  Its traffic leaves through the phone's own connection, NAT-ed, and goes wherever the app's own traffic goes:
  `sard` copies, for each environment, the policy-routing rules Android applies to the app's UID (a VPN that covers
  the app, full or split tunnel; a per-app default network; then the device's default network), in Android's order,
  keyed on the environment's subnet. The system app reports every network change (Wi-Fi, cellular, a VPN coming or
  going), so the copy follows at once; a 15 s refresh is the fallback. Its resolvers are those networks' DNS servers, a
  VPN's first, as the framework reports them through the system app. An app outside a VPN keeps its Agent outside
  too. `persist.sar.net_mode=default` makes environments follow only the device's default network. Nothing can
  connect into an environment; the app reaches its own environment through `connect` / `expose`.
- **Hosted, continuous execution (FR-RUN-*).** Work runs as children of `sard` in its own cgroup, never in an app's process or cgroup, so the app freezer, recents dismiss and process death don't touch it. `sard` holds a wake lock while any hosted work is live. Force stop (`ACTION_PACKAGE_RESTARTED`) is an intentional stop with no automatic restart. Emergency low battery and overheating pause visibly and resume when the condition clears.
- **Recovery (FR-REC-*).** Volumes mount only after the user unlocks (CE storage). After a restart, live processes and pages are marked interrupted. Tasks registered with `recovery: rearm` start once more with the same key and `SAR_TASK_RESUMED=1`. Nothing else is replayed. Create, task start (by key) and GUI start are idempotent. Task logs are bounded ring files (2 MB plus rotation, with a dropped-bytes count).
- **Graphical session (FR-GUI-*).** Each environment runs one Xvfb and one Chromium as its GUI user. Contract operations cover windows, PNG frames, click, drag, scroll, keys and text (CJK through per-character keycode mapping), plus open URL and stop. Display crash and browser crash are distinct states. Takeover is exclusive, and the person's input is never logged.
- **Hardened against a hostile Agent, page or app (runtime 1.3.0).** `sard` runs as root and takes requests from
  any app and from the Agents themselves, so it treats what they send as hostile:
  - *Words never become commands.* Key names in `gui.input` are checked one by one (letters, digits, `_`, joined
    by `+`; nothing that is an `xdotool` command), its numbers are held to their ranges (a point on the screen,
    button 1–9, at most 20 clicks), and an address for `gui.start` / `gui.open` must be `http(s)`, `data:`,
    `about:blank` or a file under `/home/agent`: a browser switch such as `--remote-debugging-port`, or a
    `chrome://` or `javascript:` address, is refused, and the address is passed after `--`. Typed text reaches the
    tools on standard input, never in a command line that `ps` or a bug report would show.
  - *The browser shows the Agent's files, not its own.* The browser runs as its own user, whose profile (cookies)
    and X authority the Agent's user cannot read. Two rules keep the Agent from reading them through the browser:
    the graphical view mounts the Agent's home `nosymfollow`, so a link the Agent makes there leads the browser
    nowhere, and a browser policy written by `sard` refuses every `file://` address outside `/home/agent`,
    typed into the address bar included. (The Agent still drives the browser, see Deviations.)
  - *Takeover is private.* While the person is in control the Agent cannot type, click, open pages, take
    screenshots, list windows or stop the session (`user-controlled`). Typing the Agent began earlier stops within
    a step (about a second of typing) and taking control waits for that step, so none of it lands in what the
    person does next.
  - *Root never follows an Agent's links.* Directories `sard` prepares inside a volume are opened without following
    links and changed through the descriptor, so a link planted in place of `Downloads` cannot redirect a `chown`.
  - *Set-user-ID programs do not work in an environment*, with one exception: both views mount the base `nosuid`,
    and the graphical view binds the browser's sandbox helper, alone, without it.
  - *The base image comes only from the system:* the `sar_base` partition, an image in the system image, or the
    root-only file in `/data/sar`. A USB stick or SD card labelled `sarbase` is not looked at (only the emulator's
    virtual disks are).
  - *No side doors in the network.* Environments are IPv4 only: IPv6 is off at both ends of every link and dropped
    on those interfaces. The phone cannot send into an environment (`OUTPUT` drop), so another app cannot reach an
    Agent by its 10.88 address. Every 15 s `sard` checks that forwarding is on, that its chains still hold their
    rules, and that the jump into each is the first rule of its built-in chain (one found lower is moved back up
    without a moment in which it is missing). Route changes add the new rules before removing old ones.
  - *An exposed port is for the Agent.* Connections from the browser's user to a port the app exposes are refused
    (a page the Agent visits cannot talk to the app's service) unless the app passes `browser: true`.
  - *System dialogs cannot be sprung on the person.* The consent prompt and the delete confirmation an app can
    ask for are shown only for the app in front (the top app; a merely visible one, such as an overlay or a
    picture-in-picture window, is not enough, and with the screen off no app is in front):
    `not-in-foreground` otherwise. One dialog per app at a time; asking again for the same Agent re-shows its
    dialog at most every 5 s and never stacks another. After the person refuses an app twice in a row, counted
    across all its Agent names and both kinds of dialog, the next one waits (30 s, doubling to an hour). An
    answer that arrives for an Agent that is no longer waiting for one is ignored.
  - *Requests are bounded.* An app with no allowed Agent gets 16 connections and 64 KiB request lines; allowed
    apps and environments 256 connections and 8 MiB lines (use `stream` for larger input), with a memory budget
    per caller. A line must finish within 60 s. 32 Agent names per app, 16 live sessions per environment.
  - *Revoke is final.* Bring-up re-checks the Allow under the same lock that stops an environment, nothing starts
    while it is being stopped, and a process that slipped in is swept. A process the Agent left in the background
    (`nohup`, `setsid`) counts as running work: it shows, holds the wake lock, and ends with Force stop.
  - *Environment UIDs are checked.* `persist.sar.uid_base` must be 5000–9490, and an environment whose UIDs
    another process on the device already uses is refused.
  The acceptance scenario A-SEC plays these attacks; `sard/safe_test.go` covers the checks themselves.
- **Revoke, delete, uninstall (FR-REV-*, FR-UNIN-*).** Revoke flips authorization first (immediate refusal), then kills the environment's cgroup within a 5 s bound and keeps files. Delete needs a separate system confirmation. Uninstall stops work and withdraws the Allow. The data stays visible as belonging to an uninstalled app, and the same verified app is offered a restore inside its next consent prompt.

## System UI

The system screens follow the Android design guidelines (Material 3) using only platform APIs, so the app stays a
framework-only system APK with no AndroidX:

- **Look.** Colors are the Material 3 roles from the device's dynamic palette (`@android:color/system_*_light/dark`,
  API 34), so the screens match Settings and the wallpaper, in light and dark theme. M3 type scale, 40dp pill
  buttons with 48dp touch targets, 28dp dialog corners, edge-to-edge drawing with system-bar insets, collapsing
  large title, adaptive and themed launcher icon, monochrome notification icon. Strings are resources, translated
  into Simplified Chinese; layouts mirror for right-to-left languages.
- **Where it lives.** "Agent Runtime" is injected into **Settings › Apps** (and also has a launcher entry). The list
  shows each Agent with its app icon and state; tapping one opens an App-info-style page: header with a state chip,
  action tiles (View screen, Pause/Resume, Revoke/Allow), a banner explaining why it stopped or is limited,
  activity, storage with **Delete workspace**, and details.
- **Consent.** Modelled on the platform runtime-permission dialog: app icon with the Agent badge, "Allow **App** to
  run an Agent?", one line each for what it can and can't do, and two stacked buttons of equal weight
  ("Allow" / "Don’t allow"), so the prompt doesn't nudge.
- **Delete.** M3 dialog with a hero icon and the destructive action in the error color.
- **Viewer.** A banner says who has control (tertiary color while the person has it); one primary
  "Take control" action, then an input field with Send and Enter, and "Hand back".
- **Notification.** "*App* is working in the background" (or "N Agents are…"), silent, with a Manage action.
  Dismissing it doesn't stop work.

`test/ui_tour.py` walks every screen with a probe app and saves screenshots (light and dark).

## Compatibility

SAR is part of the operating system. It goes on a device in one of two ways:

- **Built into the ROM:** wherever you build and sign the system image yourself (the emulator, a custom ROM, a
  device maker's build). Guide: [INTEGRATION.md](INTEGRATION.md).
- **As a root module:** on a phone already rooted with Magisk, KernelSU or APatch, which needs an unlocked
  bootloader. Nothing is flashed; the root framework adds SAR at boot. Guide: [ROOT-INSTALL.md](ROOT-INSTALL.md).

Neither works on a retail phone with a locked bootloader.

**Tested, built into the system image.** One build (runtime 1.3.0) passed the full acceptance suite (194 checks
across 33 scenarios, including the VPN scenario and the attack scenario A-SEC) on each of these, from a factory reset, SELinux enforcing
([ACCEPTANCE.md](ACCEPTANCE.md), "Results by Android version"):

| Android | Stock AOSP emulator image | Kernel | Memory cgroup | Notes |
|---|---|---|---|---|
| 14 (API 34) | `arm64-v8a-34_r04`, `UE1A.230829.036.A1` | GKI 6.1.23 | v1 (`/dev/memcg`) | first target; the SkyBot demo below was recorded here |
| 15 (API 35) | `arm64-v8a-35_r02`, `AE3A.240806.019` | GKI 6.6.30 | v1 | netd's `BACKGROUND` firewall chain is on (see below) |
| 16 (API 36) | `arm64-v8a-36_r02`, `BE2A.250530.026.D1` | GKI 6.6.66 | v2 (`/sys/fs/cgroup`) | ships empty product policy files, merged into |
| 17 (API 37) | `arm64-v8a-37.0_r06`, `CE2A.260420.051.A3` | GKI 6.12.81 | v2 | no runtime change needed; new `ACCESS_LOCAL_NETWORK` permission (see the risks) |

All four: arm64, AOSP `default` userdebug images, emulator 37.2, the same `sar-base.img`.

**What the runtime adapts to by itself.**
- **Environment UIDs** come from Android's OEM-reserved system AID block (default 5000+2n, `persist.sar.uid_base`,
  5000–9490; a slot whose UIDs something else on the device runs as is skipped).
  netd's eBPF firewall lets system UIDs through its allow-list chains, including the `BACKGROUND` chain Android 15
  turned on; app-range UIDs that ActivityManager never tracks would lose their network. Workspaces created by runtime
  1.0 (70000+2n) are re-owned once on mount.
- **Network egress** follows each app's own routing rules as Android installs them (see "Network" above), so a VPN,
  a network switch or a new release's routing changes reach the Agent without the runtime knowing about networks.
- **Memory limit:** cgroup v1 `memory.limit_in_bytes` + `memsw` where `/dev/memcg` is mounted (14, 15); cgroup v2
  `memory.max` + `memory.swap.max = 0` on the environment's own cgroup otherwise (16, 17).
- **Image build:** `make-system-image.py` adds the runtime's SELinux files to the `product` partition, or merges them
  into the files a release already ships (16, 17).

**Tested, as a root module** ([ROOT-INSTALL.md](ROOT-INSTALL.md)): the same build installed with Magisk on a
rooted Android 14 emulator (Magisk 26.4, SELinux enforcing) passes the acceptance suite (190 checks in the full
run, the other 4 in a re-run), including a module update and a reboot and a second Android user; the details, and
a request stall seen twice and not explained, are under "What was tested" in ROOT-INSTALL.md and in
[ACCEPTANCE.md](ACCEPTANCE.md). Real phones, KernelSU, APatch, newer
Magisk and rooted Android 15–17 are untested.

**Should fit, not tested.**
- **Android 14–17 ROMs for real arm64 phones** (a maker's AOSP build, a custom ROM), with a GKI 6.1, 6.6 or 6.12 kernel or
  any kernel with the required features below. Use the source-tree build (`Android.bp`, `aosp/sar.mk`, itself
  untested), flash the `sar_base` partition, and reserve the UID block in the device's `config.fs` if its vendor
  AIDs use 5000–5999 (or move it with `persist.sar.uid_base`). Nothing has run on phone hardware yet: power
  management, thermal limits and 24-hour continuity are unmeasured there.
- **Rooted arm64 phones on Android 14–17** with Magisk 20.4+, KernelSU or APatch and a GKI kernel (or any kernel
  with the required features below): the root module. Its installer checks the Android version, CPU and kernel
  features and refuses otherwise.
- **x86_64:** `sard` and `sar-exec` rebuild for it directly (Go, NDK); the base partition must be rebuilt from
  x86_64 Debian, Node.js and Chromium. Not done.
- **Later Android versions:** releases change platform details SAR depends on (14 → 15 the firewall chain, 15 → 16
  the memory cgroup, 16 → 17 none for the runtime). Expect to re-run the suite and possibly adapt.

**Not suitable as it is.**
- **Retail phones with a locked bootloader:** Verified Boot rejects a modified system partition, and the phone
  cannot be rooted for the module.
- **Google-certified (GMS) devices:** the daemon's SELinux domain is permissive, which CTS rejects. It needs an
  enforcing policy first (see "Deviations and residual risks").
- **Android 13 and older:** the system app uses API 34 platform features (dynamic color roles, predictive back), and
  the cgroup, netd and SELinux details there were never checked.
- **Kernels without** network and UTS namespaces, veth, loop devices, NAT/MASQUERADE, memory cgroups, the cgroup v2
  freezer and `cgroup.kill` (kernel 5.14+).

**Recommended kernel options.** PID and user namespaces (`aosp/kernel/sar.config`) strengthen isolation and enable
Chromium's namespace sandbox. None of the four GKI emulator kernels has them. With user namespaces in the kernel
Chromium uses its namespace sandbox by itself; the runtime does not yet put environments in PID or user namespaces
of their own, so that part needs code as well as a kernel.

**Resources.** About 2.7 GB for the base partition (as a root module, a 2 GB image file in `/data/sar`); per environment, by default an 8 GB volume (allocated as used),
a 3 GB memory ceiling and 1024 processes; 8 environments per user (`persist.sar.*`).

## Build and run

Needs: Android SDK with `platforms/android-34`, build-tools, NDK 26; Go 1.22+; Python 3; e2fsprogs (`debugfs`,
`brew install e2fsprogs`); the AOSP Android 14 arm64 `default` system image; emulator 37.x (the older 31.x
emulator hangs SurfaceFlinger on this image).

Build the system image (runtime binaries, system UI app, init service and SELinux module written into the stock
image's `system` and `product` partitions, labelled; both file systems are checked with `e2fsck`):

```bash
tools/build-native.sh
```

```bash
tools/build-apk.sh --manifest app/AndroidManifest.xml --res app/res --src app/src --out out/SarSystem.apk --platform-key
```

```bash
python3 image/make-system-image.py --out ~/Library/Android/sdk/system-images/android-34/sar-v11/arm64-v8a
```

Create a device on it and boot it (add `--wipe-data` for a factory reset; the runtime stays, it is part of the system):

```bash
image/create-avd.sh SAR sar-v11
```

For Android 15, 16 or 17, pass that stock image with `--stock` (for example
`~/Library/Android/sdk/system-images/android-37.0/default/arm64-v8a`), write the output under the same API
directory (`android-35`, `android-36`, `android-37.0`), and set `SAR_API` to it (`35`, `36`, `37.0`) for
`create-avd.sh` and `clean-run.sh`. Use an emulator console port from 5554 to 5584 (the range adb watches).

```bash
image/run-emulator.sh --avd SAR --window
```

The base partition (`~/Library/Android/sar-images/sar-base.img`) is built once on any rooted arm64 emulator:

```bash
base/build-base.sh emulator-5580 debian-trixie-arm64-rootfs.tar.xz node-v22-linux-arm64.tar.xz out/
```

Developer loop without rebuilding the image: boot with `run-emulator.sh --writable`, then
`image/build-image.sh <serial>` once and `image/update-runtime.sh <serial> [--app]` after changes.
Full acceptance from a new device: `test/clean-run.sh NAME PORT sar-v11`.

The emulator's QEMU accepts no extra `-drive` disks, so `run-emulator.sh` attaches the base partition as the
emulator's legacy cache disk (Android 14 does not mount `/cache` on this image). On a device it is the `sar_base`
logical partition (`aosp/sar.mk`).

### Root module

Build the module zip (the same `sard`, `sar-exec` and system UI; the UI is signed with a module key created once in
`~/.cache/sar/keys/sar-module.*`, which every later update must reuse):

```bash
module/build-module.sh
```

The result is `out/sar-module-<version>.zip`. Install it with `sar-base.img` (built as above) as described in
[ROOT-INSTALL.md](ROOT-INSTALL.md). To run the acceptance suite against a module install, use a rooted arm64
emulator (for example one rooted with Magisk) with the module installed and the probe apps built
(`test/build-probes.sh`), then:

```bash
SAR_INSTALL=module SAR_SERIAL=emulator-5568 SAR_AVD=NAME SAR_PORT=5568 python3 test/acceptance.py
```

`SAR_INSTALL=module` makes the update scenario install a newer module and reboot instead of booting a newer system
image.

## Developer contract (1.0)

Newline-delimited JSON over `/dev/socket/sard` (apps) or `/run/sar/sar.sock` (inside an environment). An app
declares `<uses-permission android:name="org.sar.permission.USE_AGENT_RUNTIME"/>` to be compatible.

| Operation | Notes |
|---|---|
| `hello` | presence, contract version, device support, GUI and browser availability, whether the caller is compatible (FR-DEV-01) |
| `register`, `consent.request {waitMs}` | system-issued identity; system prompt if undecided. Ask while the app is in front (`not-in-foreground` otherwise). After the person has refused the app's dialogs twice in a row the answer carries `retryAfterMs` and no prompt is shown, whichever Agent name asks |
| `status` | lifecycle state (`consent-pending`, `denied`, `ready`, `running`, `paused`, `user-controlled`, `resource-limited`, `interrupted`, `unavailable`, `revoked`, `uninstalled`), tasks, sessions, GUI |
| `env.create` | create or return the environment (`created` tells which) |
| `exec {cmd\|argv, cwd, env, stdin, stream, timeoutMs}` | exit, stdout, stderr, truncation; `stream` sends stdin raw after the OK line |
| `task.start {name, argv, recovery: none\|rearm, key}`, `task.list`, `task.logs`, `task.cancel` | hosted tasks; same key → same in-flight task |
| `session.open/write/read/resize/close` | PTY sessions (at most 16 live per environment); reattach by name; `read {since}` reports dropped bytes |
| `gui.start/status/windows/capture/input/open/stop` | graphical session; `input.action` = move, click, drag, scroll, key, type. `url` is `http(s)://…` (a bare `host[:port]/path` means http), `data:…`, `about:blank`, or a file under `/home/agent`. `keys` are key names joined by `+`, separated by spaces (`ctrl+l`, `Return`). `x`, `y` are points on the screen, `button` 1–9, `count` 1–20, `dy`/`dx` scroll steps. During takeover everything but `gui.status` answers `user-controlled`, including a `type` that was under way |
| `connect {port}` | byte stream to 127.0.0.1:port inside the caller's own environment |
| `expose {port, browser}` / `accept` | the app serves a port inside its own environment (for example a phone-control server). The Agent's processes can connect; the browser cannot unless `browser: true` |
| `delete {waitMs}` | asks the person for confirmation through the system UI, under the rules of the consent prompt (app in front, one dialog per app, `retryAfterMs` after refusals) |

Errors: `denied`, `paused`, `user-controlled`, `resource-limited`, `unavailable`, `interrupted`,
`display-session-crashed`, `browser-crashed`, `unsupported`, `incompatible`, `not-in-foreground`, plus `not-found`,
`bad-request` and `failed`. A request line is at most 8 MiB (64 KiB before the person has allowed one of the app's
Agents); larger input goes through `exec` with `stream`. A command that ran and exited non-zero is a successful exec with a non-zero `exit`.

Inside an environment, `sar --help` lists the CLI (`sar gui capture --out f.png`, `sar gui click X Y`, `sar task start ...`).

## Example: SkyBot

![SkyBot on the System Agent Runtime: consent, automatic setup, a visual task with a real model, live view and
takeover, survival across swipe-away and restart, pause, revoke and delete](docs/media/skybot-sar-demo.gif)

*The capability demo (3× speed): 12 steps on a factory-fresh Android 14 device, recorded from the emulator's own
display. Steps: Agent Runtime in Settings › Apps, the system consent prompt, one tap on Allow and automatic setup,
a bot (DeepSeek) reading Hacker News in its own browser, the live Agent screen, takeover and hand back, swipe-away,
pause and resume, a restart with automatic recovery, revoke and delete, dark theme and Chinese.*

SkyBot (a Flutter app with a Node server, developed separately) uses the runtime when the phone has it (built into
the ROM or installed as a root module; the app sees no difference) and its older Termux setup otherwise. Its app detects the runtime, asks once, installs the server bundled in its APK into
the environment, starts it as a hosted task with `recovery: rearm`, reaches it through `connect`, and reads the
access token from the environment, so there is no pairing step. Inside the environment every bot gets browser
tools backed by `gui.*`. `examples/skybot/` has the end-to-end check and the script that records the capability
demo (12 steps on a factory-fresh device, rendered with `make_video.py`).

## Deviations and residual risks

- **Custom image from the stock build, not compiled from source.** `make-system-image.py` writes the runtime into the stock AOSP image's partitions; nothing in AOSP was recompiled (AOSP needs a Linux x86_64 build host). The Soong and product files in `Android.bp` and `aosp/` describe the source-tree build and are untested. The base partition rides on the emulator's cache disk.
- **SELinux.** The device stays enforcing; the new `sard` domain is permissive (in the system image and in the root module's `sepolicy.rule`), and processes inside environments run in it. A shipping build needs an enforcing rule set and a separate environment domain.
- **Root module.** The root framework (Magisk, KernelSU, APatch) and whoever holds the module signing key are trusted parties: they can change the runtime. The system UI is a privileged app rather than the system UID, so it has `INTERACT_ACROSS_USERS` (from its privileged-permission allowlist) but not the signature-only `INTERACT_ACROSS_USERS_FULL`: it identifies apps in other Android users, but a consent prompt for an app in another user opens in the user in front (untested). The base image is a file in `/data/sar` rather than a verified partition. A system update (OTA) usually removes root and with it the runtime until the phone is re-rooted; workspaces stay.
- **Kernel.** The stock GKI kernels of all four tested images (6.1.23, 6.6.30, 6.6.66, 6.12.81) have no PID or user namespaces. Isolation therefore rests on per-environment UIDs, mount and network namespaces and `hidepid` (the Android app-sandbox model), and Chromium runs its setuid sandbox without a PID namespace (seccomp-bpf layer intact). `aosp/kernel/sar.config` enables both in a device kernel; the runtime itself does not yet create them for environments.
- **Network parity is routing and DNS only.** An Agent's traffic is forwarded, not sent by the app, so it is not
  counted in the app's data usage, and Data Saver, metered-network and per-app background network restrictions do
  not apply to it. Android's Private DNS setting is not applied inside environments. Environments are IPv4 only
  (IPv6-only mobile networks with 464XLAT are untested). The local network is reachable; on Android 17, which adds a
  local-network permission (`ACCESS_LOCAL_NETWORK`, enforced per app UID), that holds even if the app lacks it.
- **Environments use system UIDs.** Their UIDs come from the OEM-reserved system AID block, so netd does not apply
  Doze, standby or background network restrictions to them; the runtime's own power policy (thermal and emergency
  battery pauses, a wake lock only while hosted work runs) is what limits them. They hold no binder or framework
  access, so the "system" status matters only to netd. A device whose vendor AIDs use 5000–5999 must move the block
  (`persist.sar.uid_base`, 5000–9490). The runtime refuses an environment whose UIDs another process already
  uses, but it cannot see a UID that is reserved and idle: the integrator must pick a free block.
- **Root is a system caller.** UID 0 may use system operations (maintenance, acceptance tooling). Root already controls the device.
- **The browser shares the Agent's loopback.** The graphical session is in the environment's network namespace so
  that the browser can open what the Agent serves on 127.0.0.1. A web page the Agent visits can therefore try to
  reach the Agent's own local services (a form post, a WebSocket, DNS rebinding): those must authenticate, as on a
  desktop. Ports the app exposes are closed to the browser (see "How it works").
- **The Agent drives the browser.** It can read whatever the browser can show, including the session a person
  signed into during takeover (not what they typed, and not the screen while they were in control). The browser's
  own tools show it too (the developer tools list a site's cookies). Keeping the browser's files out of the
  Agent's reach (no links followed, no `file://` outside its home) stops the Agent copying the profile wholesale;
  it does not change this: a person who signs in hands that session to the Agent. The link rule needs Linux 5.10
  (`nosymfollow`); on an older kernel `sard` logs that the browser can follow the Agent's links.
- **Who is "in front".** `sard` reads this from the kernel's view of processes (the top-app cpuset), not from the
  window manager: an input method bound to the top app counts as in front, the second app of a split screen does
  not. On a kernel without that cpuset the test is `oom_score_adj` 0, which an app also has for the moment it
  runs a broadcast receiver, and keeps when the screen goes off over it.
- **No system-call filter, real `/sys`.** Processes in an environment run without a seccomp filter and see the
  device's `sysfs` read-only; the kernel's attack surface there is larger than an app's. Together with the
  permissive domain this is the main gap to a shipping build.
- **Power policy is a first cut.** A wake lock is held for as long as hosted work is live (a long-running server
  task keeps the phone awake), the overheating check reads every thermal zone against one fixed threshold, there
  are no CPU, I/O or process-count limits per environment beyond the memory ceiling and `RLIMIT_NPROC`, and
  environment processes run at `oom_score_adj` 200. Not tuned on phone hardware.
- **Secondary Android users.** The daemon accepts the system UI of the primary user only; package events and the
  delete confirmation are not handled per user. Isolation between users is tested, managing Agents from a
  secondary user is not supported.
- **Storage.** Volumes are sparse ext4 images on `/data`: deleted files are not trimmed back, volumes are not
  checked with `e2fsck` before mounting, and they are not unmounted at shutdown (the data is synced).
- **Browser updates.** Chromium ships in the read-only base image; updating it means a new base image.
- **App-side forwarders.** If an app forwards an environment port to a loopback port in its own process (SkyBot does), other apps on the phone can reach that port; the service behind it must authenticate. Environments themselves are not reachable.
- **Not measured: the 24-hour runs (A-24H).** Continuity was measured for minutes (screen off, Doze forced, on battery and plugged in). The 24-hour targets stay open until the support matrix is frozen (OD-02).
- **Thermal and emergency battery pauses** are implemented in code but were not driven by the acceptance suite.
- **Second-user consent UI.** Isolation between Android users is tested; showing the consent prompt for a secondary user was not.
- **Open decisions.** OD-01 (orphan retention): data is kept until the person deletes it. OD-02 (support matrix): the defaults are `persist.sar.*` (8 GB volume, 3 GB memory, 8 environments per user, 1024 processes, 5 s revoke bound). OD-03 (page set): the fixtures in `test/fixtures.py` plus `https://example.com/`. (OD-xx are open decisions from the requirements.)

## License and redistribution

The code in this repository is licensed under the [Apache License 2.0](LICENSE).

Built images are deliberately not published. The stock emulator image that `make-system-image.py` patches comes
from Google's SDK repository under the Android SDK License Agreement, and it contains the GPLv2 Linux kernel; the
base partition contains Debian, Node.js and Chromium under their own licenses. Each user builds both from their
own downloads with the scripts here. If you distribute images you build, you take on those licenses' terms.
