package server

import (
	"context"
	"encoding/json"
	"log"
	"os"
	"time"

	"github.com/redis/go-redis/v9"
)

const ratesFeedKey = "fx:rates"

type ratesFeed struct {
	XMRUSD float64 `json:"xmr_usd"`
	EURUSD float64 `json:"eur_usd"`
	AUDUSD float64 `json:"aud_usd"`
	At     int64   `json:"at"`
	Source string  `json:"source"`
}

// startRatesFeed consumes the fx-feed sidecar's published quote. The app never
// makes an outbound request itself: it reads Redis, which is on internal_net.
func startRatesFeed(ctx context.Context) {
	u := os.Getenv("REDIS_URL")
	if u == "" {
		log.Printf("fx: REDIS_URL unset; live feed reader disabled")
		return
	}
	opt, err := redis.ParseURL(u)
	if err != nil {
		log.Printf("fx: REDIS_URL malformed; live feed reader disabled")
		return
	}
	rdb := redis.NewClient(opt)
	load := func() {
		cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		b, err := rdb.Get(cctx, ratesFeedKey).Bytes()
		if err != nil {
			return
		}
		ingestRatesFeed(b)
	}
	go func() {
		defer func() { _ = rdb.Close() }()
		load()
		t := time.NewTicker(time.Minute)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				load()
			}
		}
	}()
}

// ingestRatesFeed applies one published quote (U-34). Extracted so CI can drive
// the feed deterministically without Redis or the sidecar's cadence.
func ingestRatesFeed(b []byte) {
	var f ratesFeed
	if json.Unmarshal(b, &f) != nil {
		return
	}
	if f.XMRUSD <= 0 || f.At == 0 {
		return
	}
	at := time.Unix(f.At, 0)
	if time.Since(at) > 2*time.Hour {
		return
	}
	if ratesOracle != nil {
		ratesOracle.ApplyFeed(f.XMRUSD, f.EURUSD, f.AUDUSD, at, f.Source)
	}
	liveRatesStore.Store(&liveRates{XMR: f.XMRUSD, EUR: f.EURUSD, AUD: f.AUDUSD, at: at})
}
