#!/usr/bin/env python3
import sys, os, time, re
sys.path.insert(0, os.path.dirname(__file__))
from vetlib import Client, Report, spider, headers_check, boot, parse

a, base, cred = boot("buyer", sys.argv[1:])
c=Client(base); rep=Report("buyer")
ok,msg=c.login(cred["user"], cred["pass"], cred.get("totp"))
rep.check("login", ok, msg)
if not ok: rep.write("vet/vet_buyer.md"); print(msg); sys.exit(1)

acct=c.get("/account")
rep.check("anti-phishing phrase rendered", "phrase-badge" in acct.body or "Personal" in acct.body, "")
headers_check(c, rep)
spider(c, rep, ["/","/search","/cart","/orders","/messages","/wallet","/disputes","/tickets","/help","/help/buyers","/account","/pgp"], a.pages)

# browse -> product -> cart
home=c.get("/")
pid=None
for h in parse(home.body).links:
    if h.startswith("/product/"): pid=h; break
if not pid:
    s=c.get("/search?q=a")
    for h in parse(s.body).links:
        if h.startswith("/product/"): pid=h; break
rep.check("marketplace exposes a product link", bool(pid), pid or "none")

if pid and not a.dry_run:
    prod=c.get(pid)
    r,n=c.submit(prod,"/add-to-cart")
    rep.check("add to cart", r is not None and r.ok(), n or (r.url if r else ""))
    cart=c.get("/cart")
    rep.check("cart shows the item", "ZZTEST" in cart.body or "Qty" in cart.body or "qty" in cart.body, "")
    co=c.get("/checkout")
    rep.check("checkout GET mints CAPTCHA", "captcha_token" in co.body, "")
    if "captcha_token" in co.body:
        f=None
        for fm in parse(co.body).forms:
            if "/checkout" in fm["action"]: f=fm
        ov={"delivery_instructions":"VET FIXTURE — do not ship.",
            "refund_address":cred.get("refund_address","9wviCeWe2D8XS82k1ovpUXanitTQyQAhGcQ84bLJnHnTUnRvV1DkRZUw1jP1BQvXyZ9YqQqQqQqQqQqQqQqQqQqQ")}
        if f:
            for k in f["f"]:
                if k.startswith("shipping_") and not f["f"][k]:
                    m=re.search(r'name="'+re.escape(k)+r'".*?</', co.body, re.S)
                    vals=re.findall(r'name="'+re.escape(k)+r'"[^>]*value="([^"]+)"', co.body)
                    if vals: ov[k]=vals[0]
        r,n=c.submit(co,"/checkout",ov)
        good = r is not None and r.status<400 and "Failed to" not in r.body
        rep.check("checkout places order", good, (n or "")+" status="+str(r.status if r else 0))
        if not good and r is not None:
            errs=re.findall(r'Something needs attention</strong><br>([^<]+)', r.body)
            rep.find("HIGH","Checkout rejected", errs[0] if errs else r.body[:200])

orders=c.get("/orders")
rep.check("orders list renders", orders.status==200, "")
oid=None
for h in parse(orders.body).links:
    if h.startswith("/orders/") and len(h)>10: oid=h; break
if oid:
    od=c.get(oid)
    rep.check("order detail renders", od.status==200, "status="+str(od.status))
    if "awaiting_payment" in od.body:
        rep.check("Pay action present for unpaid order", "Pay" in od.body, "")
        rep.check("payment address shown", re.search(r'\b[49][0-9A-Za-z]{90,}', od.body) is not None, "")
        rep.check("no piconero notation leaked", "piconero" not in od.body.lower(), "")

msgs=c.get("/messages")
rep.check("messages inbox renders", msgs.status==200, "")
tid=None
for h in parse(msgs.body).links:
    if h.startswith("/messages/") and len(h)>12: tid=h; break
if tid and not a.dry_run:
    th=c.get(tid)
    r,n=c.submit(th,"/reply",{"body":"VET automated reply — safe to delete."})
    rep.check("message reply accepted (friction contract)", r is not None and r.status<400, n or "")
    if r is not None and r.status>=400:
        rep.find("HIGH","Message reply rejected", str(r.status))

if not a.dry_run:
    tn=c.get("/tickets/new")
    if tn.status==200:
        r,n=c.submit(tn,"/tickets/new",{"subject":"VET fixture ticket","body":"Automated vet ticket, safe to close."})
        rep.check("support ticket created", r is not None and r.status<400, n or "")

c.logout()
f,k=rep.write("vet/vet_buyer.md")
print("buyer: %d failed checks, %d findings -> vet/vet_buyer.md"%(f,k))
sys.exit(1 if f else 0)
