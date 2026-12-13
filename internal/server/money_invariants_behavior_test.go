package server

import (
	"context"
	"os"
	"strconv"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

func behaviorPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL unset")
	}
	p, err := pgxpool.New(context.Background(), dsn)
	if err != nil {
		t.Skipf("clone unreachable: %v", err)
	}
	if err := p.Ping(context.Background()); err != nil {
		p.Close()
		t.Skipf("clone unreachable: %v", err)
	}
	t.Cleanup(p.Close)
	return p
}

func countQuery(t *testing.T, p *pgxpool.Pool, q string, args ...any) int64 {
	t.Helper()
	var n int64
	if err := p.QueryRow(context.Background(), q, args...).Scan(&n); err != nil {
		t.Fatalf("invariant query failed: %v\n%s", err, q)
	}
	return n
}

// Whole-ledger double entry: credits must equal debits globally. Per-key grouping is
// NOT an invariant here (one economic event spans release:/vendor-credit:/platform-fee:).
func TestBehaviorLedgerDoubleEntry(t *testing.T) {
	p := behaviorPool(t)
	n := countQuery(t, p, `
		SELECT COALESCE(SUM(CASE WHEN direction='credit' THEN amount_piconero ELSE -amount_piconero END),0)
		FROM ledger_entries`)
	if n != 0 {
		t.Fatalf("invariant violated: ledger net %d piconero (credits != debits)", n)
	}
}

func TestBehaviorNoNegativeStock(t *testing.T) {
	p := behaviorPool(t)
	if n := countQuery(t, p, `SELECT COUNT(*) FROM products WHERE stock < 0`); n != 0 {
		t.Fatalf("invariant violated: %d products with negative stock", n)
	}
}

func TestBehaviorNoRetryableRowWithSentTx(t *testing.T) {
	p := behaviorPool(t)
	if n := countQuery(t, p, `
		SELECT COUNT(*) FROM overpay_refunds
		WHERE status='failed' AND reason='broadcast_error' AND COALESCE(tx_hash,'') <> ''`); n != 0 {
		t.Fatalf("invariant violated: %d retryable overpay rows already carry a sent tx", n)
	}
}

