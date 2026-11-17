"""Walk through every system screen with a probe app and save a screenshot of each (light and dark).

  SAR_SERIAL=emulator-5590 python3 ui_tour.py OUT_DIR

Used to review the system UI against the Android design guidelines; it changes nothing a person keeps (the probe
Agent it creates is deleted at the end through the system's own Delete dialog).
"""
import os
import sys
import time

import sarlib as s

OUT = sys.argv[1] if len(sys.argv) > 1 else "ui-tour"
os.makedirs(OUT, exist_ok=True)
PKG, AGENT = "org.sar.probe.a", "main"


def shot(name):
    time.sleep(1.2)
    with open(os.path.join(OUT, name + ".png"), "wb") as f:
        f.write(s.adb_bytes("exec-out", "screencap", "-p"))
    print("shot", name, flush=True)


def tour(mode):
    s.sh("cmd uimode night %s" % ("yes" if mode == "dark" else "no"))
    time.sleep(2)
    s.sh("am start --activity-clear-task -n org.sar.system/.ManageActivity >/dev/null")
    shot(mode + "-1-list")
    s.tap_text("Probe A", pkg="org.sar.system")
    shot(mode + "-2-agent")
    s.tap_text("View screen", pkg="org.sar.system")
    time.sleep(3)
    shot(mode + "-3-viewer")  # FLAG_SECURE: screencap shows the viewer black; the emulator recording does not
    s.sh("input keyevent KEYCODE_BACK")
    time.sleep(1)
    s.sh("input swipe 540 1800 540 600 300")
    shot(mode + "-4-agent-scrolled")
    s.tap_text("Delete workspace", pkg="org.sar.system")
    shot(mode + "-5-delete")
    s.tap_text("Cancel", pkg="org.sar.system")


def main():
    s.root()
    s.sh("input keyevent KEYCODE_WAKEUP; wm dismiss-keyguard")
    for apk in ("probe-a.apk",):
        if PKG not in s.sh("pm list packages %s" % PKG):
            s.install(os.path.join(s.OUT, apk))
    # consent prompt, light and dark (the prompt is answered Allow the second time)
    for mode in ("light", "dark"):
        s.sh("cmd uimode night %s" % ("yes" if mode == "dark" else "no"))
        time.sleep(2)
        rid = s.probe(PKG, {"op": "consent.request", "agent": AGENT, "waitMs": 60000}, wait=False)
        if not s.find_text("Allow", timeout=30, pkg="org.sar.system"):
            print("no prompt (already allowed?)")
            break
        shot(mode + "-0-consent")
        if mode == "light":
            s.tap_text("Don’t allow", pkg="org.sar.system")
            s.result(rid)
            # ask again: sard only prompts again for a denied Agent after the person allows it from the system
            s.sh("am start --activity-clear-task -n org.sar.system/.ManageActivity >/dev/null")
            time.sleep(2)
            s.tap_text("Probe A", pkg="org.sar.system")
            shot("light-0b-agent-denied")
            s.tap_text("Allow", pkg="org.sar.system")
            time.sleep(2)
            s.sh("input keyevent KEYCODE_HOME")
            break
        s.tap_text("Allow", pkg="org.sar.system")
        s.result(rid)
    # give the Agent some work and a screen
    s.probe(PKG, {"op": "env.create", "agent": AGENT}, timeout=180)
    s.probe(PKG, {"op": "task.start", "agent": AGENT, "name": "worker", "argv": ["bash", "-c", "while true; do date >> ~/tick.log; sleep 5; done"]})
    s.probe(PKG, {"op": "gui.start", "agent": AGENT, "url": "https://example.com"}, timeout=180)
    time.sleep(4)
    for mode in ("light", "dark"):
        tour(mode)
    s.sh("cmd uimode night no")
    s.sh("cmd statusbar expand-notifications")
    shot("light-6-notification")
    s.sh("cmd statusbar collapse")


if __name__ == "__main__":
    main()
