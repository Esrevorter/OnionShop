#!/usr/bin/env python3
import subprocess, sys, os, base64

def run(cmd, **kw): return subprocess.run(cmd, capture_output=True, text=True, **kw)
def plog(m): print(m, flush=True)
cred = [l.strip() for l in open("CRED") if l.strip()]
BASIC = base64.b64encode((cred[0]+":"+cred[1]).encode()).decode()
GIT_AUTH = ["-c", "http.extraHeader=Authorization: Basic " + BASIC]
GOTMP = os.path.expanduser("~/.gotmp"); os.makedirs(GOTMP, exist_ok=True)
env = dict(os.environ, GOTMPDIR=GOTMP, TMPDIR=GOTMP)

# ---- 1) notification helper ----
plog("🔧 order_notifications.go...")
open("internal/server/order_notifications.go","w").write('''package server

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

// notifyOrder posts lifecycle messages into the buyer<->vendor thread using the
// existing unread mechanism (unread = sender != me AND read_at IS NULL).
//   created: vendor->buyer  (buyer notified; vendor sees own sent line)
//   paid:    vendor->buyer  AND buyer->vendor (vendor notified only at escrow)
func notifyOrder(ctx context.Context, pool *pgxpool.Pool, orderID pgtype.UUID, kind string) error {
	var customer, vendor pgtype.UUID
	var pico, total int64
	if err := pool.QueryRow(ctx,
		`SELECT customer_id, vendor_id, xmr_amount_piconero, total_usd_cents FROM orders WHERE id=$1`,
		orderID).Scan(&customer, &vendor, &pico, &total); err != nil {
		return err
	}
	var threadID pgtype.UUID
	if err := pool.QueryRow(ctx, `
		INSERT INTO threads (participant_a, participant_b, order_ref)
		VALUES (LEAST($1::uuid,$2::uuid), GREATEST($1::uuid,$2::uuid), $3)
		ON CONFLICT (participant_a, participant_b)
		DO UPDATE SET order_ref = COALESCE(threads.order_ref, EXCLUDED.order_ref)
		RETURNING id`, customer, vendor, orderID).Scan(&threadID); err != nil {
		return err
	}
	xmr := float64(pico) / 1e12
	short := uuidString(orderID)
	if len(short) > 8 {
		short = short[:8]
	}
	insert := func(sender pgtype.UUID, body string) error {
		_, err := pool.Exec(ctx, `INSERT INTO messages (thread_id, sender_id, body) VALUES ($1,$2,$3)`,
			threadID, sender, body)
		return err
	}
	switch kind {
	case "created":
		return insert(vendor, fmt.Sprintf(
			"Order #%s received. Awaiting payment of %.12f XMR. Open the order and use the Pay button for the address. Unpaid orders expire after 12 hours.", short, xmr))
	case "paid":
		if err := insert(vendor, fmt.Sprintf(
			"Payment for order #%s confirmed (%.12f XMR). Funds are now in escrow.", short, xmr)); err != nil {
			return err
		}
		return insert(customer, fmt.Sprintf(
			"Payment for order #%s confirmed. Funds are in escrow - please prepare and mark the order as shipped.", short))
	}
	return nil
}
''')

# ---- 2) hook checkout (created) ----
plog("🔧 checkout: notify on order created...")
p = "internal/server/checkout_handlers.go"
s = open(p).read()
a = '''			fail("Failed to save payment details.")
			return
		}
	}'''
b = '''			fail("Failed to save payment details.")
			return
		}
		if err := notifyOrder(ctx, pool, orderID, "created"); err != nil {
			log.Printf("server: order notify(created) failed: %v", sanitizedErr(err))
		}
	}'''
if a in s:
    open(p,"w").write(s.replace(a,b,1)); plog("  ✅ created hook")
else: plog("  ⚠️  checkout anchor missing")

# ---- 3) hook poller (paid) ----
plog("🔧 poller: notify on payment confirmed...")
p = "internal/server/payment_poller.go"
s = open(p).read()
a = '\t\tlog.Printf("xmr: order %s payment confirmed (tx: %s)", uuidString(order.id), txHash)'
b = a + '\n\t\tif err := notifyOrder(ctx, pool, order.id, "paid"); err != nil {\n\t\t\tlog.Printf("xmr: order notify(paid) failed: %v", err)\n\t\t}'
if a in s:
    open(p,"w").write(s.replace(a,b,1)); plog("  ✅ paid hook")
else: plog("  ⚠️  poller anchor missing")

# ---- 4) header red when unread ----
plog("🔧 layout: red Messages link when unread...")
p = "web/templates/layout.html"
s = open(p).read()
a = '<a href="/messages" class="currency-btn" style="text-decoration:none;">Messages{{if .MessagesUnread}} ({{.MessagesUnread}}){{end}}</a>'
b = '<a href="/messages" class="currency-btn" style="text-decoration:none;{{if .MessagesUnread}} color:#ff5c5c; border-color:#ff5c5c; font-weight:700;{{end}}">Messages{{if .MessagesUnread}} ({{.MessagesUnread}}){{end}}</a>'
if a in s:
    open(p,"w").write(s.replace(a,b,1)); plog("  ✅ red unread link")
else: plog("  ⚠️  layout anchor missing")

# ---- 5) gates + build + commit ----
plog("\n🧪 Gates...")
for c in (["go","build","./..."],["go","vet","./internal/server"],["go","test","./internal/server/...","-count=1"]):
    g = run(c, env=env)
    if g.returncode != 0: plog("❌ "+" ".join(c)); plog((g.stdout or "")+(g.stderr or "")); sys.exit(1)
d = run(["docker","compose","build","app"])
if d.returncode != 0: plog("❌ build"); sys.exit(1)
subprocess.run(["docker","compose","up","-d","--force-recreate","app"], check=True)
subprocess.run(["git","add","internal/server/order_notifications.go","internal/server/checkout_handlers.go",
                "internal/server/payment_poller.go","web/templates/layout.html"], check=True)
if run(["git","diff","--cached","--quiet"]).returncode != 0:
    subprocess.run(["git","commit","-m","feat(messages): order lifecycle notifications (buyer on create/pay, vendor on escrow); red unread badge"], check=True)
    pr = run(["git"]+GIT_AUTH+["push"])
    if pr.returncode != 0: plog("❌ push"); sys.exit(1)
    run(["git"]+GIT_AUTH+["fetch","origin"])
    plog("  ✅ pushed+verified" if run(["git","rev-parse","HEAD"]).stdout.strip()==run(["git","rev-parse","origin/main"]).stdout.strip() else "  ❌ divergence")
plog("\n✅ Notifications live. Buyer gets order+payment messages; vendor only at escrow; header red until read.")
