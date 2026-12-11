package server

import (
	"context"
	"log"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// U-42: the checkout path already fails closed without a fresh quote, but a
// dead sidecar was silent. The watchdog turns that silence into an operator
// alert (deduped) and announces recovery, so feed death is visible in /admin/alerts.
type feedWatchState struct{ stale bool }

func feedStaleMinutes(ctx context.Context, pool *pgxpool.Pool) int {
	min := 30
	if pool != nil {
		var v string
		if err := pool.QueryRow(ctx, `SELECT value FROM site_settings WHERE key='feed_stale_min'`).Scan(&v); err == nil {
			scanPositive(v, &min)
		}
	}
	return min
}

func feedWatchdogTick(ctx context.Context, pool *pgxpool.Pool, st *feedWatchState) {
	if ratesOracle == nil {
		return
	}
	_, at := ratesOracle.Snapshot()
	stale := at.IsZero() || time.Since(at) > time.Duration(feedStaleMinutes(ctx, pool))*time.Minute
	if stale && !st.stale {
		st.stale = true
		alertf("high", "feed", "fx feed stale: no fresh quote within the staleness window; checkout fails closed until the sidecar publishes again")
	} else if !stale && st.stale {
		st.stale = false
		alertf("info", "feed", "fx feed recovered: fresh quote received; checkout unblocked")
	}
}

func StartFeedWatchdog(ctx context.Context, pool *pgxpool.Pool) {
	st := &feedWatchState{}
	go func() {
		t := time.NewTicker(time.Minute)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				feedWatchdogTick(ctx, pool, st)
			}
		}
	}()
	log.Print("fx: staleness watchdog armed (threshold from site_settings feed_stale_min, default 30m)")
}
