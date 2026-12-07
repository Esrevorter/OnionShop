#!/usr/bin/env python3
import subprocess, sys, os, base64

def run(cmd, **kw):
    return subprocess.run(cmd, capture_output=True, text=True, **kw)

lines = [l.strip() for l in open("CRED") if l.strip()]
BASIC = base64.b64encode((lines[0] + ":" + lines[1]).encode()).decode()
GIT_AUTH = ["-c", "http.extraHeader=Authorization: Basic " + BASIC]

path = "internal/server/ships_from.go"
s = open(path).read()
if '"github.com/jackc/pgx/v5/pgxpool"' not in s:
    s = s.replace('import (\n\t"net/http"\n\t"strings"\n\n\t"github.com/go-chi/chi/v5"\n)',
                  'import (\n\t"net/http"\n\t"strings"\n\n\t"github.com/go-chi/chi/v5"\n\t"github.com/jackc/pgx/v5/pgxpool"\n)')
    open(path, "w").write(s)
    print("  ✅ added pgxpool import to ships_from.go")
else:
    print("  ℹ️  pgxpool already imported")

print("🧪 Gates...")
for cmd in (["go","build","./..."], ["go","vet","./internal/server"], ["go","test","./internal/server/...","-count=1"]):
    g = run(cmd)
    if g.returncode != 0:
        print("❌ " + " ".join(cmd)); print((g.stdout or "")+(g.stderr or "")); sys.exit(1)
d = run(["docker","compose","build","app"])
if d.returncode != 0:
    print("❌ docker build"); print((d.stdout or "")+(d.stderr or "")); sys.exit(1)
subprocess.run(["docker","compose","up","-d","--force-recreate","app"], check=True)
print("  ✅ gates pass")

print("📦 Commit + push...")
subprocess.run(["git","add",path], check=True)
if subprocess.run(["git","diff","--cached","--quiet"]).returncode == 0:
    print("  ℹ️  nothing to commit")
else:
    subprocess.run(["git","commit","-m","fix(ships-from): add pgxpool import"], check=True)
    r = subprocess.run(["git"] + GIT_AUTH + ["push"])
    if r.returncode != 0:
        print("❌ push failed"); sys.exit(1)
    print("  ✅ committed + pushed")

print("✅ Item 5 build fixed. Re-run deploy_all_items.py to continue.")
