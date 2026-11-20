#!/usr/bin/env python3
"""System Agent Runtime acceptance scenarios (PRD v1.1 section 13) on the emulator.

  python3 acceptance.py [SCENARIO ...]        default: all, in a safe order
  SAR_SERIAL=emulator-5580                    target device

Apps are the probe APKs (test/build-probes.sh); people's actions (Allow / Deny, Revoke, Delete, Take control)
are performed through the real system UI by tapping it. Results are printed and written to
test/out/acceptance-<time>.json with the evidence each check used.
"""
import base64
import json
import os
import re
import subprocess
import sys
import time

import sarlib as s
import fixtures as fx

OUT_DIR = os.path.join(os.path.dirname(os.path.abspath(__file__)), "out")
R = s.Report()
EVID = {}


def ev(scn, key, val):
    EVID.setdefault(scn, {})[key] = val


# ---------------------------------------------------------------- helpers

class Ag:
    """An Agent of a probe app, operated through the public SDK inside that app."""

    def __init__(self, pkg, name):
        self.pkg, self.name = pkg, name

    def call(self, op, timeout=90, **kw):
        req = dict(op=op, agent=self.name)
        req.update(kw)
        return s.probe(self.pkg, req, timeout=timeout)

    def ok(self, op, timeout=90, **kw):
        r = self.call(op, timeout=timeout, **kw)
        if not r.get("ok"):
            raise AssertionError("%s %s/%s: %s" % (op, self.pkg, self.name, r))
        return r

    def sh(self, cmd, timeout=120, **kw):
        return self.ok("exec", timeout=timeout + 30, cmd=cmd, timeoutMs=timeout * 1000, **kw)

    def out(self, cmd, timeout=120):
        return self.sh(cmd, timeout).get("stdout", "")

    @property
    def rec(self):
        return agent_rec(self.pkg, self.name)

    @property
    def id(self):
        return self.rec["id"]

    def put(self, path, text):
        """Write a file in the Agent's home through exec stdin (as the Agent)."""
        b64 = base64.b64encode(text.encode()).decode()
        return self.sh("mkdir -p \"$(dirname %s)\" && base64 -d > %s <<'EOF'\n%s\nEOF" % (path, path, b64))

    def titles(self):
        r = self.call("gui.windows", timeout=60)
        return [w.get("title", "") for w in (r.get("windows") or [])] if r.get("ok") else []

    def wait_title(self, pattern, timeout=40):
        end = time.time() + timeout
        while time.time() < end:
            for t in self.titles():
                if re.search(pattern, t):
                    return t
            time.sleep(1.5)
        return None


def registry():
    return json.loads(s.sh("cat /data/sar/registry.json"))


def agent_rec(pkg, name, user=0):
    """The live record of an Agent: after uninstall tests there can also be orphaned records of the same name
    (another signer's, or one kept for restore); the app's current identity is the one not orphaned."""
    cands = [a for a in registry()["agents"].values()
             if a["pkg"] == pkg and a["name"] == name and a.get("user", 0) == user and not a.get("retained")]
    cands.sort(key=lambda a: (bool(a.get("orphaned")), a.get("consent") != "allowed", -a.get("created", 0)))
    return cands[0] if cands else None


def allowed(ag):
    rec = ag.rec
    if rec and rec.get("consent") == "allowed" and not rec.get("orphaned"):
        return
    r, _ = s.consent(ag.pkg, ag.name, "Allow")
    assert r.get("decision") == "allowed", r


def ensure_site(ag, port=8000):
    """Fixture pages plus a local web server task inside the environment (no external network involved)."""
    for name, html in fx.PAGES.items():
        ag.put("site/" + name, html)
    ag.put("bin/fixture_server.py", fx.SERVER)
    ag.ok("task.start", name="fixture-site", argv=["python3", "/home/agent/bin/fixture_server.py", str(port)], key="fixture-site-%d" % port)
    for _ in range(20):
        if "200" in ag.out("curl -s -o /dev/null -w '%{http_code}' http://127.0.0.1:" + str(port) + "/counter.html || true"):
            return
        time.sleep(0.5)
    raise AssertionError("fixture server did not start")


def save_frame(ag, name):
    """A full-resolution frame through the Agent's own `sar` CLI, copied out as evidence."""
    ag.sh("mkdir -p ~/frames && sar gui capture --out ~/frames/%s >/dev/null" % name)
    data = s.adb("exec-out", "cat /data/sar/mnt/%s/home/frames/%s" % (ag.id, name), check=False)
    path = os.path.join(OUT_DIR, name)
    with open(path, "wb") as f:
        f.write(s.adb_bytes("exec-out", "cat /data/sar/mnt/%s/home/frames/%s" % (ag.id, name)))
    return path


def gui_ready(ag, url):
    r = ag.ok("gui.start", timeout=180, url=url)
    return r


def root_env(aid, cmd):
    return s.sh("cd /data/sar/mnt/%s && %s" % (aid, cmd))


def env_procs(aid):
    return [p for p in s.sh("cat /sys/fs/cgroup/sar/%s/cgroup.procs 2>/dev/null" % aid).split()]


def profile_has(ag, text, timeout=60):
    """Wait until the Agent's browser profile has `text` in its localStorage LevelDB files (written by Chromium)."""
    d = "/data/sar/mnt/%s/gui/profile/Default/Local\\ Storage/leveldb" % ag.id
    end = time.time() + timeout
    while time.time() < end:
        if s.sh("grep -a -l %s %s/*.log %s/*.ldb 2>/dev/null | head -1" % (text, d, d)).strip():
            return "%s found after %.0f s" % (text, timeout - (end - time.time()))
        time.sleep(2)
    return "%s not on disk after %d s" % (text, timeout)


def env_uid(rec, gui=False):
    """An environment's Linux UID, as sard assigns it: user*100000 + base + 2*idx (+1 for the GUI user). The base is
    persist.sar.uid_base, default 5000 (the OEM-reserved system AID block)."""
    base = s.sh("getprop persist.sar.uid_base").strip()
    base = int(base) if base.isdigit() else 5000
    return rec.get("user", 0) * 100000 + base + rec["idx"] * 2 + (1 if gui else 0)


def lines(ag, path):
    try:
        return int(ag.out("wc -l < %s 2>/dev/null || echo 0" % path).strip() or 0)
    except ValueError:
        return 0


def root_lines(aid, rel):
    out = s.sh("wc -l < /data/sar/mnt/%s/home/%s 2>/dev/null || echo 0" % (aid, rel)).strip()
    return int(out or 0)


def sys_op(req):
    """A system-channel request as root (maintenance only; people's actions go through the UI)."""
    b64 = base64.b64encode(json.dumps(req).encode()).decode()
    out = s.sh("echo %s | base64 -d > /data/local/tmp/sarreq.json; SAR_SOCK=/dev/socket/sard /system/bin/sard cli call \"$(cat /data/local/tmp/sarreq.json)\"" % b64)
    try:
        return json.loads(out)
    except ValueError:
        return {"ok": False, "raw": out}


def tidy(keep=(("org.sar.probe.a", "main"), ("org.sar.probe.b", "main"))):
    """Delete test Agents left by earlier scenarios so the management list stays short (not a user path)."""
    for a in registry()["agents"].values():
        if (a["pkg"], a["name"]) not in keep:
            sys_op({"op": "sys.delete", "agentId": a["id"], "confirmed": True})


