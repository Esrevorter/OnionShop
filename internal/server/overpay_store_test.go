package server

import (
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
)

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

func TestOverpayDustSweepSettlesAll(t *testing.T) {
	pool, ctx := moneyPool(t)
	oid1, _, pico1 := cloneOrder(t, ctx, pool, "shipped")
	oid2, _, pico2 := cloneOrder(t, ctx, pool, "shipped")
	if _, err := pool.Exec(ctx, `UPDATE orders SET customer_id=(SELECT customer_id FROM orders WHERE id=$1) WHERE id=$2`, oid1, oid2); err != nil {
		t.Fatalf("unify buyer: %v", err)
	}
	for _, pr := range []struct {
		oid  pgtype.UUID
		pico int64
	}{{oid1, pico1}, {oid2, pico2}} {
		if _, err := pool.Exec(ctx, `UPDATE orders SET observed_piconero=$2, refund_address=$3, status='awaiting_payment', payment_flag='over' WHERE id=$1`,
			pr.oid, pr.pico+3000000000, "4TESTOVERPAYSWEEP"); err != nil {
			t.Fatalf("seed: %v", err)
		}
		if err := EvaluateOrderOverpay(ctx, pool, &MockProvider{}, pr.oid, 20); err != nil {
			t.Fatalf("evaluate: %v", err)
		}
	}
	var bal int64
	_ = pool.QueryRow(ctx, `SELECT balance_piconero FROM overpay_dust WHERE address='4TESTOVERPAYSWEEP'`).Scan(&bal)
	if bal != 6000000000 {
		t.Fatalf("dust=%d want 6000000000", bal)
	}
	var settledBefore int
	_ = pool.QueryRow(ctx, `SELECT count(*) FROM overpay_refunds WHERE address='4TESTOVERPAYSWEEP' AND status='settled'`).Scan(&settledBefore)
	if settledBefore != 0 {
		t.Fatalf("per-order decision must not auto-settle using dust; settled=%d", settledBefore)
	}
	if err := SweepOverpayDust(ctx, pool, &MockProvider{}); err != nil {
		t.Fatalf("sweep: %v", err)
	}
	var settled int
	_ = pool.QueryRow(ctx, `SELECT count(*) FROM overpay_refunds WHERE address='4TESTOVERPAYSWEEP' AND status='settled'`).Scan(&settled)
	if settled != 2 {
		t.Fatalf("settled=%d want 2", settled)
	}
	_ = pool.QueryRow(ctx, `SELECT balance_piconero FROM overpay_dust WHERE address='4TESTOVERPAYSWEEP'`).Scan(&bal)
	if bal != 0 {
		t.Fatalf("dust after sweep=%d want 0", bal)
	}
}

func TestOverpayDustSweepSkipsUneconomic(t *testing.T) {
	pool, ctx := moneyPool(t)
	oid, _, pico := cloneOrder(t, ctx, pool, "shipped")
	if _, err := pool.Exec(ctx, `UPDATE orders SET observed_piconero=$2, refund_address=$3, status='awaiting_payment', payment_flag='over' WHERE id=$1`,
		oid, pico+1000000000, "4TESTOVERPAYSKIP"); err != nil {
		t.Fatalf("seed: %v", err)
	}
	if err := EvaluateOrderOverpay(ctx, pool, &MockProvider{}, oid, 20); err != nil {
		t.Fatalf("evaluate: %v", err)
	}
	if err := SweepOverpayDust(ctx, pool, &MockProvider{}); err != nil {
		t.Fatalf("sweep: %v", err)
	}
	var st string
	_ = pool.QueryRow(ctx, `SELECT status FROM overpay_refunds WHERE kind='order' AND ref_id=$1`, oid).Scan(&st)
	if st != "accumulated" {
		t.Fatalf("uneconomic dust must stay accumulated, got %s", st)
	}
}

