package server

import (
	"context"
	"fmt"
	"log"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

func RunOrderCron(ctx context.Context, pool *pgxpool.Pool) error {
	now := time.Now().UTC()

	// 1. Auto-cancel awaiting_payment (12h timeout)
	rows, err := pool.Query(ctx, `SELECT id FROM orders WHERE status = 'awaiting_payment' AND created_at < $1`, now.Add(-12*time.Hour))
	if err != nil {
		return fmt.Errorf("server: query awaiting_payment: %w", err)
	}
	defer rows.Close()
	var toCancel []pgtype.UUID
	for rows.Next() {
		var id pgtype.UUID
		if err := rows.Scan(&id); err == nil {
			toCancel = append(toCancel, id)
		}
	}
	for _, id := range toCancel {
		_, err := pool.Exec(ctx, `UPDATE orders SET status='cancelled', cancelled_at=now(), updated_at=now() WHERE id=$1 AND status='awaiting_payment'`, id)
		if err != nil {
			log.Printf("server: auto-cancel order %s failed: %v", uuidString(id), err)
			continue
		}
		restoreOrderStock(ctx, pool, id)
		_ = notifyOrderEvent(ctx, pool, id, "cancelled", "")
		log.Printf("server: auto-cancelled order %s (payment timeout)", uuidString(id))
	}

	// 2. Auto-cancel in_escrow (no-ship after 3 days)
	rows2, err := pool.Query(ctx, `SELECT id FROM orders WHERE status = 'in_escrow' AND COALESCE(paid_at, created_at) < $1`, now.Add(-3*24*time.Hour))
	if err != nil {
		return fmt.Errorf("server: query in_escrow: %w", err)
	}
	defer rows2.Close()
	var toRefund []pgtype.UUID
	for rows2.Next() {
		var id pgtype.UUID
		if err := rows2.Scan(&id); err == nil {
			toRefund = append(toRefund, id)
		}
	}
	for _, id := range toRefund {
		// Money first: a failed broadcast must leave the order in escrow so the
		// next cron pass retries, never a "refunded" row with no funds returned.
		if err := refundOrder(ctx, pool, NewMoneroProvider(), id); err != nil {
			log.Printf("server: auto-refund order %s failed (will retry): %v", uuidString(id), err)
			continue
		}
		if _, err := pool.Exec(ctx, `UPDATE orders SET status='refunded', updated_at=now() WHERE id=$1 AND status='in_escrow'`, id); err != nil {
			log.Printf("server: auto-refund state write failed for order %s: %v", uuidString(id), err)
			continue
		}
		log.Printf("server: auto-refunded order %s (no-ship)", uuidString(id))
	}

	// 3. Auto-release shipped (unless disputed)
	rows3, err := pool.Query(ctx, `SELECT id, vendor_id, xmr_amount_piconero FROM orders WHERE status = 'shipped' AND auto_release_at IS NOT NULL AND auto_release_at < $1`, now)
	if err != nil {
		return fmt.Errorf("server: query shipped: %w", err)
	}
	defer rows3.Close()
	var toRelease []struct {
		id, vid pgtype.UUID
		pico    int64
	}
	for rows3.Next() {
		var id, vid pgtype.UUID
		var pico int64
		if err := rows3.Scan(&id, &vid, &pico); err == nil {
			toRelease = append(toRelease, struct {
				id, vid pgtype.UUID
				pico    int64
			}{id, vid, pico})
		}
	}
	for _, rel := range toRelease {
		var disputeCount int
		// F-09: fail closed. If the dispute-count read errors we cannot prove no
		// dispute is open — skip this order this pass rather than auto-releasing
		// funds a customer may be disputing.
		if derr := pool.QueryRow(ctx, `SELECT COUNT(*) FROM disputes WHERE order_id=$1 AND resolution IS NULL`, rel.id).Scan(&disputeCount); derr != nil {
			log.Printf("ALERT server: dispute-count query failed for order %s, skipping auto-release: %v", uuidString(rel.id), sanitizedErr(derr))
			continue
		}
		if disputeCount > 0 {
			log.Printf("server: skipping auto-release for order %s (open dispute)", uuidString(rel.id))
			continue
		}
		// Credit the vendor BEFORE flipping state; idempotent ledger keys make a
		// retry safe, whereas a discarded error silently unpaid the vendor.
		if err := PostEscrowRelease(ctx, pool, rel.vid, rel.id, rel.pico); err != nil {
			log.Printf("server: auto-release ledger post failed for order %s (will retry): %v", uuidString(rel.id), err)
			continue
		}
		if _, err := pool.Exec(ctx, `UPDATE orders SET status='released', released_at=now(), updated_at=now() WHERE id=$1 AND status='shipped'`, rel.id); err != nil {
			log.Printf("server: auto-release order %s failed: %v", uuidString(rel.id), err)
			continue
		}
		_ = notifyOrderEvent(ctx, pool, rel.id, "released", "Auto-released after inspection window.")
		log.Printf("server: auto-released order %s", uuidString(rel.id))
	}
	return nil
}

var onceStartOrderCron sync.Once

func StartOrderCron(ctx context.Context, pool *pgxpool.Pool) {
	onceStartOrderCron.Do(func() {
		t := time.NewTicker(1 * time.Hour)
		defer t.Stop()
		var lastRetention time.Time
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				if err := RunOrderCron(ctx, pool); err != nil {
					log.Printf("server: order cron failed: %v", err)
				}
				if time.Since(lastRetention) >= 24*time.Hour {
					lastRetention = time.Now()
					rep, err := RunRetention(ctx, pool, RetentionDays())
					if err != nil {
						log.Printf("server: retention failed: %v", err)
					} else if rep.Orders+rep.Messages+rep.Logins > 0 {
						log.Printf("server: retention purged order-plaintext=%d messages=%d logins=%d", rep.Orders, rep.Messages, rep.Logins)
					}
				}
			}
		}

	})
}
