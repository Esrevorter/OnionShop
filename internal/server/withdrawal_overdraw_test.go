package server

import "testing"

// The reservation SUM used status 'pending' while rows are 'requested', so it always
// returned zero and a vendor could request their whole balance repeatedly.
//
// This test MUST be repeatable: an earlier version left its 'requested' row in the
// disposable clone, so the next run saw a reservation and refused the FIRST request.
// It now clears its own marker rows first and asserts no reservation remains.
func TestMoneyWithdrawalOverdrawOrdering(t *testing.T) {
	pool, ctx := moneyPool(t)
	oid, vid, pico := cloneOrder(t, ctx, pool, "shipped")
	if _, err := pool.Exec(ctx, `DELETE FROM withdrawals WHERE xmr_address LIKE '4TESTOVERDRAW%'`); err != nil {
		t.Fatalf("clear prior marker rows: %v", err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM withdrawals WHERE xmr_address LIKE '4TESTOVERDRAW%'`)
	})
	if err := PostEscrowRelease(ctx, pool, vid, oid, pico); err != nil {
		t.Fatalf("fund vendor: %v", err)
	}
	var reserved int64
	if err := pool.QueryRow(ctx, `SELECT COALESCE(SUM(amount_piconero),0) FROM withdrawals
		WHERE vendor_id=$1 AND status IN ('requested','approved')`, vid).Scan(&reserved); err != nil {
		t.Fatalf("read reservations: %v", err)
	}
	bal := VendorBalancePiconero(ctx, pool, vid)
	avail := bal - reserved
	if avail <= 0 {
		t.Fatalf("no available balance: bal=%d reserved=%d", bal, reserved)
	}
	store := NewPGCatalogStore(pool)
	if err := store.CreateWithdrawalRequest(ctx, vid, avail, "4TESTOVERDRAW1"); err != nil {
		t.Fatalf("first full-available request refused: %v", err)
	}
	if err := store.CreateWithdrawalRequest(ctx, vid, 1, "4TESTOVERDRAW2"); err == nil {
		t.Fatal("SECOND request accepted after the balance was fully reserved")
	}
	var n int
	_ = pool.QueryRow(ctx, `SELECT count(*) FROM withdrawals WHERE vendor_id=$1 AND xmr_address LIKE '4TESTOVERDRAW%'`, vid).Scan(&n)
	if n != 1 {
		t.Fatalf("persisted %d marker requests, want 1", n)
	}
}
