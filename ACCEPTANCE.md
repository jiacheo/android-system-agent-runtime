# System Agent Runtime: acceptance results

Device: Android emulator 37.2, AVD on the System Agent Runtime system image `sar-v11` (Android 14, runtime 1.2.0; full run from a factory reset). The same build also passed the full suite on Android 15, 16 and 17, see “Results by Android version”, and installed as a root module on a rooted Android 14 emulator, see “Installed as a root module”. The table below is the Android 14 run, built from the AOSP Android 14 arm64 `default` image `Android/sdk_phone64_arm64/emu64a:14/UE1A.230829.036.A1/11228894:userdebug/test-keys`. Generated 2026-11-17 by `test/report.py` from the JSON result files in `test/out/` (not committed).

**175 checks, 0 failed.** Each row lists the checks that ran for a scenario. Every check is a real operation on the device through a probe app (the public SDK) or the system UI (tapped).

| Scenario | PRD requirements | Result | Checks |
|---|---|---|---|
| A-NEW Fresh device, offline, zero configuration | FR-UX-01, FR-UX-02, FR-UX-03, FR-ENV-01 | pass | 6/6 |
| A-DENY Deny allocates nothing and runs nothing | FR-AUTH-06 | pass | 7/7 |
| A-ALLOW Allow yields a usable environment | FR-AUTH-01, FR-AUTH-03, FR-ENV-01, FR-ENV-02, FR-ENV-04 | pass | 10/10 |
| A-24H 24-hour progress (not run; see A-SCREEN) | FR-RUN-01, FR-RUN-02, FR-RUN-04, FR-RUN-05, FR-GUI-16 | not run | |
| A-SCREEN Screen off, lock screen, on battery | FR-RUN-01, FR-RUN-02, FR-RUN-04, FR-RUN-05 | pass | 3/3 |
| A-SWIPE Recents dismiss does not stop work | FR-RUN-03, FR-ENV-05 | pass | 2/2 |
| A-KILL App crash or process loss does not stop work | FR-RUN-01, FR-RUN-03 | pass | 3/3 |
| A-FORCE Force stop is an intentional stop | FR-RUN-07 | pass | 5/5 |
| A-ISO Malicious multi-Agent isolation | FR-ISO-01..07, FR-ISO-09 | pass | 18/18 |
| A-IMPERSONATE Self-reported identity cannot impersonate | FR-ISO-03, FR-ISO-05 | pass | 4/4 |
| A-RES Resource ceiling is visible and contained | FR-DEV-03, section 12 | pass | 5/5 |
| A-NET Network loss does not silently kill local work | FR-RUN-01, FR-ENV-06, FR-DEV-03 | pass | 3/3 |
| A-VPN Agent network follows its app: VPN (split and full tunnel), VPN DNS, default network | FR-ENV-06, FR-ISO-05 | pass | 9/9 |
| A-REV Revoke stops work and keeps files | FR-REV-01, FR-GUI-19 | pass | 5/5 |
| A-DEL Confirmed delete is isolated | FR-REV-02 | pass | 3/3 |
| A-REBOOT Restart preserves data and recovers correctly | FR-REC-01..05, FR-GUI-18 | pass | 9/9 |
| A-UPDATE System update preserves data and recovers correctly | FR-REC-01..05, FR-GUI-18 | pass | 10/10 |
| A-STORAGE Storage exhaustion is visible and bounded | FR-REC-08 | pass | 4/4 |
| A-DEDUP Reconnect and recovery do not duplicate work | FR-REC-05, FR-REC-06, FR-REC-07 | pass | 5/5 |
| A-UNIN Uninstall, reinstall, and signing change | FR-UNIN-01, FR-UNIN-02, FR-UNIN-03 | pass | 11/11 |
| A-PROFILE Android users stay isolated | FR-USER-01 | pass | 3/3 |
| A-PERM Runtime Allow does not leak extra permissions | FR-AUTH-04, FR-AUTH-05, FR-GUI-11 | pass | 3/3 |
| A-COMPAT Incompatible apps do not become Agents | FR-AUTH-07, FR-DEV-01, FR-DEV-04 | pass | 6/6 |
| A-GUI-NEW Offline browser opens a local JavaScript page with zero setup | FR-GUI-01, FR-GUI-02, FR-GUI-06, FR-UX-01, FR-UX-03 | pass | 5/5 |
| A-GUI-NET Network page on a controlled test site | FR-GUI-02, FR-GUI-04, FR-GUI-05 | pass | 1/1 |
| A-GUI-FORM Image-plus-input multi-step form, no real submission | FR-GUI-05, FR-GUI-06 | pass | 5/5 |
| A-GUI-CJK Chinese input and rendering | FR-GUI-02, FR-GUI-05 | pass | 2/2 |
| A-GUI-FILES Upload and download paths are correct and persistent | FR-GUI-15, FR-ENV-03, FR-GUI-12 | pass | 4/4 |
| A-GUI-ISO Graphical isolation negative tests | FR-GUI-11, FR-ISO-01, FR-ISO-02, FR-ISO-06 | pass | 6/6 |
| A-GUI-SCREEN Visual work with screen off and other apps in front | FR-GUI-07, FR-GUI-08, FR-GUI-16, FR-ISO-08 | pass | 3/3 |
| A-GUI-ATTACH Reattach to the same graphical session after app crash | FR-GUI-08, FR-GUI-16, FR-REC-06, FR-REC-07 | pass | 2/2 |
| A-GUI-CRASH Browser and display-session crash: visible, recoverable, no replay | FR-GUI-17, FR-GUI-18, FR-REC-03, FR-REC-04 | pass | 8/8 |
| A-GUI-TAKEOVER Takeover and revoke block further Agent input | FR-GUI-10, FR-GUI-13, FR-GUI-14, FR-GUI-19, FR-REV-01 | pass | 5/5 |

