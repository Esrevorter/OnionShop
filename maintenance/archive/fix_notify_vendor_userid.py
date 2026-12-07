#!/usr/bin/env python3
import subprocess, sys, os, base64

def run(cmd, **kw): return subprocess.run(cmd, capture_output=True, text=True, **kw)
def plog(m): print(m, flush=True)
cred = [l.strip() for l in open("CRED") if l.strip()]
BASIC = base64.b64encode((cred[0]+":"+cred[1]).encode()).decode()
GIT_AUTH = ["-c", "http.extraHeader=Authorization: Basic " + BASIC]
GOTMP = os.path.expanduser("~/.gotmp"); os.makedirs(GOTMP, exist_ok=True)
env = dict(os.environ, GOTMPDIR=GOTMP, TMPDIR=GOTMP)

# ---- 1) notifyOrder: vendor participant = vendors.user_id ----
plog("🔧 order_notifications.go: join vendors for user id...")
p = "internal/server/order_notifications.go"
s = open(p).read()
a = """	if err := pool.QueryRow(ctx,
		`SELECT customer_id, vendor_id, xmr_amount_piconero, total_usd_cents FROM orders WHERE id=$1`,
		orderID).Scan(&customer, &vendor, &pico, &total); err != nil {
		return err
	}"""
b = """	if err := pool.QueryRow(ctx,
		`SELECT o.customer_id, v.user_id, o.xmr_amount_piconero, o.total_usd_cents
		 FROM orders o JOIN vendors v ON v.id = o.vendor_id WHERE o.id=$1`,
		orderID).Scan(&customer, &vendor, &pico, &total); err != nil {
		return err
	}"""
if a in s:
    open(p,"w").write(s.replace(a,b,1)); plog("  ✅ vendor user_id join")
else:
    plog("  ⚠️  anchor missing"); sys.exit(1)

# ---- 2) rebuild ----
for c in (["go","build","./..."],["go","vet","./internal/server"]):
    g = run(c, env=env)
    if g.returncode != 0: plog("❌ "+" ".join(c)); plog((g.stdout or "")+(g.stderr or "")); sys.exit(1)
d = run(["docker","compose","build","app"])
if d.returncode != 0: plog("❌ build"); sys.exit(1)
subprocess.run(["docker","compose","up","-d","--force-recreate","app"], check=True)
plog("  ✅ app rebuilt")

# ---- 3) backfill with correct user ids ----
def psql(sql):
    return (run(["docker","compose","exec","-T","postgres","psql","-U","onionshop",
                 "-d","onionshop","-t","-A","-F","|","-c",sql]).stdout or "").strip()
plog("\n🔧 Backfilling with vendor USER ids...")
rows = psql("""SELECT o.id::text, o.customer_id::text, v.user_id::text, o.xmr_amount_piconero, o.status
               FROM orders o JOIN vendors v ON v.id=o.vendor_id ORDER BY o.created_at;""").splitlines()
added = 0
for row in rows:
    if not row: continue
    oid, cust, vend, pico, status = row.split("|")
    if cust == vend: continue
    xmr = int(pico)/1e12; short = oid[:8]
    tid = psql(f"""INSERT INTO threads(participant_a,participant_b,order_ref)
        VALUES (LEAST('{cust}'::uuid,'{vend}'::uuid), GREATEST('{cust}'::uuid,'{vend}'::uuid), '{oid}'::uuid)
        ON CONFLICT (participant_a,participant_b)
        DO UPDATE SET order_ref=COALESCE(threads.order_ref, EXCLUDED.order_ref)
        RETURNING id::text;""")
    if not tid: continue
    def ins(sender, body):
        global added
        if psql(f"SELECT count(*) FROM messages WHERE thread_id='{tid}' AND sender_id='{sender}' AND body LIKE '{body[:40]}%';") == "0":
            psql(f"INSERT INTO messages(thread_id,sender_id,body) VALUES ('{tid}','{sender}','{body}');"); added += 1
    ins(vend, f"Order #{short} received. Awaiting payment of {xmr:.12f} XMR. Open the order and use the Pay button for the address.")
    if status != "awaiting_payment" and status != "cancelled":
        ins(vend, f"Payment for order #{short} confirmed ({xmr:.12f} XMR). Funds are now in escrow.")
        ins(cust, f"Payment for order #{short} confirmed. Funds are in escrow - please prepare and mark the order as shipped.")
plog(f"  ✅ backfilled {added} messages")

plog("\n🔍 Unread per user:")
plog(psql("""SELECT u.username, count(m.id) FROM users u
   JOIN threads t ON (t.participant_a=u.id OR t.participant_b=u.id)
   JOIN messages m ON m.thread_id=t.id
   WHERE m.sender_id <> u.id AND m.read_at IS NULL GROUP BY u.username;"""))

subprocess.run(["git","add",p], check=True)
if run(["git","diff","--cached","--quiet"]).returncode != 0:
    subprocess.run(["git","commit","-m","fix(messages): thread participants must be user ids (join vendors.user_id)"], check=True)
    pr = run(["git"]+GIT_AUTH+["push"])
    if pr.returncode != 0: plog("❌ push"); sys.exit(1)
    run(["git"]+GIT_AUTH+["fetch","origin"])
    plog("  ✅ pushed+verified" if run(["git","rev-parse","HEAD"]).stdout.strip()==run(["git","rev-parse","origin/main"]).stdout.strip() else "  ❌ divergence")
plog("\n✅ Buyer inbox should now show order + payment messages; header red until read.")
