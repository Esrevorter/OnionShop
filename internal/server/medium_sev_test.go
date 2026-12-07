package server

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"strings"
	"testing"
)

func msrc(t *testing.T, n string) string {
	b, err := os.ReadFile(n)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestMediumPins(t *testing.T) {
	ah := msrc(t, "auth_handlers.go")
	if !strings.Contains(ah, "func (a *App) mergeGuestCart") || !strings.Contains(ah, "a.mergeGuestCart(ctx, a.sm.Token(ctx),") {
		t.Fatalf("guest cart must merge on login")
	}
	i := strings.Index(ah, "func (a *App) requireFriction")
	rf := ah[i:]
	j := strings.Index(rf[1:], "\nfunc ")
	if j >= 0 {
		rf = rf[:j+1]
	}
	if strings.Contains(rf, "PopString(ctx, pendingTokenKey)") {
		t.Fatalf("requireFriction must not destroy the pending token binding")
	}
	if strings.Contains(ah, "if false {") {
		t.Fatalf("sed corruption leftover in auth_handlers")
	}
	if !strings.Contains(msrc(t, "checkout_handlers.go"), "liveCart") {
		t.Fatalf("fail() must re-render corrected prices")
	}
	if !strings.Contains(msrc(t, "vendor_fee.go"), `tx2 == ""`) {
		t.Fatalf("vendor fee paid path must guard empty txid")
	}
	rl := msrc(t, "ratelimit.go")
	if !strings.Contains(rl, "sha256.Sum256") {
		t.Fatalf("rate-limit keys must use SHA-256")
	}
	sum := sha256.Sum256([]byte("probe"))
	if hashKey("probe") != hex.EncodeToString(sum[:])[:16] {
		t.Fatalf("hashKey must equal truncated SHA-256 hex")
	}
	pp := msrc(t, "payment_poller.go")
	if strings.Contains(pp, "expIDs") {
		t.Fatalf("12h expiry must have a single owner (cron), not the poller")
	}
	if !strings.Contains(msrc(t, "order_cron.go"), "restoreOrderStock(ctx, pool, id)") {
		t.Fatalf("cron cancel path must restore stock per order")
	}
	if !strings.Contains(msrc(t, "order_cron.go"), "COALESCE(paid_at, created_at)") {
		t.Fatalf("auto-release window must use paid_at")
	}
	if !strings.Contains(msrc(t, "../store/sessions.go"), "durable row saved") {
		t.Fatalf("mirror commit must be non-fatal")
	}
	if !strings.Contains(msrc(t, "vendor_handlers.go"), "ALERT: session invalidation after vendor approval failed") {
		t.Fatalf("approval invalidation must retry with ALERT")
	}
}
