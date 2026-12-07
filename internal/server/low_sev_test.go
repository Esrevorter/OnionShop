package server

import (
	"math"
	"os"
	"strings"
	"testing"
)

func lsrc(t *testing.T, n string) string {
	b, err := os.ReadFile(n)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestLowPins(t *testing.T) {
	if absPiconero(math.MinInt64) != math.MaxInt64 {
		t.Fatalf("MinInt64 must clamp, not wrap")
	}
	if absPiconero(-5) != 5 || absPiconero(5) != 5 {
		t.Fatalf("absPiconero sign handling")
	}
	if itoa(0) != "0" || itoa(-12) != "12" {
		t.Fatalf("itoa must terminate for zero/negative")
	}
	if !strings.Contains(lsrc(t, "captcha.go"), "seed == 0") {
		t.Fatalf("xorshift seed needs nonzero guard")
	}
	if !strings.Contains(lsrc(t, "captcha.go"), "modulo bias") {
		t.Fatalf("modulo bias must be documented")
	}
	if !strings.Contains(lsrc(t, "fx_live.go"), "liveRatesOnce") {
		t.Fatalf("StartLiveRates must be once-guarded")
	}
	if strings.Contains(lsrc(t, "exchange_rates.go"), "TODO") {
		t.Fatalf("FetchRates stub must be gone")
	}
}
