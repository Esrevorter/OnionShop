package server

import "testing"

// A vendor whose profile predates the fee requirement was never issued an invoice, so
// requiring payment retroactively locks them out; a vendor created after the fee was
// set must still pay. Pins the grandfathering policy both directions.
func TestVendorFeeGrandfathering(t *testing.T) {
	pool, ctx := moneyPool(t)
	if _, err := pool.Exec(ctx, `INSERT INTO site_settings(key,value,updated_at)
		VALUES ('vendor_fee_usd_cents','60000',now())
		ON CONFLICT (key) DO UPDATE SET value='60000', updated_at=now()`); err != nil {
		t.Fatalf("set fee: %v", err)
	}
	_, vid, _ := cloneOrder(t, ctx, pool, "shipped")
	if _, err := pool.Exec(ctx, `DELETE FROM vendor_fee_payments WHERE vendor_id=$1`, vid); err != nil {
		t.Fatalf("clear fee rows: %v", err)
	}
	if _, err := pool.Exec(ctx, `UPDATE vendors SET created_at = now() - interval '400 days' WHERE id=$1`, vid); err != nil {
		t.Fatalf("backdate vendor: %v", err)
	}
	if !vendorFeeSettled(ctx, pool, vid) {
		t.Fatal("vendor predating the fee requirement must be settled (grandfathered)")
	}
	if _, err := pool.Exec(ctx, `UPDATE vendors SET created_at = now() + interval '1 day' WHERE id=$1`, vid); err != nil {
		t.Fatalf("postdate vendor: %v", err)
	}
	if vendorFeeSettled(ctx, pool, vid) {
		t.Fatal("vendor created after the fee was set must NOT be settled without payment")
	}
}
