## Results by Android version

One build of the runtime (`sard` 1.2.0, the Material 3 system app) was written into the stock AOSP arm64 `default`
emulator image of each version and accepted with `test/clean-run.sh` on a new device: first boot (factory
state), factory reset (`-wipe-data`; the runtime survives because it is part of the system), then every scenario in
order on that one device. Emulator 37.2, SELinux enforcing, no developer overlay.

| Android | Stock image (build) | Kernel | SAR image | Result |
|---|---|---|---|---|
| 14 (API 34) | `UE1A.230829.036.A1` (`arm64-v8a-34_r04`) | 6.1.23-android14 | `sar-v11` | 175 checks, 0 failed |
| 15 (API 35) | `AE3A.240806.019` (`arm64-v8a-35_r02`) | 6.6.30-android15 | `sar-a15h` | 175 checks, 0 failed |
| 16 (API 36) | `BE2A.250530.026.D1` (`arm64-v8a-36_r02`) | 6.6.66-android15 | `sar-a16e` | 175 checks, 0 failed |
| 17 (API 37) | `CE2A.260420.051.A3` (`arm64-v8a-37.0_r06`) | 6.12.81-android16 | `sar-a17` | 175 checks: 173 in the full run, the 2 others in a re-run (see below) |

The detailed table above is the Android 14 run. The other runs' evidence files are kept in `test/out/` with
it (not committed).

### Installed as a root module

The same runtime (`sard` 1.2.0, the same system app source) packaged by `module/build-module.sh` and installed with
`magisk --install-module` on an Android 14 emulator (`arm64-v8a-34_r04`, kernel 6.1.23) rooted with Magisk 26.4
(rootAVD), SELinux enforcing; run with `SAR_INSTALL=module`. Differences from the system image: the system app is a
privileged app instead of the system UID, `sard` is started by the module's `service.sh`, and the base image is
`/data/sar/sar-base.img`. Not from a factory reset: the emulator had been used for earlier runs.

| Run | Result |
|---|---|
| Full suite | 175 checks: A-STORAGE and A-UNIN failed because of workspaces left by earlier runs (A-STORAGE stopped early, so 3 of its checks did not run); every other check passed |
| A-STORAGE and A-UNIN re-run from a clean state | 25 of 25 checks passed |

A-UPDATE ran as a module update (1.2.0 → 1.2.1, new module zip, reboot) and A-PROFILE with a second Android user.
Two problems found while building the module were fixed before these runs: the privileged app could not identify
apps in a second Android user (it now gets `INTERACT_ACROSS_USERS` from the module's privileged-permission
allowlist), and A-GUI-TAKEOVER read the page title before all the typed text had arrived (a test race). In the first
full run one app request got no reply while the runtime was idle; it did not happen in about ten later runs of the
same steps, and its cause is unknown. Real phones, KernelSU, APatch, newer Magisk and rooted Android 15–17 were not
tested. Install guide: `ROOT-INSTALL.md`.

### What changed to support Android 15, 16 and 17

- **Environment UIDs (Android 15).** Android 15 enables netd's eBPF `BACKGROUND` firewall chain, an allow-list that
  drops egress from non-system UIDs that ActivityManager has not allow-listed. Environments ran as 70000+2n, app-range
  UIDs nothing allow-lists, so they had no network. Environments now use Android's OEM-reserved system AID block
  (default 5000+2n, `persist.sar.uid_base`), which netd passes through its allow-list chains. Workspaces created
  under the old UIDs are re-owned once when they mount (checked by moving a device with runtime-1.0 data to the new
  image: 331 entries re-owned from 70008/70009 to 5008/5009, files intact, network working).
- **Memory cgroup (Android 16, 17).** The memory controller moved from cgroup v1 (`/dev/memcg`) to the cgroup v2
  hierarchy; `/dev/memcg` is an empty directory there and every process start failed. The runtime detects which one
  is mounted; on cgroup v2 the environment's own cgroup carries `memory.max` with `memory.swap.max = 0`.
- **Product SELinux files (Android 16, 17).** Releases ship (empty) `product_sepolicy.cil` and
  `product_file_contexts`; the image builder merges the runtime's policy into existing files.
- **Android 17** needed no runtime change: the 6.12 kernel has every required feature, memory is cgroup v2 as on 16,
  and the firewall chain is on as since 15.

### Network: an Agent's network is its app's network

