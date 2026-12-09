package server

import (
	"context"
	"fmt"
	"log"
	"math"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

// overpayFeeEstimate is the conservative per-refund network-fee estimate used to
// deduct the fee from the excess. Operator-configurable via site_settings.
// overpayFeeEstimate reads the operator-configured estimate directly: the value is
// deterministic for stable settings, and dust is stored GROSS so the fee is applied exactly
// once at sweep time — repeated accumulate decisions never re-fee the same dust.
func overpayFeeEstimate(ctx context.Context, pool *pgxpool.Pool) int64 {
	if v, ok := overpaySetting(ctx, pool, "overpay_refund_fee_estimate_piconero"); ok {
		var n int64
		if _, err := fmt.Sscan(v, &n); err == nil && n >= 0 {
			return n
		}
	}
	return 100000000 // 0.0001 XMR
}

func overpayDailySpent(ctx context.Context, pool *pgxpool.Pool) int64 {
	var n int64
	err := pool.QueryRow(ctx, `SELECT COALESCE(SUM(net_piconero+fee_piconero),0)
		FROM overpay_refunds WHERE status='settled' AND settled_at >= date_trunc('day', now())`).Scan(&n)
	if err != nil {
		alertf("high", "ops", "overpay daily-spent query failed; failing closed: %v", err)
		return math.MaxInt64
	}
	return n
}

func overpayAccountID(ctx context.Context, pool *pgxpool.Pool, name string) (int, error) {
	var id int
	err := pool.QueryRow(ctx, `SELECT id FROM accounts WHERE name=$1`, name).Scan(&id)
	return id, err
}

// reserveOverpay creates the obligation (idempotent per kind+ref) and posts reserve
// legs mirroring PostEscrowRefund: source debit, refund liability credit.
func reserveOverpay(ctx context.Context, pool *pgxpool.Pool, kind string, refID, vendorID pgtype.UUID, benKind string, benID pgtype.UUID, address, sourceAccount string, gross, net, fee int64, status, reason string) (pgtype.UUID, error) {
	var id pgtype.UUID
	key := "overpay:" + kind + ":" + uuidString(refID)
	err := pool.QueryRow(ctx, `
		INSERT INTO overpay_refunds (kind, ref_id, vendor_id, beneficiary_kind, beneficiary_id, address, gross_piconero, fee_piconero, net_piconero, status, reason, idempotency_key)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12)
		ON CONFLICT (idempotency_key) DO NOTHING
		RETURNING id`, kind, refID, vendorID, benKind, benID, address, gross, fee, net, status, reason, key).Scan(&id)
	if err != nil {
		if e := pool.QueryRow(ctx, `SELECT id FROM overpay_refunds WHERE idempotency_key=$1`, key).Scan(&id); e != nil {
			return pgtype.UUID{}, fmt.Errorf("server: reserve overpay: %w", err)
		}
		return id, nil
	}
	srcID, err := overpayAccountID(ctx, pool, sourceAccount)
	if err != nil {
		return id, err
	}
	refundID, err := overpayAccountID(ctx, pool, "refund")
	if err != nil {
		return id, err
	}
	var txref pgtype.UUID
	if err := pool.QueryRow(ctx, `SELECT gen_random_uuid()`).Scan(&txref); err != nil {
		return id, err
	}
	_, err = pool.Exec(ctx, `
		INSERT INTO ledger_entries (tx_ref, idempotency_key, account_id, amount_piconero, direction, order_id, memo)
		VALUES ($1,'overpay-reserve:'||cast($2 as text), $3, $4, 'debit', $5, 'overpay reserved'),
		       ($1,'overpay-reserve-pool:'||cast($2 as text), $6, $4, 'credit', $5, 'overpay refund payable')
		ON CONFLICT (idempotency_key) DO NOTHING`,
		txref, id, srcID, gross, overpayOrderRef(kind, refID), refundID)
	if err != nil {
		return id, fmt.Errorf("server: overpay reserve legs: %w", err)
	}
	return id, nil
}

// overpayOrderRef attaches order_id only for order overpays; fee overpays carry NULL.
func overpayOrderRef(kind string, refID pgtype.UUID) interface{} {
	if kind == "order" {
		return refID
	}
	return nil
}

func accumulateOverpayDust(ctx context.Context, pool *pgxpool.Pool, kind string, beneficiary pgtype.UUID, address string, gross int64, obID pgtype.UUID) error {
	_, err := pool.Exec(ctx, `
		INSERT INTO overpay_dust (beneficiary_kind, beneficiary_id, address, balance_piconero)
		VALUES ($1,$2,$3,$4)
		ON CONFLICT (beneficiary_kind, beneficiary_id, address)
		DO UPDATE SET balance_piconero = overpay_dust.balance_piconero + EXCLUDED.balance_piconero, updated_at = now()`,
		kind, beneficiary, address, gross)
	if err != nil {
		return err
	}
	_, err = pool.Exec(ctx, `UPDATE overpay_refunds SET status='accumulated', updated_at=now() WHERE id=$1`, obID)
	return err
}

// broadcastOverpay sends net to the pre-committed address and settles the payable.
// F-02: a successful SendTransaction is recorded as status='broadcast' with the
// tx_hash BEFORE any settle attempt. If settling then fails the obligation stays
// 'broadcast' — coins already moved — and only SettleBroadcastOverpays (settle-only
// retry) may touch it. It must never return to a send-retryable state.
func broadcastOverpay(ctx context.Context, pool *pgxpool.Pool, provider MoneroProvider, obID pgtype.UUID) error {
	var address string
	var net int64
	var status string
	if err := pool.QueryRow(ctx, `SELECT address, net_piconero, status FROM overpay_refunds WHERE id=$1`, obID).
		Scan(&address, &net, &status); err != nil {
		return err
	}
	if status == "settled" || status == "broadcast" {
		return nil
	}
	txh, err := provider.SendTransaction(ctx, address, net)
	if err != nil {
		reason := "broadcast_error"
		if AmbiguousBroadcast(err) {
			// U-02: may have broadcast; exclude from automatic retry (F-01 selects only broadcast_error).
			reason = "broadcast_unknown"
			alertf("high", "ops", "overpay %s broadcast ambiguous (%v); reconcile manually", uuidString(obID), err)
		}
		_, _ = pool.Exec(ctx, `UPDATE overpay_refunds SET status='failed', reason=$2, updated_at=now() WHERE id=$1 AND status NOT IN ('settled','broadcast')`, obID, reason)
		return fmt.Errorf("server: overpay broadcast: %w", err)
	}
	// Money has left the wallet: pin the broadcast state first so a crash or a
	// failing ledger post can never rewind this row into a re-sendable status.
	if _, err := pool.Exec(ctx, `UPDATE overpay_refunds SET status='broadcast', tx_hash=$2, updated_at=now() WHERE id=$1`, obID, txh); err != nil {
		log.Printf("ALERT server: overpay obligation %s sent tx %s but the broadcast state write failed — RECONCILE MANUALLY: %v", uuidString(obID), txh, err)
	}
	return settleOverpayWithTx(ctx, pool, obID, txh)
}

// SettleBroadcastOverpays is the settle-only retry path for obligations whose
// coins moved (status='broadcast', tx_hash stored) but whose ledger legs or
// settled flag did not commit. It NEVER calls SendTransaction.
func SettleBroadcastOverpays(ctx context.Context, pool *pgxpool.Pool) error {
	rows, err := pool.Query(ctx, `SELECT id, tx_hash FROM overpay_refunds WHERE status='broadcast' ORDER BY updated_at`)
	if err != nil {
		return err
	}
	type ob struct {
		id  pgtype.UUID
		txh string
	}
	var list []ob
	for rows.Next() {
		var o ob
		if rows.Scan(&o.id, &o.txh) == nil {
			list = append(list, o)
		}
	}
	rows.Close()
	for _, o := range list {
		if o.txh == "" {
			log.Printf("ALERT server: overpay obligation %s is 'broadcast' without a tx_hash — RECONCILE MANUALLY", uuidString(o.id))
			continue
		}
		if err := settleOverpayWithTx(ctx, pool, o.id, o.txh); err != nil {
			log.Printf("server: overpay settle-only retry failed for %s: %v", uuidString(o.id), sanitizedErr(err))
			continue
		}
		var kind string
		var ref pgtype.UUID
		if pool.QueryRow(ctx, `SELECT kind, ref_id FROM overpay_refunds WHERE id=$1`, o.id).Scan(&kind, &ref) == nil && kind == "order" {
			_ = notifyOrderEvent(ctx, pool, ref, "overpay_refunded", "")
		}
	}
	return nil
}

// settleOverpayWithTx posts the settle legs and marks the obligation settled.
func settleOverpayWithTx(ctx context.Context, pool *pgxpool.Pool, obID pgtype.UUID, txh string) error {
	var gross int64
	if err := pool.QueryRow(ctx, `SELECT gross_piconero FROM overpay_refunds WHERE id=$1`, obID).Scan(&gross); err != nil {
		return err
	}
	refundID, err := overpayAccountID(ctx, pool, "refund")
	if err != nil {
		return err
	}
	escrowID, err := overpayAccountID(ctx, pool, "escrow")
	if err != nil {
		return err
	}
	var txref pgtype.UUID
	if err := pool.QueryRow(ctx, `SELECT gen_random_uuid()`).Scan(&txref); err != nil {
		return err
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO ledger_entries (tx_ref, idempotency_key, account_id, amount_piconero, direction, order_id, memo)
		VALUES ($1,'overpay-settle:'||cast($2 as text), $3, $4, 'debit', $5, 'overpay refund paid'),
		       ($1,'overpay-settle-wallet:'||cast($2 as text), $6, $4, 'credit', $5, 'overpay wallet outflow')
		ON CONFLICT (idempotency_key) DO NOTHING`,
		txref, obID, refundID, gross, overpayOrderRefKind(ctx, pool, obID), escrowID); err != nil {
		return fmt.Errorf("server: overpay settle legs: %w", err)
	}
	_, err = pool.Exec(ctx, `UPDATE overpay_refunds SET status='settled', tx_hash=$2, settled_at=now(), updated_at=now() WHERE id=$1`, obID, txh)
	return err
}

// SweepOverpayDust is the SOLE consumer of accumulated dust: one broadcast per
// beneficiary+address, settles every contributing obligation, zeroes the dust.
func SweepOverpayDust(ctx context.Context, pool *pgxpool.Pool, provider MoneroProvider) error {
	rows, err := pool.Query(ctx, `SELECT beneficiary_kind, beneficiary_id, address, SUM(balance_piconero)
		FROM overpay_dust WHERE balance_piconero > 0 GROUP BY 1,2,3`)
	if err != nil {
		return err
	}
	type group struct {
		kind  string
		ben   pgtype.UUID
		addr  string
		total int64
	}
	var groups []group
	for rows.Next() {
		var g group
		if err := rows.Scan(&g.kind, &g.ben, &g.addr, &g.total); err == nil {
			groups = append(groups, g)
		}
	}
	rows.Close()
	cfg := LoadOverpayConfig(ctx, pool)
	feeEst := overpayFeeEstimate(ctx, pool)
	daily := overpayDailySpent(ctx, pool)
	for _, g := range groups {
		net := OverpayNetAfterFee(g.total, feeEst, cfg.FeeMarginBps)
		if net <= cfg.DustMin {
			continue
		}
		fee := feeEst * cfg.FeeMarginBps / 10000
		if net > cfg.AutoCap || daily+net+fee > cfg.DailyCap {
			continue
		}
		// Claim the dust BEFORE broadcasting: zeroing first means a crash or query
		// failure can never cause the same balance to be sent twice.
		claim, cerr := pool.Exec(ctx, `UPDATE overpay_dust SET balance_piconero=0, updated_at=now()
			WHERE beneficiary_kind=$1 AND beneficiary_id=$2 AND address=$3 AND balance_piconero=$4`, g.kind, g.ben, g.addr, g.total)
		if cerr != nil || claim.RowsAffected() != 1 {
			continue
		}
		txh, err := provider.SendTransaction(ctx, g.addr, net)
		if err != nil {
			// Nothing sent: return the dust so a later tick retries.
			_, _ = pool.Exec(ctx, `UPDATE overpay_dust SET balance_piconero=balance_piconero+$4, updated_at=now()
				WHERE beneficiary_kind=$1 AND beneficiary_id=$2 AND address=$3`, g.kind, g.ben, g.addr, g.total)
			alertf("high", "ops", "overpay dust broadcast failed for address %s: %v", hashKey(g.addr), err)
			continue
		}
		// F-03: coins have moved. Pin every contributing obligation to
		// 'broadcast' + tx_hash BEFORE any settle attempt, so a failing ledger
		// post or member query can never leave a row in a re-sendable state;
		// SettleBroadcastOverpays reconciles them (settle-only, no second send).
		members, err := pool.Query(ctx, `SELECT id FROM overpay_refunds
			WHERE status='accumulated' AND beneficiary_kind=$1 AND beneficiary_id=$2 AND address=$3`, g.kind, g.ben, g.addr)
		if err != nil {
			// Coins already moved: never re-add dust. Move obligations to 'broadcast'
			// with the tx hash so the settle-only retry reconciles them (no re-send).
			_, _ = pool.Exec(ctx, `UPDATE overpay_refunds SET status='broadcast', tx_hash=$4, updated_at=now()
				WHERE status='accumulated' AND beneficiary_kind=$1 AND beneficiary_id=$2 AND address=$3`, g.kind, g.ben, g.addr, txh)
			alertf("high", "ops", "dust tx %s sent but member query failed: %v; obligations left broadcast for settle-only reconcile", txh, err)
			daily += net + fee
			continue
		}
		var ids []pgtype.UUID
		for members.Next() {
			var id pgtype.UUID
			if members.Scan(&id) == nil {
				ids = append(ids, id)
			}
		}
		members.Close()
		for _, id := range ids {
			if _, err := pool.Exec(ctx, `UPDATE overpay_refunds SET status='broadcast', tx_hash=$2, updated_at=now() WHERE id=$1 AND status NOT IN ('settled','broadcast')`, id, txh); err != nil {
				log.Printf("ALERT server: overpay obligation %s sent tx %s but the broadcast state write failed — RECONCILE MANUALLY: %v", uuidString(id), txh, sanitizedErr(err))
			}
		}
		for _, id := range ids {
			if err := settleOverpayWithTx(ctx, pool, id, txh); err != nil {
				log.Printf("server: overpay sweep settle failed for %s (stays broadcast, settle-only retry will fix): %v", uuidString(id), sanitizedErr(err))
			}
		}
		daily += net + fee
	}
	return nil
}

func overpayOrderRefKind(ctx context.Context, pool *pgxpool.Pool, obID pgtype.UUID) interface{} {
	var kind string
	var ref pgtype.UUID
	if err := pool.QueryRow(ctx, `SELECT kind, ref_id FROM overpay_refunds WHERE id=$1`, obID).Scan(&kind, &ref); err != nil {
		return nil
	}
	return overpayOrderRef(kind, ref)
}

// EvaluateOrderOverpay is the Option C entry point for a paid order. Idempotent:
// one obligation per order; re-evaluation never double-reserves or double-pays.
func EvaluateOrderOverpay(ctx context.Context, pool *pgxpool.Pool, provider MoneroProvider, orderID pgtype.UUID, conf int) error {
	var address string
	var expected, observed int64
	var customer pgtype.UUID
	var status, flag string
	if err := pool.QueryRow(ctx, `SELECT COALESCE(refund_address,''), COALESCE(xmr_amount_piconero,0), COALESCE(observed_piconero,0), customer_id, status, COALESCE(payment_flag,'') FROM orders WHERE id=$1`, orderID).
		Scan(&address, &expected, &observed, &customer, &status, &flag); err != nil {
		return err
	}
	// Overpaid orders stay awaiting_payment with payment_flag='over'; the poller
	// never moves them to escrow. Act on that flag as well as settled statuses.
	if flag != "over" && status != "in_escrow" && status != "shipped" && status != "released" {
		return nil
	}
	excess := observed - expected
	if excess <= 0 {
		return nil
	}
	var exists int
	_ = pool.QueryRow(ctx, `SELECT count(*) FROM overpay_refunds WHERE kind='order' AND ref_id=$1`, orderID).Scan(&exists)
	if exists > 0 {
		return nil
	}
	if address == "" {
		_, err := reserveOverpay(ctx, pool, "order", orderID, pgtype.UUID{}, "buyer", customer, "", "escrow", excess, 0, 0, "exception", "address_not_precommitted")
		return err
	}
	cfg := LoadOverpayConfig(ctx, pool)
	feeEst := overpayFeeEstimate(ctx, pool)
	// Dust is owned solely by SweepOverpayDust; the per-order decision ignores it
	// so an accumulated balance can never cause a silent auto-settle here.
	dust := int64(0)
	daily := overpayDailySpent(ctx, pool)
	d := DecideOverpayRefund(excess, feeEst, dust, daily, cfg)
	// Value-scaled confirmations: wait until the incoming excess is confirmed enough.
	confNeeded := cfg.ConfirmationsFor(d.SendPiconero)
	if d.Action == "accumulate" {
		// F-23: SendPiconero is 0 for accumulate; gate on the GROSS excess so dust
		// never accumulates (and later sweeps) below the value-scaled confirmation depth.
		confNeeded = cfg.ConfirmationsFor(excess)
	}
	if conf < confNeeded {
		return nil
	}
	switch d.Action {
	case "hold":
		return nil
	case "accumulate":
		ob, err := reserveOverpay(ctx, pool, "order", orderID, pgtype.UUID{}, "buyer", customer, address, "escrow", excess, 0, 0, "accumulated", d.Reason)
		if err != nil {
			return err
		}
		if err := accumulateOverpayDust(ctx, pool, "buyer", customer, address, excess, ob); err != nil {
			return err
		}
		_ = notifyOrderEvent(ctx, pool, orderID, "overpay_accumulated", "")
		return nil
	default:
		fee := feeEst * cfg.FeeMarginBps / 10000
		st := "proposed"
		if d.Action == "auto" {
			st = "approved"
		}
		ob, err := reserveOverpay(ctx, pool, "order", orderID, pgtype.UUID{}, "buyer", customer, address, "escrow", excess, d.SendPiconero, fee, st, d.Reason)
		if err != nil {
			return err
		}
		if d.Action == "auto" {
			if err := broadcastOverpay(ctx, pool, provider, ob); err != nil {
				return err
			}
			_ = notifyOrderEvent(ctx, pool, orderID, "overpay_refunded", "")
			// Excess refunded: complete the order for the EXPECTED amount only.
			if status == "awaiting_payment" && flag == "over" {
				if next, err := Apply(StateAwaitingPayment, EventPaymentConfirmed); err == nil {
					_, _ = pool.Exec(ctx, `UPDATE orders SET status=$1, observed_piconero=$2, payment_flag=NULL, updated_at=now(), paid_at=CASE WHEN $1='in_escrow' THEN COALESCE(paid_at, now()) ELSE paid_at END
						WHERE id=$3 AND status='awaiting_payment' AND payment_flag='over'`, string(next), expected, orderID)
				}
			}
		}
		return nil
	}
}

// BroadcastApprovedOverpays settles obligations an admin approved (semi-auto path).
// Called from the poller, which holds the provider; admin handlers never spend.
// F-01: only rows that are genuinely re-sendable may reach SendTransaction.
// 'failed' with reason='broadcast_error' means nothing left the wallet, so a
// retry is safe; ledger/member failures after a send now live in 'broadcast'
// (F-02/F-03) and are reconciled by SettleBroadcastOverpays, never re-sent here.
func BroadcastApprovedOverpays(ctx context.Context, pool *pgxpool.Pool, provider MoneroProvider) error {
	rows, err := pool.Query(ctx, `SELECT id FROM overpay_refunds
		WHERE (status='approved' AND address <> '')
		   OR (status='failed' AND reason='broadcast_error' AND COALESCE(tx_hash,'')='')
		ORDER BY created_at`)
	if err != nil {
		return err
	}
	var ids []pgtype.UUID
	for rows.Next() {
		var id pgtype.UUID
		if rows.Scan(&id) == nil {
			ids = append(ids, id)
		}
	}
	rows.Close()
	for _, id := range ids {
		if err := broadcastOverpay(ctx, pool, provider, id); err != nil {
			continue
		}
		var kind string
		var ref pgtype.UUID
		if pool.QueryRow(ctx, `SELECT kind, ref_id FROM overpay_refunds WHERE id=$1`, id).Scan(&kind, &ref) == nil && kind == "order" {
			_ = notifyOrderEvent(ctx, pool, ref, "overpay_refunded", "")
		}
	}
	return nil
}

// EvaluateVendorFeeOverpay refunds fee overpayment from platform_fee to the vendor's
// PGP-verified payout address; without one it is an exception (semi-auto).
func EvaluateVendorFeeOverpay(ctx context.Context, pool *pgxpool.Pool, provider MoneroProvider, feeID pgtype.UUID, conf int, observed int64) error {
	var expected int64
	var vendorID pgtype.UUID
	var status string
	if err := pool.QueryRow(ctx, `SELECT amount_piconero, vendor_id, status FROM vendor_fee_payments WHERE id=$1`, feeID).
		Scan(&expected, &vendorID, &status); err != nil {
		return err
	}
	if status != "paid" {
		return nil
	}
	excess := observed - expected
	if excess <= 0 {
		return nil
	}
	var exists int
	_ = pool.QueryRow(ctx, `SELECT count(*) FROM overpay_refunds WHERE kind='vendor_fee' AND ref_id=$1`, feeID).Scan(&exists)
	if exists > 0 {
		return nil
	}
	var address string
	_ = pool.QueryRow(ctx, `SELECT address FROM vendor_payout_addresses
		WHERE vendor_id=$1 AND verified AND revoked_at IS NULL ORDER BY committed_at DESC LIMIT 1`, vendorID).Scan(&address)
	if address == "" {
		_, err := reserveOverpay(ctx, pool, "vendor_fee", feeID, vendorID, "vendor", vendorID, "", "platform_fee", excess, 0, 0, "exception", "address_not_precommitted")
		return err
	}
	cfg := LoadOverpayConfig(ctx, pool)
	feeEst := overpayFeeEstimate(ctx, pool)
	daily := overpayDailySpent(ctx, pool)
	d := DecideOverpayRefund(excess, feeEst, 0, daily, cfg)
	confNeeded := cfg.ConfirmationsFor(d.SendPiconero)
	if d.Action == "accumulate" {
		// F-23: SendPiconero is 0 for accumulate; gate on the GROSS excess so dust
		// never accumulates (and later sweeps) below the value-scaled confirmation depth.
		confNeeded = cfg.ConfirmationsFor(excess)
	}
	if conf < confNeeded {
		return nil
	}
	switch d.Action {
	case "hold":
		return nil
	case "accumulate":
		ob, err := reserveOverpay(ctx, pool, "vendor_fee", feeID, vendorID, "vendor", vendorID, address, "platform_fee", excess, 0, 0, "accumulated", d.Reason)
		if err != nil {
			return err
		}
		return accumulateOverpayDust(ctx, pool, "vendor", vendorID, address, excess, ob)
	default:
		fee := feeEst * cfg.FeeMarginBps / 10000
		st := "proposed"
		if d.Action == "auto" {
			st = "approved"
		}
		ob, err := reserveOverpay(ctx, pool, "vendor_fee", feeID, vendorID, "vendor", vendorID, address, "platform_fee", excess, d.SendPiconero, fee, st, d.Reason)
		if err != nil {
			return err
		}
		if d.Action == "auto" {
			return broadcastOverpay(ctx, pool, provider, ob)
		}
		return nil
	}
}
