package server

import (
	"context"
	"os"
	"strings"
	"sync"
	"time"
)

// U-207: /health had DB, Redis and feed-age but NO wallet component, so the U-170
// outage — every wallet read returning "upstream status 401" through the signer —
// passed a green smoke gate. This closes that blindness.
//
// Deliberately HEADER-ONLY: a briefly unreachable wallet must not make nginx mark
// the whole app unhealthy, because pages still serve and checkout already fails
// closed on its own. Cached so health polling cannot hammer the signer.
var (
	walletHealthMu  sync.Mutex
	walletHealthAt  time.Time
	walletHealthVal string
)

const walletHealthTTL = 15 * time.Second

func walletHealthState() string {
	walletHealthMu.Lock()
	defer walletHealthMu.Unlock()
	if walletHealthVal != "" && time.Since(walletHealthAt) < walletHealthTTL {
		return walletHealthVal
	}
	v := "mock"
	if strings.ToLower(strings.TrimSpace(os.Getenv("XMR_MODE"))) == "rpc" {
		// Own context: the request's 2s budget must not truncate the probe, and a
		// client disconnect must not be reported as a wallet outage.
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		if _, err := NewMoneroProvider().GetBalance(ctx); err != nil {
			v = "unreachable"
		} else {
			v = "ok"
		}
	}
	walletHealthVal, walletHealthAt = v, time.Now()
	return v
}

// U-216: wallet-rpc answers get_balance from CACHED state with no daemon at all, so
// X-Health-Wallet alone reported "ok" while monerod was down and the market could
// neither see new payments nor broadcast. The daemon needs its own component.
var (
	daemonHealthMu  sync.Mutex
	daemonHealthAt  time.Time
	daemonHealthVal string
)

func daemonHealthState() string {
	daemonHealthMu.Lock()
	defer daemonHealthMu.Unlock()
	if daemonHealthVal != "" && time.Since(daemonHealthAt) < walletHealthTTL {
		return daemonHealthVal
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	v := "unreachable"
	if nt, err := DaemonNettype(ctx); err == nil && nt != "" {
		v = "ok"
	}
	daemonHealthVal, daemonHealthAt = v, time.Now()
	return v
}
