package server

import "testing"

func TestOverpayConfirmationsTiers(t *testing.T) {
	cfg := DefaultOverpayConfig()
	cases := []struct {
		net  int64
		want int
	}{
		{1, 3}, {100000000000, 3}, {100000000001, 5},
		{1000000000000, 5}, {1000000000001, 10},
		{10000000000000, 10}, {10000000000001, 20},
	}
	for _, c := range cases {
		if got := cfg.ConfirmationsFor(c.net); got != c.want {
			t.Fatalf("net=%d conf=%d want %d", c.net, got, c.want)
		}
	}
}

func TestOverpayNetAfterFeeMargin(t *testing.T) {
	got := OverpayNetAfterFee(10000000000, 100000000, 12000)
	if got != 10000000000-120000000 {
		t.Fatalf("net=%d want %d", got, 10000000000-120000000)
	}
	if OverpayNetAfterFee(100, 1000, 12000) != 0 {
		t.Fatal("net must clamp at 0 when fee exceeds gross")
	}
}

func TestOverpayDecisionTable(t *testing.T) {
	cfg := DefaultOverpayConfig()
	fee := int64(100000000)
	cases := []struct {
		name               string
		gross, dust, daily int64
		enabled            bool
		wantAction         string
		wantNet            int64
	}{
		{"kill switch", 10000000000, 0, 0, false, "hold", 0},
		{"no excess", 0, 0, 0, true, "hold", 0},
		{"dust accumulates", 1000000000, 0, 0, true, "accumulate", 0},
		{"dust sweep crosses min", 1000000000, 5000000000, 0, true, "auto", 6000000000 - 120000000},
		{"above auto cap -> proposal", 2000000000000, 0, 0, true, "proposal", 2000000000000 - 120000000},
		{"daily cap -> proposal", 100000000000, 0, 9950000000000, true, "proposal", 100000000000 - 120000000},
		{"normal auto", 100000000000, 0, 0, true, "auto", 100000000000 - 120000000},
	}
	for _, c := range cases {
		cfg.Enabled = c.enabled
		d := DecideOverpayRefund(c.gross, fee, c.dust, c.daily, cfg)
		if d.Action != c.wantAction || d.SendPiconero != c.wantNet {
			t.Fatalf("%s: got %s/%d want %s/%d (%s)", c.name, d.Action, d.SendPiconero, c.wantAction, c.wantNet, d.Reason)
		}
	}
}
