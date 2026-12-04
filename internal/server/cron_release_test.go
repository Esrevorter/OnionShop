package server

import (
	"testing"
	"time"
)

// The hourly cron auto-releases shipped orders past their window. Assert the vendor is
// credited EXACTLY the order's locked amount, one leg, and balanced per-order legs.
func TestMoneyCronAutoReleasePostsLegs(t *testing.T) {
	pool, ctx := moneyPool(t)
	oid, vid, pico := cloneOrder(t, ctx, pool, "shipped")
	if _, err := pool.Exec(ctx, `UPDATE orders SET auto_release_at=$2 WHERE id=$1`,
		oid, time.Now().UTC().Add(-time.Hour)); err != nil {
		t.Fatalf("backdate window: %v", err)
	}
	acct := vendorAccountName(vid)
	v0 := balance(ctx, pool, acct)
	if err := RunOrderCron(ctx, pool); err != nil {
		t.Fatalf("cron: %v", err)
	}
	var st string
	if err := pool.QueryRow(ctx, `SELECT status FROM orders WHERE id=$1`, oid).Scan(&st); err != nil {
		t.Fatalf("read order: %v", err)
	}
	if st != "released" {
		t.Fatalf("order status = %q, want released", st)
	}
	id := uuidString(oid)
	var n int
	_ = pool.QueryRow(ctx, `SELECT count(*) FROM ledger_entries WHERE idempotency_key LIKE '%vendor-credit:'||$1::text`, id).Scan(&n)
	if n != 1 {
		t.Fatalf("vendor-credit legs = %d, want 1", n)
	}
	if got := balance(ctx, pool, acct) - v0; got != pico {
		t.Fatalf("vendor delta = %d, want exactly %d", got, pico)
	}
	var s int64
	_ = pool.QueryRow(ctx, `SELECT COALESCE(SUM(CASE WHEN direction='credit' THEN amount_piconero ELSE -amount_piconero END),0) FROM ledger_entries WHERE order_id=$1`, oid).Scan(&s)
	if s != 0 {
		t.Fatalf("order legs do not balance: %d", s)
	}
}
