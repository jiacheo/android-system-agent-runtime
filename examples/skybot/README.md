# Example: SkyBot

SkyBot is an AI-bot app (Flutter client, Node server) developed separately from this repository. On a phone with
the System Agent Runtime (built into the ROM, or installed as a root module: the app sees no difference) it runs its
whole backend inside an Agent environment; elsewhere it falls back to its Termux setup. These scripts drive it on an
emulator built from this repository.

| Script | What it does |
|---|---|
| `skybot_e2e.py` | Talks to the SkyBot server inside the environment (through the app's forwarder), sets a model key, sends a visual task and prints the bot's reply and the browser tools it used. |
| `demo.py` | Records the 12-step capability demo on a factory-fresh device with the emulator's own recorder: Settings entry, consent, automatic setup, a visual task with a real model, live view, takeover, swipe-away, pause, restart recovery, revoke and delete, dark theme and Chinese. |
| `make_video.py` | Renders the recordings into a captioned 1920x1080 MP4 and a GIF (needs ffmpeg and Pillow). |

```bash
SAR_SERIAL=emulator-5594 SKYBOT_APK=path/to/app-debug.apk python3 demo.py out/demo --key-file ~/.model.key
```

```bash
python3 make_video.py out/demo
```

The model key file is read locally and sent only to the SkyBot server inside the emulator.
