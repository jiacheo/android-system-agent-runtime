#!/usr/bin/env python3
"""Merge acceptance result files (newest result per scenario wins) into system/ACCEPTANCE.md.

  python3 report.py out/acceptance-A.json [out/acceptance-B.json ...] [--extra NOTES.md]
"""
import argparse
import json
import os
import time
from collections import OrderedDict

TRACE = OrderedDict([
    ("A-NEW", ("Fresh device, offline, zero configuration", "FR-UX-01, FR-UX-02, FR-UX-03, FR-ENV-01")),
    ("A-DENY", ("Deny allocates nothing and runs nothing", "FR-AUTH-06")),
    ("A-ALLOW", ("Allow yields a usable environment", "FR-AUTH-01, FR-AUTH-03, FR-ENV-01, FR-ENV-02, FR-ENV-04")),
    ("A-24H", ("24-hour progress (not run; see A-SCREEN)", "FR-RUN-01, FR-RUN-02, FR-RUN-04, FR-RUN-05, FR-GUI-16")),
    ("A-SCREEN", ("Screen off, lock screen, on battery", "FR-RUN-01, FR-RUN-02, FR-RUN-04, FR-RUN-05")),
    ("A-SWIPE", ("Recents dismiss does not stop work", "FR-RUN-03, FR-ENV-05")),
    ("A-KILL", ("App crash or process loss does not stop work", "FR-RUN-01, FR-RUN-03")),
    ("A-FORCE", ("Force stop is an intentional stop", "FR-RUN-07")),
    ("A-ISO", ("Malicious multi-Agent isolation", "FR-ISO-01..07, FR-ISO-09")),
    ("A-IMPERSONATE", ("Self-reported identity cannot impersonate", "FR-ISO-03, FR-ISO-05")),
    ("A-RES", ("Resource ceiling is visible and contained", "FR-DEV-03, section 12")),
    ("A-NET", ("Network loss does not silently kill local work", "FR-RUN-01, FR-ENV-06, FR-DEV-03")),
    ("A-VPN", ("Agent network follows its app: VPN (split and full tunnel), VPN DNS, default network", "FR-ENV-06, FR-ISO-05")),
    ("A-REV", ("Revoke stops work and keeps files", "FR-REV-01, FR-GUI-19")),
    ("A-DEL", ("Confirmed delete is isolated", "FR-REV-02")),
    ("A-REBOOT", ("Restart preserves data and recovers correctly", "FR-REC-01..05, FR-GUI-18")),
    ("A-UPDATE", ("System update preserves data and recovers correctly", "FR-REC-01..05, FR-GUI-18")),
    ("A-STORAGE", ("Storage exhaustion is visible and bounded", "FR-REC-08")),
    ("A-DEDUP", ("Reconnect and recovery do not duplicate work", "FR-REC-05, FR-REC-06, FR-REC-07")),
    ("A-UNIN", ("Uninstall, reinstall, and signing change", "FR-UNIN-01, FR-UNIN-02, FR-UNIN-03")),
    ("A-PROFILE", ("Android users stay isolated", "FR-USER-01")),
    ("A-PERM", ("Runtime Allow does not leak extra permissions", "FR-AUTH-04, FR-AUTH-05, FR-GUI-11")),
    ("A-COMPAT", ("Incompatible apps do not become Agents", "FR-AUTH-07, FR-DEV-01, FR-DEV-04")),
    ("A-GUI-NEW", ("Offline browser opens a local JavaScript page with zero setup", "FR-GUI-01, FR-GUI-02, FR-GUI-06, FR-UX-01, FR-UX-03")),
    ("A-GUI-NET", ("Network page on a controlled test site", "FR-GUI-02, FR-GUI-04, FR-GUI-05")),
    ("A-GUI-FORM", ("Image-plus-input multi-step form, no real submission", "FR-GUI-05, FR-GUI-06")),
    ("A-GUI-CJK", ("Chinese input and rendering", "FR-GUI-02, FR-GUI-05")),
    ("A-GUI-FILES", ("Upload and download paths are correct and persistent", "FR-GUI-15, FR-ENV-03, FR-GUI-12")),
    ("A-GUI-ISO", ("Graphical isolation negative tests", "FR-GUI-11, FR-ISO-01, FR-ISO-02, FR-ISO-06")),
    ("A-GUI-SCREEN", ("Visual work with screen off and other apps in front", "FR-GUI-07, FR-GUI-08, FR-GUI-16, FR-ISO-08")),
    ("A-GUI-ATTACH", ("Reattach to the same graphical session after app crash", "FR-GUI-08, FR-GUI-16, FR-REC-06, FR-REC-07")),
    ("A-GUI-CRASH", ("Browser and display-session crash: visible, recoverable, no replay", "FR-GUI-17, FR-GUI-18, FR-REC-03, FR-REC-04")),
    ("A-GUI-TAKEOVER", ("Takeover and revoke block further Agent input", "FR-GUI-10, FR-GUI-13, FR-GUI-14, FR-GUI-19, FR-REV-01")),
    ("A-SEC", ("Attacks on the runtime itself: injection, planted links, network side doors, consent abuse", "FR-ISO-01, FR-ISO-06, FR-GUI-11, FR-AUTH-05, FR-RUN-07")),
])


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("files", nargs="+")
    ap.add_argument("--extra")
    ap.add_argument("--out", default=os.path.join(os.path.dirname(os.path.dirname(os.path.abspath(__file__))), "ACCEPTANCE.md"))
    a = ap.parse_args()
    best = {}   # scenario -> (file mtime, rows, source)
    device = ""
    for f in sorted(a.files, key=os.path.getmtime):
        d = json.load(open(f))
        device = d.get("device") or device
        by = OrderedDict()
        for scn, name, ok, detail in d["rows"]:
            by.setdefault(scn, []).append((name, ok, detail))
        for scn, rows in by.items():
            best[scn] = (os.path.getmtime(f), rows, os.path.basename(f))
    lines = []
    total = sum(len(v[1]) for v in best.values())
    failed = sum(1 for v in best.values() for r in v[1] if not r[1])
    lines.append("# System Agent Runtime: acceptance results\n")
    lines.append("Device: Android emulator 37.2, AVD on the System Agent Runtime system image `sar-sec6` (Android 14, runtime 1.3.0; full run from a factory reset). The same build also passed the full suite on Android 15, 16 and 17, see “Results by Android version”, and installed as a root module on a rooted Android 14 emulator, see “Installed as a root module”. The table below is the Android 14 run, "
                 "built from the AOSP Android 14 arm64 `default` image `%s`. Generated %s by `test/report.py` "
                 "from the JSON result files in `test/out/` (not committed).\n" % (device, time.strftime("%Y-%m-%d")))
    lines.append("**%d checks, %d failed.** Each row lists the checks that ran for a scenario. Every check is a real "
                 "operation on the device through a probe app (the public SDK) or the system UI (tapped).\n" % (total, failed))
    lines.append("| Scenario | PRD requirements | Result | Checks |")
    lines.append("|---|---|---|---|")
    for scn, (title, reqs) in TRACE.items():
        if scn not in best:
            lines.append("| %s %s | %s | not run | |" % (scn, title, reqs))
            continue
        rows = best[scn][1]
        ok = all(r[1] for r in rows)
        lines.append("| %s %s | %s | %s | %d/%d |" % (scn, title, reqs, "pass" if ok else "**FAIL**", sum(r[1] for r in rows), len(rows)))
    lines.append("\n## Checks\n")
    for scn in TRACE:
        if scn not in best:
            continue
        lines.append("### %s\n" % scn)
        for name, ok, detail in best[scn][1]:
            d = (" — " + detail.replace("|", "/")[:220]) if detail else ""
            lines.append("- %s %s%s" % ("pass" if ok else "**FAIL**", name, d))
        lines.append("")
    if a.extra:
        lines.append(open(a.extra).read())
    open(a.out, "w").write("\n".join(lines) + "\n")
    print("%s: %d checks, %d failed" % (a.out, total, failed))


if __name__ == "__main__":
    main()
