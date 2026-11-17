## Results by Android version

One build of the runtime (`sard` 1.1.0, the Material 3 system app) was written into the stock AOSP arm64 `default`
emulator image of each version and accepted with `test/clean-run.sh` on a new device: first boot (factory
state), factory reset (`-wipe-data`; the runtime survives because it is part of the system), then every scenario in
order on that one device. Emulator 37.2, SELinux enforcing, no developer overlay.

| Android | Stock image (build) | Kernel | SAR image | Result |
|---|---|---|---|---|
| 14 (API 34) | `UE1A.230829.036.A1` (`arm64-v8a-34_r04`) | 6.1.23-android14 | `sar-v8` | 166 checks, 0 failed |
| 15 (API 35) | `AE3A.240806.019` (`arm64-v8a-35_r02`) | 6.6.30-android15 | `sar-a15c` | 166 checks, 0 failed |
| 16 (API 36) | `BE2A.250530.026.D1` (`arm64-v8a-36_r02`) | 6.6.66-android15 | `sar-a16b` | 166 checks, 0 failed |

The detailed table above is the Android 14 run. The other two runs' evidence files are kept in `test/out/`
with the Android 14 one (not committed).

### What changed to support Android 15 and 16

- **Environment UIDs (Android 15).** Android 15 enables netd's eBPF `BACKGROUND` firewall chain, an allow-list that
  drops egress from non-system UIDs that ActivityManager has not allow-listed. Environments ran as 70000+2n, app-range
  UIDs nothing allow-lists, so they had no network (first Android 15 run: A-GUI-NET and A-NET failed, 162 of 166).
  Environments now use Android's OEM-reserved system AID block (default 5000+2n, `persist.sar.uid_base`), which netd
  passes through its allow-list chains. Workspaces created under the old UIDs are re-owned once when they mount;
  checked by moving the Android 14 v6 device (data from the earlier runs) to v8: 331 entries re-owned from
  70008/70009 to 5008/5009, files intact, network working. The same check was done on Android 15.
- **Memory cgroup (Android 16).** Android 16 moved the memory controller from cgroup v1 (`/dev/memcg`) to the cgroup
  v2 hierarchy; `/dev/memcg` is an empty directory there, and every process start failed (first Android 16 run). The
  runtime now detects which one is mounted; on cgroup v2 the environment's own cgroup carries `memory.max` with
  `memory.swap.max = 0`, so the limit stays hard.
- **Product SELinux files (Android 16).** Android 16 ships (empty) `product_sepolicy.cil` and
  `product_file_contexts`. The image builder merges the runtime's policy into existing files instead of adding new
  ones.

### Test fixes in this round

- **A-DEL.** After Cancel in the delete dialog the person is still on the Agent's page; the helper looked for the
  Agent list. It now recognises the page.
- **A-GUI-CRASH.** It failed intermittently on Android 14 and 15: the restarted browser did not have the page's
  localStorage value. Chromium writes localStorage to disk a few seconds after a page sets it, and a crash loses what
  is not written yet (in any browser). The test now waits until the value is in the profile's LevelDB files before it
  crashes the browser; in the Android 15 run that wait took 2 s. All three runs passed.

People's actions were done by tapping the real system UI:
- "Allow" and "Don’t allow" in the consent prompt.
- In Agent Runtime: opening an Agent from the list, then Revoke, Delete workspace (and its confirmation), and View
  screen. In the viewer: Take control, Send and Hand back.
- The PIN unlock after restarts.

Apps were played by the probe APKs (`test/build-probes.sh`). They are two different apps, the same app re-signed with another key, and an ordinary app without the contract.

Scripted visual agent. In the GUI form, CJK, files and crash scenarios, the test script is the "Agent": it decides from frames, window titles and fixture layouts, and acts only through `gui.capture` and `gui.input`. A real model doing the same is shown in the SkyBot section below and in the demo video (`examples/skybot/`).

## Example app: SkyBot on the runtime (end to end)

[SkyBot](examples/skybot/) is a separate Agent app (Flutter client, Node server) that runs its whole backend on the runtime. Its scripts are in `examples/skybot/`.

On a factory-fresh Android 14 device (`examples/skybot/demo.py`, recorded, runtime 1.0 with the Material 3 UI), the SkyBot APK was installed and opened:
- **Setup.** One system prompt ("Allow SkyBot to run an Agent?") was tapped Allow. The app then did the rest by itself: it installed the bundled server into its environment, started it as hosted task `skybot-server` (`recovery: rearm`), forwarded `127.0.0.1:8787`, and paired automatically. No Termux, no pairing code, no settings.
- **Server inside the environment.** `/health` reports `sandbox: true`, and the `skybrowser` MCP is registered for the bots.
- **Visual task with the real model.** A DeepSeek key was set through the API, never logged. The bot was asked in the chat to open a web page in its sandbox browser and report what it read from a screenshot. It answered from the frame.
- **Takeover.** From Agent Runtime › SkyBot › View screen, the person took control, typed a URL into the Agent's browser, and handed back.
- **Survives the app and a restart.** The server kept running after the app was swiped away. After a device restart it was re-armed by the runtime without opening the app.

SkyBot itself was not re-run on Android 15 or 16; the runtime contract it uses is covered there by the suite.

## Not covered by these runs

- **A-24H** (24-hour continuous progress, battery and plugged-in, with a graphical variant) was not run. A-SCREEN measured minutes, not hours: screen off, Doze forced to IDLE, on battery and plugged in. The 24-hour target belongs to the frozen support matrix (OD-02).
- Thermal and emergency-battery pauses are implemented but were not triggered.
- The consent prompt for a secondary Android user was not shown; only isolation between users was tested.
- These results are from the emulator only, not from phone hardware.
