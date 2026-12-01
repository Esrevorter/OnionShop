package server

import (
	"testing"
	"time"
)

func TestSettlementFailsClosedWithoutTrustworthyRate(t *testing.T) {
	t.Setenv("XMR_USD_RATE", "")
	e := NewExchangeRates()
	if ok, _ := e.SettlementReady(); ok {
		t.Fatal("built-in default accepted as a settlement rate")
	}
	e.ApplyFeed(386.63, 0.918, 1.506, time.Now(), "test feed")
	if ok, _ := e.SettlementReady(); !ok {
		t.Fatal("fresh feed rejected")
	}
	e.ApplyFeed(386.63, 0.918, 1.506, time.Now().Add(-3*time.Hour), "test feed")
	if ok, _ := e.SettlementReady(); ok {
		t.Fatal("stale feed accepted")
	}
	t.Setenv("XMR_USD_RATE", "380")
	o := NewExchangeRates()
	if ok, _ := o.SettlementReady(); !ok {
		t.Fatal("explicit operator rate rejected")
	}
	o.ApplyFeed(999, 0.9, 1.5, time.Now(), "feed")
	o.mu.RLock()
	got := o.rates["XMR_USD"]
	o.mu.RUnlock()
	if got != 380 {
		t.Fatalf("operator override clobbered by feed: %v", got)
	}
}

func TestLockedXMRUSDReflectsStoredOrder(t *testing.T) {
	// $7.33333 invoice for 0.019 XMR implies ~$386/XMR, independent of today's feed.
	got := LockedXMRUSD(733, 19000000000)
	if got < 380 || got > 392 {
		t.Fatalf("locked rate = %.2f, want ~386", got)
	}
	if LockedXMRUSD(0, 10) != 0 || LockedXMRUSD(10, 0) != 0 {
		t.Fatal("zero inputs must yield 0, not a division artefact")
	}
}
