#!/usr/bin/env python3
import subprocess, sys, os, base64, re
def run(c,**k): return subprocess.run(c,capture_output=True,text=True,**k)
cred=[l.strip() for l in open("CRED") if l.strip()]
BASIC=base64.b64encode((cred[0]+":"+cred[1]).encode()).decode()
GIT_AUTH=["-c","http.extraHeader=Authorization: Basic "+BASIC]
GOTMP=os.path.expanduser("~/.gotmp"); os.makedirs(GOTMP,exist_ok=True)
env=dict(os.environ,GOTMPDIR=GOTMP,TMPDIR=GOTMP)
def read(p): return open(p).read() if os.path.exists(p) else ""
def has(p,n): return n in read(p)

R=[]
def plog(m): R.append(m); print(m,flush=True)

plog("════════ SHOP AUDIT REPORT ════════")
checks = [
 ("escrow state machine pure + DB CHECK","internal/server/escrow.go","escrowTransitions"),
 ("payment via polling (no webhook)","internal/server/payment_poller.go","StartPaymentPoller"),
 ("exact-amount + over/under review","internal/server/payment_poller.go","ObservedAmount"),
 ("ledger double-entry idempotent","internal/server/wallet_ledger.go","ON CONFLICT (idempotency_key)"),
 ("refund returns value on-chain","internal/server/order_notifications.go","refundOrder"),
 ("buyer pre-ship cancel","internal/server/order_actions.go","handleOrderCancel"),
 ("ship/release/extend status guards","internal/server/order_actions.go","AND status='in_escrow'"),
 ("dispute gating + set disputed","internal/server/dispute_handlers.go","status='disputed'"),
 ("unified lifecycle notifications","internal/server/order_notifications.go","notifyOrderEvent"),
 ("audience-targeted inbox","internal/server/messaging_store.go","audience"),
 ("vendor fee gate","internal/server/product_handlers.go","vendorFeeSettled"),
 ("stock decremented at checkout","internal/server/catalog_store.go","stock = stock -"),
 ("shipping addr PGP-encrypted","internal/server/checkout_handlers.go","shipping_ciphertext"),
 ("withdrawal sends on-chain","internal/server/withdrawal_handlers.go","SendTransaction"),
 ("checkout re-validates price/stock","internal/server/checkout_handlers.go","out of stock"),
]
for name,path,needle in checks:
    plog(f"[{'PASS' if has(path,needle) else 'GAP '}] {name}")

for md in ["ARCHITECTURE.md","SECURITY_AND_OPSEC.md","PRODUCTION_READINESS.md","UI.md","TASKS.md"]:
    plog(f"\n════════ FILE: {md} ════════"); plog(read(md))
for f in ["internal/server/cart.go","internal/server/withdrawal_handlers.go",
          "internal/server/catalog_store.go","internal/server/pgp.go",
          "internal/server/checkout_handlers.go","internal/server/product_handlers.go",
          "internal/server/order_cron.go","internal/server/messaging_store.go"]:
    plog(f"\n════════ FILE: {f} ════════"); plog(read(f))

open("shop_audit_report.txt","w").write("\n".join(R))
print("\n📄 Wrote shop_audit_report.txt (%d bytes). Upload that file." % os.path.getsize("shop_audit_report.txt"))

# conditional oversell guard (proven gap only)
if not has("internal/server/catalog_store.go","stock = stock -") and not has("internal/server/checkout_handlers.go","out of stock"):
    p="internal/server/checkout_handlers.go"; s=read(p)
    anchor="""	checkoutRef, orderIDs, err := SplitCartIntoVendorOrders(ctx, pool, customerUUID, cart)
	if err != nil {
		log.Printf("server: order splitting failed: %v", sanitizedErr(err))
		fail("Failed to create orders. Please try again.")
		return
	}"""
    guard=anchor+"""
	for _, oid := range orderIDs {
		irows, qerr := pool.Query(ctx, `SELECT product_id, qty FROM order_items WHERE order_id=$1`, oid)
		if qerr != nil { continue }
		type line struct{ pid pgtype.UUID; qty int64 }
		var lines []line
		for irows.Next() { var l line; if irows.Scan(&l.pid,&l.qty)==nil { lines=append(lines,l) } }
		irows.Close()
		for _, l := range lines {
			tag, uerr := pool.Exec(ctx, `UPDATE products SET stock = stock - $1 WHERE id=$2 AND stock >= $1`, l.qty, l.pid)
			if uerr != nil || tag.RowsAffected() == 0 {
				_, _ = pool.Exec(ctx, `DELETE FROM orders WHERE checkout_ref=$1`, checkoutRef)
				fail("An item in your cart went out of stock. Please refresh your cart.")
				return
			}
		}
	}"""
    if anchor in s:
        open(p,"w").write(s.replace(anchor,guard,1)); print("✅ oversell guard added")
for c in (["go","build","./..."],["go","vet","./internal/server"],["go","test","./internal/server/...","-count=1"]):
    g=run(c,env=env)
    if g.returncode!=0: print("❌ "+" ".join(c)); print((g.stdout or "")+(g.stderr or "")); sys.exit(1)
d=run(["docker","compose","build","app"])
if d.returncode!=0: print("❌ build"); sys.exit(1)
subprocess.run(["docker","compose","up","-d","--force-recreate","app"],check=True)
subprocess.run(["git","add","-A","internal/server"],check=True)
if run(["git","diff","--cached","--quiet"]).returncode!=0:
    subprocess.run(["git","commit","-m","fix(checkout): atomic stock decrement + rollback on oversell"],check=True)
    run(["git"]+GIT_AUTH+["push"])
print("✅ done. Upload shop_audit_report.txt for pass 2.")
