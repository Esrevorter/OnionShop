#!/usr/bin/env python3
import sys, os, re, time
sys.path.insert(0, os.path.dirname(__file__))
from vetlib import Client, Report, spider, boot, parse, solve_captcha

a, BASE, ROLES = boot("vendor", sys.argv[1:])
TESTADDR = "9wviCeWe2D8XS82k1ovpUXanitTQyQAhGcQ84bLJnHnTUnRvV1DkRZUw1jP1BQvXyZ9YqQqQqQqQqQqQqQqQqQqQ"

def submit_with_policy(c, page, action_sub, overrides=None):
    f = c.form(page.body, action_sub)
    if not f: return None, "form not found: "+action_sub
    d = c.fill(f, overrides)
    if "captcha_id" in d and "captcha_token" in page.body:
        ans, _ = solve_captcha(page.body)
        if ans: d["captcha_answer"] = ans
        else: return None, "captcha unsolvable"
    return c.post(f["action"] or page.url.replace(c.base,""), d), None

c = Client(BASE); rep = Report("vendor")
ok, msg = c.login(ROLES["user"], ROLES["pass"], ROLES.get("totp"))
rep.check("login", ok, msg)
if not ok:
    rep.write("vet/vet_vendor.md"); sys.exit(1)

spider(c, rep, ["/vendor/products","/vendor/shipping","/vendor/fee","/vendor/stats",
                "/orders","/wallet","/messages","/help/vendors","/account"], 60)

acct = c.get("/account")
rep.check("PGP public key present", "BEGIN PGP PUBLIC KEY" in acct.body, "")

sh = c.get("/vendor/shipping")
rep.check("shipping options page renders", sh.status == 200, "status="+str(sh.status))
if sh.status == 200 and c.form(sh.body, "/vendor/shipping"):
    r, n = submit_with_policy(c, sh, "/vendor/shipping", {"title":"VET ship","price_usd":"1.00","eta_days":"3"})
    rep.check("shipping option created", r is not None and r.status < 400, n or str(r.status))

new = c.get("/vendor/products/new")
rep.check("product form renders", new.status == 200, "status="+str(new.status))
if new.status == 200:
    r, n = submit_with_policy(c, new, "/vendor/products/new", {
        "title": "ZZVET "+str(int(time.time())),
        "description": "Automated vet fixture.",
        "price_usd": "1.00", "stock": "5", "status": "draft"
    })
    rep.check("listing created", r is not None and r.status < 400, n or str(r.status))
    
    lst = c.get("/vendor/products")
    r, n = submit_with_policy(c, lst, "/publish")
    rep.check("listing published", r is not None and r.status < 400, n or str(r.status))

orders = c.get("/orders")
rep.check("incoming orders render", orders.status == 200, "status="+str(orders.status))

w = c.get("/wallet")
rep.check("wallet renders ledger balance", w.status == 200 and ("XMR" in w.body), "status="+str(w.status))
if w.status == 200:
    wf = c.form(w.body, "/wallet/withdraw")
    if wf:
        r, n = submit_with_policy(c, w, "/wallet/withdraw", {
            "amount_piconero": "0.001",
            "xmr_address": ROLES.get("payout_address", TESTADDR)
        })
        rep.check("withdrawal request accepted/honestly rejected", r is not None and r.status < 500, n or str(r.status))
    else:
        rep.check("withdrawal form present on /wallet", False, "no /wallet/withdraw form found")

c.logout()
f, k = rep.write("vet/vet_vendor.md")
print(f"vendor: {f} failed checks, {k} findings -> vet/vet_vendor.md")
sys.exit(1 if f else 0)
