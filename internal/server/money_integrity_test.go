package server

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

// These tests assert the money invariants that a live chain cannot prove
// cheaply: exact ledger legs, replay idempotency, terminal-state refusal and
// balance guards. They need a disposable database (DATABASE_URL); on a host
// without one they skip, so the normal unit run stays green.
func moneyPool(t *testing.T) (*pgxpool.Pool, context.Context) {
	t.Helper()
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL not set; money suite runs against a disposable clone")
	}
	if !strings.Contains(dsn, "money_test") {
		t.Skip("refusing to run mutating money tests against a non-test database")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	t.Cleanup(cancel)
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("pool: %v", err)
	}
	t.Cleanup(pool.Close)
	return pool, ctx
}

func cols(ctx context.Context, pool *pgxpool.Pool, table string) []string {
	rows, err := pool.Query(ctx, `SELECT column_name FROM information_schema.columns
		WHERE table_name=$1 AND is_generated='NEVER' ORDER BY ordinal_position`, table)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var c string
		if rows.Scan(&c) == nil {
			out = append(out, c)
		}
	}
	return out
}

// cloneOrder copies a real order row (satisfying every NOT NULL) with a fresh id
// and the requested status, so fixtures never depend on guessed schema.
func cloneOrder(t *testing.T, ctx context.Context, pool *pgxpool.Pool, status string) (pgtype.UUID, pgtype.UUID, int64) {
	t.Helper()
	var src pgtype.UUID
	if err := pool.QueryRow(ctx, `SELECT id FROM orders ORDER BY created_at LIMIT 1`).Scan(&src); err != nil {
		// U-62: never decline to run for want of a rehearsal row. Build a source
		// order with its own parties, product and line item, so the clone and the
		// stock-restore proofs have real data on a migrations-only database.
		buyer, vend := u62Party(t, pool)
		var pid, srcText string
		if e := pool.QueryRow(ctx, `INSERT INTO products (vendor_id,title,description,price_usd_cents,stock,status)
			VALUES ($1::uuid,'u62 source product','fixture product',100,5,'active') RETURNING id::text`, vend).Scan(&pid); e != nil {
			t.Fatalf("cloneOrder: synthetic product: %v", e)
		}
		if e := pool.QueryRow(ctx, `INSERT INTO orders (checkout_ref,customer_id,vendor_id,status,total_usd_cents,xmr_amount_piconero)
			VALUES (gen_random_uuid(),$1::uuid,$2::uuid,'in_escrow',100,500000000000) RETURNING id::text`, buyer, vend).Scan(&srcText); e != nil {
			t.Fatalf("cloneOrder: synthetic source order: %v", e)
		}
		if _, e := pool.Exec(ctx, `INSERT INTO order_items (order_id,product_id,product_title,qty,unit_price_usd_cents)
			VALUES ($1::uuid,$2::uuid,'u62 source product',1,100)`, srcText, pid); e != nil {
			t.Fatalf("cloneOrder: synthetic line item: %v", e)
		}
		src = parseUUIDText(srcText)
		t.Cleanup(func() {
			_, _ = pool.Exec(ctx, `DELETE FROM order_items WHERE order_id=$1::uuid`, srcText)
			_, _ = pool.Exec(ctx, `DELETE FROM orders WHERE id=$1::uuid`, srcText)
			_, _ = pool.Exec(ctx, `DELETE FROM products WHERE id=$1::uuid`, pid)
		})
	}
	c := cols(ctx, pool, "orders")
	ov := map[string]string{"id": "gen_random_uuid()", "status": "'" + status + "'", "stock_restored": "false",
		"released_at": "NULL", "cancelled_at": "NULL", "refund_tx": "NULL", "created_at": "now()", "updated_at": "now()"}
	// Every UNIQUE column needs a fresh value, otherwise the clone collides with
	// its source (orders_xmr_payment_id_key, subaddress uniqueness, ...).
	ur, err := pool.Query(ctx, `SELECT a.attname, format_type(a.atttypid, a.atttypmod)
		FROM pg_index i JOIN pg_attribute a ON a.attrelid=i.indrelid AND a.attnum = ANY(i.indkey)
		WHERE i.indrelid='orders'::regclass AND i.indisunique AND array_length(i.indkey,1)=1`)
	if err == nil {
		for ur.Next() {
			var cn, ct string
			if ur.Scan(&cn, &ct) != nil {
				continue
			}
			if _, done := ov[cn]; done {
				continue
			}
			switch {
			case strings.Contains(ct, "uuid"):
				ov[cn] = "gen_random_uuid()"
			case strings.Contains(ct, "text"), strings.Contains(ct, "character"):
				ov[cn] = "gen_random_uuid()::text"
			default:
				ov[cn] = fmt.Sprintf(`(SELECT COALESCE(max("%s"),0)+1 FROM orders)`, cn)
			}
		}
		ur.Close()
	}
	sel := make([]string, 0, len(c))
	for _, name := range c {
		if e, ok := ov[name]; ok {
			sel = append(sel, e)
		} else {
			sel = append(sel, `"`+name+`"`)
		}
	}
	sql := fmt.Sprintf(`INSERT INTO orders (%s) SELECT %s FROM orders WHERE id=$1 RETURNING id, vendor_id, xmr_amount_piconero`,
		strings.Join(c, ","), strings.Join(sel, ","))
	var id, vid pgtype.UUID
	var pico int64
	if err := pool.QueryRow(ctx, sql, src).Scan(&id, &vid, &pico); err != nil {
		t.Fatalf("clone order: %v", err)
	}
	// Clone line items with a defaulted primary key (identity/serial safe).
	ic := cols(ctx, pool, "order_items")
	names, exprs := []string{}, []string{}
	for _, name := range ic {
		if name == "id" {
			continue
		}
		names = append(names, name)
		if name == "order_id" {
			exprs = append(exprs, fmt.Sprintf("'%s'::uuid", uuidString(id)))
		} else {
			exprs = append(exprs, `"`+name+`"`)
		}
	}
	if len(names) > 0 {
		if _, err := pool.Exec(ctx, fmt.Sprintf(`INSERT INTO order_items (%s) SELECT %s FROM order_items WHERE order_id=$1`,
			strings.Join(names, ","), strings.Join(exprs, ",")), src); err != nil {
			t.Fatalf("clone order items: %v", err)
		}
	}
	return id, vid, pico
}

