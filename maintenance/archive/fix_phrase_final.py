#!/usr/bin/env python3
import subprocess, sys

def run(cmd, **kw):
    return subprocess.run(cmd, capture_output=True, text=True, **kw)

P = "internal/server/auth_handlers.go"
src = open(P).read()
orig = src

# 1) handleAccount: session read must not clobber the DB-loaded value
old1 = "data.PersonalPhrase = a.sm.GetString(r.Context(), phraseKey)"
new1 = "if pv := a.sm.GetString(r.Context(), phraseKey); pv != \"\" {\n\t\tdata.PersonalPhrase = pv\n\t}"
if old1 in src:
    src = src.replace(old1, new1, 1)
    print("  ✅ handleAccount session read now conditional")

# 2) handlePhraseSubmit fail path: same guard
old2 = "data.PersonalPhrase = a.sm.GetString(ctx, phraseKey)"
new2 = "if pv := a.sm.GetString(ctx, phraseKey); pv != \"\" {\n\t\t\tdata.PersonalPhrase = pv\n\t\t}"
if old2 in src:
    src = src.replace(old2, new2, 1)
    print("  ✅ fail-path session read now conditional")

# 3) baseData fallback: prefer canonical personal_phrase, fall back to our column
old3 = "SELECT anti_phishing_phrase FROM users WHERE id=$1"
new3 = "SELECT CASE WHEN personal_phrase <> '' THEN personal_phrase ELSE anti_phishing_phrase END FROM users WHERE id=$1"
if old3 in src:
    src = src.replace(old3, new3, 1)
    print("  ✅ baseData reads canonical personal_phrase (coalesced)")

if src == orig:
    print("  ❌ no patterns matched; aborting"); sys.exit(1)
open(P, "w").write(src)

print("🧪 Gates: build + vet + tests + docker...")
for cmd in (["go","build","./..."], ["go","vet","./internal/server"], ["go","test","./internal/server/...","-count=1"]):
    g = run(cmd)
    if g.returncode != 0:
        print("❌ " + " ".join(cmd)); print((g.stdout or "")+(g.stderr or "")); sys.exit(1)
print("  ✅ gates pass")
d = run(["docker","compose","build","app"])
if d.returncode != 0:
    print("❌ docker build failed"); print((d.stdout or "")+(d.stderr or "")); sys.exit(1)
subprocess.run(["docker","compose","up","-d","--force-recreate","app"], check=True)
print("  ✅ rebuilt + restarted")

print("📦 Commit + push...")
subprocess.run(["git","add",P], check=True)
if subprocess.run(["git","diff","--cached","--quiet"]).returncode != 0:
    msg = ("fix(auth): stop session reads clobbering DB-loaded phrase; read canonical column. "
           "handleAccount overwrote baseData's DB value with the empty post-login session value; "
           "session reads are now conditional and baseData prefers users.personal_phrase "
           "(the column AuthSetPersonalPhrase always wrote) over the redundant 0011 column.")
    subprocess.run(["git","commit","-m",msg], check=True)
    subprocess.run(["git","push"], check=True)
    print("  ✅ committed + pushed")
print("✅ Done.")
