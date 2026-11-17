"""Host-side helpers for System Agent Runtime acceptance tests on an emulator (adb).

Apps are played by the probe APK (probe) built under several package names. Every request goes through
the public SDK inside the probe, so the runtime sees a real app UID. Results come back over logcat.
"""
import base64
import json
import os
import re
import subprocess
import time
import uuid
import xml.etree.ElementTree as ET

SERIAL = os.environ.get("SAR_SERIAL", "emulator-5580")
ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
OUT = os.path.join(ROOT, "out")


def adb(*args, check=True, timeout=120, input=None):
    p = subprocess.run(["adb", "-s", SERIAL, *args], capture_output=True, timeout=timeout, input=input)
    if check and p.returncode != 0:
        raise RuntimeError("adb %s: %s" % (" ".join(args), (p.stderr or p.stdout).decode(errors="replace")))
    return p.stdout.decode(errors="replace")


def adb_bytes(*args, timeout=120):
    return subprocess.run(["adb", "-s", SERIAL, *args], capture_output=True, timeout=timeout).stdout


def sh(cmd, check=False, timeout=120):
    return adb("shell", cmd, check=check, timeout=timeout)


def root():
    adb("root", check=False)
    for _ in range(30):
        if sh("id -u").strip() == "0":
            return
        time.sleep(1)


def wait_boot(timeout=300):
    adb("wait-for-device", timeout=timeout)
    end = time.time() + timeout
    while time.time() < end:
        if sh("getprop sys.boot_completed").strip() == "1":
            return
        time.sleep(2)
    raise RuntimeError("boot timeout")


def probe(pkg, req, mode="raw", timeout=60, wait=True):
    """Send one contract request from app `pkg`; returns the parsed reply (or the rid when wait=False)."""
    rid = uuid.uuid4().hex[:10]
    b64 = base64.b64encode(json.dumps(req).encode()).decode()
    sh("am start --activity-single-top --activity-clear-top -n %s/org.sar.probe.Probe --es rid %s --es b64 %s --es mode %s >/dev/null" % (pkg, rid, b64, mode))
    keep_unfrozen(pkg)
    _rid_pkg[rid] = pkg
    if not wait:
        return rid
    return result(rid, timeout)


_rid_pkg = {}


def keep_unfrozen(pkg):
    """The probe moves itself to the background while its request runs (an app that left), and Android's cached-app
    freezer would then stop it after a few seconds: a reply arriving later sits unread until the next am start. The
    probe is a test driver, so keep it unfrozen for its process lifetime (Android 14+: am unfreeze --sticky)."""
    sh("am unfreeze --sticky %s >/dev/null 2>&1" % pkg)


def result(rid, timeout=60):
    end = time.time() + timeout
    pkg, n = _rid_pkg.get(rid), 0
    while time.time() < end:
        n += 1
        if pkg and n % 5 == 0:
            keep_unfrozen(pkg)  # covers a probe process that was (re)started for this request
        out = adb("logcat", "-d", "-v", "raw", "-s", "SARPROBE", check=False)
        parts = {}
        whole = None
        for line in out.splitlines():
            if not line.startswith(rid):
                continue
            rest = line[len(rid):]
            m = re.match(r"#(\d+) (.*)", rest)
            if m:
                parts[int(m.group(1))] = m.group(2)
            elif rest.startswith(" "):
                whole = rest[1:]
        text = whole if whole is not None else ("".join(parts[i] for i in sorted(parts)) if parts else None)
        if text:
            try:
                return json.loads(text)
            except ValueError:
                pass  # parts still arriving
        time.sleep(0.5)
    # Leave evidence of what the runtime was doing: sard's goroutine stacks (SIGUSR1), then wait for a late reply.
    sh("kill -USR1 $(pidof sard)")
    time.sleep(1.5)
    dump = os.path.join(os.path.dirname(os.path.abspath(__file__)), "out", "stall-%s.txt" % rid)
    os.makedirs(os.path.dirname(dump), exist_ok=True)
    with open(dump, "wb") as f:
        f.write(adb_bytes("exec-out", "cat", "/data/sar/sard-stacks.txt"))
        f.write(b"\n---- sard.log tail ----\n" + adb_bytes("exec-out", "tail", "-60", "/data/sar/sard.log"))
        # is the waiting app frozen by Android's cached-app freezer (its reply would then wait for the next am start)?
        f.write(b"\n---- probe processes ----\n" + adb_bytes(
            "exec-out", "sh", "-c", "dumpsys activity processes | grep -E 'ProcessRecord.*org.sar.probe|mFrozen|isFrozen|curProcState|setProcState' | grep -B1 -A3 org.sar.probe | head -40"))
        f.write(b"\n---- freezer log ----\n" + adb_bytes(
            "exec-out", "sh", "-c", "logcat -d -b all | grep -iE 'freez' | grep -i probe | tail -20"))
    late = None
    for _ in range(120):
        out = adb("logcat", "-d", "-v", "time", "-s", "SARPROBE", check=False)
        hit = [l for l in out.splitlines() if (" %s " % rid) in l or (" %s#" % rid) in l]
        if hit:
            late = hit[0][:200]
            break
        time.sleep(1)
    with open(dump, "ab") as f:
        f.write(("\n---- late reply ----\n%s\n" % late).encode())
    raise TimeoutError("no reply for %s (stacks: %s; late reply: %s)" % (rid, dump, late))


