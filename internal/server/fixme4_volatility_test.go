package server

import (
	"testing"
	"time"
)

func TestFixme4U29BreakerGrammar(t *testing.T) {
	now := time.Now()
	mk := func(rates ...float64) []fxSample {
		var s []fxSample
		for i, r := range rates {
			s = append(s, fxSample{at: now.Add(-time.Duration(len(rates)-i) * time.Minute), rate: r})
		}
		return s
	}
	if m := windowMovePct(mk(100, 109), 15*time.Minute, now); m < 8.9 || m > 9.1 {
		t.Fatalf("U-29: window move wrong: %f", m)
	}
	if m := windowMovePct(mk(100, 109), 30*time.Second, now); m != 0 {
		t.Fatalf("U-29: old samples must fall out of window: %f", m)
	}
	if a, _ := evaluateBreaker(9, 8, 4, breakerState{}, 5, false); a != "trip" {
		t.Fatalf("U-29: 9%% move must trip, got %q", a)
	}
	if a, _ := evaluateBreaker(7, 8, 4, breakerState{}, 5, false); a != "hold" {
		t.Fatalf("U-29: below trip must hold, got %q", a)
	}
	st := breakerState{}
	for i := 0; i < 4; i++ {
		a, ns := evaluateBreaker(3, 8, 4, st, 5, true)
		if a != "hold" {
			t.Fatalf("U-29: hysteresis resumed early at tick %d", i)
		}
		st = ns
	}
	if a, _ := evaluateBreaker(3, 8, 4, st, 5, true); a != "resume" {
		t.Fatalf("U-29: fifth calm tick must resume, got %q", a)
	}
	if a, _ := evaluateBreaker(3, 8, 4, breakerState{calm: 4}, 5, false); a != "hold" {
		t.Fatalf("U-29: manual pause must never auto-resume, got %q", a)
	}
}