New in this build (scenario A-VPN, run on every version): `sard` copies, for each environment, the policy-routing
rules Android applies to the owning app's UID, in Android's order, keyed on the environment's subnet; the system app
reports network changes as they happen, and a 15 s refresh is the fallback. Resolvers are the DNS servers of those
networks, a VPN's first, which the system app reads from the framework (sard cannot: SELinux stops system_server
writing into sard's pipes, so its earlier `dumpsys` reads always came back empty and it fell back to public DNS). A
test VPN (`probe-vpn`, a real `VpnService`) covering one probe app shows: split tunnel (the internal name
resolved by the VPN's DNS, internal traffic into the VPN, public traffic direct), full tunnel (every packet of that
app's Agent into the VPN), the other app's Agent outside the VPN, and the Agent back on the default network when the
VPN goes away.

### Test fixes in this round

- **The probe app was frozen by Android.** The probe moves itself to the background while a request runs (it plays
  an app that left), and Android's cached-app freezer stops it after a few seconds: a reply arriving later sat
  unread until the next request thawed it, so a slow request (a click Chromium holds up, a long command) timed out at
  random in about one scenario per run. Shown directly: a 25 s command's reply appeared only when the app was brought
  back (`am_freeze` / `am_unfreeze`). The harness now keeps the probes unfrozen (`am unfreeze --sticky`); the same
  command then replies on time while the app stays in the background. When a reply still times out, the harness
  saves sard's goroutine stacks (sard writes them on SIGUSR1), the probe's freezer state and the late reply.
- **Emulator restarts.** `clean-run.sh` and the update scenario relaunched the emulator after a fixed pause; under
  load the old instance was still exiting and the new one refused to start ("multiple emulators with the same AVD").
  They now wait for the old process to exit (and stop it after 90 s); waiting for boot times out instead of hanging.
  Runs use console ports in adb's emulator range (5554–5584).
- **A-GUI-TAKEOVER on Android 17.** adbd now logs every shell command it runs, including the harness's
  `input text <secret>` (how the test plays the person typing). Those lines, like the probe's own, are the harness's
  traces, not the system's, and are excluded; the runtime, task and system logs contain no secret. Re-run: 5/5.
- **A-PERM on Android 17.** Android 17 grants the new `ACCESS_LOCAL_NETWORK` to apps that hold INTERNET. The check
  now compares the Agent app with the same app that never used the runtime (`probe-plain`), so permissions the
  platform grants by itself are not counted against the runtime. Re-run: 3/3.
- **A-DEL**, **A-GUI-CRASH** (earlier in this round): the delete helper recognises the Agent page after Cancel; the
  crash test waits until localStorage is on disk before crashing the browser.

People's actions were done by tapping the real system UI:
- "Allow" and "Don’t allow" in the consent prompt.
- In Agent Runtime: opening an Agent from the list, then Revoke, Delete workspace (and its confirmation), and View
  screen. In the viewer: Take control, Send and Hand back.
- The PIN unlock after restarts.

Apps were played by the probe APKs (`test/build-probes.sh`). They are two different apps, the same app re-signed with another key, an ordinary app without the contract, and a test VPN.

Scripted visual agent. In the GUI form, CJK, files and crash scenarios, the test script is the "Agent": it decides from frames, window titles and fixture layouts, and acts only through `gui.capture` and `gui.input`. A real model doing the same is shown in the SkyBot section below and in the demo video (`examples/skybot/`).

## Example app: SkyBot on the runtime (end to end)

[SkyBot](examples/skybot/) is a separate Agent app (Flutter client, Node server) that runs its whole backend on the runtime. Its scripts are in `examples/skybot/`.

On a factory-fresh Android 14 device (`examples/skybot/demo.py`, recorded, runtime 1.0 with the Material 3 UI), the SkyBot APK was installed and opened:
- **Setup.** One system prompt ("Allow SkyBot to run an Agent?") was tapped Allow. The app then did the rest by itself: it installed the bundled server into its environment, started it as hosted task `skybot-server` (`recovery: rearm`), forwarded `127.0.0.1:8787`, and paired automatically. No Termux, no pairing code, no settings.
- **Server inside the environment.** `/health` reports `sandbox: true`, and the `skybrowser` MCP is registered for the bots.
- **Visual task with the real model.** A DeepSeek key was set through the API, never logged. The bot was asked in the chat to open a web page in its sandbox browser and report what it read from a screenshot. It answered from the frame.
- **Takeover.** From Agent Runtime › SkyBot › View screen, the person took control, typed a URL into the Agent's browser, and handed back.
- **Survives the app and a restart.** The server kept running after the app was swiped away. After a device restart it was re-armed by the runtime without opening the app.

SkyBot itself was not re-run on Android 15, 16 or 17; the runtime contract it uses is covered there by the suite.

## Not covered by these runs

- **A-24H** (24-hour continuous progress, battery and plugged-in, with a graphical variant) was not run. A-SCREEN measured minutes, not hours: screen off, Doze forced to IDLE, on battery and plugged in. The 24-hour target belongs to the frozen support matrix (OD-02).
- Thermal and emergency-battery pauses are implemented but were not triggered.
- The consent prompt for a secondary Android user was not shown; only isolation between users was tested.
- These results are from the emulator only (system images and a Magisk-rooted emulator), not from phone hardware.
