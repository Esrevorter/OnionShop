package server

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

func TestU141BudgetExceeded(t *testing.T) {
	cases := []struct {
		name                  string
		spent, amount, budget int64
		want                  bool
	}{
		{"well under", 0, 1, 1000, false},
		{"exactly at budget is allowed", 400, 600, 1000, false},
		{"one over", 400, 601, 1000, true},
		{"refunds consumed the budget", 900, 200, 1000, true},
		{"zero amount at budget", 1000, 0, 1000, false},
	}
	for _, c := range cases {
		if got := budgetExceeded(c.spent, c.amount, c.budget); got != c.want {
			t.Fatalf("U-141: %s => %v, want %v", c.name, got, c.want)
		}
	}
}

// The window must measure RECENT outflow, and must count refunds and dust, not just
// payouts — that is what makes it a budget rather than a second payout cap.
func TestU141OutflowWindowCountsAllOutbound(t *testing.T) {
	pool, ctx := moneyPool(t)
	_, vid, _ := cloneOrder(t, ctx, pool, "shipped")
	acct := vendorAccountName(vid)
	if _, err := pool.Exec(ctx, `INSERT INTO accounts (name,kind) VALUES ($1,'liability') ON CONFLICT (name) DO NOTHING`, acct); err != nil {
		t.Fatalf("U-141: account: %v", err)
	}
	// Keys must be unique per run: fixed keys make this a one-shot test, because
	// RecordLedgerTx is ON CONFLICT DO NOTHING and a second run against the same
	// database would insert nothing and report a delta of 0.
	u141sfx := fmt.Sprintf("%d", time.Now().UnixNano())
	base, err := outflowSpent(ctx, pool, 1440)
	if err != nil {
		t.Fatalf("U-141: baseline: %v", err)
	}
	post := func(key, memo string, amt int64, age string) {
		var txref string
		_ = pool.QueryRow(ctx, `SELECT gen_random_uuid()::text`).Scan(&txref)
		if err := NewLedgerService(pool).RecordLedgerTx(ctx, parseUUIDMust(t, txref), key, nil, memo, []LedgerLeg{
			{AccountName: acct, AmountPiconero: amt, Direction: "debit"},
			{AccountName: "escrow", AmountPiconero: amt, Direction: "credit"},
		}); err != nil {
			t.Fatalf("U-141: post %s: %v", key, err)
		}
		if age != "" {
			if _, err := pool.Exec(ctx, `UPDATE ledger_entries SET created_at = now() - interval '`+age+`' WHERE idempotency_key LIKE $1||'%'`, key); err != nil {
				t.Skipf("U-141: ledger is append-only, cannot age rows: %v", err)
			}
		}
	}
	post("u141payout"+u141sfx, "vendor withdrawal paid", 1000, "")
	post("u141refund"+u141sfx, "refund paid to buyer", 2000, "")
	post("u141dust"+u141sfx, "overpay wallet outflow", 4000, "")
	got, err := outflowSpent(ctx, pool, 1440)
	if err != nil {
		t.Fatalf("U-141: sum: %v", err)
	}
	if d := got - base; d != 7000 {
		t.Fatalf("U-141: window delta = %d, want 7000 (payout 1000 + refund 2000 + dust 4000)", d)
	}
	// A one-minute window must exclude nothing posted just now, and a zero-length
	// window must exclude everything — proving the filter is actually applied.
	zero, err := outflowSpent(ctx, pool, 0)
	if err != nil {
		t.Fatalf("U-141: zero window: %v", err)
	}
	if zero != 0 {
		t.Fatalf("U-141: zero-minute window returned %d, want 0 (filter not applied)", zero)
	}
}

// budgetHold must write the hold and alert; the delegation from velocityHoldCheck must
// exist, or the budget is dead code.
func TestU141BudgetHoldWritesAndIsWired(t *testing.T) {
	pool, ctx := moneyPool(t)
	adminUID, vendorID := u62Party(t, pool)
	_ = adminUID
	var wid string
	if err := pool.QueryRow(ctx, `
		INSERT INTO withdrawals (vendor_id, amount_piconero, xmr_address, status)
		VALUES ($1, 5000, '4TEST', 'approved') RETURNING id::text`, vendorID).Scan(&wid); err != nil {
		t.Fatalf("U-141: seed: %v", err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(ctx, `DELETE FROM withdrawals WHERE id=$1`, parseUUIDMust(t, wid)) })
	if _, err := pool.Exec(ctx, `INSERT INTO site_settings (key,value,updated_at) VALUES ('withdraw_daily_budget_piconero','1',now())
		ON CONFLICT (key) DO UPDATE SET value='1', updated_at=now()`); err != nil {
		t.Fatalf("U-141: set budget: %v", err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `UPDATE site_settings SET value='10000000000000' WHERE key='withdraw_daily_budget_piconero'`)
	})
	app := routerWithoutRateLimitForTest(t, Config{Addr: "127.0.0.1:8089"}, Deps{Pool: pool, Sm: newTestSessions(t)})
	app.vendor = NewPGCatalogStore(pool)
	if !app.budgetHold(ctx, pool, parseUUIDMust(t, wid), 5000) {
		t.Fatal("U-141: a payout over the daily budget was NOT held")
	}
	var held bool
	if err := pool.QueryRow(ctx, `SELECT velocity_hold_at IS NOT NULL FROM withdrawals WHERE id=$1`, parseUUIDMust(t, wid)).Scan(&held); err != nil {
		t.Fatalf("U-141: read hold: %v", err)
	}
	if !held {
		t.Fatal("U-141: budgetHold returned true but never wrote velocity_hold_at")
	}
	b, err := os.ReadFile("withdraw_velocity.go")
	if err != nil {
		t.Fatalf("U-141: read source: %v", err)
	}
	if !strings.Contains(string(b), "return a.budgetHold(ctx, pool, wid, wr.AmountPiconero)") {
		t.Fatal("U-141: velocityHoldCheck does not delegate to budgetHold — the budget is dead code")
	}
}
