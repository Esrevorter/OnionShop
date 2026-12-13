package server

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// u62Party creates a buyer and an approved vendor owned by a DIFFERENT user, so
// tests never borrow FK values from rehearsal rows and never create a self-trade
// (threads_check requires participant_a < participant_b, which a self-trade
// violates). Cleanup is registered here so it runs AFTER the caller's own
// fixture cleanups (t.Cleanup is LIFO).
func u62Party(t *testing.T, p *pgxpool.Pool) (buyerID, vendorID string) {
	t.Helper()
	ctx := context.Background()
	sfx := fmt.Sprintf("%d", time.Now().UnixNano())
	var ownerID string
	if err := p.QueryRow(ctx, `INSERT INTO users (username,password_hash,role,status)
		VALUES ($1,'fixture-not-a-real-hash','vendor','active') RETURNING id::text`,
		"u62own"+sfx).Scan(&ownerID); err != nil {
		t.Fatalf("u62Party: owner: %v", err)
	}
	if err := p.QueryRow(ctx, `INSERT INTO users (username,password_hash,role,status)
		VALUES ($1,'fixture-not-a-real-hash','customer','active') RETURNING id::text`,
		"u62buy"+sfx).Scan(&buyerID); err != nil {
		t.Fatalf("u62Party: buyer: %v", err)
	}
	if err := p.QueryRow(ctx, `INSERT INTO vendors (user_id,shop_name,approved)
		VALUES ($1::uuid,$2,true) RETURNING id::text`, ownerID, "u62shop"+sfx).Scan(&vendorID); err != nil {
		t.Fatalf("u62Party: vendor: %v", err)
	}
	t.Cleanup(func() {
		_, _ = p.Exec(ctx, `DELETE FROM vendors WHERE id=$1::uuid`, vendorID)
		_, _ = p.Exec(ctx, `DELETE FROM users WHERE id=$1::uuid`, buyerID)
		_, _ = p.Exec(ctx, `DELETE FROM users WHERE id=$1::uuid`, ownerID)
	})
	return buyerID, vendorID
}
