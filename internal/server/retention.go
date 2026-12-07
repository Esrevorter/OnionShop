package server

import (
	"context"
	"log"
	"os"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Retention reduces the site's plaintext footprint. It NEVER touches ledger
// rows, accounts, withdrawals, dispute records, or orders that are still live
// or under an open dispute: those are money and evidence, not clutter.
const defaultRetentionDays = 180

func RetentionDays() int {
	if v := os.Getenv("RETENTION_DAYS"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 {
			return n
		}
	}
	return defaultRetentionDays
}

type RetentionReport struct{ Orders, Messages, Logins int64 }

func nullableSentinel(ctx context.Context, pool *pgxpool.Pool, column string) any {
	var n string
	_ = pool.QueryRow(ctx, `SELECT is_nullable FROM information_schema.columns
		WHERE table_name='orders' AND column_name=$1`, column).Scan(&n)
	if n == "YES" {
		return nil
	}
	return ""
}

func RunRetention(ctx context.Context, pool *pgxpool.Pool, days int) (RetentionReport, error) {
	var rep RetentionReport
	if pool == nil || days <= 0 {
		return rep, nil
	}
	cutoff := time.Now().UTC().AddDate(0, 0, -days)
	terminal := `status IN ('released','refunded','cancelled')
		AND COALESCE(released_at, cancelled_at, updated_at) < $2
		AND NOT EXISTS (SELECT 1 FROM disputes d WHERE d.order_id = orders.id AND d.resolution IS NULL)`

	for _, col := range []string{"shipping_ciphertext", "refund_address"} {
		sent := nullableSentinel(ctx, pool, col)
		tag, err := pool.Exec(ctx, `UPDATE orders SET `+col+`=$1
			WHERE `+terminal+` AND `+col+` IS DISTINCT FROM $1`, sent, cutoff)
		if err != nil {
			log.Printf("server: retention %s failed: %v", col, err)
			continue
		}
		rep.Orders += tag.RowsAffected()
	}

	// Messages: only aged threads whose order is terminal (or absent) and with
	// no open dispute. dispute_messages is deliberately never touched.
	tag, err := pool.Exec(ctx, `DELETE FROM messages m
		WHERE m.created_at < $1
		  AND NOT EXISTS (
		    SELECT 1 FROM threads t JOIN orders o ON o.id = t.order_ref
		    WHERE t.id = m.thread_id
		      AND (o.status NOT IN ('released','refunded','cancelled')
		           OR EXISTS (SELECT 1 FROM disputes d WHERE d.order_id=o.id AND d.resolution IS NULL)))`, cutoff)
	if err != nil {
		log.Printf("server: retention messages failed: %v", err)
	} else {
		rep.Messages = tag.RowsAffected()
	}

	var exists bool
	_ = pool.QueryRow(ctx, `SELECT to_regclass('public.login_history') IS NOT NULL`).Scan(&exists)
	if exists {
		tag, err := pool.Exec(ctx, `DELETE FROM login_history WHERE occurred_at < $1`, cutoff)
		if err != nil {
			log.Printf("server: retention login_history failed: %v", err)
		} else {
			rep.Logins = tag.RowsAffected()
		}
	}
	return rep, nil
}

var _ pgtype.UUID
