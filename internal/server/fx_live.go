package server

import (
	"context"
	"math"
	"sync"
	"sync/atomic"
	"time"
)

type liveRates struct {
	XMR float64
	EUR float64
	AUD float64
	at  time.Time
}

var liveRatesStore atomic.Value

func liveRate(currency string) (float64, bool) {
	v := liveRatesStore.Load()
	if v == nil {
		return 0, false
	}
	lr, ok := v.(*liveRates)
	if !ok || time.Since(lr.at) > 60*time.Minute {
		return 0, false
	}
	switch currency {
	case "EUR":
		return lr.EUR, lr.EUR > 0
	case "AUD":
		return lr.AUD, lr.AUD > 0
	}
	return 0, false
}

func formatFiatWith(cents int64, mult float64, currency string) string {
	target := int64(math.Round(float64(cents) * mult))
	sign := ""
	if target < 0 {
		sign, target = "-", absPiconero(target)
	}
	sym := "$"
	switch currency {
	case "EUR":
		sym = "€"
	case "AUD":
		sym = "A$"
	}
	return sign + sym + itoa(target/100) + "." + pad2(target%100)
}

func itoa(v int64) string {
	if v == 0 {
		return "0"
	}
	if v < 0 {
		v = absPiconero(v)
	}

	if v == 0 {
		return "0"
	}
	out := ""
	for v > 0 {
		out = string(rune('0'+v%10)) + out
		v /= 10
	}
	return out
}

func pad2(v int64) string {
	if v < 0 {
		v = absPiconero(v)
	}

	if v < 10 {
		return "0" + itoa(v)
	}
	return itoa(v)
}

var liveRatesOnce sync.Once

func StartLiveRates(ctx context.Context) {
	liveRatesOnce.Do(func() {
		startRatesFeed(ctx)
	})
}
