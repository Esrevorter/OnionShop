package server

import (
	"os"
	"strings"
	"testing"
)

func TestFixme2N14toN18O01Pins(t *testing.T) {
	ph, err := os.ReadFile("product_handlers.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(ph), "N-14: never fall back to a deterministic zero-hex name") || !strings.Contains(string(ph), "N-14: CSPRNG failure must abort") {
		t.Fatalf("N-14: CSPRNG failure must abort the upload")
	}
	th, err := os.ReadFile("thumb.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(th), "maxDecodePixels = 2048 * 2048") {
		t.Fatalf("N-15: decode ceiling must be lowered")
	}
	k, err := os.ReadFile("checkout_handlers.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(k), "if qty > 999 {") {
		t.Fatalf("N-16: qty must be clamped")
	}
	ct, err := os.ReadFile("cart.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(ct), "cart exceeds 64 distinct items") {
		t.Fatalf("N-16: distinct-item cap missing")
	}
	pg, err := os.ReadFile("pages.go")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(pg), "ref := r.Referer()") {
		t.Fatalf("N-17: unchecked referer redirect remains")
	}
	d, err := os.ReadFile("dispute_handlers.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(d), "len(body) > 8000") || !strings.Contains(string(d), "ds, ok := a.vendor.(DisputeStore)\n\tif !ok {") {
		t.Fatalf("N-18: body cap / fail-closed store missing")
	}
	ah, err := os.ReadFile("auth_handlers.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(ah), "func StartBackgroundWorkers") || strings.Contains(string(ah), "go StartOrderCron(appLifecycleCtx, pool)") {
		t.Fatalf("O-01: workers must start from bootstrap, not registration")
	}
	mn, err := os.ReadFile("../../cmd/onionshop/main.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(mn), "server.StartBackgroundWorkers(ctx, pool)") {
		t.Fatalf("O-01: bootstrap must call StartBackgroundWorkers")
	}
}