def install(apk, *flags):
    adb("install", "-r", "-g", *flags, apk, timeout=300)


def ui_dump():
    sh("uiautomator dump /data/local/tmp/ui.xml >/dev/null 2>&1")
    xml = sh("cat /data/local/tmp/ui.xml")
    try:
        return ET.fromstring(xml[xml.index("<?xml"):] if "<?xml" in xml else xml)
    except Exception:
        return None


def find_text(text, timeout=20, pkg=None):
    end = time.time() + timeout
    while time.time() < end:
        tree = ui_dump()
        if tree is not None:
            for n in tree.iter("node"):
                label = n.get("text") or n.get("content-desc") or ""  # icon buttons carry their label as content-desc
                if label.lower() == text.lower() and (pkg is None or n.get("package") == pkg):
                    m = re.findall(r"\d+", n.get("bounds", ""))
                    if len(m) == 4:
                        x1, y1, x2, y2 = map(int, m)
                        return (x1 + x2) // 2, (y1 + y2) // 2, tree
        time.sleep(0.7)
    return None


def screen_texts():
    tree = ui_dump()
    return [n.get("text") for n in tree.iter("node") if n.get("text")] if tree is not None else []


def tap_text(text, timeout=20, pkg=None):
    hit = find_text(text, timeout, pkg)
    if not hit:
        raise RuntimeError("no %r on screen" % text)
    sh("input tap %d %d" % (hit[0], hit[1]))
    return True


def consent(pkg, agent, decision="Allow", restore=None, timeout=60):
    """Request consent from `pkg` and answer the system prompt the way a person would (by tapping)."""
    rid = probe(pkg, {"op": "consent.request", "agent": agent, "waitMs": 60000}, wait=False)
    hit = find_text(decision, timeout=timeout, pkg="org.sar.system")
    if not hit:
        raise RuntimeError("system consent prompt did not appear")
    texts = [n.get("text") for n in hit[2].iter("node") if n.get("text")]
    if restore is False:
        for n in hit[2].iter("node"):
            if n.get("class") == "android.widget.CheckBox" and n.get("checked") == "true":
                m = list(map(int, re.findall(r"\d+", n.get("bounds"))))
                sh("input tap %d %d" % ((m[0] + m[2]) // 2, (m[1] + m[3]) // 2))
    sh("input tap %d %d" % (hit[0], hit[1]))
    return result(rid, timeout), texts


def sard_log(lines=40):
    return sh("tail -%d /data/sar/sard.log" % lines)


def in_env(agent_id, cmd, uid=None, timeout=60):
    """Run a command inside an environment from the host side (as the environment's agent user), bypassing apps.
    Used only by attack tests to act *as a malicious Agent*."""
    raise NotImplementedError


class Report:
    def __init__(self):
        self.rows = []

    def check(self, scenario, name, ok, detail=""):
        detail = detail if isinstance(detail, str) else json.dumps(detail, ensure_ascii=False)
        self.rows.append((scenario, name, bool(ok), detail))
        print("%s %-14s %s%s" % ("PASS" if ok else "FAIL", scenario, name, (" — " + detail) if detail else ""), flush=True)
        return ok

    def failed(self):
        return [r for r in self.rows if not r[2]]
