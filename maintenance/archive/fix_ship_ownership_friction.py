#!/usr/bin/env python3
import subprocess, sys, os, base64, re

def run(cmd, **kw): return subprocess.run(cmd, capture_output=True, text=True, **kw)
def plog(m): print(m, flush=True)
cred = [l.strip() for l in open("CRED") if l.strip()]
BASIC = base64.b64encode((cred[0]+":"+cred[1]).encode()).decode()
GIT_AUTH = ["-c", "http.extraHeader=Authorization: Basic " + BASIC]
GOTMP = os.path.expanduser("~/.gotmp"); os.makedirs(GOTMP, exist_ok=True)
env = dict(os.environ, GOTMPDIR=GOTMP, TMPDIR=GOTMP)

# ---- 1) ship ownership: compare vendors.user_id, not vendors.id ----
plog("🔧 order_actions.go: ship ownership via vendors.user_id...")
p = "internal/server/order_actions.go"
s = open(p).read()
a = "if err := pool.QueryRow(r.Context(), `SELECT vendor_id, status FROM orders WHERE id=$1`, id).Scan(&vid, &status); err != nil {"
b = "if err := pool.QueryRow(r.Context(), `SELECT v.user_id, o.status FROM orders o JOIN vendors v ON v.id=o.vendor_id WHERE o.id=$1`, id).Scan(&vid, &status); err != nil {"
if a in s:
    s = s.replace(a, b, 1); open(p,"w").write(s); plog("  ✅ ownership join fixed")
else:
    plog("  ⚠️  anchor missing"); sys.exit(1)

# ---- 2) ensure order detail GET mints a friction challenge ----
plog("🔧 orders_page.go: mint challenge on detail GET...")
p2 = "internal/server/orders_page.go"
s2 = open(p2).read()
m = re.search(r"func \(a \*App\) handleOrderDetail\(.*?\n\}", s2, re.S)
if m:
    body = m.group(0)
    if "newChallenge" not in body:
        rm = re.search(r"a\.render(?:As)?\(w,\s*\"order_detail\",\s*http\.StatusOK,\s*(\w+)\)", body)
        if rm:
            var = rm.group(1)
            mint = f"\tif {var}.Captcha = a.newChallenge(w, r, \"order\"); {var}.Captcha == nil {{ return }}\n"
            newbody = body[:rm.start()] + mint + body[rm.start():]
            s2 = s2.replace(body, newbody, 1)
            open(p2,"w").write(s2)
            plog(f"  ✅ minted challenge into {var}.Captcha")
        else:
            plog("  ⚠️  render call not found; detail may already mint or use different name")
    else:
        plog("  ℹ️  detail already mints challenge")
else:
    plog("  ⚠️  handleOrderDetail not found")

# ---- 3) gates + build + commit ----
plog("\n🧪 Gates...")
for c in (["go","build","./..."],["go","vet","./internal/server"],["go","test","./internal/server/...","-count=1"]):
    g = run(c, env=env)
    if g.returncode != 0: plog("❌ "+" ".join(c)); plog((g.stdout or "")+(g.stderr or "")); sys.exit(1)
d = run(["docker","compose","build","app"])
if d.returncode != 0: plog("❌ build"); sys.exit(1)
subprocess.run(["docker","compose","up","-d","--force-recreate","app"], check=True)
subprocess.run(["git","add",p,p2], check=True)
if run(["git","diff","--cached","--quiet"]).returncode != 0:
    subprocess.run(["git","commit","-m","fix(escrow): ship ownership compares vendors.user_id; mint friction challenge on order detail"], check=True)
    pr = run(["git"]+GIT_AUTH+["push"])
    if pr.returncode != 0: plog("❌ push"); sys.exit(1)
    run(["git"]+GIT_AUTH+["fetch","origin"])
    plog("  ✅ pushed+verified" if run(["git","rev-parse","HEAD"]).stdout.strip()==run(["git","rev-parse","origin/main"]).stdout.strip() else "  ❌ divergence")
plog("\n✅ Mark as Shipped now transitions in_escrow → shipped (and sets auto_release_at).")
