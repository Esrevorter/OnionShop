package server

import (
	"context"
	"os"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// U-211: withdrawals had a status-vocabulary pin; orders did not. A code literal
// outside the CHECK would fail at runtime on a real money path.
func TestU211OrderStatusVocabularyMatchesSchema(t *testing.T) {
	pool, ctx := moneyPool(t)
	var def string
	if err := pool.QueryRow(ctx, `
		SELECT pg_get_constraintdef(oid) FROM pg_constraint
		WHERE conrelid='orders'::regclass AND contype='c'
		  AND pg_get_constraintdef(oid) LIKE '%status = ANY%'`).Scan(&def); err != nil {
		t.Fatalf("U-211: read orders status CHECK: %v", err)
	}
	allowed := map[string]bool{}
	for _, m := range regexp.MustCompile(`'([a-z_]+)'::text`).FindAllStringSubmatch(def, -1) {
		allowed[m[1]] = true
	}
	if len(allowed) == 0 {
		t.Fatalf("U-211: no statuses parsed from %q", def)
	}
	// Every status literal written by non-test code must be in the CHECK.
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("U-211: readdir: %v", err)
	}
	// Scope to ORDERS: other tables have their own status vocabularies.
	re := regexp.MustCompile(`UPDATE orders\s+SET status='([a-z_]+)'`)
	seen := map[string]bool{}
	for _, e := range entries {
		n := e.Name()
		if !strings.HasSuffix(n, ".go") || strings.HasSuffix(n, "_test.go") {
			continue
		}
		b, err := os.ReadFile(n)
		if err != nil {
			t.Fatalf("U-211: read %s: %v", n, err)
		}
		for _, m := range re.FindAllStringSubmatch(string(b), -1) {
			seen[m[1]] = true
		}
	}
	var bad []string
	for s := range seen {
		if !allowed[s] {
			bad = append(bad, s)
		}
	}
	sort.Strings(bad)
	if len(bad) > 0 {
		t.Fatalf("U-211: code writes order statuses absent from the CHECK: %v (allowed %v)", bad, def)
	}
	if !seen["refunded"] {
		t.Fatal("U-211: no code path writes 'refunded' — the pin would be vacuous")
	}
}

// U-211: the precise defect shape is a PAID order marked refunded with no refund
// transaction. paid_at IS NOT NULL is essential: unpaid orders legitimately carry
// the label with nothing to return (3 such rows exist on the dev stack).
const u211StrandedQuery = `SELECT count(*) FROM orders
	WHERE status='refunded' AND paid_at IS NOT NULL AND refund_tx IS NULL`

func TestU211RefundedPaidOrdersAlwaysHaveARefundTx(t *testing.T) {
	pool, ctx := moneyPool(t)
	buyer, vendor := u62Party(t, pool)

	// POSITIVE CONTROL: a fixture with the defect shape must be DETECTED, inside a
	// transaction we roll back so no residue is left on the money tables.
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatalf("U-211: begin: %v", err)
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	// Build the fixture from the schema so required columns are never guessed.
	// status/paid_at/refund_tx are set EXPLICITLY: status carries a column DEFAULT,
	// so a "column_default IS NULL" filter would silently omit it and the row would
	// get the default status instead of the defect shape.
	reqCols := []string{"status", "paid_at"}
	reqVals := []string{"'refunded'", "now()"}
	rq, err := pool.Query(ctx, `
		SELECT column_name, data_type FROM information_schema.columns
		WHERE table_name='orders' AND is_nullable='NO' AND column_default IS NULL
		ORDER BY ordinal_position`)
	if err != nil {
		t.Fatalf("U-211: introspect: %v", err)
	}
	for rq.Next() {
		var c, ty string
		if rq.Scan(&c, &ty) != nil {
			continue
		}
		switch c {
		case "status", "paid_at", "refund_tx":
			continue // handled explicitly; refund_tx stays NULL (the defect shape)
		case "customer_id":
			reqCols = append(reqCols, c)
			reqVals = append(reqVals, "$1::uuid")
		case "vendor_id":
			reqCols = append(reqCols, c)
			reqVals = append(reqVals, "$2::uuid")
		default:
			expr := "'fixture'"
			switch {
			case strings.Contains(ty, "uuid"):
				expr = "gen_random_uuid()"
			case strings.Contains(ty, "timestamp"):
				expr = "now()"
			case strings.Contains(ty, "int"):
				expr = "1"
			case strings.Contains(ty, "bool"):
				expr = "false"
			case strings.Contains(ty, "json"):
				expr = "'{}'::jsonb"
			}
			reqCols = append(reqCols, c)
			reqVals = append(reqVals, expr)
		}
	}
	rq.Close()
	var oid string
	q := "INSERT INTO orders (" + strings.Join(reqCols, ",") + ") VALUES (" + strings.Join(reqVals, ",") + ") RETURNING id::text"
	if err := tx.QueryRow(ctx, q, buyer, vendor).Scan(&oid); err != nil {
		t.Fatalf("U-211: fixture (%s): %v", q, err)
	}
	var gotStatus string
	var gotPaid bool
	if err := tx.QueryRow(ctx, `SELECT status, paid_at IS NOT NULL FROM orders WHERE id=$1::uuid`, oid).Scan(&gotStatus, &gotPaid); err != nil {
		t.Fatalf("U-211: fixture readback: %v", err)
	}
	if gotStatus != "refunded" || !gotPaid {
		t.Fatalf("U-211: fixture is status=%q paid=%v, want refunded/true - the control would be vacuous", gotStatus, gotPaid)
	}
	var detected int
	if err := tx.QueryRow(ctx, u211StrandedQuery+` AND id=$1::uuid`, oid).Scan(&detected); err != nil {
		t.Fatalf("U-211: control query: %v", err)
	}
	if detected != 1 {
		t.Fatal("U-211: the invariant query does NOT detect a paid refunded order with no refund_tx - it is vacuous")
	}
	_ = tx.Rollback(context.Background())

	var stranded int
	if err := pool.QueryRow(ctx, u211StrandedQuery).Scan(&stranded); err != nil {
		t.Fatalf("U-211: live query: %v", err)
	}
	if stranded != 0 {
		t.Fatalf("U-211: %d PAID order(s) say refunded with no refund_tx - buyers are owed coins that were never sent", stranded)
	}
}
