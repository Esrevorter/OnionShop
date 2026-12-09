package server

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
)

func TestFixme4U02Ambiguous(t *testing.T) {
	if !AmbiguousBroadcast(context.DeadlineExceeded) {
		t.Fatalf("U-02: deadline must be ambiguous")
	}
	if !AmbiguousBroadcast(errors.New("rpc call failed: unexpected EOF")) {
		t.Fatalf("U-02: EOF must be ambiguous")
	}
	if AmbiguousBroadcast(errors.New("rpc error -4: no wallet")) {
		t.Fatalf("U-02: wallet refusal must be retry-safe")
	}
	if AmbiguousBroadcast(errors.New("dial tcp: connection refused")) {
		t.Fatalf("U-02: dial refusal must be retry-safe")
	}
}

func TestFixme4U06Truthiness(t *testing.T) {
	for _, v := range []string{"", "0", "1", "true", "yes", "TRUE"} {
		t.Setenv("CAPTCHA_TEXT_ALT", v)
		_, gateAlt := rehearsalFeaturesActive()
		if gateAlt != captchaTextAlt() {
			t.Fatalf("U-06: gate and feature disagree for %q", v)
		}
	}
}

func TestFixme4G2Pins(t *testing.T) {
	w, err := os.ReadFile("withdrawal_handlers.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(w), "if serr != nil && AmbiguousBroadcast(serr)") {
		t.Fatalf("U-02: withdrawal must not revert an ambiguous claim")
	}
	o, err := os.ReadFile("overpay_store.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(o), "broadcast_unknown") {
		t.Fatalf("U-02: overpay ambiguous reason missing")
	}
	n, err := os.ReadFile("order_notifications.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(n), "refund_unknown") {
		t.Fatalf("U-02: refund ambiguous marker missing")
	}
	x, err := os.ReadFile("xmr_provider.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(x), "rpc: HTTP status %d") || !strings.Contains(string(x), "io.LimitReader(resp.Body, 1<<20)") {
		t.Fatalf("U-05: status/limit missing")
	}
}
