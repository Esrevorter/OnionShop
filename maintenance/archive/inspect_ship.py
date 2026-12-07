#!/usr/bin/env python3
import subprocess
def run(c,**k): return subprocess.run(c,capture_output=True,text=True,**k)
def plog(m): print(m,flush=True)

plog("===== internal/server/escrow.go =====")
plog(open("internal/server/escrow.go").read())
plog("\n🔍 ship route + handler location:")
plog(run(["grep","-rn","/ship","internal/server/"]).stdout)
plog("\n🔍 recent app logs (ship/order):")
logs = run(["docker","compose","logs","--tail","200","app"]).stdout or ""
for l in logs.splitlines():
    if "ship" in l.lower() or "order" in l.lower(): plog("  | "+l.strip())
plog("\n🔍 order statuses + vendor ids:")
plog(run(["docker","compose","exec","-T","postgres","psql","-U","onionshop","-d","onionshop","-c",
   "SELECT left(o.id::text,8) oid, o.status, left(o.vendor_id::text,8) vendor_row, left(v.user_id::text,8) vendor_user, o.shipped_at FROM orders o JOIN vendors v ON v.id=o.vendor_id ORDER BY o.created_at DESC LIMIT 5;"]).stdout)
