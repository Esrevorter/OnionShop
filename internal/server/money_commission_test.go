package server

import (
	"testing"

	"context"

	"github.com/jackc/pgx/v5/pgxpool"
)

// legSum returns the signed ledger total for one order: credits positive, debits
// negative. It must be zero for any balanced movement.
func legSum(t *testing.T, ctx context.Context, pool *pgxpool.Pool, oid string) int64 {
	t.Helper()
	var n int64
	if err := pool.QueryRow(ctx, `
		SELECT COALESCE(SUM(CASE WHEN direction='credit' THEN amount_piconero ELSE -amount_piconero END),0)
		FROM ledger_entries WHERE order_id=$1::uuid`, oid).Scan(&n); err != nil {
		t.Fatalf("legSum: %v", err)
	}
	return n
}

func legCount(t *testing.T, ctx context.Context, pool *pgxpool.Pool, prefix, oid string) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(ctx,
		`SELECT count(*) FROM ledger_entries WHERE idempotency_key LIKE $1||$2`,
		prefix, oid).Scan(&n); err != nil {
		t.Fatalf("legCount: %v", err)
	}
	return n
}

// The commission path had never touched the database: the existing idempotency
// test uses an order with bps=0, so the three-leg branch was unexercised.
func TestMoneyReleaseWithCommission(t *testing.T) {
	pool, ctx := moneyPool(t)
	oid, vid, pico := cloneOrder(t, ctx, pool, "shipped")
	if _, err := pool.Exec(ctx, `UPDATE orders SET platform_fee_bps=100 WHERE id=$1`, oid); err != nil {
		t.Fatalf("lock bps: %v", err)
	}
	vendor := vendorAccountName(vid)
	v0 := balance(ctx, pool, vendor)
	f0 := balance(ctx, pool, "platform_fee")
	e0 := balance(ctx, pool, "escrow")
	fee := platformFee(pico, 100)
	if fee <= 0 || fee >= pico {
		t.Fatalf("nonsense fee %d for pico %d", fee, pico)
	}

	for i := 0; i < 2; i++ {
		if err := PostEscrowRelease(ctx, pool, vid, oid, pico); err != nil {
			t.Fatalf("release %d: %v", i, err)
		}
	}

	if got := balance(ctx, pool, vendor) - v0; got != pico-fee {
		t.Fatalf("vendor delta = %d, want net %d", got, pico-fee)
	}
	if got := balance(ctx, pool, "platform_fee") - f0; got != fee {
		t.Fatalf("platform_fee delta = %d, want %d", got, fee)
	}
	if got := balance(ctx, pool, "escrow") - e0; got != -pico {
		t.Fatalf("escrow delta = %d, want %d", got, -pico)
	}
	id := uuidString(oid)
	for _, p := range []string{"release:", "vendor-credit:", "platform-fee:"} {
		if n := legCount(t, ctx, pool, p, id); n != 1 {
			t.Fatalf("%s legs = %d, want 1 (idempotency broken)", p, n)
		}
	}
	if s := legSum(t, ctx, pool, id); s != 0 {
		t.Fatalf("order legs do not balance: %d", s)
	}
}

// A zero commission must keep the original two-leg shape — no phantom fee leg.
func TestMoneyReleaseWithoutCommission(t *testing.T) {
	pool, ctx := moneyPool(t)
	oid, vid, pico := cloneOrder(t, ctx, pool, "shipped")
	if _, err := pool.Exec(ctx, `UPDATE orders SET platform_fee_bps=0 WHERE id=$1`, oid); err != nil {
		t.Fatalf("zero bps: %v", err)
	}
	vendor := vendorAccountName(vid)
	v0 := balance(ctx, pool, vendor)
	f0 := balance(ctx, pool, "platform_fee")
	if err := PostEscrowRelease(ctx, pool, vid, oid, pico); err != nil {
		t.Fatalf("release: %v", err)
	}
	if got := balance(ctx, pool, vendor) - v0; got != pico {
		t.Fatalf("vendor delta = %d, want full %d", got, pico)
	}
	if got := balance(ctx, pool, "platform_fee") - f0; got != 0 {
		t.Fatalf("platform_fee moved %d on a zero-fee order", got)
	}
	id := uuidString(oid)
	if n := legCount(t, ctx, pool, "platform-fee:", id); n != 0 {
		t.Fatalf("phantom fee legs = %d", n)
	}
	if s := legSum(t, ctx, pool, id); s != 0 {
		t.Fatalf("order legs do not balance: %d", s)
	}
}
