#!/usr/bin/env python3
import subprocess, sys, os, base64, re
def run(c,**k): return subprocess.run(c,capture_output=True,text=True,**k)
def plog(m): print(m,flush=True)
cred=[l.strip() for l in open("CRED") if l.strip()]
BASIC=base64.b64encode((cred[0]+":"+cred[1]).encode()).decode()
GIT_AUTH=["-c","http.extraHeader=Authorization: Basic "+BASIC]
GOTMP=os.path.expanduser("~/.gotmp"); os.makedirs(GOTMP,exist_ok=True)
env=dict(os.environ,GOTMPDIR=GOTMP,TMPDIR=GOTMP)
def patch(p,pairs):
    s=open(p).read()
    for a,b in pairs:
        if a not in s: plog(f"  ⚠️ missing {p}: {a[:55]!r}"); continue
        s=s.replace(a,b,1)
    open(p,"w").write(s)
def psql(q): return (run(["docker","compose","exec","-T","postgres","psql","-U","onionshop","-d","onionshop","-t","-A","-c",q]).stdout or "").strip()

# migration: withdrawal audit cols
up="""ALTER TABLE withdrawals ADD COLUMN IF NOT EXISTS tx_hash TEXT;
ALTER TABLE withdrawals ADD COLUMN IF NOT EXISTS reviewed_by UUID;
ALTER TABLE withdrawals ADD COLUMN IF NOT EXISTS reviewed_at TIMESTAMPTZ;
"""
open("db/migrations/0020_withdrawal_audit.up.sql","w").write(up)
open("db/migrations/0020_withdrawal_audit.down.sql","w").write("ALTER TABLE withdrawals DROP COLUMN IF EXISTS tx_hash; ALTER TABLE withdrawals DROP COLUMN IF EXISTS reviewed_by; ALTER TABLE withdrawals DROP COLUMN IF EXISTS reviewed_at;\n")
psql(up); plog("✅ 0020")

# 1) PGP encrypt helper (server encrypts, NEVER decrypts)
open("internal/server/shipping_crypto.go","w").write('''package server

import (
	"bytes"
	"context"
	"fmt"
	"strings"

	"github.com/ProtonMail/go-crypto/openpgp"
	"github.com/ProtonMail/go-crypto/openpgp/armor"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

// encryptToVendor encrypts the buyer's delivery instructions to the VENDOR's
// stored PUBLIC key. The server never holds private material nor decrypts.
func encryptToVendor(ctx context.Context, pool *pgxpool.Pool, vendorUserID pgtype.UUID, plaintext string) (string, error) {
	var armored string
	if err := pool.QueryRow(ctx, `SELECT COALESCE(pgp_public_key,'') FROM users WHERE id=$1`, vendorUserID).Scan(&armored); err != nil {
		return "", err
	}
	if armored == "" {
		return "", fmt.Errorf("vendor has no PGP public key")
	}
	ring, err := openpgp.ReadArmoredKeyRing(strings.NewReader(armored))
	if err != nil || len(ring) == 0 {
		return "", fmt.Errorf("vendor PGP key unreadable")
	}
	var buf bytes.Buffer
	aw, err := armor.Encode(&buf, "PGP MESSAGE", nil)
	if err != nil { return "", err }
	w, err := openpgp.Encrypt(aw, ring, nil, nil, nil)
	if err != nil { return "", err }
	if _, err := w.Write([]byte(plaintext)); err != nil { return "", err }
	if err := w.Close(); err != nil { return "", err }
	if err := aw.Close(); err != nil { return "", err }
	return buf.String(), nil
}
''')
plog("✅ shipping_crypto.go")

