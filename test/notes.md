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
