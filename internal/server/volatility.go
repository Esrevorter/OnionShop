package server

import (
	"context"
	"log"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// U-29: volatility circuit breaker. Trips the durable maintenance flag when the
// XMR/USD quote moves more than tripPct inside the window; resumes only after
// calmTicks consecutive calm evaluations (hysteresis), and NEVER clears a pause
// an admin set by hand (maintenance_auto distinguishes the two).
type fxSample struct {
	at   time.Time
	rate float64
}

type breakerState struct {
	calm int
}

func windowMovePct(samples []fxSample, window time.Duration, now time.Time) float64 {
	lo, hi := 0.0, 0.0
	for _, s := range samples {
		if now.Sub(s.at) > window {
			continue
		}
		if lo == 0 || s.rate < lo {
			lo = s.rate
		}
		if s.rate > hi {
			hi = s.rate
		}
	}
	if lo <= 0 || hi <= 0 {
		return 0
	}
	return (hi - lo) / lo * 100
}

// evaluateBreaker is pure so the trip/resume/hold grammar is unit-testable.
func evaluateBreaker(move, tripPct, resumePct float64, st breakerState, calmTicks int, autoOn bool) (string, breakerState) {
	if move >= tripPct {
		return "trip", breakerState{calm: 0}
	}
	if autoOn && move <= resumePct {
		st.calm++
		if st.calm >= calmTicks {
			return "resume", breakerState{calm: 0}
		}
		return "hold", st
	}
	return "hold", breakerState{calm: 0}
}

const volatilityMessage = "Trading is temporarily paused because cryptocurrency markets are moving unusually fast right now. " +
	"Pausing protects buyers and sellers from prices that shift mid-order. Escrow funds are untouched and no action is needed from you; " +
	"checkout resumes automatically as soon as markets settle."

var onceVolatilityLoop sync.Once

// volatilityLastMove exposes the latest window move to the operator console (U-30).
var volatilityLastMove atomic.Value

func (a *App) volatilityLoop() {
	pool, ok := a.deps.Pool.(*pgxpool.Pool)
	if !ok {
		return
	}
	onceVolatilityLoop.Do(func() {
		ctx := appLifecycleCtx
		log.Printf("volatility breaker armed (window/trip/resume read from site_settings each tick)")
		var samples []fxSample
		st := breakerState{}
		var lastAt time.Time
		t := time.NewTicker(30 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				a.volatilityTick(ctx, pool, &samples, &st, &lastAt)
			}
		}
	})
}

func scanPositive(v string, dst any) {
	switch d := dst.(type) {
	case *float64:
		if f, err := strconv.ParseFloat(v, 64); err == nil && f > 0 {
			*d = f
		}
	case *int:
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			*d = n
		}
	}
}

func setSetting(ctx context.Context, pool *pgxpool.Pool, k, v string) {
	if _, err := pool.Exec(ctx, `INSERT INTO site_settings (key, value, updated_at) VALUES ($1,$2,now())
		ON CONFLICT (key) DO UPDATE SET value=EXCLUDED.value, updated_at=now()`, k, v); err != nil {
		log.Printf("server: volatility breaker setting write failed (%s): %v", k, sanitizedErr(err))
	}
}

// volatilityTick is one breaker evaluation (U-34), extracted from the loop so a
// regression can inject quotes and assert trip/resume without waiting on ticks.
func (a *App) volatilityTick(ctx context.Context, pool *pgxpool.Pool, samples *[]fxSample, st *breakerState, lastAt *time.Time) {
	rate, at := ratesOracle.Snapshot()
	if rate <= 0 || at.IsZero() || !at.After(*lastAt) {
		return
	}
	*lastAt = at
	*samples = append(*samples, fxSample{at: at, rate: rate})
	if len(*samples) > 240 {
		*samples = (*samples)[len(*samples)-240:]
	}
	trip, resume, windowMin, calmTicks := 8.0, 4.0, 15, 5
	autoOn := false
	rows, err := pool.Query(ctx, `SELECT key, value FROM site_settings
		WHERE key IN ('volatility_trip_pct','volatility_resume_pct','volatility_window_min','volatility_calm_ticks','maintenance_auto')`)
	if err == nil {
		for rows.Next() {
			var k, v string
			if rows.Scan(&k, &v) != nil {
				return
			}
			switch k {
			case "volatility_trip_pct":
				scanPositive(v, &trip)
			case "volatility_resume_pct":
				scanPositive(v, &resume)
			case "volatility_window_min":
				scanPositive(v, &windowMin)
			case "volatility_calm_ticks":
				scanPositive(v, &calmTicks)
			case "maintenance_auto":
				autoOn = v == "on"
			}
		}
		rows.Close()
	}
	move := windowMovePct(*samples, time.Duration(windowMin)*time.Minute, time.Now())
	volatilityLastMove.Store(move)
	log.Printf("volatility: *samples=%d move=%.4f%% trip=%.4f auto=%v", len(*samples), move, trip, autoOn)
	action, ns := evaluateBreaker(move, trip, resume, *st, calmTicks, autoOn)
	*st = ns
	switch action {
	case "trip":
		// Durable read, not the 10s request-path cache: a pause an admin set
		// seconds ago must win over the breaker (U-34).
		var curOn, curAuto string
		_ = pool.QueryRow(ctx, `SELECT value FROM site_settings WHERE key='maintenance'`).Scan(&curOn)
		_ = pool.QueryRow(ctx, `SELECT value FROM site_settings WHERE key='maintenance_auto'`).Scan(&curAuto)
		if curOn == "on" && curAuto != "on" {
			return // manual pause wins; never overwrite its message
		}
		setSetting(ctx, pool, "maintenance", "on")
		setSetting(ctx, pool, "maintenance_message", volatilityMessage)
		setSetting(ctx, pool, "maintenance_reason", "volatility")
		setSetting(ctx, pool, "maintenance_auto", "on")
		a.maintenanceLoad(ctx)
		alertf("high", "ops", "volatility breaker TRIPPED: %.2f%% move in %dm window", move, windowMin)
	case "resume":
		setSetting(ctx, pool, "maintenance", "off")
		setSetting(ctx, pool, "maintenance_auto", "off")
		setSetting(ctx, pool, "maintenance_reason", "")
		a.maintenanceLoad(ctx)
		alertf("high", "ops", "volatility breaker resumed: %.2f%% move, %d calm ticks", move, calmTicks)
	}
}
