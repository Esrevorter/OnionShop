package server

// Rehearsal conveniences (mock Monero provider, machine-readable CAPTCHA answers)
// are catastrophic on mainnet: the mock fakes payout success, and the text
// alternative removes human verification from login, withdrawal and checkout.
//
// The gate is deliberately asymmetric. A production-shaped configuration
// (XMR_MODE=rpc, CAPTCHA_TEXT_ALT off) starts immediately and is never blocked by a
// slow daemon. If ANY rehearsal feature is enabled, a NON-mainnet daemon must be
// positively verified — an unverified nettype fails CLOSED, because "could not
// check" must never be treated as "safe".

import (
	"context"
	"log"
	"os"
	"strings"
	"time"
)

func rehearsalFeaturesActive() (mock bool, textAlt bool) {
	mock = strings.ToLower(strings.TrimSpace(os.Getenv("XMR_MODE"))) != "rpc"
	// U-06: identical truthiness to captchaTextAlt() — only "1" enables the alternative.
	textAlt = strings.TrimSpace(os.Getenv("CAPTCHA_TEXT_ALT")) == "1"
	return
}

// gateDecision is the pure decision table, unit-tested independently of env/daemon.
// verified=false means the daemon never answered.
func gateDecision(mock, textAlt bool, nettype string, verified bool) (fatal bool, reason string) {
	if !mock && !textAlt {
		return false, ""
	}
	features := []string{}
	if mock {
		features = append(features, "XMR_MODE is not rpc (MOCK provider fakes payouts)")
	}
	if textAlt {
		features = append(features, "CAPTCHA_TEXT_ALT is enabled (machine-readable answers)")
	}
	joined := strings.Join(features, "; ")
	if !verified {
		return true, "rehearsal features enabled (" + joined + ") and the daemon nettype could NOT be verified; refusing to start"
	}
	if nettype == "mainnet" {
		return true, "rehearsal features enabled against a MAINNET daemon (" + joined + ")"
	}
	return false, "rehearsal features enabled on " + nettype
}

// AssertStartupSafety must be called during startup, before serving or polling.
func AssertStartupSafety() {
	mock, textAlt := rehearsalFeaturesActive()
	if !mock && !textAlt {
		return
	}
	// monerod has a long start_period and the app does not depend_on it, so give a
	// genuinely slow daemon time to answer before failing closed.
	var net string
	var verified bool
	deadline := time.Now().Add(5 * time.Minute)
	for {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		n, err := DaemonNettype(ctx)
		cancel()
		if err == nil && n != "" {
			net, verified = n, true
			break
		}
		if time.Now().After(deadline) {
			break
		}
		time.Sleep(5 * time.Second)
	}
	fatal, reason := gateDecision(mock, textAlt, net, verified)
	if fatal {
		log.Fatalf("REFUSING TO START: %s. Set XMR_MODE=rpc and CAPTCHA_TEXT_ALT=0 for real settlement.", reason)
	}
	log.Printf("startup gate: %s (rehearsal only)", reason)
}
