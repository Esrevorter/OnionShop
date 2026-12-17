package server

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// U-218: the admin dispute path must delegate to the ONE refund money path, never
// post a bare set-aside (which accrues a liability without sending coins).
func TestU218AdminDisputeRefundDelegatesToRefundOrder(t *testing.T) {
	b, err := os.ReadFile("admin_dispute_handlers.go")
	if err != nil {
		t.Fatalf("U-218: read: %v", err)
	}
	m := regexp.MustCompile(`(?s)func \(a \*App\) adminDisputeResolve\(.*?\n\}`).FindString(string(b))
	if m == "" {
		t.Fatal("U-218: adminDisputeResolve not found")
	}
	if !strings.Contains(m, "refundOrder(") {
		t.Fatal("U-218: adminDisputeResolve does not call refundOrder - a paid dispute would be marked refunded with no coins sent")
	}
	if strings.Contains(m, "PostEscrowRefund(") {
		t.Fatal("U-218: adminDisputeResolve posts a bare set-aside again - liability without a broadcast")
	}
	if strings.Index(m, "refundOrder(") > strings.Index(m, "pool.Begin(") {
		t.Fatal("U-218: refundOrder runs after pool.Begin - it UPDATEs the same order row and would deadlock")
	}
}

// U-218: behavioural proof of the sequence the admin path now relies on.
func TestU218RefundOrderBroadcastsAndPostsBothLegFamilies(t *testing.T) {
	pool, ctx := moneyPool(t)
	buyer, vendor := u62Party(t, pool)
	cols := []string{"status", "paid_at", "xmr_amount_piconero", "refund_address"}
	vals := []string{"'disputed'", "now()", "1000", "'4TESTREFUND'"}
	rq, err := pool.Query(ctx, `
		SELECT column_name, data_type FROM information_schema.columns
		WHERE table_name='orders' AND is_nullable='NO' AND column_default IS NULL
		ORDER BY ordinal_position`)
	if err != nil {
		t.Fatalf("U-218: introspect: %v", err)
	}
	for rq.Next() {
		var c, ty string
		if rq.Scan(&c, &ty) != nil {
			continue
		}
		switch c {
		case "status", "paid_at", "xmr_amount_piconero", "refund_address", "refund_tx":
			continue
		case "customer_id":
			cols = append(cols, c)
			vals = append(vals, "$1::uuid")
		case "vendor_id":
			cols = append(cols, c)
			vals = append(vals, "$2::uuid")
		default:
			e := "'fixture'"
			switch {
			case strings.Contains(ty, "uuid"):
				e = "gen_random_uuid()"
			case strings.Contains(ty, "timestamp"):
				e = "now()"
			case strings.Contains(ty, "int"):
				e = "1"
			case strings.Contains(ty, "bool"):
				e = "false"
			case strings.Contains(ty, "json"):
				e = "'{}'::jsonb"
			}
			cols = append(cols, c)
			vals = append(vals, e)
		}
	}
	rq.Close()
	var oid string
	q := "INSERT INTO orders (" + strings.Join(cols, ",") + ") VALUES (" + strings.Join(vals, ",") + ") RETURNING id::text"
	if err := pool.QueryRow(ctx, q, buyer, vendor).Scan(&oid); err != nil {
		t.Fatalf("U-218: fixture (%s): %v", q, err)
	}
	id := parseUUIDMust(t, oid)
	t.Cleanup(func() { _, _ = pool.Exec(ctx, `DELETE FROM orders WHERE id=$1`, id) })

	if err := refundOrder(ctx, pool, NewMoneroProvider(), id); err != nil {
		t.Fatalf("U-218: refundOrder: %v", err)
	}
	var txh string
	if err := pool.QueryRow(ctx, `SELECT COALESCE(refund_tx,'') FROM orders WHERE id=$1`, id).Scan(&txh); err != nil {
		t.Fatalf("U-218: readback: %v", err)
	}
	if txh == "" {
		t.Fatal("U-218: no refund_tx recorded - the buyer would be told refunded with nothing sent")
	}
	for _, k := range []string{"refund:" + oid, "refund-paid:" + oid + ":debit:refund", "refund-paid:" + oid + ":credit:escrow"} {
		var n int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM ledger_entries WHERE idempotency_key=$1`, k).Scan(&n); err != nil {
			t.Fatalf("U-218: legs %s: %v", k, err)
		}
		if n != 1 {
			t.Fatalf("U-218: leg %s count=%d, want 1 - set-aside and discharge must BOTH exist", k, n)
		}
	}
	if err := refundOrder(ctx, pool, NewMoneroProvider(), id); err != nil {
		t.Fatalf("U-218: second refundOrder: %v", err)
	}
	var n int
	_ = pool.QueryRow(ctx, `SELECT count(*) FROM ledger_entries WHERE idempotency_key=$1`, "refund:"+oid).Scan(&n)
	if n != 1 {
		t.Fatalf("U-218: re-entry produced %d set-aside legs, want 1", n)
	}
}
