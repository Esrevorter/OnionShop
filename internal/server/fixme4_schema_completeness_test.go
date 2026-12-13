package server

import (
	"fmt"
	"testing"
	"time"
)

// U-67: the migration chain must produce a schema the AUTH CODE can actually use.
// Three users columns (totp_secret/totp_enabled/backup_codes) and site_stats
// existed only in the dev database, so every login on a fresh install failed with
// 'column "totp_secret" does not exist'. Nothing in CI drove PGAuthStore against a
// migrations-only schema, so the gap survived. This does exactly that.
func TestFixme4U67FreshChainSupportsAuthAndStats(t *testing.T) {
	pool, ctx := moneyPool(t)
	sfx := fmt.Sprintf("%d", time.Now().UnixNano())
	name := "u67auth" + sfx
	if _, err := pool.Exec(ctx, `INSERT INTO users (username,password_hash,role,status)
		VALUES ($1,'not-a-real-hash','customer','active')`, name); err != nil {
		t.Fatalf("U-67: user fixture: %v", err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(ctx, `DELETE FROM users WHERE username=$1`, name) })

	// The REAL store, the REAL query — not a hand-written approximation.
	u, err := NewPGAuthStore(pool).AuthUserByUsername(ctx, name)
	if err != nil {
		t.Fatalf("U-67: fresh-chain auth query failed (migration chain incomplete): %v", err)
	}
	if u == nil || u.Username != name || u.Role != "customer" {
		t.Fatalf("U-67: unexpected auth record: %+v", u)
	}
	if u.TOTPEnabled {
		t.Fatal("U-67: totp_enabled must default to false")
	}
	if _, err := pool.Exec(ctx, `UPDATE users SET totp_secret='JBSWY3DPEHPK3PXP', totp_enabled=true, backup_codes='a,b' WHERE username=$1`, name); err != nil {
		t.Fatalf("U-67: TOTP columns not writable: %v", err)
	}
	u2, err := NewPGAuthStore(pool).AuthUserByUsername(ctx, name)
	if err != nil || !u2.TOTPEnabled || u2.TOTPSecret == "" || u2.BackupCodes == "" {
		t.Fatalf("U-67: TOTP round-trip failed: %+v err=%v", u2, err)
	}

	_, vid := u62Party(t, pool)
	if _, err := pool.Exec(ctx, `INSERT INTO site_stats (day,vendor_id,metric,count)
		VALUES (CURRENT_DATE,$1::uuid,'shop_views',1)
		ON CONFLICT (day,vendor_id,metric) DO UPDATE SET count=site_stats.count+1`, vid); err != nil {
		t.Fatalf("U-67: site_stats write failed (table missing from chain?): %v", err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(ctx, `DELETE FROM site_stats WHERE vendor_id=$1::uuid`, vid) })
	var n int
	if err := pool.QueryRow(ctx, `SELECT count FROM site_stats WHERE day=CURRENT_DATE AND vendor_id=$1::uuid AND metric='shop_views'`, vid).Scan(&n); err != nil || n != 1 {
		t.Fatalf("U-67: site_stats read-back = %d err=%v", n, err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO site_stats (day,vendor_id,metric,count) VALUES (CURRENT_DATE,$1::uuid,'bogus',1)`, vid); err == nil {
		t.Fatal("U-67: site_stats metric CHECK not enforced")
	}
}
