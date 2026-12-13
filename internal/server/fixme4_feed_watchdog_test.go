package server

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// U-42: stale feed must raise a deduped warning; recovery must announce itself.
func TestFixme4U42FeedWatchdog(t *testing.T) {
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
	if _, err := p.Exec(ctx, `INSERT INTO site_settings (key,value) VALUES ('feed_stale_min','30') ON CONFLICT (key) DO UPDATE SET value='30'`); err != nil {
		t.Fatal(err)
	}
	defer func() { _, _ = p.Exec(ctx, `DELETE FROM site_settings WHERE key='feed_stale_min'`) }()
	defer func() { _, _ = p.Exec(ctx, `DELETE FROM operator_alerts WHERE kind='feed'`) }()
	if _, err := p.Exec(ctx, `DELETE FROM operator_alerts WHERE kind='feed'`); err != nil {
		t.Fatal(err)
	}
	st := &feedWatchState{}
	now := time.Now()
	orig := ratesOracle
	defer func() { ratesOracle = orig }()
	// ApplyFeed is monotonic: an older quote is refused, so each phase needs a
	// fresh oracle rather than time travel on a live one.
	ratesOracle = NewExchangeRates()
	ingestRatesFeed(quote(now, 300))
	feedWatchdogTick(ctx, p, st)
	var n int
	if err := p.QueryRow(ctx, `SELECT count(*) FROM operator_alerts WHERE kind='feed'`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("U-42: fresh feed must not alert: %d %v", n, err)
	}
	ratesOracle = NewExchangeRates()
	ingestRatesFeed(quote(now.Add(-40*time.Minute), 300))
	feedWatchdogTick(ctx, p, st)
	feedWatchdogTick(ctx, p, st) // dedupe: same message twice must not double rows
	if err := p.QueryRow(ctx, `SELECT count(*) FROM operator_alerts WHERE kind='feed' AND severity='high' AND message LIKE 'fx feed stale%'`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("U-42: stale feed must raise exactly one warning: %d %v", n, err)
	}
	if !st.stale {
		t.Fatal("U-42: state must latch stale")
	}
	ingestRatesFeed(quote(now, 300))
	feedWatchdogTick(ctx, p, st)
	if err := p.QueryRow(ctx, `SELECT count(*) FROM operator_alerts WHERE kind='feed' AND message LIKE 'fx feed recovered%'`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("U-42: recovery must announce: %d %v", n, err)
	}
	if st.stale {
		t.Fatal("U-42: state must clear on recovery")
	}
}
