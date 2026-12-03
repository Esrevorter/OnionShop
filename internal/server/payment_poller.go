package server

import (
	"strconv"
	"fmt"
	"os"
	"context"
	"log"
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

func pollPayments(ctx context.Context, pool *pgxpool.Pool, provider MoneroProvider) error {
	expRows, _ := pool.Query(ctx, `SELECT id FROM orders WHERE status='awaiting_payment' AND created_at <= now() - interval '12 hours'`)
	var expIDs []pgtype.UUID
	if expRows != nil { for expRows.Next() { var e pgtype.UUID; if expRows.Scan(&e)==nil { expIDs=append(expIDs,e) } }; expRows.Close() }
	if len(expIDs)>0 {
		if _, err := pool.Exec(ctx, `UPDATE orders SET status='cancelled', updated_at=now() WHERE status='awaiting_payment' AND created_at <= now() - interval '12 hours'`); err != nil {
			log.Printf("server: order state write failed: %v", err)
		}
		for _, e := range expIDs { _ = notifyOrderEvent(ctx, pool, e, "cancelled", "") }
	}
	// Find orders awaiting payment
	rows, err := pool.Query(ctx, `
		SELECT id, xmr_amount_piconero, xmr_address 
		FROM orders 
		WHERE status = 'awaiting_payment' 
		AND created_at > now() - interval '12 hours'`)
	if err != nil {
		return fmt.Errorf("query awaiting orders: %w", err)
	}
	defer rows.Close()
	
	var orders []struct{
		id pgtype.UUID
		pico int64
		addr string
	}
	for rows.Next() {
		var o struct{
			id pgtype.UUID
			pico int64
			addr string
		}
		if err := rows.Scan(&o.id, &o.pico, &o.addr); err == nil {
			orders = append(orders, o)
		}
	}
	
	if len(orders) == 0 {
		return nil
	}
	
	log.Printf("xmr: checking %d orders for payment", len(orders))
	
	confReq := 3
	if v := os.Getenv("XMR_CONFIRMATIONS_REQUIRED"); v != "" { if n, e := strconv.Atoi(v); e == nil && n > 0 { confReq = n } }
	for _, order := range orders {
		amt, txHash, conf, found, err := provider.ObservedAmount(ctx, order.id, order.addr)
		if err != nil { log.Printf("xmr: observe failed for order %s: %v", uuidString(order.id), err); continue }
		log.Printf("xmr: order %s observe found=%v amt=%d expected=%d conf=%d/%d",
			uuidString(order.id)[:8], found, amt, order.pico, conf, confReq)
		if !found { continue }
		if amt > order.pico {
			if _, err := pool.Exec(ctx, `UPDATE orders SET payment_flag='over', observed_piconero=$1 WHERE id=$2`, amt, order.id); err != nil {
				log.Printf("server: order state write failed: %v", err)
			}
			_ = notifyOrderEvent(ctx, pool, order.id, "overpaid", "")
			continue
		}
		if amt < order.pico {
			if _, err := pool.Exec(ctx, `UPDATE orders SET payment_flag='under', observed_piconero=$1 WHERE id=$2`, amt, order.id); err != nil {
				log.Printf("server: order state write failed: %v", err)
			}
			_ = notifyOrderEvent(ctx, pool, order.id, "underpaid", "")
			continue
		}
		if conf < confReq { continue }
		
		// Payment confirmed! Transition via escrow state machine.
		next, err := Apply(StateAwaitingPayment, EventPaymentConfirmed)
		if err != nil {
			log.Printf("xmr: illegal transition for order %s: %v", uuidString(order.id), err)
			continue
		}
		
		// Update order status atomically
		_, err = pool.Exec(ctx, `
			UPDATE orders 
			SET status = $1, observed_piconero = $3, payment_flag = NULL, updated_at = now()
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
