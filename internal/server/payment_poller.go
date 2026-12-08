package server

import (
	"context"
	"fmt"
	"log"
	"os"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

// StartPaymentPoller runs a background goroutine that checks for payments.
// Only active when XMR_MODE=rpc.
func StartPaymentPoller(ctx context.Context, pool *pgxpool.Pool, provider MoneroProvider) {
	if os.Getenv("XMR_MODE") != "rpc" {
		log.Printf("xmr: payment poller disabled (XMR_MODE != rpc)")
		return
	}
	log.Printf("xmr: starting payment poller (interval=30s, confirmations=%s)",
		os.Getenv("XMR_CONFIRMATIONS_REQUIRED"))

	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			log.Printf("xmr: payment poller stopped")
			return
		case <-ticker.C:
			if err := pollPayments(ctx, pool, provider); err != nil {
				log.Printf("xmr: poll error: %v", err)
			}
		}
	}
}

// payableOrder is one candidate for payment detection. addr is scanned nullably:
// pgx aborts the ENTIRE row iteration on a scan error, so a single order with a
// NULL xmr_address used to discard every payable order and stall all payments.
type payableOrder struct {
	id   pgtype.UUID
	pico int64
	addr string
}

// payable reports whether a scanned row can possibly be paid.
func payable(addr pgtype.Text, pico int64) bool {
	return addr.Valid && addr.String != "" && pico > 0
}