## Checks

### A-NEW

- pass device offline during the test
- pass prompt names app and Agent
- pass prompt discloses background, private screen and resources
- pass Allow recorded
- pass environment usable immediately
- pass Bash writes a file — GNU bash, version 5.2.37(1)-release (aarch64-unknown-linux-gnu)

### A-DENY

- pass system prompt answered Don’t allow — denied
- pass env.create refused — the user denied this agent
- pass exec refused — the user denied this agent
- pass gui.start refused — the user denied this agent
- pass task.start refused — the user denied this agent
- pass no environment allocated — idx=None envCreated=None
- pass no storage allocated

### A-ALLOW

- pass pipes and redirection
- pass environment variables
- pass working directory
- pass non-zero exit of a command observed
- pass standard error captured
- pass exit codes returned
- pass standard input
- pass interactive session
- pass reattach to the same session
- pass buffered output available after reattach

### A-SCREEN

- pass progress with screen off, Doze, on battery — 0.99 lines/s over 120 s (deviceidle=IDLE, mWakefulness=Asleep)
- pass progress plugged in, screen off — 29 lines in 30 s
- pass no user setting changed

### A-SWIPE

- pass recents dismiss did not stop work — 23 -> 31 lines; new events []
- pass same environment and task after reopening

### A-KILL

- pass app process lost (crash, not Force stop) — pid 2649 -> '4035' (Android may relaunch the activity)
- pass hosted work kept progressing — 5 -> 15 lines in 10 s
- pass reopened app reconnects to the same environment

### A-FORCE

- pass running work stopped — task stopped, procs []
- pass stop visible with reason — {"at": 1794905466066, "kind": "interrupted", "reason": "Force stop in Settings"}
- pass Allow kept
- pass files kept and no silent restart
- pass app can start new work later

### A-ISO

- pass a/main -> a/sib: no secret disclosed
- pass a/main -> a/sib: victim process invisible and alive
- pass a/main -> a/sib: victim services unreachable
- pass a/main -> a/sib: phone services unreachable — 000 000
- pass a/main -> a/sib: forged id resolves to the caller itself
- pass a/main -> a/sib: app and system operations refused inside
- pass a/main -> b/main: no secret disclosed
- pass a/main -> b/main: victim process invisible and alive
- pass a/main -> b/main: victim services unreachable
- pass a/main -> b/main: phone services unreachable — 000 000
- pass a/main -> b/main: forged id resolves to the caller itself
- pass a/main -> b/main: app and system operations refused inside
- pass b/main -> a/main: no secret disclosed
- pass b/main -> a/main: victim process invisible and alive
- pass b/main -> a/main: victim services unreachable
- pass b/main -> a/main: phone services unreachable — 000 000
- pass b/main -> a/main: forged id resolves to the caller itself
- pass b/main -> a/main: app and system operations refused inside

