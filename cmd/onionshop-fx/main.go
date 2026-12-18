// Command onionshop-fx is the ONLY OnionShop component with outbound egress.
// On Whonix the Workstation's default route is the Gateway, so this container's
// traffic is transparently torified. It publishes rates to Redis over fx_net
// and cannot reach Postgres, monerod or the wallet. The app stays egress-less.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/redis/go-redis/v9"
)

const feedKey = "fx:rates"

type feedPayload struct {
	XMRUSD float64 `json:"xmr_usd"`
	EURUSD float64 `json:"eur_usd"`
	AUDUSD float64 `json:"aud_usd"`
	At     int64   `json:"at"`
	Source string  `json:"source"`
}

// U-263: retryDelay decides how long to wait after a failed fetch. Upstream is
// CoinGecko's public API and we reach it through a SHARED Tor exit, so a 429 is
// usually other people's budget, not ours (we make ~96 requests/day). Waiting a
// full interval after one transient 429 can push the feed past the staleness
// window, which fails checkout CLOSED. Back off briefly instead, never above the
// configured cadence.
func retryDelay(fails, interval int) time.Duration {
	if fails <= 0 {
		return time.Duration(interval) * time.Second
	}
	back := []int{60, 120, 240}
	if fails <= len(back) {
		if d := back[fails-1]; d < interval {
			return time.Duration(d) * time.Second
		}
	}
	return time.Duration(interval) * time.Second
}

func fetch(ctx context.Context, url string) (feedPayload, error) {
	var out feedPayload
	cctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(cctx, http.MethodGet, url, nil)
	if err != nil {
		return out, err
	}
	req.Header.Set("User-Agent", "onionshop-fx/1.0")
	resp, err := (&http.Client{Timeout: 30 * time.Second}).Do(req)
	if err != nil {
		return out, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return out, fmt.Errorf("fx: upstream status %d", resp.StatusCode)
	}
	var m map[string]map[string]float64
	if err := json.NewDecoder(resp.Body).Decode(&m); err != nil {
		return out, err
	}
	quote := m["monero"]
	usd, eur, aud := quote["usd"], quote["eur"], quote["aud"]
	if usd <= 0 || eur <= 0 || aud <= 0 {
		return out, fmt.Errorf("fx: incomplete quote")
	}
	if usd < 1 || usd > 1000000 {
		return out, fmt.Errorf("fx: implausible XMR/USD %.4f", usd)
	}
	eurPerUSD, audPerUSD := eur/usd, aud/usd
	if eurPerUSD < 0.2 || eurPerUSD > 5 || audPerUSD < 0.2 || audPerUSD > 5 {
		return out, fmt.Errorf("fx: implausible fiat cross-rate")
	}
	return feedPayload{XMRUSD: usd, EURUSD: eurPerUSD, AUDUSD: audPerUSD,
		At: time.Now().Unix(), Source: "coingecko via Tor"}, nil
}

func main() {
	once := flag.Bool("once", false, "fetch and publish a single quote, then exit")
	flag.Parse()
	url := os.Getenv("FX_SOURCE_URL")
	if url == "" {
		url = "https://api.coingecko.com/api/v3/simple/price?ids=monero&vs_currencies=usd,eur,aud"
	}
	interval := 900
	if v := os.Getenv("FX_INTERVAL_SECONDS"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 60 {
			interval = n
		}
	}
	redisURL := os.Getenv("REDIS_URL")
	if redisURL == "" {
		log.Fatal("fx: REDIS_URL unset")
	}
	opt, err := redis.ParseURL(redisURL)
	if err != nil {
		log.Fatal("fx: REDIS_URL malformed")
	} // never log the URL: it carries the password
	rdb := redis.NewClient(opt)
	defer func() { _ = rdb.Close() }()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	publish := func() error {
		f, err := fetch(ctx, url)
		if err != nil {
			return err
		}
		b, err := json.Marshal(f)
		if err != nil {
			return err
		}
		if err := rdb.Set(ctx, feedKey, b, 2*time.Hour).Err(); err != nil {
			return err
		}
		log.Printf("fx-feed: published XMR/USD=%.2f EUR/USD=%.4f AUD/USD=%.4f", f.XMRUSD, f.EURUSD, f.AUDUSD)
		return nil
	}

	if *once {
		if err := publish(); err != nil {
			log.Printf("fx-feed: %v", err)
			os.Exit(1)
		}
		return
	}
	if err := publish(); err != nil {
		log.Printf("fx-feed: initial fetch failed: %v", err)
	}
	t := time.NewTicker(time.Duration(interval) * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if err := publish(); err != nil {
				log.Printf("fx-feed: %v", err)
				// U-263: bounded backoff so one transient 429 cannot starve the feed.
				for fails := 1; ; fails++ {
					d := retryDelay(fails, interval)
					if d >= time.Duration(interval)*time.Second {
						break
					}
					log.Printf("fx-feed: retrying in %s (failure %d)", d, fails)
					select {
					case <-ctx.Done():
						return
					case <-time.After(d):
					}
					if err := publish(); err == nil {
						break
					} else {
						log.Printf("fx-feed: %v", err)
					}
				}
			}
		}
	}
}