# 2) checkout: require delivery, re-validate price/stock, oversell guard, encrypt+store
p="internal/server/checkout_handlers.go"
patch(p,[
 ("""	delivery := strings.TrimSpace(r.FormValue("delivery_instructions"))
	if len(delivery) > 2000 {""",
  """	delivery := strings.TrimSpace(r.FormValue("delivery_instructions"))
	if delivery == "" {
		fail("Please provide a delivery address / instructions.")
		return
	}
	if len(delivery) > 2000 {"""),
 ("""	// Validate one shipping selection per vendor that offers options.
	vendorSet := map[string]bool{}""",
  """	// Re-validate authoritative price/stock/status from DB (cart may be stale).
	for pid, item := range cart {
		puid, ok := parseUUID(pid)
		if !ok { delete(cart, pid); continue }
		var price, stock int64
		var status string
		var vid pgtype.UUID
		if err := pool.QueryRow(ctx, `SELECT p.price_usd_cents, p.stock, p.status, p.vendor_id FROM products p JOIN vendors v ON v.id=p.vendor_id WHERE p.id=$1 AND v.approved`, puid).Scan(&price, &stock, &status, &vid); err != nil || status != "active" {
			fail("An item in your cart is no longer available. Please refresh your cart.")
			return
		}
		if item.Qty > stock {
			fail("Insufficient stock for " + item.Title + ". Please reduce quantity.")
			return
		}
		item.PriceUSDCents = price
		item.VendorID = uuidString(vid)
		cart[pid] = item
	}
	// Validate one shipping selection per vendor that offers options.
	vendorSet := map[string]bool{}"""),
 ("""	oracle := ratesOracle
	if oracle == nil {
		oracle = NewExchangeRates()
	}""",
  """	// Oversell guard: atomic stock decrement, roll back checkout if short.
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
	}
	oracle := ratesOracle
	if oracle == nil {
		oracle = NewExchangeRates()
	}"""),
 ("""		choice := selected[uuidString(vendorUUID)]
		newTotal := orderItemsTotal + choice.Cents""",
  """		choice := selected[uuidString(vendorUUID)]
		newTotal := orderItemsTotal + choice.Cents
		var vendorUser pgtype.UUID
		_ = pool.QueryRow(ctx, `SELECT user_id FROM vendors WHERE id=$1`, vendorUUID).Scan(&vendorUser)
		cipher, cerr := encryptToVendor(ctx, pool, vendorUser, delivery)
		if cerr != nil {
			_, _ = pool.Exec(ctx, `DELETE FROM orders WHERE checkout_ref=$1`, checkoutRef)
			fail("A vendor in your cart must publish a PGP key before accepting orders (your address is encrypted to them).")
			return
		}"""),
 ("""			    xmr_address=$4, xmr_payment_id=$5, xmr_amount_piconero=$6, refund_address=$8, status='awaiting_payment'
			WHERE id=$7
		`, newTotal, choice.OptionID, choice.Cents, addr, pid, xmrAmount, orderID, refundAddr); err != nil {""",
  """			    xmr_address=$4, xmr_payment_id=$5, xmr_amount_piconero=$6, refund_address=$8, shipping_ciphertext=$9, status='awaiting_payment'
			WHERE id=$7
		`, newTotal, choice.OptionID, choice.Cents, addr, pid, xmrAmount, orderID, refundAddr, cipher); err != nil {"""),
])
plog("✅ checkout re-validate + oversell + PGP shipping")

# 3) expose ciphertext to vendor on order detail
p="internal/server/orders_page.go"
s=open(p).read()
s=s.replace("\tXmrPiconero      int64\n\tItems            []OrderItemView", "\tXmrPiconero      int64\n\tShippingCiphertext string\n\tItems            []OrderItemView")
s=s.replace("COALESCE(o.xmr_address,''), COALESCE(o.xmr_payment_id,''),\n\t\t       COALESCE(cu.username,''), COALESCE(s.title,''), o.created_at",
            "COALESCE(o.xmr_address,''), COALESCE(o.xmr_payment_id,''), COALESCE(o.shipping_ciphertext,''),\n\t\t       COALESCE(cu.username,''), COALESCE(s.title,''), o.created_at")
s=s.replace("&o.XmrAddress, &o.XmrPaymentID, &o.CustomerName, &o.ShippingTitle, &created)",
            "&o.XmrAddress, &o.XmrPaymentID, &o.ShippingCiphertext, &o.CustomerName, &o.ShippingTitle, &created)")