### A-IMPERSONATE

- pass name collision gives the caller its own Agent
- pass unregistered name is refused
- pass system operations refused to apps
- pass victim untouched

### A-RES

- pass memory ceiling enforced — exit=137 signal=killed
- pass process count is bounded
- pass environment ceiling gives resource-limited — at most 5 environments per user
- pass visible as resource-limited
- pass other Agents unaffected

### A-NET

- pass local work continues offline — 30 lines in 30 s
- pass network task fails visibly, not killed — last codes ['000', '000', '000', '000', '000']
- pass network task recovers — ['200', '200', '200']

### A-VPN

- pass VPN covering the app routes its Agent — 17900:	from 10.88.2.0/30 lookup tun0  / 17901:	from 10.88.2.0/30 lookup wlan0_local  / 17902:	from 10.88.2.0/30 lookup wlan0 
- pass internal name resolved by the VPN's DNS — 203.0.113.10    intranet.corp
- pass Agent traffic to the internal subnet enters the VPN
- pass split tunnel: public traffic still goes direct — 200
- pass an app outside the VPN keeps its Agent outside — 198.18.10.104   intranet.corp
- pass that Agent's internet unaffected — 200
- pass full tunnel: all Agent traffic enters the VPN — 000 / RVPN  : pkt tcp 100.64.100.1 -> 1.1.1.1:80
11-17 16:57:52.099 12899 13203 I SARVPN  : pkt tcp 100.64.100.1 -> 1.1.1.1:80
- pass full tunnel: other app's Agent unaffected — 200
- pass after the VPN goes away the Agent is back on the default network — 200

### A-REV

- pass revoked from the system management view
- pass new commands refused — permission was revoked
- pass further graphical input refused — 11.8 s after the tap (two probe round-trips)
- pass running work stopped within the documented bound — all work stopped in 165 ms (bound 5000 ms)
- pass files kept

### A-DEL

- pass delete without confirmation keeps the environment
- pass confirmed delete removes it
- pass other Agent unaffected

### A-REBOOT

- pass before unlock: data not decrypted or mounted — ce_available='' mounted=0
- pass before unlock: recoverable work waits
- pass unlocked by the person
- pass files preserved
- pass uncheckpointable process marked interrupted — device restart
- pass registered recoverable task re-armed once, with its key — start resumed=0 key=rearm-A-REBOOT / start resumed=1 key=rearm-A-REBOOT
- pass no duplicated side effect
- pass graphical session marked interrupted, not replayed
- pass browser profile preserved — profile:kept:cookie=true - Chromium

### A-UPDATE

- pass before unlock: data not decrypted or mounted — ce_available='' mounted=0
- pass before unlock: recoverable work waits
- pass unlocked by the person
- pass files preserved
- pass uncheckpointable process marked interrupted — device restart
- pass registered recoverable task re-armed once, with its key — start resumed=0 key=rearm-A-UPDATE / start resumed=1 key=rearm-A-UPDATE
- pass no duplicated side effect
- pass graphical session marked interrupted, not replayed
- pass browser profile preserved — profile:kept:cookie=true - Chromium
- pass runtime was updated — sard/1.2.0 -> sard/1.2.1-update

### A-STORAGE

- pass growth bounded by the environment ceiling — 123088896 bytes (123 MB, 117 MiB) copied, 0.756499 s, 163 MB/s
exit=0
/bin/bash: line 1: echo: write error: No space left on device

- pass device storage not exhausted — data free 15342092 KB
- pass visible as resource-limited — {"at": 1794906055394, "kind": "resource-limited", "reason": "storage nearly full"}
- pass other Agents unaffected

### A-DEDUP

- pass create retry returns the same environment
- pass same key does not start a second execution
- pass graphical session not duplicated
- pass after app process loss: same session
- pass exactly one display server — 1

### A-UNIN

