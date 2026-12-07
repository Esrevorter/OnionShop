#!/usr/bin/env python3
import subprocess, sys, re

def run(cmd, **kw):
    return subprocess.run(cmd, capture_output=True, text=True, **kw)

P = "internal/server/auth_handlers.go"
src = open(P).read()

MARKER = "SELECT anti_phishing_phrase FROM users"
print("🔍 Checking baseData for phrase fallback...")
if MARKER in src:
    print("  ✅ Marker found in file")
    mb = re.search(r'func \(a \*App\) baseData\(r \*http\.Request\) .*?\n\}', src, re.S)
    if mb:
        print("  baseData function:")
        print("\n".join("    | " + l for l in mb.group(0).split("\n")))
    else:
        print("  ❌ baseData not found"); sys.exit(1)
else:
    print("  ❌ Marker NOT found — fallback missing. Inserting...")
    ms = re.search(r'type AuthData struct \{(.*?)\n\}', src, re.S)
    field = next((f for f in re.findall(r'(\w+)\s+string', ms.group(1)) if "hrase" in f), None)
    if not field:
        print("  ❌ no phrase field on AuthData"); sys.exit(1)
    mb = re.search(r'func \(a \*App\) baseData\(r \*http\.Request\) .*?\n\}', src, re.S)
    if not mb:
        print("  ❌ baseData not found"); sys.exit(1)
    block = mb.group(0)
    idx = block.rfind("\n\treturn d")
    if idx == -1:
        print("  ❌ baseData return not found"); sys.exit(1)
    add = (
        "\tif d." + field + " == \"\" {\n"
        "\t\tif pool, ok := a.deps.Pool.(*pgxpool.Pool); ok {\n"
        "\t\t\tif uid := CurrentUserID(r.Context(), a.sm); uid != \"\" {\n"
        "\t\t\t\tif u, ok := parseUUID(uid); ok {\n"
        "\t\t\t\t\tvar ph string\n"
        "\t\t\t\t\tif err := pool.QueryRow(r.Context(), `" + MARKER + " WHERE id=$1`, u).Scan(&ph); err == nil {\n"
        "\t\t\t\t\t\td." + field + " = ph\n"
        "\t\t\t\t\t}\n"
        "\t\t\t\t}\n"
        "\t\t\t}\n"
        "\t\t}\n"
        "\t}\n")
    src = src.replace(block, block[:idx] + "\n" + add + block[idx:], 1)
    open(P, "w").write(src)
    print("  ✅ Fallback inserted")

print("\n🧪 Gates: build + vet + tests + docker...")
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
    msg = "fix(auth): ensure baseData reads phrase from DB when session is empty"
    subprocess.run(["git","commit","-m",msg], check=True)
    subprocess.run(["git","push"], check=True)
    print("  ✅ committed + pushed")

print("\n🔬 Verifying the query works...")
r = run(["docker","compose","exec","-T","postgres","psql","-U","onionshop","-d","onionshop","-tAc",
         "SELECT anti_phishing_phrase FROM users WHERE username='denicoman'"])
print("  DB value: " + r.stdout.strip())

print("\n✅ Done. Hard-refresh, log out, log back in — pill should appear.")