func balance(ctx context.Context, pool *pgxpool.Pool, name string) int64 {
	var b int64
	_ = pool.QueryRow(ctx, `SELECT COALESCE(SUM(amount_piconero) FILTER (WHERE direction='credit'),0)
		- COALESCE(SUM(amount_piconero) FILTER (WHERE direction='debit'),0)
		FROM ledger_entries WHERE account_id=(SELECT id FROM accounts WHERE name=$1)`, name).Scan(&b)
	return b
}

func TestMoneyReleaseIsIdempotent(t *testing.T) {
	pool, ctx := moneyPool(t)
	oid, vid, pico := cloneOrder(t, ctx, pool, "shipped")
	acct := vendorAccountName(vid)
	before := balance(ctx, pool, acct)
	for i := 0; i < 2; i++ {
		if err := PostEscrowRelease(ctx, pool, vid, oid, pico); err != nil {
			t.Fatalf("release %d: %v", i, err)
		}
	}
	var n int
	_ = pool.QueryRow(ctx, `SELECT count(*) FROM ledger_entries WHERE idempotency_key LIKE '%vendor-credit:'||$1::text`, uuidString(oid)).Scan(&n)
	if n != 1 {
		t.Fatalf("vendor credit legs = %d, want 1", n)
	}
	if got := balance(ctx, pool, acct) - before; got != pico {
		t.Fatalf("vendor balance delta = %d, want %d", got, pico)
	}
}

