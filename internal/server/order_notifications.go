package server

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

// notifyOrderEvent posts audience-targeted lifecycle messages into the single
// buyer<->vendor inbox thread. audience = intended recipient (NULL = both).
func notifyOrderEvent(ctx context.Context, pool *pgxpool.Pool, orderID pgtype.UUID, event, extra string) error {
	var customer, vendor pgtype.UUID
	var pico int64
	var status string
	if err := pool.QueryRow(ctx,
		`SELECT o.customer_id, v.user_id, o.xmr_amount_piconero, o.status
		 FROM orders o JOIN vendors v ON v.id=o.vendor_id WHERE o.id=$1`,
		orderID).Scan(&customer, &vendor, &pico, &status); err != nil {
		return err
	}
	var threadID pgtype.UUID
	if err := pool.QueryRow(ctx, `
		SELECT id FROM threads
		WHERE participant_a=LEAST($1::uuid,$2::uuid) AND participant_b=GREATEST($1::uuid,$2::uuid)
		  AND order_ref IS NOT DISTINCT FROM $3`, customer, vendor, orderID).Scan(&threadID); err != nil {
		if err := pool.QueryRow(ctx, `
			INSERT INTO threads (participant_a,participant_b,order_ref)
			VALUES (LEAST($1::uuid,$2::uuid), GREATEST($1::uuid,$2::uuid), $3)
			RETURNING id`, customer, vendor, orderID).Scan(&threadID); err != nil {
			return err
		}
	}
	xmr := formatPiconero(pico)
	short := uuidString(orderID)
	if len(short) > 8 {
		short = short[:8]
	}
	ins := func(sender pgtype.UUID, body string, aud pgtype.UUID) error {
		_ = sender // system notifications are from the platform, not a party
		var n int
		_ = pool.QueryRow(ctx, `SELECT COUNT(*) FROM messages WHERE thread_id=$1 AND body LIKE $2`, threadID, body[:40]+"%").Scan(&n)
		if n > 0 {
			return nil
		}
		_, err := pool.Exec(ctx, `INSERT INTO messages (thread_id,sender_id,body,audience) VALUES ($1,NULL,$2,$3)`,
			threadID, body, aud)
		return err
	}
	switch event {
	case "created":
		return ins(vendor, fmt.Sprintf("Thanks — order #%s is reserved for you. Send %s XMR to the address on the order page within 12 hours; we hold it in escrow until you are happy.", short, xmr), customer)
	case "paid":
		if err := ins(vendor, fmt.Sprintf("Your %s XMR for order #%s is confirmed and sitting in escrow. The vendor is preparing it now; we will ping you when it ships.", xmr, short), customer); err != nil {
			return err
		}
		return ins(customer, fmt.Sprintf("Order #%s is paid — %s XMR is in escrow. Please pack it and mark it shipped once it is on its way.", short, xmr), vendor)
	case "shipped":
		body := fmt.Sprintf("Order #%s is on its way. When it arrives and looks right, release payment from the order page; if anything is wrong, open a dispute and we will step in.", short)
		if extra != "" {
			body += " Note from the vendor: " + extra
		}
		return ins(vendor, body, customer)
	case "extended":
		return ins(customer, fmt.Sprintf("The buyer gave order #%s seven more days in escrow. %s", short, extra), vendor)
	case "released":
		if err := ins(vendor, fmt.Sprintf("Order #%s is complete — payment released to the vendor. Thanks for a smooth trade; a quick review helps the next buyer.", short), customer); err != nil {
			return err
		}
		return ins(customer, fmt.Sprintf("Order #%s is complete and %s XMR is yours after fees. It is in your wallet balance, ready to withdraw. %s", short, xmr, extra), vendor)
	case "refunded":
		return ins(vendor, fmt.Sprintf("Order #%s was refunded — %s XMR is on its way back to your refund address. Give it a few confirmations to show up.", short, xmr), customer)
	case "disputed":
		return ins(customer, fmt.Sprintf("A dispute was opened on order #%s. A moderator will read both sides; keep everything in this thread. %s", short, extra), pgtype.UUID{})
	case "overpaid":
		var st string
		_ = pool.QueryRow(ctx, `SELECT status FROM overpay_refunds WHERE kind='order' AND ref_id=$1 ORDER BY created_at DESC LIMIT 1`, orderID).Scan(&st)
		if st == "settled" {
			if err := ins(vendor, fmt.Sprintf("We received more than order #%s needed. The extra has been returned to your refund address automatically — nothing for you to do.", short), customer); err != nil {
				return err
			}
			return ins(customer, fmt.Sprintf("Order #%s arrived overpaid; the excess was returned to the buyer automatically. The base payment is in escrow — ship as normal.", short), vendor)
		}
		if err := ins(vendor, fmt.Sprintf("We received more than order #%s needed. The extra is held safely while an operator approves the return; your order continues as normal.", short), customer); err != nil {
			return err
		}
		return ins(customer, fmt.Sprintf("Order #%s arrived overpaid. Hold shipping until the excess is resolved; the buyer has been reassured.", short), vendor)
	case "underpaid":
		return ins(vendor, fmt.Sprintf("Order #%s is a little short — we received less than the total. Send the remainder to the same address and it will pick up automatically.", short), customer)
	case "cancelled":
		return ins(vendor, fmt.Sprintf("Order #%s was cancelled (unpaid or expired). Nothing further is owed; anything that arrived goes back to your refund address.", short), customer)
	case "overpay_refunded":
		var tx string
		_ = pool.QueryRow(ctx, `SELECT COALESCE(tx_hash,'') FROM overpay_refunds WHERE kind='order' AND ref_id=$1 ORDER BY created_at DESC LIMIT 1`, orderID).Scan(&tx)
		return ins(vendor, fmt.Sprintf("The excess on order #%s has been returned to your refund address. Transaction: %s", short, tx), customer)
	case "overpay_accumulated":
		return ins(vendor, fmt.Sprintf("A small excess on order #%s was added to your refund balance. We will return it together with the next excess so fees do not eat it.", short), customer)
	}
	return nil
}

