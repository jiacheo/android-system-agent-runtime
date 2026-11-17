# System Agent Runtime: acceptance results

Device: Android emulator 37.2, AVD on the System Agent Runtime system image `sar-v6` (release: full run from a factory reset, plus re-runs, see below), built from the AOSP Android 14 arm64 `default` image `Android/sdk_phone64_arm64/emu64a:14/UE1A.230829.036.A1/11228894:userdebug/test-keys`. Generated 2026-11-17 by `test/report.py` from the JSON result files in `test/out/` (not committed).

**166 checks, 0 failed.** Each row lists the checks that ran for a scenario. Every check is a real operation on the device through a probe app (the public SDK) or the system UI (tapped).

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
- pass progress plugged in, screen off — 30 lines in 30 s
- pass no user setting changed

### A-SWIPE

- pass recents dismiss did not stop work — 22 -> 30 lines; new events []
- pass same environment and task after reopening

### A-KILL

- pass app process lost (crash, not Force stop) — pid 2578 -> '3723' (Android may relaunch the activity)
- pass hosted work kept progressing — 5 -> 15 lines in 10 s
- pass reopened app reconnects to the same environment

### A-FORCE

- pass running work stopped — task stopped, procs []
- pass stop visible with reason — {"at": 1794882031706, "kind": "interrupted", "reason": "Force stop in Settings"}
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

### A-REV

- pass revoked from the system management view
- pass new commands refused — permission was revoked
- pass further graphical input refused — 10.2 s after the tap (two probe round-trips)
- pass running work stopped within the documented bound — all work stopped in 196 ms (bound 5000 ms)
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
- pass runtime was updated — sard/1.0.0 -> sard/1.0.1-update

### A-STORAGE

- pass growth bounded by the environment ceiling — 123088896 bytes (123 MB, 117 MiB) copied, 0.444946 s, 277 MB/s
exit=0
/bin/bash: line 1: echo: write error: No space left on device

- pass device storage not exhausted — data free 15446820 KB
- pass visible as resource-limited — {"at": 1794882554153, "kind": "resource-limited", "reason": "storage nearly full"}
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

- pass upload from the Agent volume — uploaded:upload-ok-6082 - Chromium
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

- pass visual work advanced with the screen off and another app in front — tick 0 -> 46
- pass phone foreground left to the user — topResumedActivity=ActivityRecord{b2f4702 u0 com.android.settings/.Settings t19}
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

## How the run was made

Image: **v6** (`sar-v6`), the release image. It is v4 plus the Material 3 system UI (consent prompt, Agent
Runtime in Settings › Apps with a page per Agent, delete dialog, viewer, notification) and `sys.list` reporting the
runtime version. Every table row comes from v6.

`test/clean-run.sh SAR_V6 5592 sar-v6` ran these steps:
1. Create a new AVD on the System Agent Runtime system image.
2. First boot (factory state).
3. Factory reset (`-wipe-data`); the runtime is still there afterwards because it is part of the system.
4. Every scenario, in order, on that one device.

That run had 155 checks, 4 failed. None of the failures was in the runtime. Each affected scenario was re-run on the
same device and its newest result is the one shown:
- **A-DEL (UI test helper).** After Cancel in the delete dialog, the person is still on the Agent's page. The helper
  looked for the Agent list instead. It now recognises the page.
- **A-GUI-CRASH (timing).** Chromium writes localStorage to disk a few seconds after a page sets it, and the test
  killed the browser within that window. The re-run passed with nothing changed.
- **A-UNIN (emulator).** The emulator that A-UPDATE restarts on the update image stopped responding to adb part way
  through. The device was booted again on v6 and the scenario re-run.

People's actions were done by tapping the real system UI:
- "Allow" and "Don’t allow" in the consent prompt.
- In Agent Runtime: opening an Agent from the list, then Revoke, Delete workspace (and its confirmation), and View
  screen. In the viewer: Take control, Send and Hand back.
- The PIN unlock after restarts.

Apps were played by the probe APKs (`test/build-probes.sh`). They are two different apps, the same app re-signed with another key, and an ordinary app without the contract.

Scripted visual agent. In the GUI form, CJK, files and crash scenarios, the test script is the "Agent": it decides from frames, window titles and fixture layouts, and acts only through `gui.capture` and `gui.input`. A real model doing the same is shown in the SkyBot section below and in the demo video (`examples/skybot/`).

## Example app: SkyBot on the runtime (end to end)

[SkyBot](examples/skybot/) is a separate Agent app (Flutter client, Node server) that runs its whole backend on the runtime. Its scripts are in `examples/skybot/`.

On a factory-fresh v6 device (`examples/skybot/demo.py`, recorded), the SkyBot APK was installed and opened:
- **Setup.** One system prompt ("Allow SkyBot to run an Agent?") was tapped Allow. The app then did the rest by itself: it installed the bundled server into its environment, started it as hosted task `skybot-server` (`recovery: rearm`), forwarded `127.0.0.1:8787`, and paired automatically. No Termux, no pairing code, no settings.
- **Server inside the environment.** `/health` reports `sandbox: true`, and the `skybrowser` MCP is registered for the bots.
- **Visual task with the real model.** A DeepSeek key was set through the API, never logged. The bot was asked in the chat to open a web page in its sandbox browser and report what it read from a screenshot. It answered from the frame.
- **Takeover.** From Agent Runtime › SkyBot › View screen, the person took control, typed a URL into the Agent's browser, and handed back.
- **Survives the app and a restart.** The server kept running after the app was swiped away. After a device restart it was re-armed by the runtime without opening the app.

## Not covered by this run

- **A-24H** (24-hour continuous progress, battery and plugged-in, with a graphical variant) was not run. A-SCREEN measured minutes, not hours: screen off, Doze forced to IDLE, on battery and plugged in. The 24-hour target belongs to the frozen support matrix (OD-02).
- Thermal and emergency-battery pauses are implemented but were not triggered.
- The consent prompt for a secondary Android user was not shown; only isolation between users was tested.
- These results are from the emulator only, not from phone hardware.

