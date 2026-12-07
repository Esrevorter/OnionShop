#!/usr/bin/env python3
import subprocess, sys, os, base64, glob, re

def run(cmd, **kw):
    return subprocess.run(cmd, capture_output=True, text=True, **kw)
def plog(m): print(m, flush=True)

lines = [l.strip() for l in open("CRED") if l.strip()]
BASIC = base64.b64encode((lines[0]+":"+lines[1]).encode()).decode()
GIT_AUTH = ["-c", "http.extraHeader=Authorization: Basic " + BASIC]

# ---- 0) audit: find every UNCONDITIONAL PersonalPhrase session clobber ----
plog("\n=== 0. Audit: PersonalPhrase session assignments ===")
pat = re.compile(r'^\t(d|data)\.PersonalPhrase = a\.sm\.GetString\((r\.Context\(\)|ctx), phraseKey\)$', re.M)
hits = []
for fp in glob.glob("internal/server/*.go"):
    s = open(fp).read()
    for m in pat.finditer(s):
        hits.append((fp, m.group(0).strip()))
for fp, line in hits:
    plog(f"  ⚠️  clobber in {fp}: {line}")
if not hits:
    plog("  ℹ️  no unconditional clobbers found (already conditional)")

# ---- 1) fix catalogBase (and any other direct clobber) -> conditional ----
plog("\n=== 1. Making session reads conditional (DB stays source of truth) ===")
fixed_files = []
for fp in [h[0] for h in hits]:
    s = open(fp).read()
    # d.PersonalPhrase form (catalogBase)
    s = s.replace(
        "\td.PersonalPhrase = a.sm.GetString(r.Context(), phraseKey)\n",
        "\tif pv := a.sm.GetString(r.Context(), phraseKey); pv != \"\" {\n\t\td.PersonalPhrase = pv\n\t}\n")
    # data.PersonalPhrase form (defensive, if any handler still has it)
    s = s.replace(
        "\t\tdata.PersonalPhrase = a.sm.GetString(ctx, phraseKey)\n",
        "\t\tif pv := a.sm.GetString(ctx, phraseKey); pv != \"\" {\n\t\t\tdata.PersonalPhrase = pv\n\t\t}\n")
    open(fp, "w").write(s)
    fixed_files.append(fp)
    plog(f"  ✅ patched {fp}")

if not fixed_files:
    plog("  ℹ️  nothing to patch (catalogBase already conditional?) — verifying catalogBase body:")
    ch = open("internal/server/catalog_handlers.go").read()
    cb = re.search(r'func \(a \*App\) catalogBase\(.*?\n}', ch, re.S)
    if cb: plog("\n".join("    | "+l for l in cb.group(0).splitlines()))

# ---- 2) gates ----
plog("\n🧪 Gates...")
for c in (["go","build","./..."],["go","vet","./internal/server"],["go","test","./internal/server/...","-count=1"]):
    g = run(c)
    if g.returncode != 0:
        plog("❌ "+" ".join(c)); plog((g.stdout or "")+(g.stderr or "")); sys.exit(1)
d = run(["docker","compose","build","app"])
if d.returncode != 0: plog("❌ docker"); plog((d.stdout or "")+(d.stderr or "")); sys.exit(1)
subprocess.run(["docker","compose","up","-d","--force-recreate","app"], check=True)
plog("  ✅ gates pass, restarted")

# ---- 3) commit + push ----
plog("\n📦 Commit + push...")
subprocess.run(["git","add","internal/server/"], check=True)
if run(["git","diff","--cached","--quiet"]).returncode == 0:
    plog("  ℹ️  nothing to commit")
else:
    subprocess.run(["git","commit","-m","fix(auth): catalogBase must not clobber DB-loaded phrase; session read now conditional (phrase shows on marketplace/search)"], check=True)
    if run(["git"]+GIT_AUTH+["push"]).returncode != 0: plog("❌ push"); sys.exit(1)
    plog("  ✅ committed + pushed")

plog("\n✅ Done. Reload / and /search — the ✓ phrase pill should appear.")
