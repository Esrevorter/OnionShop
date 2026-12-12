package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// alertPool is wired at startup so any emit site can raise an operator-visible
// alert without threading a pool through every call chain (U-27).
var alertPool *pgxpool.Pool

func SetAlertPool(p *pgxpool.Pool) { alertPool = p }

// alertf logs with the historical prefix AND persists to operator_alerts so the
// queue survives log rotation. Dedupe: same kind+message inside 10 minutes updates
// nothing and inserts nothing (a poller must not flood the queue).
func alertf(severity, kind, format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	prefix := "ALERT: "
	if severity == "critical" {
		prefix = "MONEY INVARIANT VIOLATED: "
	}
	log.Print(prefix + msg)
	if alertPool == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	sum := sha256.Sum256([]byte(kind + "|" + msg))
	key := hex.EncodeToString(sum[:16])
	_, err := alertPool.Exec(ctx, `
		INSERT INTO operator_alerts (severity, kind, message, dedupe_key)
		SELECT $1,$2,$3,$4
		WHERE NOT EXISTS (
		  SELECT 1 FROM operator_alerts
		  WHERE dedupe_key=$4 AND created_at > now() - interval '10 minutes')`,
		severity, kind, msg, key)
	if err != nil {
		alertf("high", "ops", "alert persistence failed (queue blind): %v", sanitizedErr(err))
	}
}

// alertOnce raises an operator alert that stays singular until acknowledged.
// alertf dedupes only within 10 minutes, so an hourly cron retrying a stuck
// refund would emit ~24 rows a day. Money failures must be loud but not noisy:
// one unacked row per stable key, and a fresh row only after an operator acks.
func alertOnce(severity, kind, key, format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	log.Print("ALERT: " + msg)
	if alertPool == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	sum := sha256.Sum256([]byte(kind + "|" + key))
	dk := hex.EncodeToString(sum[:16])
	if _, err := alertPool.Exec(ctx, `
		INSERT INTO operator_alerts (severity, kind, message, dedupe_key)
		SELECT $1,$2,$3,$4
		WHERE NOT EXISTS (
		  SELECT 1 FROM operator_alerts WHERE dedupe_key=$4 AND acked_at IS NULL)`,
		severity, kind, msg, dk); err != nil {
		log.Printf("server: alertOnce persistence failed (queue blind): %v", sanitizedErr(err))
	}
}
