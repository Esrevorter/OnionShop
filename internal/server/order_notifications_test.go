package server

import (
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
)

func TestOrderMessagesAudiences(t *testing.T) {
	pool, ctx := moneyPool(t)
	oid, _, _ := cloneOrder(t, ctx, pool, "shipped")
	var cust, vend pgtype.UUID
	if err := pool.QueryRow(ctx, `SELECT o.customer_id, v.user_id FROM orders o JOIN vendors v ON v.id=o.vendor_id WHERE o.id=$1`, oid).Scan(&cust, &vend); err != nil {
		t.Fatalf("parties: %v", err)
	}
	count := func(aud pgtype.UUID) int {
		var n int
		_ = pool.QueryRow(ctx, `SELECT count(*) FROM messages m JOIN threads th ON th.id=m.thread_id WHERE th.order_ref=$1 AND m.audience=$2`, oid, aud).Scan(&n)
		return n
	}
	for _, ev := range []string{"paid", "shipped", "released"} {
		if err := notifyOrderEvent(ctx, pool, oid, ev, ""); err != nil {
			t.Fatalf("%s: %v", ev, err)
		}
	}
	if count(cust) < 3 {
		t.Fatalf("buyer received %d messages, want >=3", count(cust))
	}
	if count(vend) < 2 {
		t.Fatalf("vendor received %d messages, want >=2", count(vend))
	}
	if err := notifyOrderEvent(ctx, pool, oid, "overpaid", ""); err != nil {
		t.Fatalf("overpaid: %v", err)
	}
	if count(cust) < 4 || count(vend) < 3 {
		t.Fatalf("overpaid must reach BOTH parties separately: buyer=%d vendor=%d", count(cust), count(vend))
	}
	var body string
	_ = pool.QueryRow(ctx, `SELECT m.body FROM messages m JOIN threads th ON th.id=m.thread_id WHERE th.order_ref=$1 AND m.audience=$2 ORDER BY m.created_at DESC LIMIT 1`, oid, cust).Scan(&body)
	if !strings.Contains(body, uuidString(oid)[:8]) {
		t.Fatalf("buyer message lacks order ref: %s", body)
	}
	if strings.Contains(body, "do not ship") || strings.Contains(body, "Hold shipping") {
		t.Fatalf("vendor instruction leaked to buyer: %s", body)
	}
}