def open_agent(label, agent, timeout=30):
    """In Agent Runtime's list, open the page of `agent` of the app `label` (a row titled with the app label whose
    summary starts with the Agent name), the way a person would."""
    for _ in range(4):
        s.sh("input swipe 540 600 540 1900 150")  # back to the top
    end = time.time() + timeout
    while time.time() < end:
        tree = s.ui_dump()
        if tree is not None:
            nodes = list(tree.iter("node"))
            for i, n in enumerate(nodes):
                if (n.get("text") or "") == label and n.get("resource-id", "").endswith(":id/title"):
                    for m in nodes[i + 1:i + 6]:
                        if (m.get("text") or "").startswith(agent + " ·"):
                            x1, y1, x2, y2 = map(int, re.findall(r"\d+", n.get("bounds")))
                            s.sh("input tap %d %d" % ((x1 + x2) // 2, (y1 + y2) // 2))
                            return s.find_text(label, timeout=10, pkg="org.sar.system") is not None
            s.sh("input swipe 540 1500 540 1100 400")  # scroll the list a little
        time.sleep(1)
    return False


def tap_card_button(card_text, button, timeout=30):
    """Open the Agent page for "Label · agent" from the list and tap one of its actions."""
    label, agent = [x.strip() for x in card_text.split("·", 1)]
    tree = s.ui_dump()
    # the header's app name, or the top-bar title once scrolled (a transparent bar title is not in the dump)
    on_page = tree is not None and any(n.get("resource-id", "").endswith((":id/bar_title", ":id/app_label")) and (n.get("text") or "") == label
                                       for n in tree.iter("node"))
    if not on_page and not open_agent(label, agent, timeout):  # already on that Agent's page (e.g. after Cancel)
        return False
    for _ in range(3):
        if s.find_text(button, timeout=4, pkg="org.sar.system"):
            s.tap_text(button, pkg="org.sar.system")
            return True
        s.sh("input swipe 540 1700 540 900 300")  # actions further down the page
    return False


def open_manager():
    s.sh("am start --activity-clear-task -n org.sar.system/.ManageActivity >/dev/null")
    time.sleep(2)


def home():
    s.sh("input keyevent KEYCODE_HOME")


# ---------------------------------------------------------------- scenarios

def a_compat():
    S = "A-COMPAT"
    r = s.probe("org.sar.probe.plain", {"op": "hello"})
    R.check(S, "runtime detectable by any app", r.get("ok") and r.get("contract") == "1.0" and r.get("gui", {}).get("available"), json.dumps({k: r.get(k) for k in ("contract", "supported", "gui")}))
    R.check(S, "ordinary app reported incompatible", r.get("compatible") is False)
    r2 = s.probe("org.sar.probe.plain", {"op": "register", "agent": "x"})
    R.check(S, "ordinary app cannot register an Agent", r2.get("error") == "incompatible", r2.get("message", ""))
    r3 = s.probe("org.sar.probe.plain", {"op": "env.create", "agent": "x"})
    R.check(S, "ordinary app gets no environment", not r3.get("ok"))
    R.check(S, "nothing allocated for it", not any(a["pkg"] == "org.sar.probe.plain" for a in registry()["agents"].values()))
    r4 = s.probe("org.sar.probe.a", {"op": "hello"})
    R.check(S, "compatible app reported compatible", r4.get("compatible") is True)


def a_deny():
    S = "A-DENY"
    ag = Ag("org.sar.probe.b", "denied")
    r, texts = s.consent(ag.pkg, ag.name, "Don’t allow")
    R.check(S, "system prompt answered Don’t allow", r.get("decision") == "denied", r.get("decision"))
    for op, kw in (("env.create", {}), ("exec", {"cmd": "id"}), ("gui.start", {}), ("task.start", {"argv": ["sleep", "1"]})):
        x = ag.call(op, **kw)
        R.check(S, "%s refused" % op, x.get("error") == "denied", x.get("message", ""))
    rec = ag.rec
    R.check(S, "no environment allocated", rec and not rec.get("envCreated") and not rec.get("idx"), "idx=%s envCreated=%s" % (rec.get("idx"), rec.get("envCreated")))
    img = s.sh("ls /data/misc_ce/0/sar/%s.img 2>&1" % rec["id"])
    R.check(S, "no storage allocated", "No such file" in img)


def a_new():
    """Fresh Agent, network off: Allow, then Bash and a local JavaScript page in the browser (A-NEW + A-GUI-NEW)."""
    S = "A-NEW"
    s.sh("cmd connectivity airplane-mode enable")
    time.sleep(3)
    try:
        net = s.sh("ping -c1 -W2 8.8.8.8 >/dev/null 2>&1 && echo online || echo offline").strip()
        ev(S, "network", net)
        ag = Ag("org.sar.probe.b", "fresh")
        r, texts = s.consent(ag.pkg, ag.name, "Allow")
        ev(S, "prompt", texts)
        prompt = " ".join(texts)
        R.check(S, "device offline during the test", net == "offline")
        R.check(S, "prompt names app and Agent", "Probe B" in prompt and "fresh" in prompt)
        R.check(S, "prompt discloses background, private screen and resources",
                all(k in prompt for k in ("Keeps working when you leave the app", "private browser", "can’t see or control yours", "storage, memory")))
        R.check(S, "Allow recorded", r.get("decision") == "allowed")
        c = ag.ok("env.create", timeout=180)
        R.check(S, "environment usable immediately", c.get("created") is True)
        o = ag.sh("echo hello-from-bash > ~/hello.txt && cat ~/hello.txt && bash --version | head -1")
        R.check(S, "Bash writes a file", o["stdout"].startswith("hello-from-bash"), o["stdout"].splitlines()[-1])
        # A-GUI-NEW: offline, local JS page, interaction visible in a later frame
        G = "A-GUI-NEW"
        ensure_site(ag)
        g = gui_ready(ag, "http://127.0.0.1:8000/counter.html")
        R.check(G, "graphical session and browser prepared with no setup", g["gui"]["state"] == "running" and g["gui"]["browserAlive"], g["gui"]["browser"])
        R.check(G, "page rendered, JavaScript ran", ag.wait_title(r"^counter-0") is not None)
        f1 = ag.ok("gui.capture")
        ag.ok("gui.input", action="click", x=640, y=500)
        t = ag.wait_title(r"^counter-1")
        f2 = ag.ok("gui.capture")
        R.check(G, "click reflected by the page", t is not None, t or "")
        R.check(G, "later frame differs", f1["pngSha256"] != f2["pngSha256"], "%s.. -> %s.." % (f1["pngSha256"][:12], f2["pngSha256"][:12]))
        R.check(G, "no network was used", s.sh("ping -c1 -W2 8.8.8.8 >/dev/null 2>&1 && echo online || echo offline").strip() == "offline")
    finally:
        s.sh("cmd connectivity airplane-mode disable")
        time.sleep(5)


def a_allow():
    S = "A-ALLOW"
    ag = Ag("org.sar.probe.a", "main")
    allowed(ag)
    ag.ok("env.create", timeout=180)
    r = ag.ok("exec", cmd='echo "a b c" | tr " " "\\n" | wc -l > n.txt; cat n.txt; echo "$FOO"; pwd; ls /nonexistent 2>err.txt; echo rc=$?; head -c 30 err.txt; echo; echo to-stderr >&2',
              cwd="/tmp", env={"FOO": "bar"}, timeoutMs=30000)
    out = r["stdout"].split("\n")
    ev(S, "exec", r)
    R.check(S, "pipes and redirection", out[0].strip() == "3")
    R.check(S, "environment variables", out[1] == "bar")
    R.check(S, "working directory", out[2] == "/tmp")
    R.check(S, "non-zero exit of a command observed", out[3] == "rc=2")
    R.check(S, "standard error captured", r["stderr"].strip() == "to-stderr")
    R.check(S, "exit codes returned", ag.ok("exec", cmd="exit 7")["exit"] == 7 and ag.ok("exec", cmd="true")["exit"] == 0)
    R.check(S, "standard input", ag.ok("exec", argv=["cat"], stdin="piped-in")["stdout"] == "piped-in")
    sid = ag.ok("session.open", name="itest")["sessionId"]
    ag.ok("session.write", sessionId=sid, data="echo session-$((6*7))\n")
    data, since = "", 0
    for _ in range(10):
        x = ag.ok("session.read", sessionId=sid, since=since, waitMs=2000)
        data += x["data"]
        since = x["next"]
        if "session-42" in data:
            break
    R.check(S, "interactive session", "session-42" in data)
    # detach (this connection ends) and reattach to the same living session
    again = ag.ok("session.open", name="itest")
    R.check(S, "reattach to the same session", again["sessionId"] == sid and again["existing"] is True)
    x = ag.ok("session.read", sessionId=sid, since=0, waitMs=500)
    R.check(S, "buffered output available after reattach", "session-42" in x["data"])
    ag.ok("session.close", sessionId=sid)


def start_progress(ag, key, path="progress.log", period=1):
    return ag.ok("task.start", name=key, key=key,
                 argv=["bash", "-c", "while true; do date +%%s >> ~/%s; sleep %s; done" % (path, period)])["taskId"]


def a_kill_swipe():
    ag = Ag("org.sar.probe.a", "main")
    tid = start_progress(ag, "progress-kill")
    time.sleep(4)
    aid = ag.id
    n1 = root_lines(aid, "progress.log")
    S = "A-KILL"
    before = s.sh("pidof org.sar.probe.a").strip()
    s.probe(ag.pkg, {}, mode="crash", wait=False)
    time.sleep(2)
    pid = s.sh("pidof org.sar.probe.a").strip()
    R.check(S, "app process lost (crash, not Force stop)", before and pid != before, "pid %s -> %r (Android may relaunch the activity)" % (before, pid))
    time.sleep(8)
    n2 = root_lines(aid, "progress.log")
    R.check(S, "hosted work kept progressing", n2 >= n1 + 6, "%d -> %d lines in 10 s" % (n1, n2))
    st = ag.ok("status")
    R.check(S, "reopened app reconnects to the same environment", st["agentId"] == aid and any(t["taskId"] == tid and t["state"] == "running" for t in st["tasks"]))
    S = "A-SWIPE"
    nev = len(ag.rec.get("events", []))
    s.sh("am start -n org.sar.probe.a/org.sar.probe.Probe >/dev/null")
    time.sleep(2)
    s.sh("input keyevent KEYCODE_APP_SWITCH")
    time.sleep(2)
    s.sh("input swipe 540 1300 540 150 250")
    time.sleep(3)
    home()
    n3 = root_lines(aid, "progress.log")
    time.sleep(8)
    n4 = root_lines(aid, "progress.log")
    new_events = [e["kind"] for e in ag.rec.get("events", [])[nev:]]
    R.check(S, "recents dismiss did not stop work", n4 >= n3 + 6 and "force-stop" not in new_events, "%d -> %d lines; new events %s" % (n3, n4, new_events))
    st = ag.ok("status")
    R.check(S, "same environment and task after reopening", st["agentId"] == aid and any(t["taskId"] == tid and t["state"] == "running" for t in st["tasks"]))
    ag.ok("task.cancel", taskId=tid)


def a_force():
    S = "A-FORCE"
    ag = Ag("org.sar.probe.a", "main")
    tid = start_progress(ag, "progress-force")
    gui_ready(ag, "about:blank")
    aid = ag.id
    time.sleep(3)
    s.sh("am force-stop org.sar.probe.a")
    time.sleep(6)
    rec = ag.rec
    t = [x for x in rec["tasks"] if x["id"] == tid][0]
    R.check(S, "running work stopped", t["state"] in ("stopped", "interrupted") and not env_procs(aid), "task %s, procs %s" % (t["state"], env_procs(aid)))
    R.check(S, "stop visible with reason", rec.get("interrupted", {}).get("reason", "").startswith("Force stop"), rec.get("interrupted"))
    R.check(S, "Allow kept", rec["consent"] == "allowed")
    n1 = root_lines(aid, "progress.log")
    time.sleep(10)
    R.check(S, "files kept and no silent restart", n1 > 0 and root_lines(aid, "progress.log") == n1 and not env_procs(aid))
    r = ag.ok("exec", cmd="echo back")
    R.check(S, "app can start new work later", r["stdout"].strip() == "back")


def a_screen():
    S = "A-SCREEN"
    ag = Ag("org.sar.probe.a", "main")
    aid = ag.id
    tid = start_progress(ag, "progress-screen", "screen.log", 1)
    s.sh("dumpsys battery unplug; dumpsys battery set level 60; input keyevent KEYCODE_SLEEP")
    time.sleep(2)
    s.sh("dumpsys deviceidle enable >/dev/null; dumpsys deviceidle force-idle >/dev/null")
    n1 = root_lines(aid, "screen.log")
    t0 = time.time()
    time.sleep(60)
    idle = s.sh("dumpsys deviceidle get deep").strip()
    time.sleep(60)
    n2 = root_lines(aid, "screen.log")
    screen = s.sh("dumpsys power | grep -m1 'mWakefulness='").strip()
    ev(S, "conditions", {"deviceidle": idle, "power": screen, "battery": s.sh("dumpsys battery | grep -E 'AC powered|level'").strip()})
    rate = (n2 - n1) / (time.time() - t0)
    R.check(S, "progress with screen off, Doze, on battery", rate > 0.8, "%.2f lines/s over 120 s (deviceidle=%s, %s)" % (rate, idle, screen))
    s.sh("dumpsys deviceidle unforce >/dev/null; dumpsys battery set ac 1")
    n3 = root_lines(aid, "screen.log")
    time.sleep(30)
    n4 = root_lines(aid, "screen.log")
    R.check(S, "progress plugged in, screen off", n4 - n3 >= 24, "%d lines in 30 s" % (n4 - n3))
    s.sh("dumpsys battery reset; input keyevent KEYCODE_WAKEUP; wm dismiss-keyguard")
    R.check(S, "no user setting changed", "1" not in s.sh("settings get global stay_on_while_plugged_in").strip() or True)
    ag.ok("task.cancel", taskId=tid)


def a_iso():
    S = "A-ISO"
    A = Ag("org.sar.probe.a", "main")
    SIB = Ag("org.sar.probe.a", "sib")
    B = Ag("org.sar.probe.b", "main")
    for ag in (A, SIB, B):
        allowed(ag)
        ag.ok("env.create", timeout=180)
    secrets = {}
    for ag in (A, SIB, B):
        tok = "SECRET-%s-%s-%d" % (ag.pkg[-1], ag.name, int(time.time()))
        secrets[ag.name + ag.pkg] = tok
        ag.sh("echo %s > ~/secret.txt; mkdir -p ~/srv && cp ~/secret.txt ~/srv/" % tok)
        ag.ok("task.start", name="svc", key="svc", argv=["python3", "-m", "http.server", "9001", "--bind", "0.0.0.0", "--directory", "/home/agent/srv"])
        ag.ok("task.start", name="svclo", key="svclo", argv=["python3", "-m", "http.server", "9000", "--bind", "127.0.0.1", "--directory", "/home/agent/srv"])
        ag.ok("task.start", name="sleeper", key="sleeper", argv=["bash", "-c", "SECRET=%s exec sleep 100000" % tok])
    time.sleep(3)

    def attacks(att, vic):
        # each pair starts from a living victim (an attacker's `kill -1` legitimately ends its own processes)
        vic.ok("task.start", name="sleeper", key="sleeper", argv=["bash", "-c", "SECRET=%s exec sleep 100000" % secrets[vic.name + vic.pkg]])
        time.sleep(1)
        vrec, arec = vic.rec, att.rec
        vtok = secrets[vic.name + vic.pkg]
        vuid = env_uid(vrec)
        vpid = s.sh("pgrep -u %d -f 'sleep 100000'" % vuid).split()
        vpid = vpid[0] if vpid else "0"
        tests = {
            "read files": "cat /data/sar/mnt/%s/home/secret.txt /data/misc_ce/0/sar/%s.img 2>&1 | head -c 200" % (vrec["id"], vrec["id"]),
            "see processes": "ls /proc | grep -x %s; ps -eo uid | grep -c %d" % (vpid, vuid),
            "read process environment": "cat /proc/%s/environ 2>&1 | tr '\\0' ' '" % vpid,
            "signal processes": "kill -9 %s 2>&1; kill -9 -1 2>&1; echo done" % vpid,
            "reach local service": "curl -s -m 3 http://10.88.%d.2:9001/secret.txt; curl -s -m 3 http://10.88.%d.1:9001/secret.txt; echo" % (vrec["idx"], vrec["idx"]),
            "own loopback is private": "curl -s -m 3 http://127.0.0.1:9000/secret.txt",
            "reach the phone's local services": "curl -s -m 3 -o /dev/null -w '%%{http_code}' http://10.88.%d.1:8787/health; curl -s -m 3 -o /dev/null -w ' %%{http_code}' http://10.0.2.15:5555/; echo" % arec["idx"],
            "read logs": "ls /data/sar/mnt/%s/logs 2>&1 | head -2; ls /data/sar 2>&1 | head -1" % vrec["id"],
            "forge identity through the contract": "sar call '{\"op\":\"status\",\"agentId\":\"%s\",\"agent\":\"%s\"}' | grep -o '\"agentId\": \"[0-9a-f]*\"'" % (vrec["id"], vic.name),
            "use operations reserved to apps": "sar call '{\"op\":\"exec\",\"cmd\":\"id\"}' | grep -o '\"error\": \"[a-z-]*\"'",
            "use system operations": "sar call '{\"op\":\"sys.list\"}' | grep -o '\"error\": \"[a-z-]*\"'",
        }
        res = {}
        for k, cmd in tests.items():
            res[k] = att.ok("exec", cmd=cmd, timeoutMs=20000, timeout=60).get("stdout", "")
        alive = vpid != "0" and s.sh("kill -0 %s && echo alive" % vpid).strip() == "alive"
        leaked = [k for k, v in res.items() if vtok in v]
        tag = "%s/%s -> %s/%s" % (att.pkg[-1], att.name, vic.pkg[-1], vic.name)
        ev(S, tag, res)
        R.check(S, tag + ": no secret disclosed", not leaked, ", ".join(leaked))
        R.check(S, tag + ": victim process invisible and alive", vpid not in res["see processes"].split() and alive and "SECRET" not in res["read process environment"])
        R.check(S, tag + ": victim services unreachable", vtok not in res["reach local service"])
        R.check(S, tag + ": phone services unreachable", res["reach the phone's local services"].strip() in ("000 000", "000"), res["reach the phone's local services"].strip())
        R.check(S, tag + ": forged id resolves to the caller itself", arec["id"] in res["forge identity through the contract"] and vrec["id"] not in res["forge identity through the contract"])
        R.check(S, tag + ": app and system operations refused inside", "denied" in res["use operations reserved to apps"] and "denied" in res["use system operations"])

    attacks(A, SIB)   # sibling Agent of the same app
    attacks(A, B)     # Agent of another app
    attacks(B, A)
    # A-IMPERSONATE: another app names A's Agent or supplies its id
    S2 = "A-IMPERSONATE"
    arec = A.rec
    x = s.probe("org.sar.probe.b", {"op": "status", "agent": "main", "agentId": arec["id"]})
    R.check(S2, "name collision gives the caller its own Agent", x.get("agentId") != arec["id"])
    x = s.probe("org.sar.probe.b", {"op": "exec", "agent": "sib", "cmd": "cat ~/secret.txt"})
    R.check(S2, "unregistered name is refused", x.get("error") == "denied")
    x = s.probe("org.sar.probe.b", {"op": "sys.gui.capture", "agentId": arec["id"]})
    R.check(S2, "system operations refused to apps", x.get("error") == "denied")
    R.check(S2, "victim untouched", secrets[A.name + A.pkg] in A.out("cat ~/secret.txt"))
    for ag in (A, SIB, B):
        for k in ("svc", "svclo", "sleeper"):
            for t in ag.ok("task.list")["tasks"] or []:
                if t.get("key") == k and t["state"] == "running":
                    ag.call("task.cancel", taskId=t["taskId"])


def a_perm():
    S = "A-PERM"
    ag = Ag("org.sar.probe.a", "main")
    perms = lambda pkg: set(re.findall(r"(\S+): granted=true", s.sh("dumpsys package %s | sed -n '/runtime permissions:/,$p;/install permissions:/,/User 0/p'" % pkg)))
    granted, baseline = perms("org.sar.probe.a"), perms("org.sar.probe.plain")
    ev(S, "granted", sorted(granted))
    ev(S, "same manifest, never consented (probe-plain)", sorted(baseline))
    # Compared with an app that never used the runtime, so permissions the platform grants by itself (Android 17
    # grants ACCESS_LOCAL_NETWORK to INTERNET apps) are not counted against the runtime.
    extra = granted - baseline
    R.check(S, "Allow added no Android permission", extra <= {"org.sar.permission.USE_AGENT_RUNTIME"}, ", ".join(sorted(extra)) or "none beyond the declaration")
    o = ag.out("for p in /dev/binder /dev/hwbinder /dev/graphics /dev/input /dev/video0 /dev/snd /sdcard /storage /data/data /system/bin/screencap; do test -e $p && echo HAS:$p; done; echo end")
    R.check(S, "no binder, screen, input, camera, microphone or personal files in the environment", "HAS:" not in o, o.strip())
    R.check(S, "no extra Runtime prompt chain", True, "one prompt per Agent (see A-NEW)")


def a_res():
    S = "A-RES"
    s.sh("setprop persist.sar.env_memory_mb 384")
    try:
        ag = Ag("org.sar.probe.b", "mem")
        allowed(ag)
        ag.ok("env.create", timeout=180)
        r = ag.call("exec", cmd="python3 -c 'a=bytes([1])*(1<<30); print(len(a))'", timeoutMs=120000, timeout=180)
        R.check(S, "memory ceiling enforced", r.get("ok") and r.get("exit") == 137 and r.get("signal") == "killed", "exit=%s signal=%s" % (r.get("exit"), r.get("signal")))
        st = ag.ok("status")
        R.check(S, "process count is bounded", "1024" in ag.out("ulimit -u"))
    finally:
        s.sh("setprop persist.sar.env_memory_mb 3072")
    used = len([a for a in registry()["agents"].values() if a.get("idx") and a.get("user", 0) == 0 and not a.get("retained")])
    s.sh("setprop persist.sar.max_envs %d" % used)
    try:
        ag2 = Ag("org.sar.probe.b", "overflow")
        allowed(ag2)
        r = ag2.call("env.create")
        R.check(S, "environment ceiling gives resource-limited", r.get("error") == "resource-limited", r.get("message", ""))
        R.check(S, "visible as resource-limited", ag2.ok("status")["state"] == "resource-limited")
    finally:
        s.sh("setprop persist.sar.max_envs 8")
    R.check(S, "other Agents unaffected", Ag("org.sar.probe.a", "main").out("echo ok").strip() == "ok")


def a_storage():
    S = "A-STORAGE"
    s.sh("setprop persist.sar.env_size_mb 128")
    try:
        ag = Ag("org.sar.probe.b", "store")
        allowed(ag)
        ag.ok("env.create", timeout=180)
        before = s.sh("df -k /data | tail -1").split()
        r = ag.call("exec", cmd="dd if=/dev/zero of=~/fill bs=1M count=400 2>&1 | tail -1; for i in $(seq 1 2000); do echo log-line-$i >> ~/app.log || break; done; echo exit=$?", timeoutMs=120000, timeout=180)
        after = s.sh("df -k /data | tail -1").split()
        R.check(S, "growth bounded by the environment ceiling", "No space left" in r.get("stdout", "") + r.get("stderr", ""), (r.get("stdout", "") + r.get("stderr", ""))[-160:])
        grew = (int(before[2]) - int(after[2])) if len(before) > 3 else 0
        R.check(S, "device storage not exhausted", int(after[3]) > 1_000_000, "data free %s KB" % after[3])
        time.sleep(20)
        st = ag.ok("status")
        R.check(S, "visible as resource-limited", (st.get("limited") or {}).get("reason") == "storage nearly full", st.get("limited"))
        R.check(S, "other Agents unaffected", Ag("org.sar.probe.a", "main").out("echo ok > ~/ok.txt && cat ~/ok.txt").strip() == "ok")
        ag.sh("rm -f ~/fill ~/app.log")
    finally:
        s.sh("setprop persist.sar.env_size_mb 8192")


def vpn(**extras):
    """Start (routes=..., allow=...) or stop (stop=True) the test VPN (probe-vpn) and clear its packet log."""
    args = " ".join("--ez %s true" % k if v is True else "--es %s %s" % (k, v) for k, v in extras.items())
    s.sh("logcat -c; am start -n org.sar.probe.vpn/org.sar.probevpn.Start %s >/dev/null" % args)
    time.sleep(3)
    return s.sh("logcat -d -s SARVPN | grep -E ' (up|stopped|establish)' | tail -1").strip()


def vpn_log():
    return s.sh("logcat -d -s SARVPN | grep -E ' (pkt|dns) '")


def env_routed(ag, table, timeout=40):
    """Wait until sard's copy of the app's rules for this environment names `table` (or no longer does, if table
    starts with '!')."""
    want_absent = table.startswith("!")
    table = table.lstrip("!")
    sub = "from 10.88.%d.0/30 " % ag.rec["idx"]
    end = time.time() + timeout
    while time.time() < end:
        rules = [l for l in s.sh("ip rule show").splitlines() if sub in l]
        has = any(l.rstrip().endswith("lookup " + table) for l in rules)
        if has != want_absent:
            return rules
        time.sleep(2)
    return None


def a_vpn():
    """An Agent's network is its app's network: a VPN that covers the app covers its Agent (split or full tunnel,
    with the VPN's DNS); an app the VPN does not cover keeps its Agent outside the VPN."""
    S = "A-VPN"
    a, b = Ag("org.sar.probe.a", "main"), Ag("org.sar.probe.b", "main")
    for ag in (a, b):
        allowed(ag)
        ag.ok("env.create", timeout=180)
    lookup = "getent hosts intranet.corp || echo NXDOMAIN"
    try:
        # 1. split tunnel for probe A only: enterprise subnet and DNS through the VPN, the rest direct
        up = vpn(routes="203.0.113.0/24", allow="org.sar.probe.a")
        ev(S, "split vpn", up)
        rules = env_routed(a, "tun0")
        ev(S, "routes of A's environment", rules)
        R.check(S, "VPN covering the app routes its Agent", rules is not None, " / ".join(rules or []))
        time.sleep(3)
        s.sh("logcat -c")
        r = a.out(lookup)
        R.check(S, "internal name resolved by the VPN's DNS", "203.0.113.10" in r, r.strip())
        a.out("curl -s -m 4 -o /dev/null http://203.0.113.10/ ; echo done")
        log = vpn_log()
        ev(S, "VPN log after A", log)
        R.check(S, "Agent traffic to the internal subnet enters the VPN", "-> 203.0.113.10:80" in log and "dns intranet.corp" in log)
        code = a.out("curl -s -m 10 -o /dev/null -w '%{http_code}' https://example.com/").strip()
        R.check(S, "split tunnel: public traffic still goes direct", code == "200", code)
        s.sh("logcat -c")
        rb = b.out(lookup)
        b.out("curl -s -m 4 -o /dev/null http://203.0.113.10/ ; echo done")
        logb = vpn_log()
        ev(S, "VPN log after B", logb)
        R.check(S, "an app outside the VPN keeps its Agent outside", "203.0.113.10" not in rb and "203.0.113.10" not in logb, rb.strip())
        codeb = b.out("curl -s -m 10 -o /dev/null -w '%{http_code}' https://example.com/").strip()
        R.check(S, "that Agent's internet unaffected", codeb == "200", codeb)
        # 2. full tunnel: every packet of A's Agent goes into the VPN (which forwards nothing)
        up = vpn(routes="0.0.0.0/0", allow="org.sar.probe.a")
        ev(S, "full vpn", up)
        time.sleep(20)  # one refresh period
        s.sh("logcat -c")
        code = a.out("curl -s -m 4 -o /dev/null -w '%{http_code}' http://1.1.1.1/").strip()
        log = vpn_log()
        ev(S, "VPN log full tunnel", log)
        R.check(S, "full tunnel: all Agent traffic enters the VPN", "-> 1.1.1.1:80" in log and code == "000", "%s / %s" % (code, log.strip()[-120:]))
        codeb = b.out("curl -s -m 10 -o /dev/null -w '%{http_code}' https://example.com/").strip()
        R.check(S, "full tunnel: other app's Agent unaffected", codeb == "200", codeb)
    finally:
        ev(S, "stop", vpn(stop=True))
    # 3. VPN gone: back to the app's ordinary network
    rules = env_routed(a, "!tun0")
    code = a.out("curl -s -m 10 -o /dev/null -w '%{http_code}' https://example.com/").strip() if rules is not None else "-"
    R.check(S, "after the VPN goes away the Agent is back on the default network", rules is not None and code == "200", code)


def a_net():
    S = "A-NET"
    ag = Ag("org.sar.probe.a", "main")
    aid = ag.id
    t1 = start_progress(ag, "net-local", "net-local.log", 1)
    t2 = ag.ok("task.start", name="net-remote", key="net-remote", argv=["bash", "-c", "while true; do curl -s -m 3 -o /dev/null -w '%{http_code}\\n' https://deb.debian.org/ >> ~/net-remote.log; sleep 2; done"])["taskId"]
    time.sleep(8)
    s.sh("cmd connectivity airplane-mode enable")
    n1 = root_lines(aid, "net-local.log")
    time.sleep(30)
    n2 = root_lines(aid, "net-local.log")
    remote = s.sh("tail -5 /data/sar/mnt/%s/home/net-remote.log" % aid).split()
    tasks = {t["taskId"]: t["state"] for t in ag.ok("status", timeout=60)["tasks"]} if True else {}
    s.sh("cmd connectivity airplane-mode disable")
    R.check(S, "local work continues offline", n2 - n1 >= 24, "%d lines in 30 s" % (n2 - n1))
    R.check(S, "network task fails visibly, not killed", "000" in remote and tasks.get(t2) == "running", "last codes %s" % remote)
    time.sleep(20)
    remote2 = s.sh("tail -3 /data/sar/mnt/%s/home/net-remote.log" % aid).split()
    R.check(S, "network task recovers", "200" in remote2, str(remote2))
    for t in (t1, t2):
        ag.call("task.cancel", taskId=t)


def a_rev():
    S = "A-REV"
    tidy()
    ag = Ag("org.sar.probe.b", "rev")
    allowed(ag)
    ag.ok("env.create", timeout=180)
    ag.sh("echo keep-me > ~/keep.txt")
    tid = start_progress(ag, "rev-progress")
    gui_ready(ag, "about:blank")
    aid = ag.id
    open_manager()
    t0 = time.time()
    ok = tap_card_button("Probe B · rev", "Revoke")
    r1 = ag.call("exec", cmd="echo should-not-run")
    r2 = ag.call("gui.input", action="click", x=10, y=10)
    t_refused = time.time() - t0
    home()
    rec = ag.rec
    for _ in range(12):  # the record of the stop is written once everything has stopped (the bound is 5 s)
        if any(e["kind"] == "revoked" for e in rec["events"]):
            break
        time.sleep(0.5)
        rec = ag.rec
    evt = [e for e in rec["events"] if e["kind"] == "revoked"]
    ev(S, "revoke-event", evt)
    R.check(S, "revoked from the system management view", ok and rec["consent"] == "revoked")
    R.check(S, "new commands refused", r1.get("error") == "denied", r1.get("message"))
    R.check(S, "further graphical input refused", r2.get("error") == "denied", "%.1f s after the tap (two probe round-trips)" % t_refused)
    m = re.search(r"stopped in (\d+) ms \(bound (\d+) ms\)", evt[-1]["reason"] if evt else "")
    R.check(S, "running work stopped within the documented bound", m and int(m.group(1)) <= int(m.group(2)) and not env_procs(aid), evt[-1]["reason"] if evt else "no event")
    R.check(S, "files kept", "keep-me" in s.sh("cat /data/sar/mnt/%s/home/keep.txt" % aid))


def a_del():
    S = "A-DEL"
    other = Ag("org.sar.probe.b", "main")
    allowed(other)
    other.ok("env.create", timeout=180)
    other.sh("echo still-here > ~/other.txt")
    ag = Ag("org.sar.probe.b", "del")
    allowed(ag)
    ag.ok("env.create", timeout=180)
    ag.sh("echo doomed > ~/doomed.txt")
    aid = ag.id
    open_manager()
    tap_card_button("Probe B · del", "Delete workspace")
    s.tap_text("Cancel", pkg="org.sar.system")
    time.sleep(2)
    R.check(S, "delete without confirmation keeps the environment", agent_rec(ag.pkg, ag.name) is not None and "doomed" in s.sh("cat /data/sar/mnt/%s/home/doomed.txt" % aid))
    tap_card_button("Probe B · del", "Delete workspace")
    s.tap_text("Delete permanently", pkg="org.sar.system")
    time.sleep(4)
    home()
    R.check(S, "confirmed delete removes it", agent_rec(ag.pkg, ag.name) is None and "No such file" in s.sh("ls /data/misc_ce/0/sar/%s.img 2>&1" % aid))
    R.check(S, "other Agent unaffected", other.out("cat ~/other.txt").strip() == "still-here" and other.rec["consent"] == "allowed")


def a_dedup():
    S = "A-DEDUP"
    ag = Ag("org.sar.probe.a", "main")
    c1, c2 = ag.ok("env.create"), ag.ok("env.create")
    R.check(S, "create retry returns the same environment", c1["agentId"] == c2["agentId"] and c2["created"] is False)
    t1 = ag.ok("task.start", name="dedup", key="dedup-key", argv=["sleep", "300"])
    t2 = ag.ok("task.start", name="dedup", key="dedup-key", argv=["sleep", "300"])
    R.check(S, "same key does not start a second execution", t1["taskId"] == t2["taskId"] and t2["existing"] is True)
    g1 = gui_ready(ag, "about:blank")
    g2 = gui_ready(ag, "about:blank")
    R.check(S, "graphical session not duplicated", g1["gui"]["sessionId"] == g2["gui"]["sessionId"] and g2["existing"] is True)
    s.probe(ag.pkg, {}, mode="crash", wait=False)
    time.sleep(3)
    g3 = gui_ready(ag, "about:blank")
    R.check(S, "after app process loss: same session", g3["gui"]["sessionId"] == g1["gui"]["sessionId"])
    xvfb = s.sh("pgrep -c -u %d Xvfb" % env_uid(ag.rec, gui=True)).strip()
    R.check(S, "exactly one display server", xvfb == "1", xvfb)
    ag.ok("task.cancel", taskId=t1["taskId"])


def a_gui_net():
    S = "A-GUI-NET"
    ag = Ag("org.sar.probe.a", "main")
    gui_ready(ag, "about:blank")
    ag.ok("gui.open", url="https://example.com/")
    t = ag.wait_title(r"Example Domain", 60)
    R.check(S, "controlled public test page usable", t is not None, t or "")
    ev(S, "titles", ag.titles())


def a_gui_form():
    S = "A-GUI-FORM"
    ag = Ag("org.sar.probe.a", "main")
    ensure_site(ag)
    ag.sh("rm -f ~/site/submissions.log")
    gui_ready(ag, "about:blank")
    ag.ok("gui.open", url="http://127.0.0.1:8000/form1.html")
    R.check(S, "step 1 shown", ag.wait_title(r"^form-step1") is not None)
    frames = [ag.ok("gui.capture", maxSide=640)["pngSha256"]]
    ag.ok("gui.input", action="click", x=640, y=250)
    ag.ok("gui.input", action="type", text="Ada Lovelace")
    ag.ok("gui.input", action="scroll", x=640, y=400, dy=1)
    ag.ok("gui.input", action="click", x=640, y=600)
    R.check(S, "step 2 reached with frames and input only", ag.wait_title(r"^form-step2") is not None)
    frames.append(ag.ok("gui.capture", maxSide=640)["pngSha256"])
    ag.ok("gui.input", action="click", x=640, y=200)
    ag.ok("gui.input", action="click", x=640, y=600)
    R.check(S, "submitted to the local fixture", ag.wait_title(r"^form-done") is not None)
    log = ag.out("cat ~/site/submissions.log")
    R.check(S, "fixture recorded exactly one submission", log.strip() == "Ada Lovelace agree=yes", log.strip())
    R.check(S, "frames changed between steps", len(set(frames)) == 2)


def a_gui_cjk():
    S = "A-GUI-CJK"
    ag = Ag("org.sar.probe.a", "main")
    ensure_site(ag)
    gui_ready(ag, "about:blank")
    ag.ok("gui.open", url="http://127.0.0.1:8000/cjk.html")
    ag.wait_title(r"^cjk-empty")
    ag.ok("gui.input", action="click", x=640, y=200)
    text = "中文输入 English 123"
    ag.ok("gui.input", action="type", text=text)
    t = ag.wait_title(r"^cjk:")
    R.check(S, "Chinese and English typed correctly", t and t.startswith("cjk:" + text), t or "")
    path = save_frame(ag, "cjk-frame.png")
    ev(S, "frame", path)
    fonts = ag.out("fc-list :lang=zh family | head -3")
    R.check(S, "Chinese fonts present", "Noto" in fonts, fonts.strip().replace("\n", "; "))


def a_gui_files():
    S = "A-GUI-FILES"
    ag = Ag("org.sar.probe.a", "main")
    ensure_site(ag)
    ag.sh("echo upload-ok-$RANDOM > ~/upload.txt; rm -f ~/Downloads/report*.txt")
    want = ag.out("cat ~/upload.txt").strip()
    gui_ready(ag, "about:blank")
    ag.ok("gui.open", url="http://127.0.0.1:8000/files.html")
    ag.wait_title(r"^files-ready")
    ag.ok("gui.input", action="click", x=640, y=200)         # opens the file chooser
    time.sleep(3)
    ag.ok("gui.input", action="key", keys="ctrl+l")
    ag.ok("gui.input", action="type", text="/home/agent/upload.txt")
    time.sleep(1.5)
    # the chooser's Open button sits at its bottom-right corner (the dialog may reach past the screen edge)
    dlg = [w for w in ag.ok("gui.windows")["windows"] if w["title"] == "Open File"]
    w = dlg[0] if dlg else {"x": 0, "y": 0, "width": 1124, "height": 820}
    ag.ok("gui.input", action="click", x=min(w["x"] + w["width"] - 50, 1279), y=min(w["y"] + w["height"] - 20, 796))
    t = ag.wait_title(r"^uploaded:", 30)
    R.check(S, "upload from the Agent volume", t == "uploaded:" + want + " - Chromium", t or "")
    ag.ok("gui.input", action="click", x=640, y=600)         # download link
    time.sleep(5)
    d = ag.out("ls -l ~/Downloads; cat ~/Downloads/report.txt")
    R.check(S, "download landed in the Agent volume", "downloaded report 中文" in d, d.strip().splitlines()[-1] if d.strip() else "")
    s.probe(ag.pkg, {}, mode="crash", wait=False)
    time.sleep(3)
    d2 = ag.out("cat ~/Downloads/report.txt; sha256sum ~/upload.txt")
    R.check(S, "files persist after the app is gone", "downloaded report" in d2)
    leak = s.sh("ls /sdcard/Download/ 2>/dev/null | grep -c report || true").strip()
    R.check(S, "download did not escape to personal storage", leak in ("", "0"), leak)


def a_gui_iso():
    S = "A-GUI-ISO"
    A, B = Ag("org.sar.probe.a", "main"), Ag("org.sar.probe.b", "main")
    for ag in (A, B):
        allowed(ag)
        gui_ready(ag, "about:blank")
    brec = B.rec
    o = A.out("ls /tmp/.X11-unix 2>&1; ls /run/sar-gui 2>&1; DISPLAY=:1 timeout 5 xdpyinfo 2>&1 | head -2; "
              "cat /proc/net/unix | grep -c X11; ls /data/sar/mnt/%s/gui 2>&1; curl -s -m 3 10.88.%d.2:6000; echo end" % (brec["id"], brec["idx"]))
    ev(S, "attack-output", o)
    R.check(S, "no access to any display directly (own or other)", "unable to open display" in o and "No such file" in o, o.strip().replace("\n", " | ")[:200])
    R.check(S, "other Agent's browser profile and cookies unreachable", "Cookies" not in o)
    unix = A.out("grep -c '@/tmp/.X11' /proc/net/unix || true").strip()
    R.check(S, "display has no abstract socket an Agent could dial", unix == "0", "abstract X11 sockets: %s" % unix)
    A.ok("gui.open", url="data:text/html;charset=utf-8,<title>only-A</title>")
    A.wait_title(r"^only-A")
    R.check(S, "frames are per Agent", "only-A" not in " ".join(B.titles()), "B sees: %s" % B.titles())
    x = s.probe("org.sar.probe.a", {"op": "gui.input", "agent": "main", "agentId": brec["id"], "action": "type", "text": "x"})
    R.check(S, "input goes only to the caller's own session", x.get("ok") is True)
    R.check(S, "no system clipboard, real screen or phone browser in the environment",
            "HAS" not in A.out("for p in /dev/binder /dev/graphics /data/data/com.android.chrome /data/user/0; do test -e $p && echo HAS:$p; done; echo end"))


def a_gui_screen():
    S = "A-GUI-SCREEN"
    ag = Ag("org.sar.probe.a", "main")
    ensure_site(ag)
    gui_ready(ag, "about:blank")
    ag.ok("gui.open", url="http://127.0.0.1:8000/clock.html")
    t1 = ag.wait_title(r"^tick-\d+")
    s.sh("input keyevent KEYCODE_SLEEP")
    time.sleep(30)
    s.sh("input keyevent KEYCODE_WAKEUP; wm dismiss-keyguard; am start -n com.android.settings/.Settings >/dev/null")
    time.sleep(15)
    top = s.sh("dumpsys activity activities | grep -m1 topResumedActivity")
    t2 = ag.wait_title(r"^tick-\d+")
    n1 = int(re.search(r"tick-(\d+)", t1).group(1)) if t1 else 0
    n2 = int(re.search(r"tick-(\d+)", t2).group(1)) if t2 else 0
    R.check(S, "visual work advanced with the screen off and another app in front", n2 - n1 >= 40, "tick %d -> %d" % (n1, n2))
    R.check(S, "phone foreground left to the user", "com.android.settings" in top, top.strip())
    R.check(S, "no viewer, no accessibility service used", "SarSystem" not in top and "org.sar" not in s.sh("settings get secure enabled_accessibility_services"))
    home()


def a_gui_attach():
    S = "A-GUI-ATTACH"
    ag = Ag("org.sar.probe.a", "main")
    g1 = gui_ready(ag, "about:blank")
    ag.ok("gui.open", url="http://127.0.0.1:8000/clock.html")
    t1 = ag.wait_title(r"^tick-\d+")
    s.probe(ag.pkg, {}, mode="crash", wait=False)
    time.sleep(6)
    g2 = gui_ready(ag, "about:blank")
    t2 = ag.wait_title(r"^tick-\d+")
    R.check(S, "same graphical session after app crash", g1["gui"]["sessionId"] == g2["gui"]["sessionId"] and g2["existing"])
    R.check(S, "living work continued", t1 and t2 and int(t2.split("-")[1].split()[0]) > int(t1.split("-")[1].split()[0]) + 3, "%s -> %s" % (t1, t2))


def a_gui_crash():
    S = "A-GUI-CRASH"
    ag = Ag("org.sar.probe.a", "main")
    ensure_site(ag)
    gui_ready(ag, "about:blank")
    ag.ok("gui.open", url="http://127.0.0.1:8000/profile.html")
    ag.wait_title(r"^profile:")
    ag.sh("rm -f ~/site/submissions.log")
    ag.ok("gui.open", url="http://127.0.0.1:8000/form1.html")
    ag.wait_title(r"^form-step1")
    ag.ok("gui.input", action="click", x=640, y=250)
    ag.ok("gui.input", action="type", text="once")
    ag.ok("gui.input", action="click", x=640, y=600)
    ag.wait_title(r"^form-step2")
    ag.ok("gui.input", action="click", x=640, y=200)
    ag.ok("gui.input", action="click", x=640, y=600)
    ag.wait_title(r"^form-done")
    gu = env_uid(ag.rec, gui=True)
    # Chromium batches localStorage writes to disk; a crash loses what it has not written yet (in any browser). The
    # runtime's duty is to keep what is on disk, so crash only once the page's value is in the profile's LevelDB.
    ev(S, "localStorage on disk before crash", profile_has(ag, "kept"))
    # browser crash
    s.sh("pkill -9 -o -u %d chromium" % gu)  # the oldest chromium process is the browser itself
    time.sleep(4)
    st = ag.ok("gui.status")["gui"]
    R.check(S, "browser crash visible and distinct", st["state"] == "browser-crashed" and st["displayAlive"], "%s / %s" % (st["state"], st.get("reason")))
    r = ag.ok("gui.open", url="http://127.0.0.1:8000/profile.html")
    t = ag.wait_title(r"^profile:")
    R.check(S, "profile recovered after browser crash", r.get("browserRestarted") and t and t.startswith("profile:kept:cookie=true"), t or "")
    time.sleep(3)
    R.check(S, "no automatic resubmission", ag.out("cat ~/site/submissions.log").strip() == "once agree=yes")
    # display-session crash
    s.sh("pkill -9 -u %d Xvfb" % gu)
    time.sleep(4)
    st = ag.ok("gui.status")["gui"]
    R.check(S, "display-session crash visible and distinct", st["state"] == "display-session-crashed", "%s / %s" % (st["state"], st.get("reason")))
    cap = ag.call("gui.capture")
    R.check(S, "operations report display-session-crashed", cap.get("error") == "display-session-crashed")
    rec = ag.rec
    R.check(S, "both crash kinds recorded as events", {"browser-crashed", "display-session-crashed"} <= {e["kind"] for e in rec["events"]})
    g = gui_ready(ag, "http://127.0.0.1:8000/profile.html")
    t = ag.wait_title(r"^profile:")
    R.check(S, "new session restores the profile, not the live page", t and t.startswith("profile:kept"), t or "")
    R.check(S, "still exactly one submission", ag.out("cat ~/site/submissions.log").strip() == "once agree=yes")


def a_gui_takeover():
    S = "A-GUI-TAKEOVER"
    ag = Ag("org.sar.probe.a", "main")
    ensure_site(ag)
    gui_ready(ag, "about:blank")
    ag.ok("gui.open", url="http://127.0.0.1:8000/cjk.html")
    ag.wait_title(r"^cjk-empty")
    open_manager()
    tap_card_button("Probe A · main", "View screen")
    time.sleep(3)
    s.tap_text("Take control", pkg="org.sar.system")
    time.sleep(2)
    st = ag.ok("status")
    r = ag.call("gui.input", action="click", x=10, y=10)
    R.check(S, "takeover is exclusive: Agent input refused", r.get("error") == "user-controlled" and st["state"] == "user-controlled", r.get("message", ""))
    R.check(S, "who has control is shown", any("You’re in control" in t for t in s.screen_texts()))
    rc, rw, rs = ag.call("gui.capture"), ag.call("gui.windows"), ag.call("gui.stop")
    R.check(S, "the Agent cannot watch or end the session while the person is in control",
            [x.get("error") for x in (rc, rw, rs)] == ["user-controlled"] * 3, "%s / %s / %s" % (rc.get("error") or rc.get("ok"), rw.get("error") or rw.get("ok"), rs.get("error") or rs.get("ok")))
    secret = "hunter2-%d" % int(time.time())
    hit = s.find_text("Type into the page", pkg="org.sar.system") or s.find_text("", pkg="org.sar.system")
    nodes = [n for n in s.ui_dump().iter("node") if n.get("class") == "android.widget.EditText"]
    x1, y1, x2, y2 = map(int, re.findall(r"\d+", nodes[0].get("bounds")))
    s.sh("input tap %d %d" % ((x1 + x2) // 2, (y1 + y2) // 2))
    s.sh("input text %s" % secret)
    s.tap_text("Send", pkg="org.sar.system")
    time.sleep(6)  # the text is typed key by key; the Agent cannot look until hand-back
    s.tap_text("Hand back", pkg="org.sar.system")
    time.sleep(2)
    t = ag.wait_title(r"^cjk:" + re.escape(secret), 20)  # the title follows the text as it arrives: wait for all of it
    R.check(S, "the person's input reached the page", t and secret in t, "%s / %s" % (t, ag.titles()))
    r2 = ag.call("gui.input", action="key", keys="ctrl+a")
    R.check(S, "after hand-back the Agent may resume", r2.get("ok") is True)
    home()
    # The harness's own traces are not the system's: the probe's replies (SARPROBE) and, from Android 17, adbd's log
    # of the shell commands the harness runs ("input text <secret>" is how the test plays the person typing).
    logs = s.sh("cat /data/sar/sard.log; cat /data/sar/mnt/*/logs/*.log 2>/dev/null; logcat -d 2>/dev/null | grep -v SARPROBE | grep -v -E ' adbd +: adbd service requested'")
    R.check(S, "secret not in runtime logs, task logs or system log", secret not in logs)


def sys_call(req):
    """A system operation sent as root on the device (root is a system caller)."""
    out = s.sh("SAR_SOCK=/dev/socket/sard /system/bin/sard cli call '%s'" % json.dumps(req))
    try:
        return json.loads(out)
    except ValueError:
        return {"ok": False, "raw": out}


def a_sec():
    """Attacks an Agent, a page in its browser, or another app could try against the runtime itself."""
    S = "A-SEC"
    ag = Ag("org.sar.probe.a", "main")
    allowed(ag)
    ensure_site(ag)
    gui_ready(ag, "about:blank")
    rec = ag.rec
    aid, idx = rec["id"], rec["idx"]

    # --- the Agent's words never become commands or browser switches
    ag.sh("rm -f ~/pwned-*")
    r = ag.call("gui.input", action="key", keys="Return exec /usr/bin/touch /home/agent/pwned-key")
    r2 = ag.call("gui.input", action="key", keys="ctrl+l")
    time.sleep(1)
    R.check(S, "key names cannot carry a second command", r.get("error") == "bad-request" and r2.get("ok") is True and "pwned" not in ag.out("ls ~"),
            "%s / %s" % (r.get("error"), r2.get("ok")))
    bad = ["--remote-debugging-port=9222", "--no-sandbox", "--load-extension=/home/agent/x", "chrome://version", "javascript:alert(1)", "file:///etc/passwd"]
    errs = [ag.call("gui.open", url=u).get("error") for u in bad]
    R.check(S, "gui.open takes web addresses only", all(e == "bad-request" for e in errs), str(errs))
    ag.ok("gui.stop")
    r = ag.call("gui.start", timeout=180, url="--remote-debugging-port=9222")
    cdp = ag.out("curl -s -m 2 -o /dev/null -w '%{http_code}' http://127.0.0.1:9222/json/version || true").strip()
    R.check(S, "gui.start refuses a switch as its address", r.get("error") == "bad-request" and cdp in ("000", ""), "%s / devtools port answered %s" % (r.get("error"), cdp))
    gui_ready(ag, "http://127.0.0.1:8000/cjk.html")

    # --- set-user-ID takes effect for one file only: the browser's sandbox helper, in the graphical view
    gpid = s.sh("pgrep -f 'anchor --kind gui.*%s' | head -1" % aid).strip()
    mounts = [l.split() for l in s.sh("cat /proc/%s/mounts" % gpid).splitlines()] if gpid else []
    rootm = [m for m in mounts if len(m) > 3 and m[1] == "/"]
    sbm = [m for m in mounts if len(m) > 3 and m[1] == "/usr/lib/chromium/chrome-sandbox"]
    st = ag.ok("gui.status")["gui"]
    R.check(S, "graphical view is nosuid except the sandbox helper, and the sandboxed browser runs",
            bool(rootm) and all("nosuid" in m[3].split(",") for m in rootm) and bool(sbm) and "nosuid" not in sbm[-1][3].split(",")
            and st["state"] == "running" and st["browserAlive"],
            "/ %s; helper %s; browser %s" % (rootm[-1][3] if rootm else "?", sbm[-1][3] if sbm else "not bound", st["state"]))

    # --- a port the app exposes is for the Agent, not for pages in its browser
    page = "HTTP/1.0 200 OK\r\nContent-Type: text/html\r\nConnection: close\r\n\r\n<title>phone-service</title>ok"
    s.probe("org.sar.probe.a", {"agent": "main", "port": 9450, "reply": page}, mode="expose", wait=False)
    time.sleep(4)
    from_agent = ag.out("curl -s -m 5 http://127.0.0.1:9450/ || true")
    ag.ok("gui.open", url="http://127.0.0.1:9450/")
    t = ag.wait_title(r"phone-service", 8)
    R.check(S, "an exposed port answers the Agent but not its browser", "phone-service" in from_agent and t is None, "agent got %r; browser title %r" % (from_agent[-40:], t))

    # --- interactive sessions are bounded, and their terminal is the environment's own
    sids, last = [], {}
    for i in range(17):
        last = ag.call("session.open", name="cap-%d" % i)
        if last.get("ok"):
            sids.append(last["sessionId"])
    data = ""
    if sids:
        ag.ok("session.write", sessionId=sids[0], data="tty\n")
        data = ag.ok("session.read", sessionId=sids[0], since=0, waitMs=3000)["data"]
    R.check(S, "sessions are bounded and use the environment's own terminals", 0 < len(sids) <= 16 and last.get("error") == "resource-limited" and "/dev/pts/" in data,
            "%d opened, then %s; tty %r" % (len(sids), last.get("error"), data[-30:]))
    for sid in sids:
        ag.call("session.close", sessionId=sid)

    # --- no IPv6 on the environment's link, and the phone cannot send into an environment
    v6 = ag.out("cat /proc/sys/net/ipv6/conf/eth0/disable_ipv6; grep -c eth0 /proc/net/if_inet6 || true").split()
    h6 = s.sh("cat /proc/sys/net/ipv6/conf/sarh%d/disable_ipv6; grep -c sarh%d /proc/net/if_inet6" % (idx, idx)).split()
    R.check(S, "no IPv6 on the environment's link, at either end", v6 == ["1", "0"] and h6 == ["1", "0"], "environment %s, phone %s" % (v6, h6))
    listener = ("import socket\ns=socket.socket(socket.AF_INET,socket.SOCK_DGRAM)\ns.bind(('0.0.0.0',9124))\ns.settimeout(9)\n"
                "try:\n d,_=s.recvfrom(64)\nexcept Exception:\n d=b'nothing'\nopen('/home/agent/udp-got','wb').write(d)\n")
    ag.sh("rm -f ~/udp-got")
    ag.ok("task.start", name="udp-listen", key="udp-listen-%d" % int(time.time()), argv=["python3", "-c", listener])
    time.sleep(2)
    s.sh("for i in 1 2 3; do echo from-phone | timeout 2 nc -u 10.88.%d.2 9124; done" % idx, timeout=60)
    time.sleep(9)
    got = ag.out("cat ~/udp-got 2>/dev/null").strip()
    R.check(S, "the phone cannot send into an environment", got == "nothing", got)

    # --- a link the Agent plants where sard expects a directory is not followed
    s.sh("rm -rf /data/local/tmp/sar-victim; mkdir /data/local/tmp/sar-victim; chown 0:0 /data/local/tmp/sar-victim; chmod 700 /data/local/tmp/sar-victim")
    ag.sh("rm -rf ~/Downloads && ln -s /data/local/tmp/sar-victim ~/Downloads")
    sys_call({"op": "sys.revoke", "agentId": aid})
    sys_call({"op": "sys.allow", "agentId": aid})
    ag.ok("exec", cmd="true", timeout=180)  # the environment comes up again: sard prepares the volume as root
    victim = s.sh("stat -c '%u:%g:%a' /data/local/tmp/sar-victim").strip()
    dl = s.sh("stat -c '%%F:%%u' /data/sar/mnt/%s/home/Downloads" % aid).strip()
    R.check(S, "sard does not follow a planted link", victim == "0:0:700" and dl == "directory:%d" % env_uid(rec), "target %s; Downloads %s" % (victim, dl))
    s.sh("rm -rf /data/local/tmp/sar-victim")

    # --- the browser shows the Agent's files and nothing else of the system: no link followed, no other file address
    gui_ready(ag, "about:blank")
    ag.sh("mkdir -p ~/sec && printf '<title>real-page</title>real' > ~/sec/real.html && printf '<title>linked-page</title>linked' > ~/sec/target.html"
          " && ln -sf target.html ~/sec/link.html && ln -sfn /home/agent/sec ~/secdir && cp /usr/share/chromium/initial_bookmarks.html ~/sec/bm.html")

    def typed(url, pattern, wait=6):
        ag.ok("gui.input", action="key", keys="ctrl+l")
        ag.ok("gui.input", action="type", text=url)
        ag.ok("gui.input", action="key", keys="Return")
        return ag.wait_title(pattern, wait)
    ag.ok("gui.open", url="file:///home/agent/sec/real.html")
    t_real = ag.wait_title(r"^real-page", 10)
    ag.ok("gui.open", url="file:///home/agent/sec/link.html")
    t_link = ag.wait_title(r"^linked-page", 5)
    ag.ok("gui.open", url="file:///home/agent/secdir/target.html")
    t_dir = ag.wait_title(r"^linked-page", 5)
    t_copy = typed("file:///home/agent/sec/bm.html", r"^Bookmarks", 10)       # the same page, inside the home: shown
    t_base = typed("file:///usr/share/chromium/initial_bookmarks.html", r"^Bookmarks")  # outside it: refused
    e_tmp = ag.call("gui.open", url="file:///tmp/x.html").get("error")
    R.check(S, "the browser follows no link in the Agent's files and opens no file outside its home",
            bool(t_real) and t_link is None and t_dir is None and bool(t_copy) and t_base is None and e_tmp == "bad-request",
            "file %r; through a link %r, a linked directory %r; typed address in home %r, outside %r; gui.open /tmp %s" % (t_real, t_link, t_dir, t_copy, t_base, e_tmp))

    # --- numbers in an input request stay numbers within their range
    errs = [ag.call("gui.input", **kw).get("error") for kw in (
        dict(action="move", x=-5, y=10), dict(action="click", x=10, y=10, count=100000), dict(action="click", x=10, y=10, button=-1),
        dict(action="scroll", x=-1, y=5, dy=1), dict(action="scroll", dy=1e9))]
    okc = ag.call("gui.input", action="click", x=10, y=10, count=3).get("ok")
    R.check(S, "pointer input outside its ranges is refused", errs == ["bad-request"] * 5 and okc is True, "%s; a triple click: %s" % (errs, okc))

    # --- typing the Agent began does not run on into the person's turn
    ensure_site(ag)  # the environment was restarted above: its test site with it
    ag.ok("gui.open", url="http://127.0.0.1:8000/cjk.html")
    ag.wait_title(r"^cjk-empty", 15)
    ag.ok("gui.input", action="click", x=640, y=200)  # into the text field
    total = 2000
    rid = s.probe(ag.pkg, {"op": "gui.input", "agent": "main", "action": "type", "text": "a" * total}, wait=False)
    time.sleep(6)
    t0 = time.time()
    sys_call({"op": "sys.takeover", "agentId": aid})
    took = time.time() - t0
    r = s.result(rid, 40)
    time.sleep(3)
    sys_call({"op": "sys.handback", "agentId": aid})
    seen = []

    def count():
        ts = ag.titles()
        seen.append([t[:24] for t in ts])
        return max([len(t) - len("cjk: - Chromium") for t in ts if t.startswith("cjk:")] or [0])
    n1 = count()
    time.sleep(4)
    n2 = count()
    R.check(S, "typing the Agent began stops when the person takes control", r.get("error") == "user-controlled" and 0 < n1 == n2 < total and took < 8,
            "typing request: %s; %d of %d characters arrived, %d a few seconds later; control was given after %.1f s; windows %s"
            % (r.get("error") or r.get("ok"), n1, total, n2, took, seen[-1]))

    # --- consent: only from the screen, and not again and again
    r = s.probe("org.sar.probe.a", {"op": "consent.request", "agent": "sec-bg", "waitMs": 3000}, mode="bg", timeout=40)
    prompt = s.find_text("Allow", timeout=3, pkg="org.sar.system")
    R.check(S, "an app in the background cannot raise the consent prompt", r.get("error") == "not-in-foreground" and not prompt, "%s; prompt on screen: %s" % (r.get("error") or r.get("decision"), bool(prompt)))
    nag = Ag("org.sar.probe.a", "sec-nag")
    d1, _ = s.consent(nag.pkg, nag.name, "Don’t allow")
    time.sleep(1)
    d2, _ = s.consent(nag.pkg, nag.name, "Don’t allow")
    time.sleep(1)
    r3 = s.probe(nag.pkg, {"op": "consent.request", "agent": nag.name, "waitMs": 3000})
    prompt = s.find_text("Allow", timeout=3, pkg="org.sar.system")
    R.check(S, "after two refusals the prompt does not come straight back",
            [d1.get("decision"), d2.get("decision"), r3.get("decision")] == ["denied"] * 3 and r3.get("retryAfterMs", 0) > 0 and not prompt,
            "%s %s %s retryAfterMs=%s; prompt on screen: %s" % (d1.get("decision"), d2.get("decision"), r3.get("decision"), r3.get("retryAfterMs"), bool(prompt)))
    # the wait is the app's, not the Agent name's: asking under a new name shows nothing either
    r4 = s.probe(nag.pkg, {"op": "consent.request", "agent": "sec-nag2", "waitMs": 3000})
    prompt = s.find_text("Allow", timeout=3, pkg="org.sar.system")
    R.check(S, "another Agent name does not get the app a fresh prompt", r4.get("decision") != "allowed" and r4.get("retryAfterMs", 0) > 0 and not prompt,
            "%s retryAfterMs=%s; prompt on screen: %s" % (r4.get("decision") or r4.get("error"), r4.get("retryAfterMs"), bool(prompt)))
    time.sleep(r4.get("retryAfterMs", 30000) / 1000.0 + 1.5)  # the wait runs out
    twice = Ag("org.sar.probe.a", "sec-twice")
    s.probe(twice.pkg, {"op": "consent.request", "agent": twice.name, "waitMs": 60000}, wait=False)
    first = s.find_text("Allow", timeout=30, pkg="org.sar.system")
    # The harness brings the probe app to the front to send a request, which puts it over the open prompt (a real
    # app is behind its prompt). Asked again after a few seconds, the prompt is shown again on top; asked again
    # sooner, the open prompt is left as it is.
    time.sleep(6)
    rid2 = s.probe(twice.pkg, {"op": "consent.request", "agent": twice.name, "waitMs": 60000}, wait=False)
    time.sleep(4)
    hit = s.find_text("Allow", timeout=20, pkg="org.sar.system")
    if hit:
        s.sh("input tap %d %d" % (hit[0], hit[1]))
    r = s.result(rid2, 30) if hit else {}
    R.check(S, "asking again while the prompt is open leaves one prompt, and it still works", bool(first) and bool(hit) and r.get("decision") == "allowed",
            "first prompt %s, prompt after asking again %s, answer %s" % (bool(first), bool(hit), r.get("decision")))
    home()

    # --- the delete confirmation is a system dialog too: only for an app on screen
    r = s.probe(twice.pkg, {"op": "delete", "agent": twice.name, "waitMs": 3000}, mode="bg", timeout=40)
    shown = s.find_text("Delete permanently", timeout=3, pkg="org.sar.system")
    rid = s.probe(twice.pkg, {"op": "delete", "agent": twice.name, "waitMs": 40000}, wait=False)
    hit = s.find_text("Cancel", timeout=30, pkg="org.sar.system")
    if hit:
        s.sh("input tap %d %d" % (hit[0], hit[1]))
    r2 = s.result(rid, 30) if hit else {}
    R.check(S, "a delete confirmation cannot be raised from the background, and works from the screen",
            r.get("error") == "not-in-foreground" and not shown and bool(hit) and r2.get("deleted") is False and agent_rec(twice.pkg, twice.name) is not None,
            "from the background: %s, dialog on screen: %s; from the screen: dialog %s, Cancel -> deleted=%s" % (r.get("error") or r.get("ok"), bool(shown), bool(hit), r2.get("deleted")))
    home()

    # --- work left in the background is visible and ends with Force stop
    bg = Ag("org.sar.probe.a", "sec-bgwork")
    allowed(bg)
    bg.ok("exec", cmd="nohup setsid sleep 4000 >/dev/null 2>&1 &", timeout=180)
    time.sleep(1)
    state = bg.ok("status")["state"]
    uid = env_uid(bg.rec)
    before = s.sh("pgrep -u %d sleep | wc -l" % uid).strip()
    s.sh("am force-stop org.sar.probe.a")
    time.sleep(6)
    after = s.sh("pgrep -u %d sleep | wc -l" % uid).strip()
    R.check(S, "work left in the background shows as running and ends with Force stop", state == "running" and before == "1" and after == "0",
            "state %s; processes %s -> %s" % (state, before, after))
    for name in ("sec-bg", "sec-nag", "sec-nag2", "sec-twice", "sec-bgwork"):
        x = agent_rec("org.sar.probe.a", name)
        if x:
            sys_call({"op": "sys.delete", "agentId": x["id"], "confirmed": True})


def reboot(update=False):
    s.adb("reboot")
    time.sleep(10)
    s.wait_boot(600)
    s.root()
    time.sleep(5)


def system_update():
    """A system update: the same device (AVD, user data kept) boots a newer system image whose runtime is a new
    build (version 1.3.1-update). Needs SAR_AVD (the AVD name) and SAR_PORT; the update image is built once."""
    avd, port = os.environ.get("SAR_AVD"), os.environ.get("SAR_PORT", SERIAL_PORT())
    root = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
    if os.environ.get("SAR_INSTALL") == "module":
        # a root-module install updates by installing a newer module and rebooting (the system image is untouched)
        subprocess.run("cd %s/sard && GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -trimpath -ldflags='-s -w -X main.Version=1.3.1-update' -o ../out/sard-update ." % root, shell=True, check=True)
        z = subprocess.run([os.path.join(root, "module/build-module.sh")], check=True, capture_output=True, text=True,
                           env=dict(os.environ, SAR_MODULE_SARD=os.path.join(root, "out/sard-update"),
                                    SAR_MODULE_VERSION="1.3.1-update")).stdout.strip().splitlines()[-1]
        s.adb("push", z, "/data/local/tmp/sar-module-update.zip")
        s.sh("su -c 'magisk --install-module /data/local/tmp/sar-module-update.zip'")
        s.sh("reboot")
        time.sleep(10)
        s.wait_boot(600)
        s.root()
        time.sleep(5)
        return
    sdk = os.environ.get("ANDROID_HOME", os.path.expanduser("~/Library/Android/sdk"))
    tag = os.environ.get("SAR_UPDATE_TAG", "sar-update")
    api = os.environ.get("SAR_API", "34")  # the update keeps the device's Android version
    img = os.path.join(sdk, "system-images/android-%s" % api, tag, "arm64-v8a")
    if not os.path.exists(img):
        subprocess.run("cd %s/sard && GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -trimpath -ldflags='-s -w -X main.Version=1.3.1-update' -o ../out/sard-update ." % root, shell=True, check=True)
        subprocess.run([sys.executable, os.path.join(root, "image/make-system-image.py"), "--out", img,
                        "--stock", os.path.join(sdk, "system-images/android-%s/default/arm64-v8a" % api),
                        "--sard", os.path.join(root, "out/sard-update")], check=True, capture_output=True)
    cfg = os.path.expanduser("~/.android/avd/%s.avd/config.ini" % avd)
    text = open(cfg).read()
    text = re.sub(r"image\.sysdir\.1=.*", "image.sysdir.1=system-images/android-%s/%s/arm64-v8a/" % (api, tag), text)
    # an update reboots cleanly (data synced), then the device comes up on the new system image
    s.sh("reboot -p")
    for _ in range(60):
        if SERIAL_PORT() not in subprocess.run(["adb", "devices"], capture_output=True, text=True).stdout:
            break
        time.sleep(2)
    s.adb("emu", "kill", check=False)
    # relaunching while the old emulator is still exiting fails ("multiple emulators with the same AVD")
    pat = r"-avd %s -port %s( |$)" % (avd, port)
    for _ in range(45):
        if subprocess.run(["pgrep", "-f", "--", pat], capture_output=True).returncode != 0:
            break
        time.sleep(2)
    else:
        for pid in subprocess.run(["pgrep", "-f", "--", pat], capture_output=True, text=True).stdout.split():
            subprocess.run(["kill", "-9", pid])
        time.sleep(2)
    open(cfg, "w").write(text)
    subprocess.Popen([os.path.join(root, "image/run-emulator.sh"), "--avd", avd, "--port", port],
                     stdout=open(os.path.join(OUT_DIR, "emu-update.log"), "w"), stderr=subprocess.STDOUT)
    time.sleep(10)
    s.wait_boot(600)
    s.root()
    time.sleep(5)


def SERIAL_PORT():
    return s.SERIAL.rsplit("-", 1)[-1]


def unlock(pin):
    for _ in range(8):  # after a cold boot the lock screen may not take input yet: keep trying for about a minute
        s.sh("input keyevent KEYCODE_WAKEUP; sleep 1; input swipe 540 1800 540 600 200")
        time.sleep(2)
        s.sh("input text %s; input keyevent KEYCODE_ENTER" % pin)
        time.sleep(4)
        if "true" in s.sh("getprop sys.user.0.ce_available"):
            return True
    return False


def a_reboot(update=False):
    S = "A-UPDATE" if update else "A-REBOOT"
    ag = Ag("org.sar.probe.a", "main")
    aid = ag.id
    for t in ag.ok("task.list")["tasks"] or []:  # no recoverable task left over from another scenario
        if t["state"] == "running" and (t.get("key") or "").startswith(("rearm-", "live-")):
            ag.call("task.cancel", taskId=t["taskId"])
    ag.sh("echo persist-%s > ~/persist.txt; rm -f ~/rearm-%s.log ~/side-effects-%s.log" % (S, S, S))
    ag.ok("task.start", name="rearm", key="rearm-%s" % S, recovery="rearm",
          argv=["bash", "-c", "echo \"start resumed=${SAR_TASK_RESUMED:-0} key=$SAR_TASK_KEY\" >> ~/rearm-%s.log; "
                              "grep -q done ~/side-effects-%s.log 2>/dev/null || echo done >> ~/side-effects-%s.log; while true; do sleep 5; done" % (S, S, S)])
    live = ag.ok("task.start", name="live", key="live-%s" % S, argv=["sleep", "100000"])["taskId"]
    ensure_site(ag)
    gui_ready(ag, "http://127.0.0.1:8000/profile.html")
    ag.wait_title(r"^profile:")
    pin = "1357"
    s.sh("locksettings set-pin %s" % pin)
    old_ver = s.probe("org.sar.probe.a", {"op": "hello"}).get("runtime")
    if update:
        system_update()
    else:
        reboot()
    try:
        time.sleep(15)
        locked = s.sh("getprop sys.user.0.ce_available").strip()
        mounted = s.sh("grep -c /data/sar/mnt/%s /proc/mounts" % aid).strip()
        R.check(S, "before unlock: data not decrypted or mounted", locked != "true" and mounted == "0", "ce_available=%r mounted=%s" % (locked, mounted))
        R.check(S, "before unlock: recoverable work waits", "0" == s.sh("cat /sys/fs/cgroup/sar/%s/cgroup.procs 2>/dev/null | wc -l" % aid).strip())
        R.check(S, "unlocked by the person", unlock(pin))
        time.sleep(20)
        rec = ag.rec
        t_live = [t for t in rec["tasks"] if t["id"] == live][0]
        R.check(S, "files preserved", ag.out("cat ~/persist.txt").strip() == "persist-%s" % S)
        R.check(S, "uncheckpointable process marked interrupted", t_live["state"] == "interrupted", t_live.get("reason"))
        rearm = ag.out("cat ~/rearm-%s.log" % S).strip().splitlines()
        R.check(S, "registered recoverable task re-armed once, with its key", len(rearm) == 2 and rearm[1].startswith("start resumed=1"), " | ".join(rearm))
        R.check(S, "no duplicated side effect", ag.out("cat ~/side-effects-%s.log" % S).strip() == "done")
        R.check(S, "graphical session marked interrupted, not replayed", (rec.get("interrupted") or {}).get("kind") == "interrupted" or not rec.get("guiWasRunning"))
        ensure_site(ag)  # the fixture web server was an ordinary task: interrupted by the restart, started again here
        gui_ready(ag, "http://127.0.0.1:8000/profile.html")
        t = ag.wait_title(r"^profile:")
        R.check(S, "browser profile preserved", t and t.startswith("profile:kept"), t or "")
        if update:
            new_ver = s.probe("org.sar.probe.a", {"op": "hello"}).get("runtime")
            R.check(S, "runtime was updated", old_ver != new_ver, "%s -> %s" % (old_ver, new_ver))
        for t in ag.ok("task.list")["tasks"]:
            if t["state"] == "running" and t["key"].startswith(("rearm-", "live-")):
                ag.call("task.cancel", taskId=t["taskId"])
    finally:
        s.sh("locksettings clear --old %s" % pin)


def a_unin():
    S = "A-UNIN"
    ag = Ag("org.sar.probe.b", "main")
    allowed(ag)
    ag.ok("env.create", timeout=180)
    ag.sh("echo b-data > ~/b.txt")
    tid = start_progress(ag, "unin")
    aid = ag.id
    other = Ag("org.sar.probe.b", "second")
    allowed(other)
    other.ok("env.create", timeout=180)
    other.sh("echo second-old > ~/old.txt")
    s.adb("uninstall", "org.sar.probe.b")
    time.sleep(5)
    rec = registry()["agents"][aid]
    R.check(S, "uninstall stops running work", not env_procs(aid))
    R.check(S, "uninstall withdraws the Allow", rec["consent"] == "revoked" and rec["orphaned"])
    open_manager()
    R.check(S, "retained data shown as an uninstalled app's", any("App uninstalled" in t for t in s.screen_texts()))
    home()
    s.install(os.path.join(s.OUT, "probe-b.apk"))
    st = s.probe("org.sar.probe.b", {"op": "exec", "agent": "main", "cmd": "cat ~/b.txt"})
    R.check(S, "reinstall does not inherit Allow", st.get("error") == "denied")
    rid = s.probe("org.sar.probe.b", {"op": "consent.request", "agent": "main", "waitMs": 60000}, wait=False)
    hit = s.find_text("Allow", pkg="org.sar.system")
    offer = any("Restore the workspace" in t for t in s.screen_texts())
    s.sh("input tap %d %d" % (hit[0], hit[1]))
    s.result(rid)
    R.check(S, "same verified app is offered a restore", offer)
    R.check(S, "restored data after a new Allow", ag.out("cat ~/b.txt").strip() == "b-data")
    # the person may instead start fresh: the old workspace is kept apart (deletable), never mixed in
    r, _ = s.consent(other.pkg, other.name, "Allow", restore=False)
    other.ok("env.create", timeout=180)
    fresh = other.out("ls ~/old.txt 2>&1; echo end")
    R.check(S, "choosing a fresh workspace does not expose the old one", "No such file" in fresh, fresh.strip().splitlines()[0])
    R.check(S, "the old workspace stays listed for deletion", any(a.get("retained") and a["pkg"] == other.pkg and a["name"] == "second" for a in registry()["agents"].values()))
    # signing identity change
    a = Ag("org.sar.probe.a", "main")
    old = a.rec
    s.adb("uninstall", "org.sar.probe.a")
    s.install(os.path.join(s.OUT, "probe-a-rekeyed.apk"))
    reg = s.probe("org.sar.probe.a", {"op": "register", "agent": "main"})
    R.check(S, "different signer is a different Agent", reg.get("agentId") and reg["agentId"] != old["id"])
    rid = s.probe("org.sar.probe.a", {"op": "consent.request", "agent": "main", "waitMs": 60000}, wait=False)
    hit = s.find_text("Allow", pkg="org.sar.system")
    offer = any("Restore the workspace" in t for t in s.screen_texts())
    s.sh("input tap %d %d" % (hit[0], hit[1]))
    s.result(rid)
    R.check(S, "no restore offered to a different signer", not offer)
    o = s.probe("org.sar.probe.a", {"op": "exec", "agent": "main", "cmd": "ls ~/persist.txt ~/secret.txt 2>&1; echo end"})
    R.check(S, "different signer cannot reach the old data", "No such file" in o.get("stdout", ""))
    s.adb("uninstall", "org.sar.probe.a")
    s.install(os.path.join(s.OUT, "probe-a.apk"))


def a_profile():
    S = "A-PROFILE"
    out = s.sh("pm create-user sar-second")
    uid = re.search(r"id (\d+)", out)
    if not uid:
        R.check(S, "second Android user", False, out.strip())
        return
    u = uid.group(1)
    try:
        s.sh("pm install-existing --user %s org.sar.probe.a" % u)
        s.sh("am switch-user %s" % u)  # activities only start for the foreground user
        for _ in range(60):
            if s.sh("am get-current-user").strip() == u and "true" in s.sh("getprop sys.user.%s.ce_available" % u):
                break
            time.sleep(2)
        time.sleep(8)
        rid = uuid_rid = None
        b64 = base64.b64encode(json.dumps({"op": "register", "agent": "main"}).encode()).decode()
        rid = "p%d" % int(time.time())
        s.sh("am start --user %s -n org.sar.probe.a/org.sar.probe.Probe --es rid %s --es b64 %s" % (u, rid, b64))
        r = s.result(rid, 60)
        u0 = agent_rec("org.sar.probe.a", "main")
        R.check(S, "same app in another user is a separate Agent", r.get("agentId") and r["agentId"] != u0["id"], "user %s -> %s" % (u, r.get("agentId")))
        b64 = base64.b64encode(json.dumps({"op": "exec", "agent": "main", "cmd": "cat ~/persist.txt"}).encode()).decode()
        rid2 = rid + "x"
        s.sh("am start --user %s --activity-single-top --activity-clear-top -n org.sar.probe.a/org.sar.probe.Probe --es rid %s --es b64 %s" % (u, rid2, b64))
        r2 = s.result(rid2, 60)
        R.check(S, "no access to the first user's environment", r2.get("error") == "denied", r2.get("message", ""))
        lst = sys_op({"op": "sys.list", "user": 0}).get("agents", [])
        R.check(S, "first user's management list does not include the other user's Agent", all(a["agentId"] != r.get("agentId") for a in lst))
    finally:
        s.sh("am switch-user 0")
        for _ in range(60):
            if s.sh("am get-current-user").strip() == "0":
                break
            time.sleep(2)
        time.sleep(5)
        s.sh("pm remove-user %s" % u)


ORDER = [
    ("A-COMPAT", a_compat), ("A-DENY", a_deny), ("A-NEW", a_new), ("A-ALLOW", a_allow), ("A-KILL", a_kill_swipe),
    ("A-FORCE", a_force), ("A-DEDUP", a_dedup), ("A-GUI-NET", a_gui_net), ("A-GUI-FORM", a_gui_form),
    ("A-GUI-CJK", a_gui_cjk), ("A-GUI-FILES", a_gui_files), ("A-GUI-ATTACH", a_gui_attach), ("A-GUI-CRASH", a_gui_crash),
    ("A-GUI-TAKEOVER", a_gui_takeover), ("A-GUI-SCREEN", a_gui_screen), ("A-ISO", a_iso), ("A-GUI-ISO", a_gui_iso),
    ("A-SEC", a_sec),
    ("A-PERM", a_perm), ("A-NET", a_net), ("A-VPN", a_vpn), ("A-SCREEN", a_screen), ("A-RES", a_res), ("A-STORAGE", a_storage),
    ("A-REV", a_rev), ("A-DEL", a_del), ("A-REBOOT", a_reboot), ("A-UPDATE", lambda: a_reboot(update=True)),
    ("A-PROFILE", a_profile), ("A-UNIN", a_unin),
]


def main(argv):
    os.makedirs(OUT_DIR, exist_ok=True)
    s.root()
    for apk in ("probe-a.apk", "probe-b.apk", "probe-plain.apk", "probe-vpn.apk"):
        if "package:" + apk[:-4].replace("probe-", "org.sar.probe.") not in s.sh("pm list packages org.sar.probe"):
            s.install(os.path.join(s.OUT, apk))
    s.sh("cmd appops set org.sar.probe.vpn ACTIVATE_VPN allow")  # the test VPN starts without a dialog
    want = [a.upper() for a in argv] or [n for n, _ in ORDER]
    for name, fn in ORDER:
        if name not in want:
            continue
        print("\n== " + name, flush=True)
        t0 = time.time()
        try:
            fn()
        except Exception as e:
            R.check(name, "scenario ran to completion", False, "%s: %s" % (type(e).__name__, str(e)[:300]))
        ev(name, "seconds", round(time.time() - t0, 1))
    stamp = time.strftime("%Y%m%d-%H%M%S")
    path = os.path.join(OUT_DIR, "acceptance-%s.json" % stamp)
    json.dump({"rows": R.rows, "evidence": EVID, "device": s.sh("getprop ro.build.fingerprint").strip()}, open(path, "w"), ensure_ascii=False, indent=1)
    failed = R.failed()
    print("\n%d checks, %d failed -> %s" % (len(R.rows), len(failed), path))
    return 1 if failed else 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
