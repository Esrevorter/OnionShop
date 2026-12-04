package server

import "testing"

func TestOverpayOrderAutoSettles(t *testing.T) {
	pool, ctx := moneyPool(t)
	oid, _, pico := cloneOrder(t, ctx, pool, "shipped")
	if _, err := pool.Exec(ctx, `UPDATE orders SET observed_piconero=$2, refund_address=$3, status='awaiting_payment', payment_flag='over' WHERE id=$1`,
		oid, pico+100000000000, "4TESTOVERPAYAUTO"); err != nil {
		t.Fatalf("seed overpay: %v", err)
	}
	if err := EvaluateOrderOverpay(ctx, pool, &MockProvider{}, oid, 20); err != nil {
		t.Fatalf("evaluate: %v", err)
	}
	var st string
	var net int64
	if err := pool.QueryRow(ctx, `SELECT status, net_piconero FROM overpay_refunds WHERE kind='order' AND ref_id=$1`, oid).Scan(&st, &net); err != nil {
		t.Fatalf("obligation: %v", err)
	}
	if st != "settled" {
		t.Fatalf("status=%s want settled", st)
	}
	if net != 100000000000-120000000 {
		t.Fatalf("net=%d want %d", net, 100000000000-120000000)
	}
	var st2, flag2 string
	_ = pool.QueryRow(ctx, `SELECT status, COALESCE(payment_flag,'') FROM orders WHERE id=$1`, oid).Scan(&st2, &flag2)
	if st2 != "in_escrow" || flag2 != "" {
		t.Fatalf("order not completed: status=%s flag=%s", st2, flag2)
	}
	if err := EvaluateOrderOverpay(ctx, pool, &MockProvider{}, oid, 20); err != nil {
		t.Fatalf("re-evaluate: %v", err)
	}
	var n int
	_ = pool.QueryRow(ctx, `SELECT count(*) FROM overpay_refunds WHERE kind='order' AND ref_id=$1`, oid).Scan(&n)
	if n != 1 {
		t.Fatalf("obligations=%d want 1", n)
	}
}

func TestOverpayOrderDustAccumulates(t *testing.T) {
	pool, ctx := moneyPool(t)
	oid, _, pico := cloneOrder(t, ctx, pool, "shipped")
	if _, err := pool.Exec(ctx, `UPDATE orders SET observed_piconero=$2, refund_address=$3, status='awaiting_payment', payment_flag='over' WHERE id=$1`,
		oid, pico+1000000000, "4TESTOVERPAYDUST"); err != nil {
		t.Fatalf("seed dust: %v", err)
	}
	if err := EvaluateOrderOverpay(ctx, pool, &MockProvider{}, oid, 20); err != nil {
		t.Fatalf("evaluate: %v", err)
	}
	var st string
	_ = pool.QueryRow(ctx, `SELECT status FROM overpay_refunds WHERE kind='order' AND ref_id=$1`, oid).Scan(&st)
	if st != "accumulated" {
		t.Fatalf("status=%s want accumulated", st)
	}
	var bal int64
	_ = pool.QueryRow(ctx, `SELECT balance_piconero FROM overpay_dust WHERE address='4TESTOVERPAYDUST'`).Scan(&bal)
	if bal != 1000000000 {
		t.Fatalf("dust=%d want 1000000000", bal)
	}
}

func TestOverpayOrderAboveCapProposes(t *testing.T) {
	pool, ctx := moneyPool(t)
	oid, _, pico := cloneOrder(t, ctx, pool, "shipped")
	if _, err := pool.Exec(ctx, `UPDATE orders SET observed_piconero=$2, refund_address=$3, status='awaiting_payment', payment_flag='over' WHERE id=$1`,
		oid, pico+2000000000000, "4TESTOVERPAYCAP"); err != nil {
		t.Fatalf("seed cap: %v", err)
	}
	if err := EvaluateOrderOverpay(ctx, pool, &MockProvider{}, oid, 20); err != nil {
		t.Fatalf("evaluate: %v", err)
	}
	var st string
	_ = pool.QueryRow(ctx, `SELECT status FROM overpay_refunds WHERE kind='order' AND ref_id=$1`, oid).Scan(&st)
	if st != "proposed" {
		t.Fatalf("status=%s want proposed (semi-auto)", st)
	}
}

func TestOverpayWaitsForConfirmations(t *testing.T) {
	pool, ctx := moneyPool(t)
	oid, _, pico := cloneOrder(t, ctx, pool, "shipped")
	if _, err := pool.Exec(ctx, `UPDATE orders SET observed_piconero=$2, refund_address=$3, status='awaiting_payment', payment_flag='over' WHERE id=$1`,
		oid, pico+100000000000, "4TESTOVERPAYCONF"); err != nil {
		t.Fatalf("seed: %v", err)
	}
	if err := EvaluateOrderOverpay(ctx, pool, &MockProvider{}, oid, 1); err != nil {
		t.Fatalf("evaluate low conf: %v", err)
	}
	var n int
	_ = pool.QueryRow(ctx, `SELECT count(*) FROM overpay_refunds WHERE kind='order' AND ref_id=$1`, oid).Scan(&n)
	if n != 0 {
		t.Fatalf("obligation created at conf=1; must wait for value-scaled confirmations")
	}
}
