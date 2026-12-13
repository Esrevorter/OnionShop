package server

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

func quote(at time.Time, rate float64) []byte {
	return []byte(fmt.Sprintf(`{"xmr_usd":%f,"eur_usd":0.92,"aud_usd":1.52,"at":%d,"source":"ci-rehearsal"}`, rate, at.Unix()))
}

func setting(ctx context.Context, p *pgxpool.Pool, k, v string) {
	setSetting(ctx, p, k, v)
}

func flag(ctx context.Context, p *pgxpool.Pool, k string) string {
	var v string
	_ = p.QueryRow(ctx, `SELECT value FROM site_settings WHERE key=$1`, k).Scan(&v)
	return v
}

// U-34: deterministic breaker regression — inject quotes, assert trip, manual
// protection, and hysteresis resume, all against the clone with no sleeps.
func TestFixme4U34BreakerTripResumeCI(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL unset")
	}
	ctx := context.Background()
	p, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Skipf("clone unreachable: %v", err)
	}
	defer p.Close()
	SetAlertPool(p)
	defer SetAlertPool(nil)
	for k, v := range map[string]string{"volatility_trip_pct": "8", "volatility_resume_pct": "4", "volatility_window_min": "15", "volatility_calm_ticks": "2", "maintenance": "off", "maintenance_auto": "off", "maintenance_reason": "", "maintenance_message": ""} {
		setting(ctx, p, k, v)
	}
	defer func() {
		for _, k := range []string{"volatility_trip_pct", "volatility_resume_pct", "volatility_window_min", "volatility_calm_ticks"} {
			_, _ = p.Exec(ctx, `DELETE FROM site_settings WHERE key=$1`, k)
		}
		_, _ = p.Exec(ctx, `DELETE FROM operator_alerts WHERE message LIKE 'volatility breaker%'`)
		setting(ctx, p, "maintenance", "off")
		setting(ctx, p, "maintenance_auto", "off")
		setting(ctx, p, "maintenance_reason", "")
	}()
	a := &App{}
	var samples []fxSample
	st := breakerState{}
	var lastAt time.Time
	now := time.Now()
	ingestRatesFeed(quote(now.Add(-2*time.Minute), 300))
	a.volatilityTick(ctx, p, &samples, &st, &lastAt)
	if flag(ctx, p, "maintenance") != "off" {
		t.Fatal("U-34: single calm quote must not trip")
	}
	ingestRatesFeed(quote(now.Add(-119*time.Second), 330))
	a.volatilityTick(ctx, p, &samples, &st, &lastAt)
	if flag(ctx, p, "maintenance") != "on" || flag(ctx, p, "maintenance_reason") != "volatility" || flag(ctx, p, "maintenance_auto") != "on" {
		t.Fatalf("U-34: +10%% move must trip with reason/auto, got %q/%q/%q", flag(ctx, p, "maintenance"), flag(ctx, p, "maintenance_reason"), flag(ctx, p, "maintenance_auto"))
	}
	var trips int
	if err := p.QueryRow(ctx, `SELECT count(*) FROM operator_alerts WHERE message LIKE 'volatility breaker TRIPPED%'`).Scan(&trips); err != nil || trips < 1 {
		t.Fatalf("U-34: trip must alert: %d %v", trips, err)
	}
	// manual pause must never be overwritten by the breaker
	setting(ctx, p, "maintenance_auto", "off")
	setting(ctx, p, "maintenance_message", "manual pause copy")
	ingestRatesFeed(quote(now.Add(-118*time.Second), 360))
	a.volatilityTick(ctx, p, &samples, &st, &lastAt)
	if flag(ctx, p, "maintenance_message") != "manual pause copy" {
		t.Fatal("U-34: breaker overwrote a manual pause message")
	}
	// hysteresis resume: calm settings + fresh quote inside a 1m window
	setting(ctx, p, "maintenance_auto", "on")
	setting(ctx, p, "volatility_window_min", "1")
	setting(ctx, p, "volatility_resume_pct", "100")
	setting(ctx, p, "volatility_calm_ticks", "1")
	ingestRatesFeed(quote(now, 330))
	a.volatilityTick(ctx, p, &samples, &st, &lastAt)
	if flag(ctx, p, "maintenance") != "off" || flag(ctx, p, "maintenance_auto") != "off" {
		t.Fatalf("U-34: calm tick must resume, got %q/%q", flag(ctx, p, "maintenance"), flag(ctx, p, "maintenance_auto"))
	}
	// wiring pins: loop and feed reader must use the extracted units
	vb, _ := os.ReadFile("volatility.go")
	if !strings.Contains(string(vb), "a.volatilityTick(ctx, pool, &samples, &st, &lastAt)") {
		t.Fatal("U-34: loop must call volatilityTick")
	}
	fb, _ := os.ReadFile("fx_feed.go")
	if !strings.Contains(string(fb), "ingestRatesFeed(b)") {
		t.Fatal("U-34: feed reader must call ingestRatesFeed")
	}
}