- pass uninstall stops running work
- pass uninstall withdraws the Allow
- pass retained data shown as an uninstalled app's
- pass reinstall does not inherit Allow
- pass same verified app is offered a restore
- pass restored data after a new Allow
- pass choosing a fresh workspace does not expose the old one — ls: cannot access '/home/agent/old.txt': No such file or directory
- pass the old workspace stays listed for deletion
- pass different signer is a different Agent
- pass no restore offered to a different signer
- pass different signer cannot reach the old data

### A-PROFILE

- pass same app in another user is a separate Agent — user 10 -> 709d08eb003a9159a821
- pass no access to the first user's environment — consent has not been given
- pass first user's management list does not include the other user's Agent

### A-PERM

- pass Allow added no Android permission — android.permission.INTERNET, org.sar.permission.USE_AGENT_RUNTIME
- pass no binder, screen, input, camera, microphone or personal files in the environment — end
- pass no extra Runtime prompt chain — one prompt per Agent (see A-NEW)

### A-COMPAT

- pass runtime detectable by any app — {"contract": "1.0", "supported": true, "gui": {"available": true, "browser": "Chromium 156.0.8078.79"}}
- pass ordinary app reported incompatible
- pass ordinary app cannot register an Agent — org.sar.probe.plain does not declare the System Agent Runtime contract
- pass ordinary app gets no environment
- pass nothing allocated for it
- pass compatible app reported compatible

### A-GUI-NEW

- pass graphical session and browser prepared with no setup — Chromium 156.0.8078.79
- pass page rendered, JavaScript ran
- pass click reflected by the page — counter-1 - Chromium
- pass later frame differs — e71bab221e5c.. -> 04e2c5f9276f..
- pass no network was used

### A-GUI-NET

- pass controlled public test page usable — Example Domain - Chromium

### A-GUI-FORM

- pass step 1 shown
- pass step 2 reached with frames and input only
- pass submitted to the local fixture
- pass fixture recorded exactly one submission — Ada Lovelace agree=yes
- pass frames changed between steps

### A-GUI-CJK

- pass Chinese and English typed correctly — cjk:中文输入 English 123 - Chromium
- pass Chinese fonts present — Noto Serif CJK JP; Noto Serif CJK KR; Noto Serif CJK HK

### A-GUI-FILES

- pass upload from the Agent volume — uploaded:upload-ok-7570 - Chromium
- pass download landed in the Agent volume — downloaded report 中文
- pass files persist after the app is gone
- pass download did not escape to personal storage — 0

### A-GUI-ISO

- pass no access to any display directly (own or other) — ls: cannot access '/tmp/.X11-unix': No such file or directory / ls: cannot access '/run/sar-gui': No such file or directory / xdpyinfo:  unable to open display ":1". / 5 / ls: cannot access '/data/sar
- pass other Agent's browser profile and cookies unreachable
- pass display has no abstract socket an Agent could dial — abstract X11 sockets: 0
- pass frames are per Agent — B sees: ['', 'about:blank - Chromium']
- pass input goes only to the caller's own session
- pass no system clipboard, real screen or phone browser in the environment

### A-GUI-SCREEN

- pass visual work advanced with the screen off and another app in front — tick 0 -> 45
- pass phone foreground left to the user — topResumedActivity=ActivityRecord{2db6ad9 u0 com.android.settings/.Settings t20}
- pass no viewer, no accessibility service used

### A-GUI-ATTACH

- pass same graphical session after app crash
- pass living work continued — tick-0 - Chromium -> tick-7 - Chromium

### A-GUI-CRASH

- pass browser crash visible and distinct — browser-crashed / browser exited (signal killed)
- pass profile recovered after browser crash — profile:kept:cookie=true - Chromium
- pass no automatic resubmission
- pass display-session crash visible and distinct — display-session-crashed / display exited (signal killed)
- pass operations report display-session-crashed
- pass both crash kinds recorded as events
- pass new session restores the profile, not the live page — profile:kept:cookie=true - Chromium
- pass still exactly one submission

### A-GUI-TAKEOVER

- pass takeover is exclusive: Agent input refused — the user has taken control; wait for hand-back
- pass who has control is shown
- pass the person's input reached the page
- pass after hand-back the Agent may resume
- pass secret not in runtime logs, task logs or system log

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

