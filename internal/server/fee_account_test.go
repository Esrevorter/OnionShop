package server

import (
	"testing"
)

// TestPlatformFeeAccountKind asserts migration 0032 correctly classifies
// the platform fee account as 'revenue'. If a future migration copies the
// kind from 'escrow' (which is 'asset') like 0030 did, this test will fail.
func TestPlatformFeeAccountKind(t *testing.T) {
	pool, ctx := moneyPool(t)
	var kind string
	if err := pool.QueryRow(ctx, `SELECT kind FROM accounts WHERE name='platform_fee'`).Scan(&kind); err != nil {
		t.Fatalf("missing platform_fee account: %v", err)
	}
	if kind != "revenue" {
		t.Fatalf("platform_fee account is '%s', must be 'revenue' to balance correctly", kind)
	}
}
