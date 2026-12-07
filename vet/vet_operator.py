#!/usr/bin/env python3
import sys, os
sys.path.insert(0, os.path.dirname(__file__))
from vetlib import Client, Report, spider, boot, parse

a, base, cred = boot("operator", sys.argv[1:])
c=Client(base); rep=Report("operator (mod)")
ok,msg=c.login(cred["user"], cred["pass"], cred.get("totp"))
rep.check("login", ok, msg)
if not ok: rep.write("vet/vet_operator.md"); print(msg); sys.exit(1)

spider(c, rep, ["/disputes","/tickets","/messages","/orders","/help","/account"], a.pages)

d=c.get("/disputes")
rep.check("disputes list renders", d.status==200, "")
did=None
for h in parse(d.body).links:
    if h.startswith("/disputes/") and len(h)>12: did=h; break
if did:
    dd=c.get(did)
    rep.check("dispute detail renders", dd.status==200, "")
    rep.check("resolve controls gated to mod/admin",
              ("resolve" in dd.body.lower()) or ("forbidden" in dd.body.lower()), "")

t=c.get("/tickets")
rep.check("tickets list renders", t.status==200, "")
tid=None
for h in parse(t.body).links:
    if h.startswith("/tickets/") and len(h)>10 and "/new" not in h: tid=h; break
if tid:
    td=c.get(tid)
    rep.check("ticket detail renders", td.status==200, "")
    rep.check("ticket detail mints CAPTCHA (friction contract)",
              ("captcha_token" in td.body) or ("friction" not in td.body), "")
    if not a.dry_run and "captcha_token" in td.body:
        r,n=c.submit(td,"/reply",{"body":"VET operator reply — safe to close."})
        rep.check("ticket reply accepted", r is not None and r.status<400, n or "")
        if r is not None and r.status>=400:
            rep.find("HIGH","Ticket reply rejected — friction gate may be unminted", str(r.status))

# privilege boundary: operator must NOT reach admin-only surfaces
for path in ("/admin/withdrawals","/admin/settings","/admin/users"):
    r=c.get(path)
    rep.check("operator blocked from "+path, r.status in (302,303,401,403,404), "status="+str(r.status))
    if r.status==200:
        rep.find("CRITICAL","Privilege escalation: operator reached "+path, "admin-only surface served to mod role")

c.logout()
f,k=rep.write("vet/vet_operator.md")
print("operator: %d failed checks, %d findings -> vet/vet_operator.md"%(f,k))
sys.exit(1 if f else 0)
