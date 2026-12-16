package server

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
)

func u190seed(t *testing.T, attempted bool) (string, string) {
	t.Helper()
	pool, ctx := moneyPool(t)
	_, vidStr := u62Party(t, pool)
	vendorID := parseUUIDMust(t, vidStr)
	acct := vendorAccountName(vendorID)
	if _, err := pool.Exec(ctx, `INSERT INTO accounts (name,kind) VALUES ($1,'liability') ON CONFLICT (name) DO NOTHING`, acct); err != nil {
		t.Fatalf("U-190: account: %v", err)
	}
	sfx := fmt.Sprintf("%d", time.Now().UnixNano())
	var txref string
	_ = pool.QueryRow(ctx, `SELECT gen_random_uuid()::text`).Scan(&txref)
	if err := NewLedgerService(pool).RecordLedgerTx(ctx, parseUUIDMust(t, txref), "u190fund"+sfx, nil, "u190 fixture", []LedgerLeg{
		{AccountName: acct, AmountPiconero: 100000, Direction: "credit"},
		{AccountName: "escrow", AmountPiconero: 100000, Direction: "debit"},
	}); err != nil {
		t.Fatalf("U-190: fund: %v", err)
	}
	// Pre-ACKed: under mock GetBalance returns 0 and velocity fails closed, so an
	// unacked fixture would never pay and the test would prove nothing.
	q := `INSERT INTO withdrawals (vendor_id, amount_piconero, xmr_address, status, velocity_acked_at)
	      VALUES ($1, 1000, '4TEST', 'approved', now()) RETURNING id::text`
	if attempted {
		q = `INSERT INTO withdrawals (vendor_id, amount_piconero, xmr_address, status, velocity_acked_at, payout_attempted_at)
		     VALUES ($1, 1000, '4TEST', 'approved', now(), now()) RETURNING id::text`
	}
	var wid string
	if err := pool.QueryRow(ctx, q, vendorID).Scan(&wid); err != nil {
		t.Fatalf("U-190: seed: %v", err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(ctx, `DELETE FROM withdrawals WHERE id=$1`, parseUUIDMust(t, wid)) })
	return wid, sfx
}

func TestU190DrainRetriesAttemptedPayout(t *testing.T) {
	wid, _ := u190seed(t, true)
	pool, ctx := moneyPool(t)
	id := parseUUIDMust(t, wid)
	if err := RunPayoutDrain(ctx, pool); err != nil {
		t.Fatalf("U-190: drain: %v", err)
	}
	var status string
	var txSet, reviewerNull bool
	if err := pool.QueryRow(ctx, `SELECT status, tx_hash IS NOT NULL, reviewed_by IS NULL FROM withdrawals WHERE id=$1`, id).Scan(&status, &txSet, &reviewerNull); err != nil {
		t.Fatalf("U-190: read back: %v", err)
	}
	if status != "paid" {
		t.Fatalf("U-190: status = %q, want paid - the drain did not retry an attempted payout", status)
	}
	if !txSet {
		t.Fatal("U-190: no tx_hash recorded")
	}
	if !reviewerNull {
		t.Fatal("U-190: an automated payout must have a NULL reviewer, not a fabricated actor")
	}
	var legs int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM ledger_entries WHERE idempotency_key LIKE 'withdraw:'||$1||'%'`, wid).Scan(&legs); err != nil {
		t.Fatalf("U-190: legs: %v", err)
	}
	if legs != 2 {
		t.Fatalf("U-190: %d legs, want 2 - a retry must post the same balanced pair", legs)
	}
	// A second pass must not double-pay: the claim rejects terminal states.
	if err := RunPayoutDrain(ctx, pool); err != nil {
		t.Fatalf("U-190: second drain: %v", err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM ledger_entries WHERE idempotency_key LIKE 'withdraw:'||$1||'%'`, wid).Scan(&legs); err != nil {
		t.Fatalf("U-190: legs2: %v", err)
	}
	if legs != 2 {
		t.Fatalf("U-190: %d legs after a second pass, want 2 - the drain double-paid", legs)
	}
}

func TestU190DrainLeavesUnattemptedApprovalAlone(t *testing.T) {
	wid, _ := u190seed(t, false)
	pool, ctx := moneyPool(t)
	id := parseUUIDMust(t, wid)
	if err := RunPayoutDrain(ctx, pool); err != nil {
		t.Fatalf("U-190: drain: %v", err)
	}
	var status string
	if err := pool.QueryRow(ctx, `SELECT status FROM withdrawals WHERE id=$1`, id).Scan(&status); err != nil {
		t.Fatalf("U-190: read back: %v", err)
	}
	if status != "approved" {
		t.Fatalf("U-190: status = %q - the drain paid an approval the admin never attempted", status)
	}
	var legs int
	_ = pool.QueryRow(ctx, `SELECT count(*) FROM ledger_entries WHERE idempotency_key LIKE 'withdraw:'||$1||'%'`, wid).Scan(&legs)
	if legs != 0 {
		t.Fatalf("U-190: %d legs posted for an unattempted approval", legs)
	}
	// An explicit attempt must stamp the row, which is what makes it retryable later.
	ws := NewPGCatalogStore(pool)
	if err := ws.ReviewWithdrawal(ctx, id, pgtype.UUID{}, "paid"); err != nil {
		t.Fatalf("U-190: claim: %v", err)
	}
	_ = executePayout(pool, ws, id)
	var stamped bool
	if err := pool.QueryRow(ctx, `SELECT payout_attempted_at IS NOT NULL FROM withdrawals WHERE id=$1`, id).Scan(&stamped); err != nil {
		t.Fatalf("U-190: stamp read: %v", err)
	}
	if !stamped {
		t.Fatal("U-190: executePayout did not stamp the attempt - a refused payout would never be retried")
	}
}

func TestU190DrainIsRegistered(t *testing.T) {
	b, err := os.ReadFile("auth_handlers.go")
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if !strings.Contains(string(b), "go StartPayoutDrain(ctx, pool)") {
		t.Fatal("U-190: the drain is not registered in StartBackgroundWorkers - dead code")
	}
}
