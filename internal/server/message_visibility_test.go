package server

import (
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
)

func TestSystemMessagesNotImpersonatingParty(t *testing.T) {
	pool, ctx := moneyPool(t)
	oid, _, _ := cloneOrder(t, ctx, pool, "shipped")
	var cust, vend pgtype.UUID
	if err := pool.QueryRow(ctx, `SELECT o.customer_id, v.user_id FROM orders o JOIN vendors v ON v.id=o.vendor_id WHERE o.id=$1`, oid).Scan(&cust, &vend); err != nil {
		t.Fatalf("parties: %v", err)
	}
	if err := notifyOrderEvent(ctx, pool, oid, "released", ""); err != nil {
		t.Fatalf("released: %v", err)
	}
	preview := func(viewer pgtype.UUID) string {
		var b string
		_ = pool.QueryRow(ctx, `SELECT COALESCE((SELECT m.body FROM messages m JOIN threads th ON th.id=m.thread_id WHERE th.order_ref=$1 AND (m.audience IS NULL OR m.audience=$2 OR m.sender_id=$2) ORDER BY m.created_at DESC LIMIT 1),'')`, oid, viewer).Scan(&b)
		return b
	}
	bp := preview(cust)
	vp := preview(vend)
	if !strings.Contains(bp, "smooth trade") {
		t.Fatalf("buyer preview wrong: %s", bp)
	}
	if strings.Contains(bp, "ready to withdraw") || strings.Contains(bp, "is yours after fees") {
		t.Fatalf("buyer preview leaks vendor copy: %s", bp)
	}
	if !strings.Contains(vp, "ready to withdraw") {
		t.Fatalf("vendor preview wrong: %s", vp)
	}
	var nulls int
	_ = pool.QueryRow(ctx, `SELECT count(*) FROM messages m JOIN threads th ON th.id=m.thread_id WHERE th.order_ref=$1 AND m.sender_id IS NULL`, oid).Scan(&nulls)
	if nulls < 2 {
		t.Fatalf("system messages must have NULL sender, got %d", nulls)
	}
}
