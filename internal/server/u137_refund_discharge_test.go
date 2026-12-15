package server

import (
	"os"
	"strings"
	"testing"
)

// U-137: the discharge must settle the liability without touching the F-31 re-send
// guard leg, and must be idempotent against the U-133 backfill keys.
func TestU137RefundDischargeSettlesAndIsIdempotent(t *testing.T) {
	pool, ctx := moneyPool(t)
	oid, _, _ := cloneOrder(t, ctx, pool, "in_escrow")
	const pico int64 = 123456789
	var before int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM ledger_entries`).Scan(&before); err != nil {
		t.Fatalf("U-137: count: %v", err)
	}
	if err := PostEscrowRefund(ctx, pool, oid, pico); err != nil {
		t.Fatalf("U-137: set aside: %v", err)
	}
	if err := PostRefundDischarge(ctx, pool, oid, pico); err != nil {
		t.Fatalf("U-137: discharge: %v", err)
	}
	var guard int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM ledger_entries WHERE idempotency_key='refund:'||cast($1 as text)`, oid).Scan(&guard); err != nil {
		t.Fatalf("U-137: guard: %v", err)
	}
	if guard != 1 {
		t.Fatalf("U-137: F-31 re-send guard legs = %d, want 1", guard)
	}
	for _, acct := range []string{"refund", "escrow"} {
		var net int64
		if err := pool.QueryRow(ctx, `
			SELECT COALESCE(SUM(l.amount_piconero) FILTER (WHERE l.direction='credit'),0)
			     - COALESCE(SUM(l.amount_piconero) FILTER (WHERE l.direction='debit'),0)
			FROM ledger_entries l JOIN accounts a ON a.id=l.account_id
			WHERE a.name=$1 AND l.order_id=$2`, acct, oid).Scan(&net); err != nil {
			t.Fatalf("U-137: net %s: %v", acct, err)
		}
		if net != 0 {
			t.Fatalf("U-137: %s net = %d, want 0 (accrued then settled)", acct, net)
		}
	}
	var paid int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM ledger_entries WHERE order_id=$1 AND memo='refund paid to buyer'`, oid).Scan(&paid); err != nil {
		t.Fatalf("U-137: discharge legs: %v", err)
	}
	if paid != 2 {
		t.Fatalf("U-137: discharge legs = %d, want 2", paid)
	}
	if err := PostRefundDischarge(ctx, pool, oid, pico); err != nil {
		t.Fatalf("U-137: replay: %v", err)
	}
	var after int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM ledger_entries`).Scan(&after); err != nil {
		t.Fatalf("U-137: recount: %v", err)
	}
	if after != before+4 {
		t.Fatalf("U-137: replay changed the ledger: before=%d after=%d", before, after)
	}
}

// The dispute path must NOT discharge: adminDisputeResolve posts the set-aside with no
// broadcast at all, so discharging there would mark unsent money as paid.
func TestU137DischargeOnlyAtPostBroadcastSites(t *testing.T) {
	for _, f := range []string{"order_notifications.go", "admin_refund_reconcile.go"} {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatalf("U-137: read %s: %v", f, err)
		}
		if n := strings.Count(string(b), "PostRefundDischarge("); n < 1 {
			t.Fatalf("U-137: %s has no discharge call", f)
		}
	}
	b, err := os.ReadFile("admin_dispute_handlers.go")
	if err != nil {
		t.Fatalf("U-137: read dispute handlers: %v", err)
	}
	s := string(b)
	if strings.Contains(s, "PostRefundDischarge(") {
		t.Fatal("U-137: the dispute path must NOT discharge — it never broadcasts")
	}
	if strings.Contains(s, "SendTransaction") {
		t.Fatal("U-137: dispute path now broadcasts; re-review before relying on this pin")
	}
}