// notifyOrder keeps older call-sites working.
func notifyOrder(ctx context.Context, pool *pgxpool.Pool, orderID pgtype.UUID, kind string) error {
	return notifyOrderEvent(ctx, pool, orderID, kind, "")
}

// refundOrder returns value to the buyer on-chain (refund address) and posts the
// escrow refund ledger legs, then notifies. Idempotent via ledger keys.
func refundOrder(ctx context.Context, pool *pgxpool.Pool, provider MoneroProvider, orderID pgtype.UUID) error {
	// Money effects must survive caller cancellation. A cron shutdown or a
	// disconnected client must not abort the ledger post after a refund was
	// broadcast. Scoped to this single order, so the deadline cannot expire
	// part-way through a batch of refunds.
	moneyCtx, moneyCancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer moneyCancel()

	var pico int64
	var addr, flag string
	if err := pool.QueryRow(ctx, `SELECT xmr_amount_piconero, COALESCE(refund_address,''), COALESCE(payment_flag,'') FROM orders WHERE id=$1`, orderID).Scan(&pico, &addr, &flag); err != nil {
		return err
	}
	if flag == "refund_unknown" {
		return fmt.Errorf("order %s refund broadcast ambiguous; manual reconcile required", uuidString(orderID))
	}
	// Already broadcast? Never pay twice; just ensure the ledger legs exist.
	var prior string
	if err := pool.QueryRow(ctx, `SELECT COALESCE(refund_tx,'') FROM orders WHERE id=$1`, orderID).Scan(&prior); err != nil {
		return fmt.Errorf("refund idempotency lookup failed for order %s: %w", uuidString(orderID), err)
	}
	if prior == "" {
		// F-31: the refund_tx write can fail after a broadcast; the ledger legs are the
		// durable proof a refund already left the wallet. Never re-send on that hole.
		var legs int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM ledger_entries WHERE idempotency_key='refund:'||cast($1 as text)`, orderID).Scan(&legs); err != nil {
			return fmt.Errorf("refund ledger probe failed for order %s: %w", uuidString(orderID), err)
		}
		if legs > 0 {
			prior = "ledger"
		}
	}
	if prior != "" {
		if err := PostEscrowRefund(moneyCtx, pool, orderID, pico); err != nil {
			return fmt.Errorf("refund ledger post failed for order %s: %w", uuidString(orderID), err)
		}
		if err := PostRefundDischarge(moneyCtx, pool, orderID, pico); err != nil {
			return fmt.Errorf("refund discharge post failed for order %s: %w", uuidString(orderID), err)
		}
		return notifyOrderEvent(moneyCtx, pool, orderID, "refunded", "")
	}
	if addr == "" {
		return fmt.Errorf("order %s has no refund address", uuidString(orderID))
	}
	// Money integrity: a failed broadcast must NOT ledger a refund or tell the
	// buyer their funds were returned.
	tx, err := provider.SendTransaction(moneyCtx, addr, pico)
	if err != nil {
		if AmbiguousBroadcast(err) {
			_, _ = pool.Exec(moneyCtx, `UPDATE orders SET payment_flag='refund_unknown', updated_at=now() WHERE id=$1`, orderID)
			alertf("high", "ops", "order %s refund broadcast ambiguous (%v); automatic retry disabled", uuidString(orderID), err)
		} else {
			// U-56: a DEFINITE failure clears nothing and retries hourly, but used to
			// leave only a log line — the queue kept showing the stale ambiguity alert
			// and the stuck refund was invisible. One unacked alert per order.
			alertOnce("high", "ops", "refund-definite-failure:"+uuidString(orderID),
				"order %s refund send failed (%v); cron retries hourly until it succeeds", uuidString(orderID), err)
		}
		return fmt.Errorf("refund broadcast failed for order %s: %w", uuidString(orderID), err)
	}
	for attempt := 0; attempt < 3; attempt++ {
		if _, err := pool.Exec(moneyCtx, `UPDATE orders SET refund_tx=$1 WHERE id=$2`, tx, orderID); err == nil {
			break
		} else if attempt == 2 {
			alertf("high", "ops", "refund tx %s broadcast for order %s but refund_tx record failed; ledger legs guard re-send: %v", tx, uuidString(orderID), err)
		}
	}
	if err := PostEscrowRefund(moneyCtx, pool, orderID, pico); err != nil {
		return fmt.Errorf("refund ledger post failed for order %s: %w", uuidString(orderID), err)
	}
	if err := PostRefundDischarge(moneyCtx, pool, orderID, pico); err != nil {
		return fmt.Errorf("refund discharge post failed for order %s: %w", uuidString(orderID), err)
	}
	restoreOrderStock(moneyCtx, pool, orderID)
	return notifyOrderEvent(moneyCtx, pool, orderID, "refunded", "")
}
