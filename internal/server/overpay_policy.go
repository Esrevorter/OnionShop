package server

import (
	"context"
	"encoding/json"
	"log"
	"os"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"
)

// OverpayConfTier maps a refund value ceiling to required confirmations.
// MaxPiconero == 0 means "no ceiling" (the top tier).
type OverpayConfTier struct {
	MaxPiconero   int64 `json:"max_piconero"`
	Confirmations int   `json:"confirmations"`
}

type OverpayConfig struct {
	Enabled      bool
	AutoCap      int64
	DustMin      int64
	DailyCap     int64
	FeeMarginBps int64
	Tiers        []OverpayConfTier
}

func DefaultOverpayConfig() OverpayConfig {
	return OverpayConfig{
		Enabled:      true,
		AutoCap:      1000000000000,  // 1 XMR
		DustMin:      5000000000,     // 0.005 XMR
		DailyCap:     10000000000000, // 10 XMR
		FeeMarginBps: 12000,          // x1.2
		Tiers: []OverpayConfTier{
			{100000000000, 3},
			{1000000000000, 5},
			{10000000000000, 10},
			{0, 20},
		},
	}
}

func overpaySetting(ctx context.Context, pool *pgxpool.Pool, key string) (string, bool) {
	if pool == nil {
		return "", false
	}
	var v string
	if err := pool.QueryRow(ctx, `SELECT value FROM site_settings WHERE key=$1`, key).Scan(&v); err != nil {
		return "", false
	}
	return v, true
}

// LoadOverpayConfig resolves precedence: .env > site_settings > compiled default.
func LoadOverpayConfig(ctx context.Context, pool *pgxpool.Pool) OverpayConfig {
	cfg := DefaultOverpayConfig()
	if v, ok := overpaySetting(ctx, pool, "overpay_refund_enabled"); ok {
		switch strings.ToLower(strings.TrimSpace(v)) {
		case "1", "true", "yes", "on":
			cfg.Enabled = true
		case "", "0", "false", "no", "off":
			cfg.Enabled = false
		default:
			log.Printf("overpay: unknown OVERPAY_REFUND_ENABLED value %q; treating as disabled", v)
			cfg.Enabled = false
		}
	}
	if v, ok := overpaySetting(ctx, pool, "overpay_refund_auto_cap_piconero"); ok {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil && n > 0 {
			cfg.AutoCap = n
		}
	}
	if v, ok := overpaySetting(ctx, pool, "overpay_refund_dust_min_piconero"); ok {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil && n >= 0 {
			cfg.DustMin = n
		}
	}
	if v, ok := overpaySetting(ctx, pool, "overpay_refund_daily_cap_piconero"); ok {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil && n > 0 {
			cfg.DailyCap = n
		}
	}
	if v, ok := overpaySetting(ctx, pool, "overpay_refund_fee_margin_bps"); ok {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil && n >= 10000 {
			cfg.FeeMarginBps = n
		}
	}
	if v, ok := overpaySetting(ctx, pool, "overpay_refund_conf_tiers"); ok {
		var t []OverpayConfTier
		if json.Unmarshal([]byte(v), &t) == nil && len(t) > 0 {
			cfg.Tiers = t
		}
	}
	// .env overrides win. XMR has 12 decimals (money_parse.go).
	if v := os.Getenv("OVERPAY_REFUND_ENABLED"); v != "" {
		cfg.Enabled = v == "1" || strings.EqualFold(v, "true")
	}
	if v := os.Getenv("OVERPAY_REFUND_AUTO_CAP_XMR"); v != "" {
		if p, err := parseDecimalUnits(v, 12); err == nil && p > 0 {
			cfg.AutoCap = p
		}
	}
	if v := os.Getenv("OVERPAY_REFUND_DUST_MIN_XMR"); v != "" {
		if p, err := parseDecimalUnits(v, 12); err == nil && p >= 0 {
			cfg.DustMin = p
		}
	}
	if v := os.Getenv("OVERPAY_REFUND_DAILY_CAP_XMR"); v != "" {
		if p, err := parseDecimalUnits(v, 12); err == nil && p > 0 {
			cfg.DailyCap = p
		}
	}
	if v := os.Getenv("OVERPAY_REFUND_FEE_MARGIN"); v != "" {
		if f, err := strconv.ParseFloat(v, 64); err == nil && f >= 1 {
			cfg.FeeMarginBps = int64(f * 10000)
		}
	}
	if v := os.Getenv("OVERPAY_REFUND_CONF_TIERS"); v != "" {
		var t []OverpayConfTier
		if json.Unmarshal([]byte(v), &t) == nil && len(t) > 0 {
			cfg.Tiers = t
		}
	}
	return cfg
}

func (c OverpayConfig) ConfirmationsFor(net int64) int {
	for _, t := range c.Tiers {
		if t.MaxPiconero == 0 || net <= t.MaxPiconero {
			return t.Confirmations
		}
	}
	return 20
}

// OverpayNetAfterFee deducts the margined fee from the gross excess.
func OverpayNetAfterFee(gross, feeEstimate, marginBps int64) int64 {
	if gross <= 0 {
		return 0
	}
	fee := feeEstimate * marginBps / 10000
	net := gross - fee
	if net < 0 {
		return 0
	}
	return net
}

type OverpayDecision struct {
	Action       string // accumulate | auto | proposal | hold
	SendPiconero int64
	Reason       string
}

// DecideOverpayRefund is the Option C policy gate. dustBalance is the beneficiary's
// accumulated dust at the SAME pre-committed address; dailySpent is today's settled
// auto-refund outflow (net + fee) used by the global circuit breaker.
func DecideOverpayRefund(gross, feeEstimate, dustBalance, dailySpent int64, cfg OverpayConfig) OverpayDecision {
	if !cfg.Enabled {
		return OverpayDecision{"hold", 0, "kill_switch"}
	}
	if gross <= 0 {
		return OverpayDecision{"hold", 0, "no_excess"}
	}
	total := dustBalance + gross
	net := OverpayNetAfterFee(total, feeEstimate, cfg.FeeMarginBps)
	if net <= cfg.DustMin {
		return OverpayDecision{"accumulate", 0, "dust_below_min"}
	}
	if net > cfg.AutoCap {
		return OverpayDecision{"proposal", net, "above_auto_cap"}
	}
	fee := feeEstimate * cfg.FeeMarginBps / 10000
	if dailySpent+net+fee > cfg.DailyCap {
		return OverpayDecision{"proposal", net, "daily_cap"}
	}
	return OverpayDecision{"auto", net, "ok"}
}

// jsonUnmarshalTiers validates an operator-supplied confirmation-tier JSON array.
func jsonUnmarshalTiers(s string, out *[]OverpayConfTier) bool {
	return json.Unmarshal([]byte(s), out) == nil && len(*out) > 0
}
