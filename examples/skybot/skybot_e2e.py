"""End-to-end: SkyBot's backend runs inside the System Agent Runtime and a bot completes a visual task with the
sandbox browser. Talks to the server through the SkyBot app's own forwarder (adb forward to the app's
127.0.0.1:8787), exactly the path the app uses.

  python3 skybot_e2e.py --key-file FILE [--prompt TEXT]

The DeepSeek key is read from the file and sent only to this local server; it is never printed.
"""
import argparse
import json
import os
import sys
import time
import urllib.request

sys.path.insert(0, os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", "..", "test"))
import sarlib as s  # noqa: E402

PORT = 18787


def agent_id_for(pkg, agent):
    out = s.sh("cat /data/sar/registry.json")
    reg = json.loads(out)
    for a in reg["agents"].values():
        if a["pkg"] == pkg and a["name"] == agent and not a.get("retained"):
            return a["id"]
    raise RuntimeError("no agent for %s/%s" % (pkg, agent))


def api(token, method, path, body=None, timeout=30):
    req = urllib.request.Request("http://127.0.0.1:%d%s" % (PORT, path), method=method,
                                 data=None if body is None else json.dumps(body).encode(),
                                 headers={"Authorization": "Bearer " + token, "Content-Type": "application/json"})
    with urllib.request.urlopen(req, timeout=timeout) as r:
        return json.loads(r.read().decode())


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--key-file", required=True, help="file holding the model API key")
    ap.add_argument("--prompt", default=(
        "请用你的沙箱浏览器（skybrowser 工具）完成：1) browser_start 并打开 https://example.com ；"
        "2) 截图；3) 告诉我页面的大标题文字，以及页面上那个链接的文字。只根据截图回答，最后说明你用了哪些 browser_ 工具。"))
    ap.add_argument("--timeout", type=int, default=600)
    a = ap.parse_args()
    s.root()
    adb_fwd = s.adb("forward", "tcp:%d" % PORT, "tcp:8787")
    aid = agent_id_for("eth.jtalk.bots_app", "backend")
    token = s.sh("cat /data/sar/mnt/%s/home/workspace/server-data/auth-token" % aid).strip()
    h = api(token, "GET", "/health")
    print("health:", {k: h[k] for k in ("ok", "sandbox", "engine", "bots")})
    print("sandbox:", api(token, "GET", "/sandbox"))
    key = open(a.key_file).read().strip()
    st = api(token, "POST", "/settings", {"deepseekApiKey": key, "provider": "deepseek"}, timeout=120)
    print("settings: key set =", bool(st.get("keySet", st.get("deepseekKeySet", True))))
    for _ in range(60):
        if api(token, "GET", "/health").get("codex"):
            break
        time.sleep(2)
    before = api(token, "GET", "/bots/main/messages?after=0")
    last = max([m.get("seq", 0) for m in before.get("messages", [])] + [0])
    r = api(token, "POST", "/bots/main/messages", {"text": a.prompt})
    print("sent:", {k: r[k] for k in r if k in ("ok", "queued", "steered", "id")})
    t0 = time.time()
    reply = None
    while time.time() - t0 < a.timeout:
        time.sleep(5)
        st = api(token, "GET", "/bots/main/state")
        msgs = api(token, "GET", "/bots/main/messages?after=%d" % last).get("messages", [])
        bot_msgs = [m for m in msgs if m.get("role") in ("assistant", "bot") and not m.get("partial")]
        busy = st.get("running")
        print("  %3ds busy=%s status=%s" % (time.time() - t0, bool(busy), (st.get("status") or "")[:80]), flush=True)
        if bot_msgs and not busy:
            reply = bot_msgs[-1]
            break
    if not reply:
        print("no reply in time")
        return 1
    print("\nBOT REPLY:\n" + (reply.get("text") or json.dumps(reply, ensure_ascii=False))[:2000])
    log = s.sh("ls -t /data/sar/mnt/%s/logs/t-*.log | head -1 | xargs grep -E 'skybrowser|browser_' | tail -5" % aid)
    print("\nserver log mentions:\n" + log)
    return 0


if __name__ == "__main__":
    sys.exit(main())
