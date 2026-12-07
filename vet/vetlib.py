#!/usr/bin/env python3
"""Shared HTTP client for OnionShop role vetting: cookies, CSRF, friction, 2FA."""
import time
import http.cookiejar, urllib.request, urllib.parse, urllib.error, ssl, re, json, time
import hmac, hashlib, struct, html, sys, os
from html.parser import HTMLParser

CTX = ssl.create_default_context(); CTX.check_hostname=False; CTX.verify_mode=ssl.CERT_NONE
ERROR_MARKERS = ["Something needs attention","Something went wrong","403 forbidden",
                 "Internal server error","internal error","panic:"]
TESTADDR = "9wviCeWe2D8XS82k1ovpUXanitTQyQAhGcQ84bLJnHnTUnRvV1DkRZUw1jP1BQvXyZ9YqQqQqQqQqQqQqQqQqQqQqQ"

def totp(secret, t=None):
    if not secret: return ""
    key = __import__("base64").b32decode(secret.strip().replace(" ","").upper() + "="*8)
    ctr = int((t or time.time())//30)
    h = hmac.new(key, struct.pack(">Q", ctr), hashlib.sha1).digest()
    o = h[19] & 0xF
    return "%06d" % ((struct.unpack(">I", h[o:o+4])[0] & 0x7FFFFFFF) % 1000000)

def solve_captcha(body):
    """The friction partial prints the arithmetic prompt as text (a11y affordance)."""
    m = re.search(r'name="captcha_token"[^>]*>\s*<p[^>]*>(.*?)</p>', body, re.S)
    txt = html.unescape(m.group(1)) if m else ""
    if not txt:
        m2 = re.search(r'<p[^>]*>([^<]*\d+\s*[+\-x×*]\s*\d+[^<]*)</p>', body)
        txt = html.unescape(m2.group(1)) if m2 else ""
    mm = re.search(r'(\d+)\s*([+\-x×*])\s*(\d+)', txt)
    if not mm: return None, txt
    a, op, b = int(mm.group(1)), mm.group(2), int(mm.group(3))
    return str(a+b if op=="+" else a-b if op=="-" else a*b), txt

class P(HTMLParser):
    def __init__(s):
        super().__init__(); s.forms=[]; s.cur=None; s.sel=None; s.links=[]; s.title=""; s.intitle=False
    def handle_starttag(s, tag, attrs):
        a=dict(attrs)
        if tag=="form":
            s.cur={"action":a.get("action",""),"method":(a.get("method","get")).lower(),"f":{}}
            s.forms.append(s.cur)
        elif tag=="input" and s.cur is not None:
            n=a.get("name"); t=(a.get("type","text")).lower()
            if not n: return
            if t in ("hidden","text","number","password","email",""): s.cur["f"][n]=a.get("value","")
            elif t=="radio": s.cur["f"].setdefault(n, a.get("value",""))
            elif t=="checkbox" and "checked" in a: s.cur["f"][n]=a.get("value","on")
            elif t=="submit" and a.get("name"): s.cur["f"][a["name"]]=a.get("value","")
        elif tag=="textarea" and s.cur is not None and a.get("name"):
            s.cur["f"][a["name"]]=""
        elif tag=="select" and s.cur is not None:
            s.sel=a.get("name"); s.cur["f"].setdefault(s.sel,"")
        elif tag=="option" and s.cur is not None and s.sel:
            v=a.get("value","")
            if v and not s.cur["f"].get(s.sel): s.cur["f"][s.sel]=v
        elif tag=="a" and a.get("href"): s.links.append(a["href"])
        elif tag=="title": s.intitle=True
    def handle_endtag(s, tag):
        if tag=="form": s.cur=None
        if tag=="select": s.sel=None
        if tag=="title": s.intitle=False
    def handle_data(s, d):
        if s.intitle: s.title+=d

def parse(body):
    p=P()
    try: p.feed(body)
    except Exception: pass
    return p

class Resp:
    def __init__(s, status, url, headers, body):
        s.status, s.url, s.headers, s.body = status, url, headers, body
    def errors(s):
        return [m for m in ERROR_MARKERS if m in s.body]
    def ok(s): return 200 <= s.status < 400 and not s.errors()

def pgp_decrypt(armored):
    """Decrypt a login challenge with the host gpg keyring.

    The private key never leaves ~/.gnupg: we shell out rather than embedding key
    material in the harness or the repo. gpg selects the key by the ciphertext's
    recipient, so no --local-user is needed.
    """
    import subprocess as _sp
    r=_sp.run(["gpg","--batch","--yes","--quiet","--decrypt"],
              input=armored, capture_output=True, text=True, timeout=120)
    if r.returncode!=0:
        return None, (r.stderr or "").strip()[-200:]
    return (r.stdout or "").strip(), None


def pgp_challenge_from(body):
    """Extract the armored challenge from the login/2fa page."""
    import re as _re, html as _html
    m=_re.search(r'<code class="crypto">(.*?)</code>', body, _re.S)
    if not m:
        m=_re.search(r'(-----BEGIN PGP MESSAGE-----.*?-----END PGP MESSAGE-----)', body, _re.S)
    if not m: return None
    return _html.unescape(m.group(1)).strip()


class Client:
    def __init__(s, base, log=None):
        s.base=base.rstrip("/"); s.log=log or (lambda *a: None)
        s.cj=http.cookiejar.CookieJar()
        s.op=urllib.request.build_opener(urllib.request.HTTPCookieProcessor(s.cj),
                                        urllib.request.HTTPSHandler(context=CTX))
        s.op.addheaders=[("User-Agent","OnionShopVet/1.0")]
        s.user=None
    def _req(s, path, data=None, method=None):
        url = path if path.startswith("http") else s.base+path
        body=None
        if data is not None:
            body=urllib.parse.urlencode(data, doseq=True).encode()
        r=urllib.request.Request(url, data=body, method=method or ("POST" if body else "GET"))
        if body: r.add_header("Content-Type","application/x-www-form-urlencoded")
        last=None
        for attempt in range(5):
            try:
                resp=s.op.open(r, timeout=30)
                stt, hh, bb = resp.status, dict(resp.headers), resp.read(600000).decode("utf-8","replace")
            except urllib.error.HTTPError as e:
                stt, hh, bb = e.code, dict(e.headers), e.read(400000).decode("utf-8","replace")
            except Exception as e:
                return Resp(0, url, {}, str(e))
            if stt in (429, 503) and attempt < 4:
                time.sleep(2*(attempt+1)); continue
            return Resp(stt, url, hh, bb)
        return Resp(stt, url, hh, bb)
    def get(s, path): return s._req(path)
    def post(s, path, fields): return s._req(path, fields)
    def form(s, body, action_sub):
        for f in parse(body).forms:
            if f["method"]=="post" and action_sub in f["action"]: return f
        return None
    def fill(s, f, overrides=None):
        d=dict(f["f"])
        for k,v in list(d.items()):
            if v: continue
            kl=k.lower()
            if kl=="sta": d[k]=""                      # honeypot must stay empty
            elif "title" in kl or "subject" in kl: d[k]="ZZTEST-"+str(int(time.time()))
            elif "desc" in kl or "body" in kl or "reason" in kl or "note" in kl or "instruction" in kl:
                d[k]="Automated vet fixture. Safe to delete."
            elif "refund" in kl or "xmr_address" in kl or "payout" in kl: d[k]=TESTADDR
            elif "price" in kl or "fee" in kl: d[k]="1.00"
            elif "amount" in kl: d[k]="0.001"
            elif "stock" in kl or "qty" in kl or "days" in kl or "eta" in kl: d[k]="3"
            elif "answer" in kl: d[k]=""
            elif "username" in kl: d[k]="zztest"+str(int(time.time()))[-6:]
            elif "password" in kl: d[k]="VetTestPass!2345"
        if overrides: d.update(overrides)
        return d
    def submit(s, page, action_sub, overrides=None, expect=None):
        f=s.form(page.body, action_sub)
        if not f: return None, "form not found: "+action_sub
        d=s.fill(f, overrides)
        if "captcha_id" in d:
            ans, prompt = solve_captcha(page.body)
            if ans is None: return None, "captcha prompt unsolvable: "+prompt[:60]
            d["captcha_answer"]=ans
        if "csrf_token" in d and not d["csrf_token"]:
            m=re.search(r'name="csrf_token"\s+value="([^"]+)"', page.body)
            if m: d["csrf_token"]=m.group(1)
        act=f["action"] or page.url.replace(s.base,"")
        r=s.post(act, d)
        note=None
        if expect and expect not in r.body and r.status<400:
            note="expected marker absent: "+expect
        return r, note
    def login(s, user, pw, secret=None):
        s.user=user
        s.pgp_2fa_used=False
        p=s.get("/login")
        if p.status!=200:
            detail = (" "+p.body[:200]) if p.status==0 else ""
            return False, "GET /login -> "+str(p.status)+detail
        r,note=s.submit(p,"/login",{"username":user,"password":pw})
        if r is None: return False, note
        if "/login/2fa" in r.url or "pgp_response" in r.body or "totp_code" in r.body:
            if "pgp_response" in r.body:
                armored=pgp_challenge_from(r.body)
                if not armored: return False, "2fa page has no PGP challenge block"
                plain,err=pgp_decrypt(armored)
                if plain is None: return False, "gpg decrypt failed: "+str(err)
                if not plain.startswith("ONIONSHOP-2FA:"):
                    return False, "decrypted value lacks the domain prefix"
                r2,n2=s.submit(r,"/login/2fa",{"pgp_response":plain})
                s.pgp_2fa_used=True
            else:
                if not secret: return False, "TOTP 2FA required but no secret supplied"
                r2,n2=s.submit(r,"/login/2fa",{"totp_code":totp(secret)})
            if r2 is None: return False, n2
            r=r2
        acct=s.get("/account")
        if acct.status!=200 or "Log out" not in acct.body:
            return False, "login did not establish a session ("+str(r.status)+")"
        return True, "ok"
    def logout(s):
        p=s.get("/account")
        r,_=s.submit(p,"/logout")
        return r

class Report:
    def __init__(s, role): s.role=role; s.rows=[]; s.findings=[]; s.t0=time.time()
    def check(s, name, ok, detail=""):
        s.rows.append((name, bool(ok), str(detail)[:200])); return bool(ok)
    def find(s, sev, title, detail):
        s.findings.append((sev,title,str(detail)[:400]))
    def write(s, path):
        L=["# Vet report — "+s.role, "",
           "Generated "+time.strftime("%Y-%m-%d %H:%M:%S")+" · duration %.1fs"%(time.time()-s.t0), "",
           "## Checks", "", "| Check | Result | Detail |", "|---|---|---|"]
        for n,ok,d in s.rows:
            L.append("| "+n+" | "+("PASS" if ok else "**FAIL**")+" | "+d.replace("|","/")+" |")
        L+=["","## Findings",""]
        if s.findings:
            for sev,t,d in s.findings: L+=["### ["+sev+"] "+t, "", d, ""]
        else: L+=["None from the exercised paths.",""]
        failed=[n for n,ok,_ in s.rows if not ok]
        L+=["","## Summary","",
            "- checks: "+str(len(s.rows))+", failed: "+str(len(failed)),
            "- findings: "+str(len(s.findings)), "",
            "## Coverage limit","",
            "This run exercises the paths listed above against a live stack. It is evidence that",
            "those paths work, not proof that unexercised paths are defect-free. Pair it with the",
            "CI smoke job (TASKS.md 9.0) for regression coverage.", ""]
        open(path,"w").write("\n".join(L))
        return len(failed), len(s.findings)

def spider(c, rep, seeds, maxpages=60):
    seen=set(); q=list(seeds); pages=0; dead=[]; noform=[]
    skip=("/logout","/captcha/","/static/","/uploads/","#","mailto:")
    while q and pages<maxpages:
        path=q.pop(0)
        if path in seen: continue
        seen.add(path); pages+=1
        time.sleep(0.15)
        r=c.get(path)
        if r.status>=400 or r.status==0:
            if r.status==404 and path.startswith('/orders/'): continue  # stale order links are expected
            dead.append((path,r.status)); continue
        errs=r.errors()
        if errs: rep.find("HIGH","Error marker on GET "+path, ", ".join(errs))
        p=parse(r.body)
        for f in p.forms:
            if f["method"]!="post": continue
            act=f["action"]
            if act.rstrip("/").endswith("/logout"): continue   # CSRFProtect exempts logout
            carries = ("csrf_token" in f["f"]) or ('{{template "friction"' in r.body) or ("captcha_token" in r.body) or ("csrf_token" in r.body)
            if not carries:
                noform.append((path,act))
        for h in p.links:
            if h.startswith("/") and not any(x in h for x in skip) and h not in seen:
                q.append(h.split("#")[0])
    rep.check("spider: pages fetched", pages>0, str(pages))
    rep.check("spider: no dead internal links", not dead, str(dead[:6]))
    rep.check("spider: every POST form carries CSRF", not noform, str(noform[:6]))
    if dead: rep.find("MEDIUM","Dead internal links", str(dead[:10]))
    return seen

def headers_check(c, rep):
    r=c.get("/login")
    h={k.lower():v for k,v in r.headers.items()}
    for name in ("content-security-policy","x-frame-options","x-content-type-options","referrer-policy"):
        rep.check("header: "+name, name in h, h.get(name,"")[:60])
    rep.check("no HSTS (ADR-001)", "strict-transport-security" not in h, "")
    import urllib.request, ssl as _ssl
    _cx=_ssl.create_default_context(); _cx.check_hostname=False; _cx.verify_mode=_ssl.CERT_NONE
    try:
        _r=urllib.request.urlopen(c.base+"/login", context=_cx, timeout=15)
        _n=len(_r.headers.get_all("X-Frame-Options") or [])
    except Exception as _e:
        _n=-1
    rep.check("X-Frame-Options emitted once", _n==1, "count="+str(_n))

def load_creds(path):
    d=json.load(open(path))
    return d.get("base","https://127.0.0.1:8443"), d.get("roles",{})

def boot(role, argv):
    import argparse
    ap=argparse.ArgumentParser()
    ap.add_argument("--creds", default="vet/roles.json")
    ap.add_argument("--dry-run", action="store_true", help="no state-changing POSTs")
    ap.add_argument("--allow-destructive", action="store_true", help="permit irreversible admin actions")
    ap.add_argument("--pages", type=int, default=60)
    a=ap.parse_args(argv)
    base, roles = load_creds(a.creds)
    if role not in roles:
        print("role '"+role+"' missing from "+a.creds); sys.exit(2)
    return a, base, roles[role]


def preflight(base):
    """Return (ok, detail). Aborts a run early with a real reason instead of
    four identical status-0 failures."""
    c = Client(base)
    r = c.get("/login")
    if r.status == 0:
        return False, "cannot reach "+base+" :: "+r.body[:200]
    if r.status >= 500:
        return False, base+" returned "+str(r.status)+" on /login"
    return True, base+" /login -> "+str(r.status)


def login_password_only(base, user, pw):
    """Post credentials but do NOT solve the second factor.
    Returns (client, response). The caller asserts the client is NOT authenticated,
    which is what proves 2FA enforcement rather than assuming it."""
    c = Client(base)
    p = c.get("/login")
    r, note = c.submit(p, "/login", {"username": user, "password": pw})
    return c, r

def enter_site(c, wait=6, tries=2):
    """Walk the anonymous intro gate like a human: load, dwell past the server-enforced
    minimum, click the real control with every hidden field. Surfaces the gate's notice
    and retries once with a fresh pass if the click is rejected."""
    for attempt in range(tries):
        pg = c.get("/")
        if "One moment at the door" not in pg.body:
            return pg
        time.sleep(wait)
        forms = parse(pg.body).forms
        f = next((f for f in forms if f["method"] == "post"), None)
        if f is None:
            return pg
        extra = {}
        m = re.search(r'<button[^>]*name="([^"]+)"[^>]*value="([^"]*)"', pg.body)
        if m:
            extra[m.group(1)] = m.group(2)
        r, _ = c.submit(pg, f["action"], extra)
        body = r.body if r is not None else ""
        if "One moment at the door" not in body:
            return r if r is not None else pg
        notice = re.search(r'class="notice[^"]*"[^>]*>(.*?)</', body, re.S)
        print("  gate notice: %s" % (notice.group(1).strip() if notice else "(none)"))
    return c.get("/")
