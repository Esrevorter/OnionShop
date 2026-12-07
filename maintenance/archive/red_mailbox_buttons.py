#!/usr/bin/env python3
import subprocess, sys, base64

def run(cmd, **kw): return subprocess.run(cmd, capture_output=True, text=True, **kw)
def plog(m): print(m, flush=True)
cred = [l.strip() for l in open("CRED") if l.strip()]
BASIC = base64.b64encode((cred[0]+":"+cred[1]).encode()).decode()
GIT_AUTH = ["-c", "http.extraHeader=Authorization: Basic " + BASIC]

RED = 'background:#c62828; color:#ffffff; border:1px solid #ff8a80; border-radius:.4rem; cursor:pointer;'

def patch(path, pairs):
    s = open(path).read()
    for a,b in pairs:
        if a not in s: plog(f"  ⚠️  missing in {path}: {a[:50]!r}"); continue
        s = s.replace(a,b)
    open(path,"w").write(s)

plog("🔧 Red mailbox buttons...")
patch("web/templates/page_message_thread.html", [
 ('<button type="submit" class="btn-secondary" style="font-size:.75rem;">Delete</button>',
  f'<button type="submit" style="{RED} font-size:.75rem; padding:.35rem .7rem;">Delete</button>'),
 ('<button type="submit" class="btn-secondary">Remove from inbox</button>',
  f'<button type="submit" style="{RED} font-size:.8rem; padding:.4rem .8rem;">Remove from inbox</button>'),
 ('<button type="submit" class="btn-secondary">Restore to inbox</button>',
  f'<button type="submit" style="{RED} font-size:.8rem; padding:.4rem .8rem;">Restore to inbox</button>'),
])
patch("web/templates/page_messages.html", [
 ('<button type="submit" class="btn-secondary" style="font-size:.8rem;">Remove from inbox</button>',
  f'<button type="submit" style="{RED} font-size:.8rem; padding:.4rem .8rem;">Remove from inbox</button>'),
])
plog("  ✅ templates updated")

d = run(["docker","compose","build","app"])
if d.returncode != 0: plog("❌ build"); plog((d.stdout or "")+(d.stderr or "")); sys.exit(1)
subprocess.run(["docker","compose","up","-d","--force-recreate","app"], check=True)
plog("  ✅ app rebuilt")

subprocess.run(["git","add","web/templates/page_message_thread.html","web/templates/page_messages.html"], check=True)
if run(["git","diff","--cached","--quiet"]).returncode != 0:
    subprocess.run(["git","commit","-m","style(messages): red, high-contrast mailbox action buttons"], check=True)
    pr = run(["git"]+GIT_AUTH+["push"])
    if pr.returncode != 0: plog("❌ push"); sys.exit(1)
    run(["git"]+GIT_AUTH+["fetch","origin"])
    plog("  ✅ pushed+verified" if run(["git","rev-parse","HEAD"]).stdout.strip()==run(["git","rev-parse","origin/main"]).stdout.strip() else "  ❌ divergence")
plog("\n✅ Delete / Remove / Restore buttons are now solid red with white text.")