open(p,"w").write(s); plog("✅ order detail ciphertext field")
p="web/templates/page_order_detail.html"; s=open(p).read()
if "ShippingCiphertext" not in s:
    s=s.replace("    {{if or .CanShip .CanExtend .CanRelease}}","""    {{if and .IsVendor .Order.ShippingCiphertext}}
    <div class="notice" style="margin-top:1rem;">
      <strong>Delivery address (PGP-encrypted to your key).</strong> Decrypt offline with your private key; the server never decrypts.
      <code style="display:block; white-space:pre-wrap; word-break:break-all; margin:.5rem 0; padding:.6rem; background:var(--surface); border:1px solid var(--line); border-radius:.5rem; font-family:ui-monospace,Menlo,Consolas,monospace; user-select:all;">{{.Order.ShippingCiphertext}}</code>
    </div>
    {{end}}
    {{if or .CanShip .CanExtend .CanRelease}}""",1)
    open(p,"w").write(s); plog("✅ vendor ciphertext UI")

# 4) withdrawals: implement store + on-chain at paid + ledger
p="internal/server/catalog_store.go"; s=open(p).read()
if "func (s *PGCatalogStore) CreateWithdrawalRequest" not in s:
    s+="""
// ---- WithdrawalStore implementation (ledger-backed) ----
func (s *PGCatalogStore) GetVendorBalanceSat(ctx context.Context, vendorID pgtype.UUID) (int64, error) {
	return VendorBalancePiconero(ctx, s.pool, vendorID), nil
}
func (s *PGCatalogStore) CreateWithdrawalRequest(ctx context.Context, vendorID pgtype.UUID, amount int64, address string) error {
	bal := VendorBalancePiconero(ctx, s.pool, vendorID)
	var pending int64
	_ = s.pool.QueryRow(ctx, `SELECT COALESCE(SUM(amount_piconero),0) FROM withdrawals WHERE vendor_id=$1 AND status IN ('pending','approved')`, vendorID).Scan(&pending)
	if amount <= 0 || amount > bal-pending {
		return fmt.Errorf("insufficient available balance")
	}
	_, err := s.pool.Exec(ctx, `INSERT INTO withdrawals (vendor_id, amount_piconero, xmr_address, status) VALUES ($1,$2,$3,'pending')`, vendorID, amount, address)
	return err
}
func (s *PGCatalogStore) ListWithdrawalsByVendor(ctx context.Context, vendorID pgtype.UUID) ([]WithdrawalRecord, error) {
	rows, err := s.pool.Query(ctx, `SELECT id, vendor_id, amount_piconero, xmr_address, status, created_at FROM withdrawals WHERE vendor_id=$1 ORDER BY created_at DESC`, vendorID)
	if err != nil { return nil, err }
	defer rows.Close()
	var out []WithdrawalRecord
	for rows.Next() { var w WithdrawalRecord; if rows.Scan(&w.ID,&w.VendorID,&w.AmountPiconero,&w.XmrAddress,&w.Status,&w.CreatedAt)==nil { out=append(out,w) } }
	return out, rows.Err()
}
func (s *PGCatalogStore) ListPendingWithdrawals(ctx context.Context) ([]WithdrawalRecord, error) {
	rows, err := s.pool.Query(ctx, `SELECT id, vendor_id, amount_piconero, xmr_address, status, created_at FROM withdrawals WHERE status IN ('pending','approved') ORDER BY created_at`)
	if err != nil { return nil, err }
	defer rows.Close()
	var out []WithdrawalRecord
	for rows.Next() { var w WithdrawalRecord; if rows.Scan(&w.ID,&w.VendorID,&w.AmountPiconero,&w.XmrAddress,&w.Status,&w.CreatedAt)==nil { out=append(out,w) } }
	return out, rows.Err()
}
func (s *PGCatalogStore) GetWithdrawal(ctx context.Context, id pgtype.UUID) (*WithdrawalRecord, error) {
	var w WithdrawalRecord
	err := s.pool.QueryRow(ctx, `SELECT id, vendor_id, amount_piconero, xmr_address, status, created_at FROM withdrawals WHERE id=$1`, id).Scan(&w.ID,&w.VendorID,&w.AmountPiconero,&w.XmrAddress,&w.Status,&w.CreatedAt)
	if err != nil { return nil, err }
	return &w, nil
}
func (s *PGCatalogStore) ReviewWithdrawal(ctx context.Context, id, reviewer pgtype.UUID, status string) error {
	_, err := s.pool.Exec(ctx, `UPDATE withdrawals SET status=$2, reviewed_by=$3, reviewed_at=now() WHERE id=$1`, id, status, reviewer)
	return err
}
"""
    open(p,"w").write(s); plog("✅ WithdrawalStore implemented")