func TestMoneyRefundIsIdempotent(t *testing.T) {
	pool, ctx := moneyPool(t)
	oid, _, pico := cloneOrder(t, ctx, pool, "in_escrow")
	for i := 0; i < 2; i++ {
		if err := PostEscrowRefund(ctx, pool, oid, pico); err != nil {
			t.Fatalf("refund %d: %v", i, err)
		}
	}
	var n int
	_ = pool.QueryRow(ctx, `SELECT count(*) FROM ledger_entries WHERE order_id=$1`, oid).Scan(&n)
	if n != 2 {
		t.Fatalf("refund legs = %d, want exactly 2 (one debit, one credit)", n)
	}
}

func TestMoneyWithdrawalLegsReplaySafe(t *testing.T) {
	pool, ctx := moneyPool(t)
	_, vid, _ := cloneOrder(t, ctx, pool, "released")
	acct := vendorAccountName(vid)
	if err := PostEscrowRelease(ctx, pool, vid, mustOrder(ctx, pool, vid), 500000000000); err != nil {
		t.Fatalf("seed credit: %v", err)
	}
	before := balance(ctx, pool, acct)
	var txref pgtype.UUID
	_ = pool.QueryRow(ctx, `SELECT gen_random_uuid()`).Scan(&txref)
	key := "withdraw:test-" + uuidString(txref)
	legs := []LedgerLeg{
		{AccountName: acct, AmountPiconero: 1000, Direction: "debit"},
		{AccountName: "escrow", AmountPiconero: 1000, Direction: "credit"},
	}
	svc := NewLedgerService(pool)
	for i := 0; i < 2; i++ {
		if err := svc.RecordLedgerTx(ctx, txref, key, nil, "test payout", legs); err != nil {
			t.Fatalf("payout ledger %d: %v", i, err)
		}
	}
	var n int
	_ = pool.QueryRow(ctx, `SELECT count(*) FROM ledger_entries WHERE idempotency_key LIKE $1`, key+"%").Scan(&n)
	if n != 2 {
		t.Fatalf("payout legs = %d, want 2 after replay", n)
	}
	if got := before - balance(ctx, pool, acct); got != 1000 {
		t.Fatalf("vendor debit = %d, want 1000", got)
	}
}

func mustOrder(ctx context.Context, pool *pgxpool.Pool, vid pgtype.UUID) pgtype.UUID {
	var id pgtype.UUID
	_ = pool.QueryRow(ctx, `SELECT id FROM orders WHERE vendor_id=$1 LIMIT 1`, vid).Scan(&id)
	return id
}