// Scoped lifecycle: the suite creates its own rows through the REAL store code and
// asserts the invariants on exactly those rows, so shared dev/seed data cannot mask
// or fake a result.
func TestBehaviorWithdrawalLifecycleLegs(t *testing.T) {
	p := behaviorPool(t)
	ctx := context.Background()
	var uid pgtype.UUID
	if err := p.QueryRow(ctx, `INSERT INTO users (username,password_hash,role,status) VALUES ($1,'x','vendor','active') RETURNING id`,
		"inv_w_"+strconv.FormatUint(randSeq(), 10)).Scan(&uid); err != nil {
		t.Fatalf("fixture insert failed: %v", err)
	}
	var vid pgtype.UUID
	if err := p.QueryRow(ctx, `INSERT INTO vendors (user_id,shop_name,approved) VALUES ($1,'inv shop',true) RETURNING id`, uid).Scan(&vid); err != nil {
		t.Fatalf("vendor fixture failed: %v", err)
	}
	const amt = int64(400000000000)
	var seedRef pgtype.UUID
	_ = p.QueryRow(ctx, `SELECT gen_random_uuid()`).Scan(&seedRef)
	// The vendor ledger account is created by the release/payout paths, not by
	// migrations; a fresh database has only escrow/platform_fee/refund.
	if _, err := p.Exec(ctx, `INSERT INTO accounts (name,kind) VALUES ($1,'liability') ON CONFLICT (name) DO NOTHING`, vendorAccountName(vid)); err != nil {
		t.Fatalf("vendor account fixture: %v", err)
	}
	if err := NewLedgerService(p).RecordLedgerTx(ctx, seedRef, "inv-seed:"+uuidString(vid), nil, "seed credit", []LedgerLeg{
		{AccountName: vendorAccountName(vid), AmountPiconero: amt, Direction: "credit"},
		{AccountName: "escrow", AmountPiconero: amt, Direction: "debit"},
	}); err != nil {
		t.Fatalf("seed ledger failed: %v", err)
	}
	store := NewPGCatalogStore(p)
	if err := store.CreateWithdrawalRequest(ctx, vid, amt/2, "inv-address"); err != nil {
		t.Fatalf("CreateWithdrawalRequest: %v", err)
	}
	var wid pgtype.UUID
	if err := p.QueryRow(ctx, `SELECT id FROM withdrawals WHERE vendor_id=$1 ORDER BY created_at DESC LIMIT 1`, vid).Scan(&wid); err != nil {
		t.Fatalf("withdrawal lookup: %v", err)
	}
	if err := store.ReviewWithdrawal(ctx, wid, uid, "paid"); err != nil {
		t.Fatalf("ReviewWithdrawal: %v", err)
	}
	var txref pgtype.UUID
	_ = p.QueryRow(ctx, `SELECT gen_random_uuid()`).Scan(&txref)
	if err := NewLedgerService(p).RecordLedgerTx(ctx, txref, "withdraw:"+uuidString(wid), nil, "inv payout", []LedgerLeg{
		{AccountName: vendorAccountName(vid), AmountPiconero: amt / 2, Direction: "debit"},
		{AccountName: "escrow", AmountPiconero: amt / 2, Direction: "credit"},
	}); err != nil {
		t.Fatalf("payout ledger: %v", err)
	}
	if n := countQuery(t, p, `SELECT COUNT(*) FROM ledger_entries WHERE idempotency_key LIKE 'withdraw:'||$1::text||'%'`, wid); n != 2 {
		t.Fatalf("invariant violated: paid withdrawal has %d legs, want 2", n)
	}
	if n := countQuery(t, p, `
		SELECT COALESCE(SUM(CASE WHEN direction='credit' THEN amount_piconero ELSE -amount_piconero END),0)
		FROM ledger_entries WHERE idempotency_key LIKE 'withdraw:'||$1::text||'%'`, wid); n != 0 {
		t.Fatalf("invariant violated: payout legs net %d", n)
	}
}

func TestBehaviorRefundWritesProof(t *testing.T) {
	p := behaviorPool(t)
	ctx := context.Background()
	var uid, vid, oid pgtype.UUID
	if err := p.QueryRow(ctx, `INSERT INTO users (username,password_hash,role,status) VALUES ($1,'x','customer','active') RETURNING id`,
		"inv_r_"+strconv.FormatUint(randSeq(), 10)).Scan(&uid); err != nil {
		t.Fatalf("fixture insert failed: %v", err)
	}
	_, vidStr := u62Party(t, p)
	vid = parseUUIDText(vidStr)
	if err := p.QueryRow(ctx, `
		INSERT INTO orders (checkout_ref,customer_id,vendor_id,status,total_usd_cents,xmr_amount_piconero,refund_address)
		VALUES (gen_random_uuid(),$1,$2,'in_escrow',100,1000000000000,'inv-refund-address') RETURNING id`, uid, vid).Scan(&oid); err != nil {
		t.Fatalf("order fixture failed: %v", err)
	}
	t.Cleanup(func() {
		_, _ = p.Exec(context.Background(), `DELETE FROM ledger_entries WHERE order_id=$1`, oid)
		_, _ = p.Exec(context.Background(), `DELETE FROM messages WHERE thread_id IN (SELECT id FROM threads WHERE order_ref=$1)`, oid)
		_, _ = p.Exec(context.Background(), `DELETE FROM threads WHERE order_ref=$1`, oid)
		_, _ = p.Exec(context.Background(), `DELETE FROM orders WHERE id=$1`, oid)
	})
	if err := refundOrder(ctx, p, &MockProvider{}, oid); err != nil {
		t.Fatalf("refundOrder: %v", err)
	}
	var proof string
	if err := p.QueryRow(ctx, `SELECT COALESCE(refund_tx,'') FROM orders WHERE id=$1`, oid).Scan(&proof); err != nil {
		t.Fatalf("proof lookup: %v", err)
	}
	if proof == "" {
		t.Fatalf("invariant violated: refund completed without refund_tx proof")
	}
}
