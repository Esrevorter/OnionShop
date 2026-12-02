#!/usr/bin/env python3
"""Differential cross-tenant IDOR matrix.

For every object the first buyer can legitimately open, a second buyer must not
see the same content. Asserting on content (not status) is deliberate: the app
redirects anonymous users and styles its 403/404 pages, so a status-only check
would pass on an error page and miss a leak.
"""
import re, sys, time, random, string
sys.path.insert(0, "vet")
from vetlib import Client, load_creds, solve_captcha

BASE, ROLES = load_creds("vet/roles.json")

def collect(c):
    out = []
    for path, pat, marker in (
        ("/orders",   r'href="/orders/([0-9a-f-]{36})"',   "uuid"),
        ("/disputes", r'href="/disputes/([0-9a-f-]{36})"', "Reason given"),
        ("/tickets",  r'href="/tickets/([0-9a-f-]{36})"',  "uuid"),
    ):
        body = c.get(path).body
        for oid in dict.fromkeys(re.findall(pat, body)):
            out.append((path.split("/")[1], oid, marker))
    return out[:12]

def sees(c, kind, oid, marker):
    r = c.get("/%s/%s" % (kind, oid))
    if r.status >= 500:
        return None, r.status
    hit = (oid in r.body) if marker == "uuid" else (marker in r.body)
    return hit, r.status

def make_second_buyer():
    a = Client(BASE)
    ok, _ = a.login(ROLES["admin"]["user"], ROLES["admin"]["pass"], ROLES["admin"].get("totp"))
    if not ok:
        print("cannot log in as admin to provision a second buyer"); return None
    user = "idor" + "".join(random.choice(string.ascii_lowercase) for _ in range(8))
    pw = "Idor-" + "".join(random.choice(string.ascii_letters + string.digits) for _ in range(18)) + "!7"
    page = a.get("/admin/users")
    f = a.form(page.body, "/admin/users/create") or a.form(page.body, "/admin/users")
    if not f:
        acts = re.findall(r'<form[^>]*method="post"[^>]*action="([^"]+)"', page.body)
        print("admin user-create form not found; actions:", acts); return None
    fields = dict(f["f"])
    for k in list(fields):
        lk = k.lower()
        if "user" in lk: fields[k] = user
        elif "pass" in lk: fields[k] = pw
        elif "role" in lk: fields[k] = "customer"
    ans, _ = solve_captcha(page.body)
    if "captcha_answer" in fields: fields["captcha_answer"] = ans or ""
    r = a.post(f["action"] if "action" in f else "/admin/users/create", fields)
    a.logout()
    b = Client(BASE)
    ok, msg = b.login(user, pw)
    if not ok:
        print("second buyer login failed:", msg, "(create status %s)" % r.status); return None
    return b, user

def main():
    b1 = Client(BASE)
    ok, msg = b1.login(ROLES["buyer"]["user"], ROLES["buyer"]["pass"], ROLES["buyer"].get("totp"))
    if not ok:
        print("buyer login failed:", msg); return 1
    objs = collect(b1)
    if not objs:
        print("no objects to test"); b1.logout(); return 1
    second = make_second_buyer()
    if not second:
        b1.logout(); return 2
    b2, user2 = second
    leaks, unreadable = [], []
    for kind, oid, marker in objs:
        mine, s1 = sees(b1, kind, oid, marker)
        theirs, s2 = sees(b2, kind, oid, marker)
        state = "LEAK" if theirs else ("ok" if mine else "owner-cannot-read")
        print("  %-9s %s  owner=%s(%s) intruder=%s(%s)  %s" % (kind, oid[:8], mine, s1, theirs, s2, state))
        if theirs: leaks.append((kind, oid))
        if mine is None or not mine: unreadable.append((kind, oid, s1))
    b1.logout(); b2.logout()
    if leaks:
        print("IDOR LEAKS:", leaks); return 3
    if unreadable:
        print("inconclusive: owner could not read", unreadable); return 4
    print("IDOR matrix clean: %d objects, second buyer (%s) saw none" % (len(objs), user2))
    return 0

if __name__ == "__main__":
    sys.exit(main())
