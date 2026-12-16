package server

import (
	"fmt"
	"testing"
	"time"
)

// U-184: a mutation disabling the N-04 availability re-check went UNDETECTED by the
// whole existing suite. This closes that hole behaviourally: with the claim already
// taken (status='paid'), an amount the vendor can no longer cover must refuse the
// send, REVERT the claim, and post no legs.
func TestU184PayoutRefusesWhenAvailabilityShrank(t *testing.T) {
	pool, ctx := moneyPool(t)
	_, vidStr := u62Party(t, pool)
	vendorID := parseUUIDMust(t, vidStr)
	ws := NewPGCatalogStore(pool)
	acct := vendorAccountName(vendorID)
	if _, err := pool.Exec(ctx, `INSERT INTO accounts (name,kind) VALUES ($1,'liability') ON CONFLICT (name) DO NOTHING`, acct); err != nil {
		t.Fatalf("U-184: account: %v", err)
	}
	sfx := fmt.Sprintf("%d", time.Now().UnixNano())
	var txref string
	_ = pool.QueryRow(ctx, `SELECT gen_random_uuid()::text`).Scan(&txref)
	if err := NewLedgerService(pool).RecordLedgerTx(ctx, parseUUIDMust(t, txref), "u184fund"+sfx, nil, "u184 fixture credit", []LedgerLeg{
		{AccountName: acct, AmountPiconero: 1000, Direction: "credit"},
		{AccountName: "escrow", AmountPiconero: 1000, Direction: "debit"},
	}); err != nil {
		t.Fatalf("U-184: fund: %v", err)
	}
	avail := VendorBalancePiconero(ctx, pool, vendorID)
	if avail < 1000 {
		t.Fatalf("U-184: fixture balance = %d, expected at least 1000", avail)
	}
	amount := avail + 5000 // strictly more than the vendor can cover
	var wid string
	if err := pool.QueryRow(ctx, `
		INSERT INTO withdrawals (vendor_id, amount_piconero, xmr_address, status, reviewed_at)
		VALUES ($1, $2, '4TEST', 'paid', now()) RETURNING id::text`, vendorID, amount).Scan(&wid); err != nil {
		t.Fatalf("U-184: seed claimed withdrawal: %v", err)
	}
	id := parseUUIDMust(t, wid)
	t.Cleanup(func() { _, _ = pool.Exec(ctx, `DELETE FROM withdrawals WHERE id=$1`, id) })

	if got := executePayout(pool, ws, id); got != payoutUnavailable {
		t.Fatalf("U-184: outcome = %v, want payoutUnavailable - the availability re-check did not refuse", got)
	}
	var status string
	var txNull, reviewerNull bool
	if err := pool.QueryRow(ctx, `SELECT status, tx_hash IS NULL, reviewed_by IS NULL FROM withdrawals WHERE id=$1`, id).Scan(&status, &txNull, &reviewerNull); err != nil {
		t.Fatalf("U-184: read back: %v", err)
	}
	if status != "approved" {
		t.Fatalf("U-184: status = %q, want 'approved' - the claim must be released for retry", status)
	}
	if !txNull {
		t.Fatal("U-184: a tx_hash was recorded although nothing may be sent")
	}
	if !reviewerNull {
		t.Fatal("U-184: reviewed_by must be cleared when the claim is reverted")
	}
	var legs int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM ledger_entries WHERE idempotency_key LIKE 'withdraw:'||$1||'%'`, wid).Scan(&legs); err != nil {
		t.Fatalf("U-184: legs: %v", err)
	}
	if legs != 0 {
		t.Fatalf("U-184: %d ledger legs posted for a refused payout", legs)
	}
}
