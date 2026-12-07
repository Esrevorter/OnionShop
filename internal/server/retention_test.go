package server

import (
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
)

// Retention must age out ONLY terminal-order plaintext. Live orders, recent
// orders and the ledger are invariant — that is the whole safety contract.
func TestRetentionPurgesOnlyAgedTerminalPlaintext(t *testing.T) {
	pool, ctx := moneyPool(t)
	oldID, _, _ := cloneOrder(t, ctx, pool, "released")
	recentID, _, _ := cloneOrder(t, ctx, pool, "released")
	liveID, _, _ := cloneOrder(t, ctx, pool, "in_escrow")
	aged := time.Now().UTC().AddDate(0, 0, -400)
	fresh := time.Now().UTC().AddDate(0, 0, -1)
	set := func(id pgtype.UUID, at time.Time, secret string) {
		if _, err := pool.Exec(ctx, `UPDATE orders SET shipping_ciphertext=$2, refund_address=$3,
			released_at=$4, cancelled_at=NULL, updated_at=$4 WHERE id=$1`, id, secret, "4REFUNDADDR", at); err != nil {
			t.Fatalf("seed %s: %v", uuidString(id), err)
		}
	}
	set(oldID, aged, "OLD-SECRET")
	set(recentID, fresh, "RECENT-SECRET")
	set(liveID, aged, "LIVE-SECRET")
	if _, err := pool.Exec(ctx, `UPDATE orders SET released_at=NULL WHERE id=$1`, liveID); err != nil {
		t.Fatalf("clear live released_at: %v", err)
	}
	var ledgerBefore int
	_ = pool.QueryRow(ctx, `SELECT count(*) FROM ledger_entries`).Scan(&ledgerBefore)

	if _, err := RunRetention(ctx, pool, 180); err != nil {
		t.Fatalf("RunRetention: %v", err)
	}
	get := func(id pgtype.UUID) string {
		var s string
		_ = pool.QueryRow(ctx, `SELECT COALESCE(shipping_ciphertext,'') FROM orders WHERE id=$1`, id).Scan(&s)
		return s
	}
	if get(oldID) == "OLD-SECRET" {
		t.Error("aged terminal order plaintext survived retention")
	}
	if get(recentID) != "RECENT-SECRET" {
		t.Error("recent order plaintext was purged early")
	}
	if get(liveID) != "LIVE-SECRET" {
		t.Error("live (in_escrow) order plaintext was purged")
	}
	var addr string
	_ = pool.QueryRow(ctx, `SELECT COALESCE(refund_address,'') FROM orders WHERE id=$1`, liveID).Scan(&addr)
	if addr != "4REFUNDADDR" {
		t.Error("live order refund address was purged")
	}
	var ledgerAfter int
	_ = pool.QueryRow(ctx, `SELECT count(*) FROM ledger_entries`).Scan(&ledgerAfter)
	if ledgerBefore != ledgerAfter {
		t.Errorf("ledger rows changed: %d -> %d", ledgerBefore, ledgerAfter)
	}
}
