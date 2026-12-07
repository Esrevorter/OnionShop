#!/usr/bin/env python3
import subprocess, sys, os, base64

def run(cmd, **kw): return subprocess.run(cmd, capture_output=True, text=True, **kw)
def plog(m): print(m, flush=True)
cred = [l.strip() for l in open("CRED") if l.strip()]
BASIC = base64.b64encode((cred[0]+":"+cred[1]).encode()).decode()
GIT_AUTH = ["-c", "http.extraHeader=Authorization: Basic " + BASIC]
GOTMP = os.path.expanduser("~/.gotmp"); os.makedirs(GOTMP, exist_ok=True)
env = dict(os.environ, GOTMPDIR=GOTMP, TMPDIR=GOTMP)

p = "internal/server/dispute_handlers.go"
s = open(p).read()
bad = ('\tif pool, ok := a.deps.Pool.(*pgxpool.Pool); ok {\n'
       '\t\tvar oid pgtype.UUID\n'
       '\t\tif pool.QueryRow(ctx, `SELECT order_id FROM disputes WHERE id=$1`, did).Scan(&oid) == nil { _ = notifyOrderEvent(ctx, pool, oid, resolution, "") }\n'
       '\t}\n'
       '\thttp.Redirect(w, r, "/disputes/"+disputeIDStr, http.StatusSeeOther)')
if bad in s:
    s = s.replace(bad, '\thttp.Redirect(w, r, "/disputes/"+disputeIDStr, http.StatusSeeOther)', 1)
    plog("  ✅ removed misplaced block from handleAddDisputeMessage")
resolve_anchor = ('\t\tif a.auth != nil {\n'
                  '\t\t\t_ = a.auth.AuditAppend(ctx, *uid, "user", "dispute.resolve", "disputes:"+disputeIDStr, `{"resolution":"`+resolution+`"}`)\n'
                  '\t\t}\n'
                  '\t}\n'
                  '\n'
                  '\thttp.Redirect(w, r, "/disputes/"+disputeIDStr, http.StatusSeeOther)')
good = ('\tif pool, ok := a.deps.Pool.(*pgxpool.Pool); ok {\n'
        '\t\tvar oid pgtype.UUID\n'
        '\t\tif pool.QueryRow(ctx, `SELECT order_id FROM disputes WHERE id=$1`, did).Scan(&oid) == nil { _ = notifyOrderEvent(ctx, pool, oid, resolution, "") }\n'
        '\t}\n'
        '\thttp.Redirect(w, r, "/disputes/"+disputeIDStr, http.StatusSeeOther)')
if resolve_anchor in s and "notifyOrderEvent(ctx, pool, oid, resolution" not in s:
    s = s.replace(resolve_anchor, resolve_anchor.replace('\thttp.Redirect(w, r, "/disputes/"+disputeIDStr, http.StatusSeeOther)', good), 1)
    plog("  ✅ notify placed in handleResolveDispute")
open(p,"w").write(s)

# ensure order_cron imports
cf = "internal/server/order_cron.go"
if os.path.exists(cf):
    c = open(cf).read()
    if "pgtype" not in c:
        if '"github.com/jackc/pgx/v5/pgxpool"' in c:
            c = c.replace('"github.com/jackc/pgx/v5/pgxpool"', '"github.com/jackc/pgx/v5/pgxpool"\n\t"github.com/jackc/pgx/v5/pgtype"', 1)
        else:
            c = c.replace("import (", 'import (\n\t"github.com/jackc/pgx/v5/pgtype"\n\t"github.com/jackc/pgx/v5/pgxpool"', 1)
        open(cf,"w").write(c); plog("  ✅ order_cron imports")

plog("\n🧪 Gates...")
for c in (["go","build","./..."],["go","vet","./internal/server"],["go","test","./internal/server/...","-count=1"]):
    g = run(c, env=env)
    if g.returncode != 0: plog("❌ "+" ".join(c)); plog((g.stdout or "")+(g.stderr or "")); sys.exit(1)
d = run(["docker","compose","build","app"])
if d.returncode != 0: plog("❌ build"); sys.exit(1)
subprocess.run(["docker","compose","up","-d","--force-recreate","app"], check=True)
subprocess.run(["git","add","internal/server/dispute_handlers.go","internal/server/order_cron.go",
                "internal/server/order_notifications.go","internal/server/order_actions.go",
                "internal/server/payment_poller.go","web/templates/page_order_detail.html"], check=True)
if run(["git","diff","--cached","--quiet"]).returncode != 0:
    subprocess.run(["git","commit","-m","fix(messages): place resolve notification in handleResolveDispute; cron imports"], check=True)
    pr = run(["git"]+GIT_AUTH+["push"])
    if pr.returncode != 0: plog("❌ push"); sys.exit(1)
    run(["git"]+GIT_AUTH+["fetch","origin"])
    plog("  ✅ pushed+verified" if run(["git","rev-parse","HEAD"]).stdout.strip()==run(["git","rev-parse","origin/main"]).stdout.strip() else "  ❌ divergence")
plog("\n✅ Build green. Full lifecycle messaging live.")
