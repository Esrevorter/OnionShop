#!/usr/bin/env python3
import subprocess, sys, os, base64, json

def run(cmd, **kw): return subprocess.run(cmd, capture_output=True, text=True, **kw)
def plog(m): print(m, flush=True)
cred = [l.strip() for l in open("CRED") if l.strip()]
BASIC = base64.b64encode((cred[0]+":"+cred[1]).encode()).decode()
GIT_AUTH = ["-c", "http.extraHeader=Authorization: Basic " + BASIC]

def psql(sql):
    return (run(["docker","compose","exec","-T","postgres","psql","-U","onionshop",
                 "-d","onionshop","-t","-A","-F","|","-c",sql]).stdout or "").strip()

# ---- 1) are the hooks in the source? ----
plog("🔍 Hook presence:")
for f, needle in [("internal/server/checkout_handlers.go",'notifyOrder(ctx, pool, orderID, "created")'),
                  ("internal/server/payment_poller.go",'notifyOrder(ctx, pool, order.id, "paid")')]:
    s = open(f).read()
    plog(f"  {f}: {'✅ present' if needle in s else '❌ MISSING'}")

# ---- 2) app log notify errors ----
plog("\n🔍 App notify log lines:")
logs = run(["docker","compose","logs","--tail","300","app"]).stdout or ""
hits = [l for l in logs.splitlines() if "notify" in l]
for l in hits[-8:]: plog("  | " + l.strip())
if not hits: plog("  (none — hook may never have run)")

# ---- 3) DB state ----
plog("\n🔍 threads / messages counts:")
plog("  threads=" + psql("SELECT count(*) FROM threads;") + "  messages=" + psql("SELECT count(*) FROM messages;"))
plog("\n🔍 recent orders (id|customer|vendor|status):")
plog(psql("SELECT left(id::text,8), left(customer_id::text,8), left(vendor_id::text,8), status FROM orders ORDER BY created_at DESC LIMIT 5;"))

# ---- 4) backfill notifications for existing orders ----
plog("\n🔧 Backfilling lifecycle messages for existing orders...")
rows = psql("SELECT id::text, customer_id::text, vendor_id::text, xmr_amount_piconero, status FROM orders ORDER BY created_at;").splitlines()
added = 0
for row in rows:
    if not row: continue
    oid, cust, vend, pico, status = row.split("|")
    if cust == vend:
        plog(f"  ⚠️  order {oid[:8]}: buyer==vendor, self-thread impossible, skipped")
        continue
    pico = int(pico); xmr = pico/1e12; short = oid[:8]
    tid = psql(f"""INSERT INTO threads(participant_a,participant_b,order_ref)
        VALUES (LEAST('{cust}'::uuid,'{vend}'::uuid), GREATEST('{cust}'::uuid,'{vend}'::uuid), '{oid}'::uuid)
        ON CONFLICT (participant_a,participant_b)
        DO UPDATE SET order_ref=COALESCE(threads.order_ref, EXCLUDED.order_ref)
        RETURNING id::text;""")
    if not tid: continue
    def has(sender, prefix):
        return psql(f"SELECT count(*) FROM messages WHERE thread_id='{tid}' AND sender_id='{sender}' AND body LIKE '{prefix}%';") != "0"
    if status == "awaiting_payment":
        if not has(vend, f"Order #{short} received"):
            psql(f"INSERT INTO messages(thread_id,sender_id,body) VALUES ('{tid}','{vend}','Order #{short} received. Awaiting payment of {xmr:.12f} XMR. Open the order and use the Pay button for the address. Unpaid orders expire after 12 hours.');")
            added += 1
    else:
        if not has(vend, f"Order #{short} received"):
            psql(f"INSERT INTO messages(thread_id,sender_id,body) VALUES ('{tid}','{vend}','Order #{short} received. Awaiting payment of {xmr:.12f} XMR.');"); added += 1
        if not has(vend, f"Payment for order #{short} confirmed"):
            psql(f"INSERT INTO messages(thread_id,sender_id,body) VALUES ('{tid}','{vend}','Payment for order #{short} confirmed ({xmr:.12f} XMR). Funds are now in escrow.');"); added += 1
        if not has(cust, f"Payment for order #{short} confirmed"):
            psql(f"INSERT INTO messages(thread_id,sender_id,body) VALUES ('{tid}','{cust}','Payment for order #{short} confirmed. Funds are in escrow - please prepare and mark the order as shipped.');"); added += 1
plog(f"  ✅ backfilled {added} messages")

# ---- 5) buyer unread now ----
plog("\n🔍 Buyer unread count (sender != buyer, read_at null):")
plog(psql("""SELECT u.username, count(m.id) FROM users u
   JOIN threads t ON (t.participant_a=u.id OR t.participant_b=u.id)
   JOIN messages m ON m.thread_id=t.id
   WHERE m.sender_id <> u.id AND m.read_at IS NULL GROUP BY u.username;"""))

plog("\n✅ Debug complete. If buyer unread > 0 above, the inbox/header will show it.")
plog("If still 0, paste the 'threads/messages counts' + 'recent orders' + any notify log lines.")
