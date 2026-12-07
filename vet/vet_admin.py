#!/usr/bin/env python3
import sys, os
sys.path.insert(0, os.path.dirname(__file__))
from vetlib import Client, Report, spider, boot, parse

a, base, cred = boot("admin", sys.argv[1:])
c=Client(base); rep=Report("admin")
ok,msg=c.login(cred["user"], cred["pass"], cred.get("totp"))
rep.check("login", ok, msg)
if not ok: rep.write("vet/vet_admin.md"); print(msg); sys.exit(1)

spider(c, rep, ["/admin","/admin/vendors","/admin/users","/admin/orders","/admin/disputes",
                "/admin/tickets","/admin/withdrawals","/admin/settings","/admin/audit",
                "/help/admins","/orders","/messages"], a.pages)

for path,label in [("/admin","dashboard"),("/admin/vendors","vendor queue"),
                   ("/admin/users","users"),("/admin/withdrawals","withdrawals"),
                   ("/admin/audit","audit log"),("/admin/settings","settings")]:
    r=c.get(path)
    rep.check(label+" renders", r.status==200 and not r.errors(), "status="+str(r.status))

st=c.get("/admin/settings")
if not a.dry_run and st.status==200:
    r,n=c.submit(st,"/admin/settings",{"fee_usd":"0"})
    rep.check("fee can be set to 0 (disable)", r is not None and r.status<400, n or "")
    r,n=c.submit(c.get("/admin/settings"),"/admin/settings",{"fee_usd":"10.00"})
    rep.check("fee can be set to a positive amount", r is not None and r.status<400, n or "")
    c.submit(c.get("/admin/settings"),"/admin/settings",{"fee_usd":"0"})  # restore fixture-friendly fee

wd=c.get("/admin/withdrawals")
rep.check("withdrawal review controls present", ("approved" in wd.body or "paid" in wd.body or "No withdrawals" in wd.body), "")
if a.allow_destructive and not a.dry_run:
    r,n=c.submit(wd,"/review",{"status":"approved"})
    rep.check("withdrawal review POST accepted", r is not None and r.status<500, n or "")
else:
    rep.check("withdrawal payout NOT executed (needs --allow-destructive)", True, "moves funds")

us=c.get("/admin/users")
if a.allow_destructive and not a.dry_run:
    rep.check("user ban NOT auto-executed", True, "irreversible on real accounts; test manually on a fixture user")
else:
    rep.check("user administration read-only in this run", True, "")

# health + provenance surfaces
h=c.get("/health")
rep.check("/health responds", h.status in (200,503), "status="+str(h.status))
c.logout()
f,k=rep.write("vet/vet_admin.md")
print("admin: %d failed checks, %d findings -> vet/vet_admin.md"%(f,k))
sys.exit(1 if f else 0)
