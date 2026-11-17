#!/usr/bin/env python3
"""Drive a factory-fresh SkyBot system image through every capability and record each step from the emulator.

  SAR_SERIAL=emulator-5594 python3 demo.py DEMO_DIR --key-file FILE
  python3 make_video.py DEMO_DIR

Recording uses the emulator's own recorder (`adb emu screenrecord`), which captures the real display; the Agent
viewer is FLAG_SECURE, so on-device screen capture would show it black. People's actions are taps on the real UI.
The DeepSeek key is read from the file and sent only to the SkyBot server inside the emulator, off camera; it is
never printed or recorded. Writes DEMO_DIR/segments.json and DEMO_DIR/seg-NN.webm.
"""
import argparse
import json
import os
import re
import sys
import time
import urllib.request

sys.path.insert(0, os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", "..", "test"))
import sarlib as s  # noqa: E402

SKYBOT = "eth.jtalk.bots_app"
APK = os.environ.get("SKYBOT_APK", "app-debug.apk")  # the SkyBot app is a separate project
FWD = 18788
SEGS = []
DIR = None


# ------------------------------------------------------------------ recording

class Seg:
    """`with Seg(...)`: record what happens inside the block as one captioned segment."""

    def __init__(self, title, zh, text, speed=1, limit=170):
        self.meta = dict(title=title, zh=zh, text=text, speed=speed)
        self.limit = limit

    def __enter__(self):
        n = len(SEGS) + 1
        self.meta["file"] = "seg-%02d.webm" % n
        self.path = os.path.join(DIR, self.meta["file"])
        if os.path.exists(self.path):
            os.unlink(self.path)
        s.adb("emu", "screenrecord", "start", "--time-limit", str(self.limit), "--bit-rate", "6000000", self.path)
        time.sleep(1.5)
        self.t0 = time.time()
        print("== %d %s" % (n, self.meta["title"]), flush=True)
        return self

    def __exit__(self, *exc):
        time.sleep(1.5)
        s.adb("emu", "screenrecord", "stop", check=False)
        time.sleep(2)
        self.meta["seconds"] = round(time.time() - self.t0, 1)
        SEGS.append(self.meta)
        save()
        return False


def save():
    json.dump({
        "width": 1080, "height": 2340, "gif_speed": 3,
        "intro": {"title": "SkyBot on a System Agent Runtime", "zh": "定制 Android 14 系统 · 能力演示",
                  "lines": [("The phone's system hosts the Agent, not the app", "Agent 由系统托管，而不是由应用自己运行"),
                            ("One system prompt, then everything is automatic", "一次系统授权，之后全部自动完成"),
                            ("A private Linux workspace and browser per Agent", "每个 Agent 都有私有的 Linux 工作区和浏览器"),
                            ("You stay in control: watch, take over, pause, revoke, delete", "你始终掌控：查看、接管、暂停、撤销、删除")]},
        "outro": {"title": "What was shown", "zh": "演示回顾",
                  "lines": [("System consent, auto-provisioned backend, auto-pairing", "系统授权、后端自动部署、自动配对"),
                            ("A real model doing a visual task in its own browser", "真实大模型在自己的浏览器里完成视觉任务"),
                            ("Live view and exclusive takeover of the Agent's screen", "实时查看并独占接管 Agent 屏幕"),
                            ("Work survives leaving the app and restarting the phone", "离开应用、重启手机后工作继续"),
                            ("Pause, revoke and delete from Settings › Apps", "在 设置 › 应用 中暂停、撤销、删除"),
                            ("Material 3 system UI: dynamic color, dark theme, 中文", "Material 3 系统界面：动态配色、深色模式、中文")]},
        "segments": SEGS,
    }, open(os.path.join(DIR, "segments.json"), "w"), ensure_ascii=False, indent=1)


# ------------------------------------------------------------------ device helpers

def tap(text, pkg=None, timeout=20):
    s.tap_text(text, timeout=timeout, pkg=pkg)
    time.sleep(1.2)


def tap_xy(x, y, pause=1.0):
    s.sh("input tap %d %d" % (x, y))
    time.sleep(pause)


def nodes():
    t = s.ui_dump()
    return list(t.iter("node")) if t is not None else []


def center(n):
    x1, y1, x2, y2 = map(int, re.findall(r"\d+", n.get("bounds")))
    return (x1 + x2) // 2, (y1 + y2) // 2


def wait_for(pred, timeout=120, step=1.5):
    end = time.time() + timeout
    while time.time() < end:
        r = pred()
        if r is not None and r is not False and r != "" and r != 0:  # XML leaf elements are falsy: test identity
            return r
        time.sleep(step)
    return None


def find(pred):
    for n in nodes():
        if pred(n):
            return n
    return None


def type_text(t):
    """`input text` with the device shell's quoting: spaces as %s, the whole string single-quoted."""
    s.sh("input text '%s'" % t.replace("'", "").replace(" ", "%s"))


def home():
    s.sh("input keyevent KEYCODE_HOME")
    time.sleep(1)


def open_runtime():
    s.sh("am start --activity-clear-task -n org.sar.system/.ManageActivity >/dev/null")
    time.sleep(2.5)


def skybot_agent():
    reg = json.loads(s.sh("cat /data/sar/registry.json"))
    for a in reg["agents"].values():
        if a["pkg"] == SKYBOT and not a.get("retained"):
            return a
    return None


def api(token, method, path, body=None, timeout=60):
    req = urllib.request.Request("http://127.0.0.1:%d%s" % (FWD, path), method=method,
                                 data=None if body is None else json.dumps(body).encode(),
                                 headers={"Authorization": "Bearer " + token, "Content-Type": "application/json"})
    with urllib.request.urlopen(req, timeout=timeout) as r:
        return json.loads(r.read().decode())


def server_token():
    a = skybot_agent()
    return s.sh("cat /data/sar/mnt/%s/home/workspace/server-data/auth-token" % a["id"]).strip()


def set_model_key(key_file):
    """Off camera: give the SkyBot server inside the environment the DeepSeek key, as a person would in settings."""
    s.adb("forward", "tcp:%d" % FWD, "tcp:8787")
    token = server_token()
    key = open(os.path.expanduser(key_file)).read().strip()
    api(token, "POST", "/settings", {"deepseekApiKey": key, "provider": "deepseek"}, timeout=120)
    wait_for(lambda: api(token, "GET", "/health").get("codex"), timeout=120, step=2)
    return token


def bot_busy(token):
    try:
        return bool(api(token, "GET", "/bots/main/state").get("running"))
    except Exception:
        return True


def skybot_input():
    return find(lambda n: n.get("package") == SKYBOT and n.get("class") == "android.widget.EditText")


def chat_send(text):
    n = wait_for(skybot_input, timeout=30)
    tap_xy(*center(n), pause=1.0)
    type_text(text)
    time.sleep(1.5)
    edit = wait_for(skybot_input, timeout=15, step=1)
    ex1, ey1, ex2, ey2 = map(int, re.findall(r"\d+", edit.get("bounds")))
    # the send button: the clickable view right after the text field, within its height (Flutter gives it no label)
    btn = wait_for(lambda: find(lambda m: m.get("package") == SKYBOT and m.get("clickable") == "true"
                                and m.get("class") == "android.view.View"
                                and abs(int(re.findall(r"\d+", m.get("bounds"))[0]) - ex2) < 30
                                and ey1 <= center(m)[1] <= ey2), timeout=15, step=1)
    tap_xy(*center(btn), pause=1.0)
    s.sh("input keyevent KEYCODE_BACK")  # close the keyboard


def open_view_screen(timeout=120):
    """Agent Runtime › SkyBot › View screen, once the Agent has started its browser (re-opening the page meanwhile)."""
    end = time.time() + timeout
    while time.time() < end:
        runtime_agent_page()
        if s.find_text("View screen", timeout=6, pkg="org.sar.system"):
            tap("View screen", pkg="org.sar.system")
            return
    raise RuntimeError("the Agent's screen did not start")


def runtime_agent_page(label="SkyBot"):
    open_runtime()
    tap(label, pkg="org.sar.system")


PROMPT = ("Use your sandbox browser (skybrowser tools): open https://news.ycombinator.com and take a screenshot. "
          "Then tell me the top 3 story titles you can read in it, based only on the screenshot.")


def steps(a):
    # 1. Nothing runs before the person allows it
    with Seg("A system feature, in Settings", "Agent 运行时是系统功能，位于“设置 › 应用”",
             "Agent Runtime lives in Settings › Apps. Before any app asks, there are no Agents and nothing runs."):
        s.sh("am start -n 'com.android.settings/.Settings$AppDashboardActivity' >/dev/null")
        time.sleep(3)
        tap("Agent Runtime", pkg="com.android.settings")
        time.sleep(3)
    home()
    # 2. Install and open SkyBot: the system asks
    if SKYBOT not in s.sh("pm list packages %s" % SKYBOT):
        s.install(APK)
    with Seg("Open SkyBot: the system asks", "打开 SkyBot：由系统弹出授权",
             "The prompt is the system's, not the app's. It names the app and its Agent and says what the Agent can and can't do."):
        s.sh("monkey -p %s -c android.intent.category.LAUNCHER 1 >/dev/null 2>&1" % SKYBOT)
        wait_for(lambda: s.find_text("Allow", timeout=2, pkg="org.sar.system"), timeout=90)
        time.sleep(4)
    # 3. One tap, then everything is automatic
    with Seg("One tap: Allow. The rest is automatic", "轻点一次“允许”，其余全部自动完成",
             "SkyBot installs its backend into its private workspace, starts it as a system-hosted task and pairs itself. No Termux, no pairing code.",
             speed=4):
        tap("Allow", pkg="org.sar.system")
        wait_for(lambda: skybot_agent() and "skybot-server" in s.sh("cat /data/sar/registry.json"), timeout=300, step=3)
        wait_for(skybot_home_ready, timeout=300, step=3)
        time.sleep(4)
    token = set_model_key(a.key_file)  # off camera
    # 4. A real model, a visual task, in the Agent's own browser
    with Seg("Ask the bot for a visual task", "让 Bot 用它自己的浏览器完成视觉任务",
             "The bot (DeepSeek) drives a private Chromium inside its workspace through screenshots, clicks and keys.",
             speed=3):
        open_main_chat()
        chat_send(PROMPT)
        wait_for(lambda: bot_busy(token), timeout=60, step=1)
        time.sleep(5)
    # 5. Watch it work from the system
    with Seg("Watch the Agent's screen", "在系统里实时查看 Agent 的屏幕",
             "The notification says SkyBot is working. Agent Runtime shows its page; View screen shows the browser live. Watching changes nothing."):
        s.sh("cmd statusbar expand-notifications")
        time.sleep(4)
        s.sh("cmd statusbar collapse")
        open_view_screen()
        time.sleep(14)
    # 6. The answer
    with Seg("The answer comes from the screenshot", "Bot 根据截图给出答案",
             "Back in SkyBot, the reply lists the top stories, read from the frame its own browser rendered.",
             speed=4):
        s.sh("monkey -p %s -c android.intent.category.LAUNCHER 1 >/dev/null 2>&1" % SKYBOT)
        wait_for(lambda: not bot_busy(token), timeout=600, step=3)
        time.sleep(6)
        s.sh("input swipe 540 1500 540 700 300")
        time.sleep(3)
    # 7. Take over and hand back
    with Seg("Take control, then hand back", "接管控制，再交还给 Agent",
             "Takeover is exclusive: while you have control the Agent can't click or type. What you type is never logged."):
        open_view_screen()
        time.sleep(3)
        tap("Take control", pkg="org.sar.system")
        time.sleep(2)
        frame = find(lambda n: n.get("resource-id", "").endswith("id/frame"))
        x1, y1, x2, y2 = map(int, re.findall(r"\d+", frame.get("bounds")))
        tap_xy(*frame_point(x1, y1, x2, y2, 400, 52), pause=0.5)  # the browser's address bar (1280x800 frame)
        inp = find(lambda n: n.get("class") == "android.widget.EditText" and n.get("package") == "org.sar.system")
        tap_xy(*center(inp))
        type_text("wikipedia.org")
        time.sleep(0.5)
        s.sh("input keyevent KEYCODE_BACK")
        time.sleep(0.5)
        tap("Send", pkg="org.sar.system")
        tap("Enter key", pkg="org.sar.system")
        time.sleep(6)
        tap("Hand back", pkg="org.sar.system")
        time.sleep(3)
    # 8. Leave the app: the work goes on
    with Seg("Swipe SkyBot away: it keeps working", "从最近任务划掉 SkyBot：后端继续运行",
             "The backend runs as a child of the system runtime, not in the app's process, so recents, the app freezer and process death don't stop it."):
        s.sh("input keyevent KEYCODE_APP_SWITCH")
        time.sleep(2.5)
        s.sh("input swipe 540 1300 540 200 250")
        time.sleep(2)
        home()
        runtime_agent_page()
        time.sleep(4)
    # 9. Pause and resume
    with Seg("Pause and resume", "暂停与继续", "Pausing freezes every process of the Agent at once; Resume continues where it was."):
        runtime_agent_page()
        tap("Pause", pkg="org.sar.system")
        time.sleep(3)
        tap("Resume", pkg="org.sar.system")
        time.sleep(3)
    # 10. Restart the phone
    with Seg("Restart the phone: the backend comes back by itself", "重启手机：后端自动恢复",
             "After the restart and unlock, the runtime re-arms SkyBot's server task once. The app is not opened.",
             speed=6):
        s.adb("reboot")
        time.sleep(8)
        s.wait_boot()
        time.sleep(5)
        s.sh("input keyevent KEYCODE_WAKEUP; wm dismiss-keyguard")
        s.root()
        time.sleep(20)
        runtime_agent_page()
        time.sleep(5)
    # 11. Revoke and delete
    with Seg("Revoke, then delete", "撤销授权，然后删除工作区",
             "Revoke stops everything within seconds and keeps the files. Delete needs its own confirmation and removes the workspace for good."):
        runtime_agent_page()
        tap("Revoke", pkg="org.sar.system")
        time.sleep(4)
        tap("Delete workspace", pkg="org.sar.system")
        time.sleep(2)
        tap("Delete permanently", pkg="org.sar.system")
        time.sleep(4)
    # 12. Follows the system: dark theme and Chinese
    with Seg("Follows the system: dark theme, 中文", "跟随系统：深色模式与中文",
             "The system screens use the device's dynamic colors, switch with dark theme and are translated."):
        s.sh("cmd uimode night yes")
        s.sh("cmd locale set-app-locales org.sar.system --locales zh-CN")
        time.sleep(3)
        open_runtime()
        time.sleep(4)
        s.sh("cmd uimode night no")
        s.sh("cmd locale set-app-locales org.sar.system --locales ''")


def frame_point(x1, y1, x2, y2, fx, fy, fw=1280, fh=800):
    """Screen point of frame pixel (fx, fy) in the viewer's fit-center image view."""
    vw, vh = x2 - x1, y2 - y1
    sc = min(vw / fw, vh / fh)
    return x1 + (vw - fw * sc) / 2 + fx * sc, y1 + (vh - fh * sc) / 2 + fy * sc


def open_main_chat():
    """From SkyBot's home, open the main bot's chat (its card is labelled with the bot's name)."""
    if wait_for(skybot_input, timeout=8, step=1) is not None:
        return
    card = wait_for(lambda: find(lambda n: n.get("package") == SKYBOT and n.get("content-desc") == "SkyBot"), timeout=60)
    tap_xy(*center(card), pause=2.5)
    wait_for(skybot_input, timeout=30)


def skybot_home_ready():
    return find(lambda n: n.get("package") == SKYBOT and n.get("content-desc") == "SkyBot" and n.get("clickable") == "true")


def main():
    global DIR
    ap = argparse.ArgumentParser()
    ap.add_argument("dir")
    ap.add_argument("--key-file", required=True, help="file holding the model API key")
    a = ap.parse_args()
    DIR = os.path.abspath(a.dir)
    os.makedirs(DIR, exist_ok=True)
    s.root()
    s.sh("input keyevent KEYCODE_WAKEUP; wm dismiss-keyguard; settings put system screen_off_timeout 1800000")
    steps(a)
    print("segments:", len(SEGS))


if __name__ == "__main__":
    main()
