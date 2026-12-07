#!/usr/bin/env python3
import subprocess, sys, os, base64

def run(cmd, **kw):
    return subprocess.run(cmd, capture_output=True, text=True, **kw)

lines = [l.strip() for l in open("CRED") if l.strip()]
BASIC = base64.b64encode((lines[0] + ":" + lines[1]).encode()).decode()
GIT_AUTH = ["-c", "http.extraHeader=Authorization: Basic " + BASIC]

# Fix 1: Add pgtype import to admin_dispute_handlers.go
path = "internal/server/admin_dispute_handlers.go"
s = open(path).read()
if '"github.com/jackc/pgx/v5/pgtype"' not in s:
    s = s.replace('import (', 'import (\n\t"github.com/jackc/pgx/v5/pgtype"', 1)
    open(path, "w").write(s)
    print("  ✅ added pgtype import to admin_dispute_handlers.go")
else:
    print("  ℹ️  pgtype import already present")

# Fix 2: Change a.render to a.renderAs in wallet_ledger.go
path = "internal/server/wallet_ledger.go"
s = open(path).read()
if 'a.render(w, "wallet", http.StatusOK, data)' in s:
    s = s.replace('a.render(w, "wallet", http.StatusOK, data)', 'a.renderAs(w, "wallet", http.StatusOK, data)', 1)
    open(path, "w").write(s)
    print("  ✅ changed a.render → a.renderAs in wallet_ledger.go")
else:
    print("  ℹ️  a.renderAs already used")

# Gates
print("🧪 Gates...")
for cmd in (["go","build","./..."], ["go","vet","./internal/server"], ["go","test","./internal/server/...","-count=1"]):
    g = run(cmd)
    if g.returncode != 0:
        print("❌ " + " ".join(cmd)); print((g.stdout or "")+(g.stderr or "")); sys.exit(1)
d = run(["docker","compose","build","app"])
if d.returncode != 0:
    print("❌ docker build"); print((d.stdout or "")+(d.stderr or "")); sys.exit(1)
subprocess.run(["docker","compose","up","-d","--force-recreate","app"], check=True)
print("  ✅ gates pass, restarted")

# Commit + push
print("📦 Commit + push...")
subprocess.run(["git","add","internal/server/admin_dispute_handlers.go","internal/server/wallet_ledger.go"], check=True)
if subprocess.run(["git","diff","--cached","--quiet"]).returncode == 0:
    print("  ℹ️  nothing to commit")
else:
    subprocess.run(["git","commit","-m","fix(wallet): add pgtype import + use renderAs for WalletData"], check=True)
    r = subprocess.run(["git"] + GIT_AUTH + ["push"])
    if r.returncode != 0:
        print("❌ push failed"); sys.exit(1)
    print("  ✅ committed + pushed")

print("✅ Item 4 fixed. Continue with the main script for items 5 and 3.")