func TestOverpayApprovedBroadcasts(t *testing.T) {
	pool, ctx := moneyPool(t)
	oid, _, pico := cloneOrder(t, ctx, pool, "shipped")
	if _, err := pool.Exec(ctx, `UPDATE orders SET observed_piconero=$2, refund_address=$3, status='awaiting_payment', payment_flag='over' WHERE id=$1`,
		oid, pico+2000000000000, "4TESTOVERPAYAPPROVE"); err != nil {
		t.Fatalf("seed: %v", err)
	}
	if err := EvaluateOrderOverpay(ctx, pool, &MockProvider{}, oid, 20); err != nil {
		t.Fatalf("evaluate: %v", err)
	}
	var st, id string
	_ = pool.QueryRow(ctx, `SELECT status, id::text FROM overpay_refunds WHERE kind='order' AND ref_id=$1`, oid).Scan(&st, &id)
	if st != "proposed" {
		t.Fatalf("status=%s want proposed", st)
	}
	if _, err := pool.Exec(ctx, `UPDATE overpay_refunds SET status='approved' WHERE id=$1::uuid`, id); err != nil {
		t.Fatalf("approve: %v", err)
	}
	if err := BroadcastApprovedOverpays(ctx, pool, &MockProvider{}); err != nil {
		t.Fatalf("broadcast approved: %v", err)
	}
	_ = pool.QueryRow(ctx, `SELECT status FROM overpay_refunds WHERE id=$1::uuid`, id).Scan(&st)
	if st != "settled" {
		t.Fatalf("approved obligation not settled: %s", st)
	}
}

func TestVendorFeeOverpayAuto(t *testing.T) {
	pool, ctx := moneyPool(t)
	_, vid, _ := cloneOrder(t, ctx, pool, "shipped")
	if _, err := pool.Exec(ctx, `DELETE FROM vendor_fee_payments WHERE vendor_id=$1`, vid); err != nil {
		t.Fatalf("clear fee rows: %v", err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO vendor_payout_addresses (vendor_id, address, pgp_signature, verified)
		VALUES ($1,'4TESTVENDORPAYOUT','sig',true) ON CONFLICT (vendor_id, address) DO NOTHING`, vid); err != nil {
		t.Fatalf("seed payout: %v", err)
	}
	var feeID pgtype.UUID
	if err := pool.QueryRow(ctx, `INSERT INTO vendor_fee_payments (vendor_id, amount_piconero, xmr_address, status)
		VALUES ($1,100000000000,'4TESTFEEADDR','paid') RETURNING id`, vid).Scan(&feeID); err != nil {
		t.Fatalf("seed fee: %v", err)
	}
	if err := EvaluateVendorFeeOverpay(ctx, pool, &MockProvider{}, feeID, 20, 200000000000); err != nil {
		t.Fatalf("evaluate: %v", err)
	}
	var st string
	var net int64
	_ = pool.QueryRow(ctx, `SELECT status, net_piconero FROM overpay_refunds WHERE kind='vendor_fee' AND ref_id=$1`, feeID).Scan(&st, &net)
	if st != "settled" || net != 100000000000-120000000 {
		t.Fatalf("fee overpay not auto-settled correctly: %s net=%d", st, net)
	}
}

func TestVendorFeeOverpayNoAddressException(t *testing.T) {
	pool, ctx := moneyPool(t)
	_, vid, _ := cloneOrder(t, ctx, pool, "shipped")
	if _, err := pool.Exec(ctx, `DELETE FROM vendor_fee_payments WHERE vendor_id=$1`, vid); err != nil {
		t.Fatalf("clear fee rows: %v", err)
	}
		if _, err := pool.Exec(ctx, `DELETE FROM vendor_payout_addresses WHERE vendor_id=$1`, vid); err != nil {
		t.Fatalf("clear payout addresses: %v", err)
	}
	var feeID pgtype.UUID
	if err := pool.QueryRow(ctx, `INSERT INTO vendor_fee_payments (vendor_id, amount_piconero, xmr_address, status)
		VALUES ($1,100000000000,'4TESTFEEADDR2','paid') RETURNING id`, vid).Scan(&feeID); err != nil {
		t.Fatalf("seed fee: %v", err)
	}
	if err := EvaluateVendorFeeOverpay(ctx, pool, &MockProvider{}, feeID, 20, 200000000000); err != nil {
		t.Fatalf("evaluate: %v", err)
	}
	var st, reason string
	_ = pool.QueryRow(ctx, `SELECT status, reason FROM overpay_refunds WHERE kind='vendor_fee' AND ref_id=$1`, feeID).Scan(&st, &reason)
	if st != "exception" || reason != "address_not_precommitted" {
		t.Fatalf("unverified destination must be exception, got %s/%s", st, reason)
	}
}
