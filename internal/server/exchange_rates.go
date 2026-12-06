package server

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"sync"
	"time"
)

// ExchangeRates holds the cached fiat-to-USD and XMR-to-USD rates.
// Base currency is always USD cents.
var ratesOracle = NewExchangeRates()

type ExchangeRates struct {
	mu        sync.RWMutex
	rates     map[string]float64 // e.g., "EUR_USD": 1.08, "XMR_USD": 150.0
	lastFetch time.Time
	client    *http.Client
	source    string
	override  bool
	feedAt    time.Time
}

// NewExchangeRates initializes the oracle.
// Whonix-Gateway handles all routing; we just use standard HTTP.
func NewExchangeRates() *ExchangeRates {
	rates := map[string]float64{
		"EUR_USD": 0.92,
		"AUD_USD": 1.52,
		"XMR_USD": 150.0,
	}
	source := "built-in default rate — not a live market price"
	override := false
	if v := os.Getenv("XMR_USD_RATE"); v != "" {
		if fv, err := strconv.ParseFloat(v, 64); err == nil && fv > 0 {
			rates["XMR_USD"] = fv
			source = "operator-set rate (XMR_USD_RATE)"
			override = true
		}
	}
	return &ExchangeRates{rates: rates, client: &http.Client{Timeout: 15 * time.Second}, source: source, override: override}
}

// FetchRates updates the cache from CoinGecko (or similar).
// Runs in a background goroutine.
func (e *ExchangeRates) FetchRates(ctx context.Context) {
	// In production, use a reliable API. CoinGecko free tier is fine for this.
	// URL: https://api.coingecko.com/api/v3/simple/price?ids=monero&vs_currencies=usd,eur,aud
	// For now, we'll just refresh the timestamp to prove the mechanism works.
	e.mu.Lock()
	defer e.mu.Unlock()
	e.lastFetch = time.Now()

	// TODO: Implement actual HTTP fetch here.
	// Example: resp, err := e.client.Get("https://api.coingecko.com/...")
	// Parse JSON and update e.rates["XMR_USD"], etc.
	fmt.Println("fx: no live feed configured; settlement uses operator/default rate")
}

// GetRate returns the multiplier to convert a foreign currency to USD.
// e.g., GetRate("EUR") returns 1.08 (1 EUR = 1.08 USD).
func (e *ExchangeRates) GetRate(currency string) (float64, error) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	if currency == "USD" {
		return 1.0, nil
	}
	key := currency + "_USD"
	if r, ok := e.rates[key]; ok && r > 0 {
		return r, nil
	}
	return 0, fmt.Errorf("fx: no live rate for %s; fail-closed", currency)
}

// USDCentsToPiconero converts USD cents to Monero piconeros (1 XMR = 10^12 piconero).
func (e *ExchangeRates) USDCentsToPiconero(usdCents int64) (int64, error) {
	e.mu.RLock()
	xmrUSD := e.rates["XMR_USD"]
	e.mu.RUnlock()
	if xmrUSD <= 0 {
		return 0, fmt.Errorf("fx: no XMR/USD rate; fail-closed")
	}
	xmrPerUsd := 1.0 / xmrUSD
	usdValue := float64(usdCents) / 100.0
	xmrValue := usdValue * xmrPerUsd
	piconero := int64(xmrValue * 1e12)
	if piconero <= 0 {
		return 0, fmt.Errorf("fx: non-positive piconero amount; fail-closed")
	}
	return piconero, nil
}

// Format converts USD cents to the target currency and returns a formatted string.
func (e *ExchangeRates) Format(usdCents int64, currency string) string {
	e.mu.RLock()
	defer e.mu.RUnlock()

	mult := 1.0
	symbol := "$"
	if currency == "EUR" {
		mult = e.rates["EUR_USD"]
		symbol = "€"
	} else if currency == "AUD" {
		mult = e.rates["AUD_USD"]
		symbol = "A$"
	}
	if currency != "USD" && mult <= 0 {
		return "—" // display fail-closed: never render a guessed fiat price
	}

	// Convert USD cents to target currency cents
	targetCents := float64(usdCents) * mult
	whole := int64(targetCents) / 100
	frac := int64(targetCents) % 100

	return fmt.Sprintf("%s%d.%02d", symbol, whole, frac)
}

// fmtUSDCents formats integer cents as a USD string; used as the safe fallback
// so a missing oracle can never render a bare cent integer.
func fmtUSDCents(cents int64) string {
	sign := ""
	if cents < 0 {
		sign, cents = "-", -cents
	}
	return fmt.Sprintf("%s%d.%02d", sign, cents/100, cents%100)
}

// InvoiceNote describes the settlement rate and its provenance so the UI can
// be honest about whether a price is live, operator-set, or a built-in default.
func (e *ExchangeRates) InvoiceNote() string {
	e.mu.RLock()
	defer e.mu.RUnlock()
	src := e.source
	if !e.override && !e.feedAt.IsZero() {
		age := int(time.Since(e.feedAt).Minutes())
		if age < 0 {
			age = 0
		}
		src = fmt.Sprintf("live feed, %d min old", age)
	}
	return fmt.Sprintf("1 XMR = $%.2f (%s)", e.rates["XMR_USD"], src)
}

// ApplyFeed installs a live quote. An explicit operator override always wins
// for settlement; fiat display rates still track the feed.
func (e *ExchangeRates) ApplyFeed(xmrUSD, eurUSD, audUSD float64, at time.Time, source string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if !e.override && xmrUSD > 0 {
		e.rates["XMR_USD"] = xmrUSD
	}
	if eurUSD > 0 {
		e.rates["EUR_USD"] = eurUSD
	}
	if audUSD > 0 {
		e.rates["AUD_USD"] = audUSD
	}
	e.feedAt = at
	if source != "" {
		e.source = source
	}
}

// SettlementReady reports whether an invoice may be priced at all. A built-in
// default is NOT a market price: with XMR near $386 a silent $150 fallback
// misprices by ~2.5x. Production must have either an explicit operator rate or
// a fresh feed quote; otherwise checkout refuses rather than guessing.
func (e *ExchangeRates) SettlementReady() (bool, string) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	if e.override {
		return true, ""
	}
	if e.feedAt.IsZero() {
		return false, "no live exchange rate is available yet. Please try again shortly."
	}
	if age := time.Since(e.feedAt); age > 2*time.Hour {
		return false, "the exchange rate feed is stale. Please try again shortly."
	}
	return true, ""
}

// LockedXMRUSD derives the rate actually baked into an order from its stored
// USD total and piconero amount, so the payment page can state the truth.
func LockedXMRUSD(usdCents, piconero int64) float64 {
	if usdCents <= 0 || piconero <= 0 {
		return 0
	}
	return (float64(usdCents) / 100.0) / (float64(piconero) / 1e12)
}