func pollPayments(ctx context.Context, pool *pgxpool.Pool, provider MoneroProvider) error {
	log.Printf("xmr: poll tick")
	// F-02/F-03: reconcile obligations whose coins moved but whose settle legs
	// did not commit. Settle-only (never sends), so it runs BEFORE any sweep or
	// approved-broadcast pass to shrink the unreconciled window.
	if err := SettleBroadcastOverpays(ctx, pool); err != nil {
		log.Printf("xmr: broadcast settle reconciliation failed: %v", err)
	}
	if err := SweepOverpayDust(ctx, pool, provider); err != nil {
		log.Printf("xmr: dust sweep failed: %v", err)
	}
	if err := BroadcastApprovedOverpays(ctx, pool, provider); err != nil {
		log.Printf("xmr: approved overpay broadcast failed: %v", err)
	}
	cancelUnpayableOrders(ctx, pool)
	expRows, _ := pool.Query(ctx, `SELECT id FROM orders WHERE status='awaiting_payment' AND created_at <= now() - interval '12 hours'`)
	var expIDs []pgtype.UUID
	if expRows != nil {
		for expRows.Next() {
			var e pgtype.UUID
			if expRows.Scan(&e) == nil {
				expIDs = append(expIDs, e)
			}
		}
		expRows.Close()
	}
	if len(expIDs) > 0 {
		for _, e := range expIDs {
			if tag, err := pool.Exec(ctx, `UPDATE orders SET status='cancelled', updated_at=now() WHERE id=$1 AND status='awaiting_payment'`, e); err == nil && tag.RowsAffected() == 1 {
				restoreOrderStock(ctx, pool, e)
			}
		}
		for _, e := range expIDs {
			_ = notifyOrderEvent(ctx, pool, e, "cancelled", "")
		}
	}
	// Find orders awaiting payment
	rows, err := pool.Query(ctx, `
		SELECT id, xmr_amount_piconero, xmr_address 
		FROM orders 
		WHERE status = 'awaiting_payment'
		AND created_at > now() - interval '12 hours'
		AND xmr_address IS NOT NULL AND xmr_amount_piconero > 0`)
	if err != nil {
		return fmt.Errorf("query awaiting orders: %w", err)
	}
	defer rows.Close()

	var orders []payableOrder
	for rows.Next() {
		var id pgtype.UUID
		var pico int64
		var addr pgtype.Text
		if err := rows.Scan(&id, &pico, &addr); err != nil {
			log.Printf("xmr: row scan failed: %v", err)
			continue
		}
		if !payable(addr, pico) {
			continue
		}
		orders = append(orders, payableOrder{id: id, pico: pico, addr: addr.String})
	}

	if err := rows.Err(); err != nil {
		log.Printf("xmr: rows iteration error: %v", err)
	}
	log.Printf("xmr: poll selected %d payable orders", len(orders))
	if len(orders) == 0 {
		return nil
	}

	log.Printf("xmr: checking %d orders for payment", len(orders))

	confReq := 3
	if v := os.Getenv("XMR_CONFIRMATIONS_REQUIRED"); v != "" {
		if n, e := strconv.Atoi(v); e == nil && n > 0 {
			confReq = n
		}
	}
	for _, order := range orders {
		amt, txHash, conf, found, err := provider.ObservedAmount(ctx, order.id, order.addr)
		if err != nil {
			log.Printf("xmr: observe failed for order %s: %v", uuidString(order.id), err)
			continue
		}
		log.Printf("xmr: order %s observe found=%v amt=%d expected=%d conf=%d/%d",
			uuidString(order.id)[:8], found, amt, order.pico, conf, confReq)
		if !found {
			continue
		}
		if amt > order.pico {
			if _, err := pool.Exec(ctx, `UPDATE orders SET payment_flag='over', observed_piconero=$1 WHERE id=$2`, amt, order.id); err != nil {
				log.Printf("server: order state write failed: %v", err)
			}
			_ = notifyOrderEvent(ctx, pool, order.id, "overpaid", "")
			if err := EvaluateOrderOverpay(ctx, pool, provider, order.id, conf); err != nil {
				log.Printf("xmr: overpay evaluation failed for order %s: %v", uuidString(order.id), err)
			}
			continue
		}
		if amt < order.pico {
			if _, err := pool.Exec(ctx, `UPDATE orders SET payment_flag='under', observed_piconero=$1 WHERE id=$2`, amt, order.id); err != nil {
				log.Printf("server: order state write failed: %v", err)
			}
			_ = notifyOrderEvent(ctx, pool, order.id, "underpaid", "")
			continue
		}
		if conf < confReq {
			continue
		}

		// Payment confirmed! Transition via escrow state machine.
		next, err := Apply(StateAwaitingPayment, EventPaymentConfirmed)
		if err != nil {
			log.Printf("xmr: illegal transition for order %s: %v", uuidString(order.id), err)
			continue
		}

		// Update order status atomically. F-11: stamp paid_at on confirmation so
		// the cron's COALESCE(paid_at, created_at) measures the no-ship window
		// from actual payment, not order creation (a buyer who pays at hour 11
		// previously entered the 3-day refund clock almost immediately).
		_, err = pool.Exec(ctx, `
			UPDATE orders 
			SET status = $1, observed_piconero = $3, payment_flag = NULL, updated_at = now(),
			    paid_at = CASE WHEN $1 = 'in_escrow' THEN COALESCE(paid_at, now()) ELSE paid_at END
			WHERE id = $2 AND status = 'awaiting_payment'`, string(next), order.id, amt)
		if err != nil {
			log.Printf("xmr: update order failed: %v", err)
			continue
		}

		log.Printf("xmr: order %s payment confirmed (tx: %s)", uuidString(order.id), txHash)
		if err := notifyOrder(ctx, pool, order.id, "paid"); err != nil {
			log.Printf("xmr: order notify(paid) failed: %v", err)
		}
	}

	return nil
}

// cancelUnpayableOrders cancels address-less/amount-less orders per order and restores their
// stock; the previous bulk UPDATE silently discarded decremented inventory.
func cancelUnpayableOrders(ctx context.Context, pool *pgxpool.Pool) {
	rows, err := pool.Query(ctx, `SELECT id FROM orders WHERE status='awaiting_payment' AND (xmr_address IS NULL OR xmr_amount_piconero <= 0) AND created_at < now() - interval '5 minutes'`)
	if err != nil {
		log.Printf("xmr: unpayable order query failed: %v", sanitizedErr(err))
		return
	}
	var ids []pgtype.UUID
	for rows.Next() {
		var oid pgtype.UUID
		if rows.Scan(&oid) == nil {
			ids = append(ids, oid)
		}
	}
	rows.Close()
	for _, oid := range ids {
		if tag, err := pool.Exec(ctx, `UPDATE orders SET status='cancelled', updated_at=now() WHERE id=$1 AND status='awaiting_payment'`, oid); err == nil && tag.RowsAffected() == 1 {
			restoreOrderStock(ctx, pool, oid)
		}
	}
}
