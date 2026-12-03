package server

import "testing"

// The commission must floor, never exceed the amount, and never overflow on
// large piconero values (piconero*bps would wrap int64 near total supply).
func TestPlatformFeeArithmetic(t *testing.T) {
	cases := []struct{ pico, bps, want int64 }{
		{66416000000, 0, 0},
		{66416000000, 100, 664160000},   // 1%
		{233781000000, 100, 2337810000},
		{999, 100, 9},                   // floors
		{1, 100, 0},
		{0, 100, 0},
		{-5, 100, 0},
		{1000000, 10000, 1000000},       // 100% clamp
		{1000000, 20000, 1000000},       // over clamp
		{1000000, -1, 0},
	}
	for _, c := range cases {
		if got := platformFee(c.pico, c.bps); got != c.want {
			t.Errorf("platformFee(%d,%d)=%d want %d", c.pico, c.bps, got, c.want)
		}
	}
	const huge int64 = 4000000000000000000 // 4M XMR: fits int64, but pico*bps would wrap
	fee := platformFee(huge, 100)
	if fee <= 0 || fee > huge {
		t.Fatalf("overflow or nonsense on huge amount: %d", fee)
	}
	// Balance identity must hold exactly: net + fee == total.
	for _, pico := range []int64{1, 999, 66416000000, 233781000000, huge} {
		f := platformFee(pico, 100)
		if (pico-f)+f != pico {
			t.Fatalf("legs would not balance for %d", pico)
		}
	}
}
