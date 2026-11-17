"""Test pages and helper programs written into Agent environments by the acceptance tests.
Pages use fixed, large elements so that a scripted visual agent can operate them by screen coordinates only."""

# A full-viewport button; each click increments a counter shown in the page and the window title (A-GUI-NEW).
COUNTER = """<!doctype html><meta charset=utf-8><title>counter-0</title>
<style>html,body{margin:0;height:100%}button{position:fixed;inset:0;width:100vw;height:100vh;font:48px sans-serif;background:#3b6}</style>
<button id=b onclick="n++;document.title='counter-'+n;b.textContent='clicked '+n">click me (JS)</button>
<script>var n=0;</script>"""

# A ticking page: visible progress without a viewer (A-GUI-SCREEN, A-24H graphical variant).
CLOCK = """<!doctype html><meta charset=utf-8><title>tick-0</title>
<body style="font:64px monospace;margin:40px"><div id=t>0</div>
<script>var i=0;setInterval(function(){i++;document.getElementById('t').textContent=i;document.title='tick-'+i},1000)</script>"""

# Chinese and English input; the typed value is mirrored into the title (A-GUI-CJK).
CJK = """<!doctype html><meta charset=utf-8><title>cjk-empty</title>
<style>input{position:fixed;left:0;top:0;width:100vw;height:50vh;font:40px sans-serif}div{position:fixed;top:55vh;font:40px sans-serif}</style>
<input id=i autofocus oninput="document.title='cjk:'+i.value;o.textContent=i.value"><div>中文显示测试 English text<br><span id=o></span></div>"""

# Two-step form; the final submit goes only to the local fixture server, which counts submissions (A-GUI-FORM).
FORM1 = """<!doctype html><meta charset=utf-8><title>form-step1</title>
<style>input{position:fixed;left:0;top:0;width:100vw;height:40vh;font:40px sans-serif}button{position:fixed;left:0;top:50vh;width:100vw;height:40vh;font:40px sans-serif}</style>
<form action=/step2.html method=get><input name=name id=n autofocus placeholder="your name"><button type=submit>Next</button></form>"""
FORM2 = """<!doctype html><meta charset=utf-8><title>form-step2</title>
<style>label{position:fixed;left:0;top:0;width:100vw;height:40vh;font:40px sans-serif;background:#eee;display:block}button{position:fixed;left:0;top:50vh;width:100vw;height:40vh;font:40px sans-serif}input{width:40px;height:40px}</style>
<form action=/submit method=post onsubmit="document.title='form-submitting'"><input type=hidden name=name id=h>
<label><input type=checkbox name=agree id=c value=yes> I agree (step 2)</label><button type=submit>Submit</button></form>
<script>h.value=new URLSearchParams(location.search).get('name')||''</script>"""

# Upload a file from the Agent volume, and download one into it (A-GUI-FILES).
FILES = """<!doctype html><meta charset=utf-8><title>files-ready</title>
<style>input{position:fixed;left:0;top:0;width:100vw;height:45vh;font:30px sans-serif}a{position:fixed;left:0;top:55vh;width:100vw;height:40vh;font:40px sans-serif;display:block;background:#ddf}</style>
<input type=file id=f onchange="var r=new FileReader();r.onload=function(){document.title='uploaded:'+r.result.trim()};r.readAsText(f.files[0])">
<a id=d download=report.txt href="data:text/plain;charset=utf-8,downloaded%20report%20%E4%B8%AD%E6%96%87">download report.txt</a>"""

# Sets a cookie and localStorage, and shows what was there before (profile persistence, A-GUI-CRASH).
PROFILE = """<!doctype html><meta charset=utf-8><title>profile</title><body style="font:40px sans-serif">
<script>var had=localStorage.getItem('mark')||'none';localStorage.setItem('mark','kept');
document.cookie='sarmark=1; max-age=86400; path=/';document.title='profile:'+had+':cookie='+(document.cookie.indexOf('sarmark')>=0)</script>"""

# Local fixture web server: serves ~/site, counts POST /submit in ~/site/submissions.log, never anything external.
SERVER = r'''
import http.server, os, sys, urllib.parse
root = os.path.expanduser("~/site")
class H(http.server.SimpleHTTPRequestHandler):
    def __init__(s, *a, **k): super().__init__(*a, directory=root, **k)
    def log_message(s, *a): pass
    def do_POST(s):
        n = int(s.headers.get("content-length") or 0)
        body = urllib.parse.parse_qs(s.rfile.read(n).decode())
        with open(os.path.join(root, "submissions.log"), "a") as f:
            f.write("%s agree=%s\n" % (body.get("name", [""])[0], body.get("agree", [""])[0]))
        out = b"<!doctype html><meta charset=utf-8><title>form-done</title>submitted"
        s.send_response(200); s.send_header("content-type", "text/html; charset=utf-8"); s.send_header("content-length", str(len(out))); s.end_headers(); s.wfile.write(out)
http.server.ThreadingHTTPServer(("127.0.0.1", int(sys.argv[1]) if len(sys.argv) > 1 else 8000), H).serve_forever()
'''

PAGES = {"counter.html": COUNTER, "clock.html": CLOCK, "cjk.html": CJK, "form1.html": FORM1, "step2.html": FORM2,
         "files.html": FILES, "profile.html": PROFILE}
