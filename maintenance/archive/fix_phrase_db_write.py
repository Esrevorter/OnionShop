#!/usr/bin/env python3
import subprocess, sys, re, glob

def run(cmd, **kw):
    return subprocess.run(cmd, capture_output=True, text=True, **kw)

# ---- 0) ensure column exists
r = run(["docker","compose","exec","-T","postgres","psql","-U","onionshop","-d","onionshop","-tAc",
         "SELECT count(*) FROM information_schema.columns WHERE table_name='users' AND column_name='anti_phishing_phrase'"])
if r.stdout.strip() != "1":
    run(["docker","compose","exec","-T","postgres","psql","-U","onionshop","-d","onionshop","-c",
         "ALTER TABLE users ADD COLUMN IF NOT EXISTS anti_phishing_phrase TEXT NOT NULL DEFAULT ''"])
    print("  ✅ column ensured")
else:
    print("  ✅ column present")

# ---- 1) locate the phrase update handler by line walking (no fragile regex)
target = None
for p in glob.glob("internal/server/*.go"):
    s = open(p).read()
    if "Personal phrase updated" in s:
        target = (p, s)
        break
if not target:
    print("❌ phrase handler not found in any .go file"); sys.exit(1)
path, src = target
lines = src.split("\n")
flash_idx = next(i for i, l in enumerate(lines) if "Personal phrase updated" in l)
fs = flash_idx
while fs > 0 and not lines[fs].startswith("func "):
    fs -= 1
fe = flash_idx
while fe < len(lines) and lines[fe] != "}":
    fe += 1
func = "\n".join(lines[fs:fe+1])
print("  🔎 patching function:")
print("\n".join("    | " + l for l in lines[fs:fe+1]))

if "anti_phishing_phrase" in func:
    print("  ℹ️  DB write already present in handler")
else:
    m = re.search(r'(\w+)\s*:=\s*strings\.TrimSpace\(r\.FormValue\("[^"]*phrase[^"]*"\)\)', func, re.I) or \
        re.search(r'(\w+)\s*:=\s*r\.FormValue\("[^"]*phrase[^"]*"\)', func, re.I)
    if not m:
        print("❌ could not find phrase form variable; function printed above"); sys.exit(1)
    vname = m.group(1)
    db = [
        "\tif pool, ok := a.deps.Pool.(*pgxpool.Pool); ok {",
        "\t\tif uid := CurrentUserID(r.Context(), a.sm); uid != \"\" {",
        "\t\t\tif u, ok := parseUUID(uid); ok {",
        "\t\t\t\t_, _ = pool.Exec(r.Context(), `UPDATE users SET anti_phishing_phrase=$1 WHERE id=$2`, " + vname + ", u)",
        "\t\t\t}",
        "\t\t}",
        "\t}",
    ]
    lines[flash_idx:flash_idx] = db
    src = "\n".join(lines)
    if '"github.com/jackc/pgx/v5/pgxpool"' not in src:
        src = src.replace("import (", 'import (\n\t"github.com/jackc/pgx/v5/pgxpool"', 1)
    open(path, "w").write(src)
    print("  ✅ DB write inserted before flash (var: " + vname + ") in " + path)

# ---- 2) ensure baseData fallback exists
ah = open("internal/server/auth_handlers.go").read()
if "anti_phishing_phrase" not in ah:
    ms = re.search(r'type AuthData struct \{(.*?)\n\}', ah, re.S)
    field = None
    for f in re.findall(r'(\w+)\s+string', ms.group(1)):
        if "hrase" in f:
            field = f
    if not field:
        print("❌ no phrase field on AuthData"); sys.exit(1)
    mb = re.search(r'func \(a \*App\) baseData\(r \*http\.Request\) .*?\n\}', ah, re.S)
    block = mb.group(0)
    idx = block.rfind("\n\treturn d")
    add = (
        "\tif d." + field + " == \"\" {\n"
        "\t\tif pool, ok := a.deps.Pool.(*pgxpool.Pool); ok {\n"
        "\t\t\tif uid := CurrentUserID(r.Context(), a.sm); uid != \"\" {\n"
        "\t\t\t\tif u, ok := parseUUID(uid); ok {\n"
        "\t\t\t\t\tvar ph string\n"
        "\t\t\t\t\tif err := pool.QueryRow(r.Context(), `SELECT anti_phishing_phrase FROM users WHERE id=$1`, u).Scan(&ph); err == nil {\n"
        "\t\t\t\t\t\td." + field + " = ph\n"
        "\t\t\t\t\t}\n"
        "\t\t\t\t}\n"
        "\t\t\t}\n"
        "\t\t}\n"
        "\t}\n")
    ah = ah.replace(block, block[:idx] + "\n" + add + block[idx:], 1)
    if '"github.com/jackc/pgx/v5/pgxpool"' not in ah:
        ah = ah.replace("import (", 'import (\n\t"github.com/jackc/pgx/v5/pgxpool"', 1)
    open("internal/server/auth_handlers.go", "w").write(ah)
    print("  ✅ baseData fallback ensured")
else:
    print("  ✅ baseData fallback present")

# ---- 3) gates + deploy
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
subprocess.run(["git","add","internal/server/"], check=True)
if subprocess.run(["git","diff","--cached","--quiet"]).returncode != 0:
    msg = ("fix(auth): phrase update handler now writes users.anti_phishing_phrase. "
           "The v2 patch silently skipped the DB write (regex aborted on an @ in the "
           "handler body), so the phrase lived only in the session and died at logout. "
           "Line-based insertion before the success flash; idempotent.")
    subprocess.run(["git","commit","-m",msg], check=True)
    subprocess.run(["git","push"], check=True)
    print("  ✅ committed + pushed")
print("✅ Done.")
