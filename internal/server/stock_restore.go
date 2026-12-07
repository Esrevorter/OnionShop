package server

import (
	"context"
	"log"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

// restoreOrderStock returns reserved units to the listings exactly once. The
// claim (stock_restored) is taken in the same transaction as the increments, so
// concurrent cron/admin/buyer paths cannot double-restock.
func restoreOrderStock(ctx context.Context, pool *pgxpool.Pool, orderID pgtype.UUID) {
	if pool == nil {
		return
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		return
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var claimed bool
	if err := tx.QueryRow(ctx, `
		UPDATE orders SET stock_restored=true
		WHERE id=$1 AND stock_restored=false
		RETURNING true`, orderID).Scan(&claimed); err != nil || !claimed {
		if err != nil {
			log.Printf("server: stock restore claim scan failed (DB down?): %v", sanitizedErr(err))
		}
		return // already restored (or unknown order)
	}
	if _, err := tx.Exec(ctx, `
		UPDATE products p SET stock = p.stock + oi.qty, updated_at=now()
		FROM order_items oi
		WHERE oi.order_id=$1 AND oi.product_id = p.id`, orderID); err != nil {
		log.Printf("server: stock restore failed for order %s: %v", uuidString(orderID), err)
		return
	}
	if err := tx.Commit(ctx); err != nil {
		log.Printf("server: stock restore commit failed for order %s: %v", uuidString(orderID), err)
	}
}
