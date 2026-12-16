package server

import (
	"os"
	"path/filepath"
	"regexp"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
)

// The payout passed &wr.VendorID into RecordLedgerTx's order-id parameter, so the
// insert violated ledger_entries_order_id_fkey and funds left the wallet with NO
// ledger legs ("RECONCILE MANUALLY"). Withdrawals have no order; it must be nil.
func TestWithdrawalPayoutLedgerCallHasNoOrderID(t *testing.T) {
	wd, _ := os.Getwd()
	var src string
	for i := 0; i < 6; i++ {
		up := wd
		for j := 0; j < i; j++ {
			up = filepath.Dir(up)
		}
		p := filepath.Join(up, "internal", "server", "payout_execute.go")
		if b, err := os.ReadFile(p); err == nil {
			src = string(b)
			break
		}
	}
	if src == "" {
		t.Fatal("payout_execute.go not locatable — the pin must not silently disable")
	}
	m := regexp.MustCompile(`RecordLedgerTx\((\w+), txref, "withdraw:"\+uuidString\(wid\), ([^,]+),`).FindStringSubmatch(src)
	if m == nil {
		t.Fatal("withdrawal payout ledger call not found")
	}
	if m[1] != "moneyCtx" {
		t.Fatalf("payout ledger runs on %s; it must use the detached moneyCtx", m[1])
	}
	if m[2] != "nil" {
		t.Fatalf("withdrawal payout passes %s as the order id; withdrawals have no order and the FK will reject it", m[2])
	}
}

// A withdrawal payout must post two balanced legs with no order reference.
func TestMoneyWithdrawalPayoutPostsBalancedLegs(t *testing.T) {
	pool, ctx := moneyPool(t)
	oid, vid, _ := cloneOrder(t, ctx, pool, "shipped")
	_ = oid
	var wid string
	if err := pool.QueryRow(ctx, `
		INSERT INTO withdrawals (vendor_id, amount_piconero, xmr_address, status)
		VALUES ($1, 12345, '4TEST', 'paid') RETURNING id::text`, vid).Scan(&wid); err != nil {
		t.Fatalf("seed withdrawal: %v", err)
	}
	var txref string
	_ = pool.QueryRow(ctx, `SELECT gen_random_uuid()::text`).Scan(&txref)
	acct := vendorAccountName(vid)
	v0 := balance(ctx, pool, acct)
	e0 := balance(ctx, pool, "escrow")
	key := "withdraw:" + wid
	if err := NewLedgerService(pool).RecordLedgerTx(ctx, parseUUIDMust(t, txref), key, nil, "vendor withdrawal paid", []LedgerLeg{
		{AccountName: acct, AmountPiconero: 12345, Direction: "debit"},
		{AccountName: "escrow", AmountPiconero: 12345, Direction: "credit"},
	}); err != nil {
		t.Fatalf("payout ledger post failed: %v", err)
	}
	if got := balance(ctx, pool, acct) - v0; got != -12345 {
		t.Fatalf("vendor delta = %d, want -12345", got)
	}
	if got := balance(ctx, pool, "escrow") - e0; got != 12345 {
		t.Fatalf("escrow delta = %d, want +12345", got)
	}
	var n int
	_ = pool.QueryRow(ctx, `SELECT count(*) FROM ledger_entries WHERE idempotency_key LIKE $1||'%'`, key).Scan(&n)
	if n == 0 {
		t.Fatal("payout posted no legs")
	}
}

func parseUUIDMust(t *testing.T, s string) (u pgtype.UUID) {
	t.Helper()
	v, ok := parseUUID(s)
	if !ok {
		t.Fatalf("bad uuid %q", s)
	}
	return v
}
