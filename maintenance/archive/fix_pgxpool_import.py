#!/usr/bin/env python3
import subprocess, sys, os, base64

def run(cmd, **kw):
    return subprocess.run(cmd, capture_output=True, text=True, **kw)
def plog(m): print(m, flush=True)

lines = [l.strip() for l in open("CRED") if l.strip()]
BASIC = base64.b64encode((lines[0]+":"+lines[1]).encode()).decode()
GIT_AUTH = ["-c", "http.extraHeader=Authorization: Basic " + BASIC]

p = "internal/server/product_handlers.go"
s = open(p).read()

# Insert pgxpool right after the pgtype import (verified anchor from ground truth).
anchor = '"github.com/jackc/pgx/v5/pgtype"'
addition = '"github.com/jackc/pgx/v5/pgtype"\n\t"github.com/jackc/pgx/v5/pgxpool"'
if '"github.com/jackc/pgx/v5/pgxpool"' not in s:
    if anchor not in s:
        plog("❌ pgtype import anchor not found; aborting"); sys.exit(1)
    s = s.replace(anchor, addition, 1)
    open(p, "w").write(s)
    plog("  ✅ added pgxpool import to product_handlers.go")
else:
    plog("  ℹ️  pgxpool import already present")

plog("\n🧪 Gates...")
for c in (["go","build","./..."],["go","vet","./internal/server"],["go","test","./internal/server/...","-count=1"]):
    g = run(c)
    if g.returncode != 0:
        plog("❌ "+" ".join(c)); plog((g.stdout or "")+(g.stderr or "")); sys.exit(1)
d = run(["docker","compose","build","app"])
if d.returncode != 0: plog("❌ docker"); plog((d.stdout or "")+(d.stderr or "")); sys.exit(1)
subprocess.run(["docker","compose","up","-d","--force-recreate","app"], check=True)
plog("  ✅ gates pass, restarted")

plog("\n📦 Commit + push...")
subprocess.run(["git","add", p], check=True)
if run(["git","diff","--cached","--quiet"]).returncode == 0:
    plog("  ℹ️  nothing to commit")
else:
    subprocess.run(["git","commit","-m","fix(listings): add missing pgxpool import in product_handlers.go"], check=True)
    if run(["git"]+GIT_AUTH+["push"]).returncode != 0: plog("❌ push"); sys.exit(1)
    plog("  ✅ committed + pushed")

plog("\n✅ Done. Shipping-option gating for listings is now live.")