func TestMoneyUnbalancedAndAppendOnly(t *testing.T) {
	pool, ctx := moneyPool(t)
	var txref pgtype.UUID
	_ = pool.QueryRow(ctx, `SELECT gen_random_uuid()`).Scan(&txref)
	err := NewLedgerService(pool).RecordLedgerTx(ctx, txref, "unbalanced:"+uuidString(txref), nil, "bad", []LedgerLeg{
		{AccountName: "escrow", AmountPiconero: 10, Direction: "debit"},
		{AccountName: "refund", AmountPiconero: 11, Direction: "credit"},
	})
	if err == nil {
		t.Fatal("unbalanced transaction accepted")
	}
	// U-62: the old assertion targeted (SELECT id ... LIMIT 1), which is NULL on
	// an empty table: zero rows matched, no error, and the test passed without
	// ever attempting a mutation. Seed a real balanced pair inside a transaction
	// and target that row, so the guard is genuinely exercised. A savepoint lets
	// us continue after the expected error; the rollback leaves no rows behind
	// (ledger_entries forbids DELETE as well as UPDATE, so committed legs could
	// never be cleaned up).
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var seedRef pgtype.UUID
	if err := tx.QueryRow(ctx, `SELECT gen_random_uuid()`).Scan(&seedRef); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO ledger_entries (tx_ref, idempotency_key, account_id, amount_piconero, direction, memo)
		VALUES ($1,'u62-appendonly:'||gen_random_uuid()::text,(SELECT id FROM accounts WHERE name='escrow'),7,'debit','u62 original'),
		       ($1,'u62-appendonly:'||gen_random_uuid()::text,(SELECT id FROM accounts WHERE name='refund'),7,'credit','u62 original')`,
		seedRef); err != nil {
		t.Fatalf("U-62: seed legs: %v", err)
	}
	var legID int64
	if err := tx.QueryRow(ctx, `SELECT id FROM ledger_entries WHERE tx_ref=$1 AND direction='debit'`, seedRef).Scan(&legID); err != nil {
		t.Fatalf("U-62: seeded leg not found: %v", err)
	}
	if _, err := tx.Exec(ctx, `SAVEPOINT u62`); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `UPDATE ledger_entries SET memo='tamper' WHERE id=$1`, legID); err == nil {
		t.Fatal("U-62: append-only ledger allowed an UPDATE of a real row")
	}
	if _, err := tx.Exec(ctx, `ROLLBACK TO SAVEPOINT u62`); err != nil {
		t.Fatal(err)
	}
	var memo string
	if err := tx.QueryRow(ctx, `SELECT memo FROM ledger_entries WHERE id=$1`, legID).Scan(&memo); err != nil {
		t.Fatal(err)
	}
	if memo != "u62 original" {
		t.Fatalf("U-62: memo was mutated: %q", memo)
	}
	if _, err := tx.Exec(ctx, `DELETE FROM ledger_entries WHERE id=$1`, legID); err == nil {
		t.Fatal("U-62: append-only ledger allowed a DELETE")
	}
	if _, err := tx.Exec(ctx, `ROLLBACK TO SAVEPOINT u62`); err != nil {
		t.Fatal(err)
	}
}

func TestMoneyWithdrawalGuards(t *testing.T) {
	pool, ctx := moneyPool(t)
	_, vid, _ := cloneOrder(t, ctx, pool, "released")
	store := NewPGCatalogStore(pool)
	if err := store.CreateWithdrawalRequest(ctx, vid, 1<<62, "4TEST"); err == nil {
		t.Fatal("withdrawal beyond available balance accepted")
	}
	var wid, reviewer pgtype.UUID
	_ = pool.QueryRow(ctx, `INSERT INTO withdrawals (vendor_id, amount_piconero, xmr_address, status)
		VALUES ($1, 1, '4TEST', 'paid') RETURNING id`, vid).Scan(&wid)
	_ = pool.QueryRow(ctx, `SELECT user_id FROM vendors WHERE id=$1`, vid).Scan(&reviewer)
	if err := store.ReviewWithdrawal(ctx, wid, reviewer, "paid"); err == nil {
		t.Fatal("terminal withdrawal re-reviewed (double payout path)")
	}
}

func TestMoneyStockRestoreOnce(t *testing.T) {
	pool, ctx := moneyPool(t)
	oid, _, _ := cloneOrder(t, ctx, pool, "refunded")
	var pid pgtype.UUID
	var qty, before int64
	if err := pool.QueryRow(ctx, `SELECT oi.product_id, oi.qty, p.stock FROM order_items oi JOIN products p ON p.id=oi.product_id WHERE oi.order_id=$1 LIMIT 1`, oid).Scan(&pid, &qty, &before); err != nil {
		t.Skip("clone has no order items")
	}
	restoreOrderStock(ctx, pool, oid)
	restoreOrderStock(ctx, pool, oid)
	var after int64
	_ = pool.QueryRow(ctx, `SELECT stock FROM products WHERE id=$1`, pid).Scan(&after)
	if after-before != qty {
		t.Fatalf("stock delta = %d, want %d (exactly once)", after-before, qty)
	}
}