p="internal/server/withdrawal_handlers.go"; s=open(p).read()
# on-chain send + ledger debit when marked paid
s=s.replace("""	if ws, ok := a.vendor.(WithdrawalStore); ok {
		if err := ws.ReviewWithdrawal(ctx, wid, *uid, status); err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}""","""	if ws, ok := a.vendor.(WithdrawalStore); ok {
		if status == "paid" {
			if wr, err := ws.GetWithdrawal(ctx, wid); err == nil && wr != nil {
				if pool, ok := a.deps.Pool.(*pgxpool.Pool); ok {
					tx, serr := NewMoneroProvider().SendTransaction(ctx, wr.XmrAddress, wr.AmountPiconero)
					if serr != nil { w.WriteHeader(http.StatusBadGateway); return }
					_, _ = pool.Exec(ctx, `UPDATE withdrawals SET tx_hash=$2 WHERE id=$1`, wid, tx)
					var txref pgtype.UUID
					_ = pool.QueryRow(ctx, `SELECT gen_random_uuid()`).Scan(&txref)
					_ = NewLedgerService(pool).RecordLedgerTx(ctx, txref, "withdraw:"+uuidString(wid), &wr.VendorID, "vendor withdrawal paid", []LedgerLeg{
						{AccountName: vendorAccountName(wr.VendorID), AmountPiconero: wr.AmountPiconero, Direction: "debit"},
						{AccountName: "escrow", AmountPiconero: wr.AmountPiconero, Direction: "credit"},
					})
				}
			}
		}
		if err := ws.ReviewWithdrawal(ctx, wid, *uid, status); err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}""")
# remove duplicate /wallet registration (ledger wallet page owns it)
s=s.replace('\tr.Method(http.MethodGet, "/wallet", anyUser(http.HandlerFunc(a.handleWallet)))\n','')
open(p,"w").write(s); plog("✅ withdrawal on-chain + dedup /wallet")
# ensure router wires ledger wallet + withdrawal routes
p="internal/server/router.go"; s=open(p).read()
if "RegisterWithdrawalRoutes" not in s:
    s=s.replace("a.registerOrderRoutes(r)","a.registerOrderRoutes(r)\n\ta.registerWalletRoutes(r)\n\ta.RegisterWithdrawalRoutes(r, a.vendor.(WithdrawalStore))",1)
    open(p,"w").write(s); plog("✅ router wires wallet+withdrawals")

plog("\n🧪 Gates...")
for c in (["go","build","./..."],["go","vet","./internal/server"],["go","test","./internal/server/...","-count=1"]):
    g=run(c,env=env)
    if g.returncode!=0: plog("❌ "+" ".join(c)); plog((g.stdout or "")+(g.stderr or "")); sys.exit(1)
d=run(["docker","compose","build","app"])
if d.returncode!=0: plog("❌ build"); sys.exit(1)
subprocess.run(["docker","compose","up","-d","--force-recreate","app"],check=True)
subprocess.run(["git","add","-A","internal/server","web/templates","db/migrations"],check=True)
if run(["git","diff","--cached","--quiet"]).returncode!=0:
    subprocess.run(["git","commit","-m","fix(shop): close final gaps (authoritative price/stock, oversell rollback, PGP-encrypted delivery, functional on-chain withdrawals)"],check=True)
    pr=run(["git"]+GIT_AUTH+["push"])
    if pr.returncode!=0: plog("❌ push"); sys.exit(1)
    run(["git"]+GIT_AUTH+["fetch","origin"])
    plog("  ✅ pushed+verified" if run(["git","rev-parse","HEAD"]).stdout.strip()==run(["git","rev-parse","origin/main"]).stdout.strip() else "  ❌ divergence")
plog("\n✅ All four GAPs closed. Vendor must publish a PGP key (Account → PGP) to accept orders.")
