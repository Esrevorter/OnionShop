package server

import (
	"os"
	"strings"
	"testing"
	"time"
)

// U-57: the inspection window is eta_days + grace, with a clamped fallback.
// The 33-day deadline observed in rehearsal is a 30-day eta plus 3 days grace,
// not a defect and not an extension.
func TestFixme4U57AutoReleaseDeadline(t *testing.T) {
	now := time.Date(2026, 11, 24, 14, 49, 49, 0, time.UTC)
	for _, c := range []struct{ eta, wantDays int }{
		{30, 33}, {14, 17}, {1, 4}, {60, 63},
		{0, 17}, {61, 17}, {-5, 17}, // out of range -> fallback 14 + 3
	} {
		got := autoReleaseDeadline(now, c.eta)
		want := now.AddDate(0, 0, c.wantDays)
		if !got.Equal(want) {
			t.Fatalf("U-57: eta=%d want +%dd (%s), got %s", c.eta, c.wantDays, want, got)
		}
	}
	if escrowGraceDays != 3 {
		t.Fatalf("U-57: grace changed to %d — update the docs and this pin deliberately", escrowGraceDays)
	}
}

// U-57: the ship handler must use the single source, not a private duplicate.
func TestFixme4U57ShipUsesHelper(t *testing.T) {
	b, err := os.ReadFile("order_actions.go")
	if err != nil {
		t.Skip("source not reachable from test wd")
	}
	s := string(b)
	i := strings.Index(s, "func (a *App) handleOrderShip(")
	if i < 0 {
		t.Fatal("handleOrderShip missing")
	}
	j := strings.Index(s[i+10:], "\nfunc ")
	body := s[i:]
	if j >= 0 {
		body = s[i : i+10+j]
	}
	if !strings.Contains(body, "autoReleaseDeadline(time.Now(), etaDays)") {
		t.Fatal("U-57: ship must compute the deadline via autoReleaseDeadline")
	}
	if strings.Contains(body, "AddDate(") {
		t.Fatal("U-57: ship re-implements the window inline (duplicate logic)")
	}
}
