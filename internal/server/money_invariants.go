package server

// Money-integrity monitor. Two invariants that a rehearsal found by accident and
// that must be checked continuously:
//
//  1. every withdrawal marked 'paid' has ledger legs (a payout was once broadcast
//     while its ledger post failed on an FK, leaving the vendor unde­bited);
//  2. total vendor obligations do not exceed the hot wallet's unlocked balance.
//
// Violations are logged loudly, never auto-corrected: silently mutating money
// records would be worse than the drift itself.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

func daemonURL() string {
	for _, k := range []string{"XMR_DAEMON_URL", "XMR_DAEMON_RPC_URL", "MONEROD_URL"} {
		if v := strings.TrimSpace(os.Getenv(k)); v != "" {
			return strings.TrimRight(v, "/")
		}
	}
	return "http://monerod:18081"
}

// daemonPost performs a JSON-RPC/HTTP call against monerod.
func daemonPost(ctx context.Context, path string, payload any, out any) error {
	b, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, daemonURL()+path, bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	c := &http.Client{Timeout: 20 * time.Second, Transport: walletTransport()}
	res, err := c.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("daemon: status %d", res.StatusCode)
	}
	return json.NewDecoder(res.Body).Decode(out)
}

// CheckXMRAddress asks the DAEMON to validate an address and report its network.
// Reimplementing base58/checksum locally would risk accepting a bad address; the
// daemon is authoritative and already knows the running nettype.
func CheckXMRAddress(ctx context.Context, addr string) (bool, string, error) {
	// validate_address is a JSON-RPC METHOD, not a monerod HTTP route: POSTing to
	// /validate_address returns 404. The wallet RPC exposes it and knows its own
	// network, which is the network that must actually send.
	var r struct {
		Result struct {
			Valid   bool   `json:"valid"`
			Nettype string `json:"nettype"`
		} `json:"result"`
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := walletPost(ctx, "validate_address", map[string]any{
		"address": addr, "any_net_type": true,
	}, &r); err != nil {
		return false, "", err
	}
	if r.Error != nil {
		return false, "", fmt.Errorf("validate_address: %s", r.Error.Message)
	}
	return r.Result.Valid, r.Result.Nettype, nil
}

func DaemonNettype(ctx context.Context) (string, error) {
	var r struct {
		Nettype string `json:"nettype"`
	}
	if err := daemonPost(ctx, "/get_info", map[string]any{}, &r); err != nil {
		return "", err
	}
	return r.Nettype, nil
}

// StartIntegrityMonitor runs the money invariants on a slow ticker.
var onceStartIntegrityMonitor sync.Once

func StartIntegrityMonitor(ctx context.Context, pool *pgxpool.Pool, unlocked func(context.Context) (int64, error)) {
	onceStartIntegrityMonitor.Do(func() {
		if pool == nil {
			return
		}
		t := time.NewTicker(5 * time.Minute)
		go func() {
			defer t.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-t.C:
					checkMoneyInvariants(ctx, pool, unlocked)
				}
			}
		}()

	})
}

// UnledgeredPaidWithdrawals counts paid withdrawals missing their ledger legs
// (the historical broadcast-before-post drift). Exposed so a regression can
// create, catch and heal the drift deterministically (U-33).
func UnledgeredPaidWithdrawals(ctx context.Context, pool *pgxpool.Pool) (int, error) {
	var n int
	err := pool.QueryRow(ctx, `
		SELECT count(*) FROM withdrawals w
		WHERE w.status='paid' AND NOT EXISTS (
			SELECT 1 FROM ledger_entries l
			WHERE l.idempotency_key LIKE 'withdraw:'||w.id::text||':%')`).Scan(&n)
	return n, err
}

func checkMoneyInvariants(ctx context.Context, pool *pgxpool.Pool, unlocked func(context.Context) (int64, error)) {
	if unledgered, err := UnledgeredPaidWithdrawals(ctx, pool); err != nil {
		log.Printf("server: money invariant query failed: %v", sanitizedErr(err))
	} else if unledgered > 0 {
		alertf("critical", "money", "%d paid withdrawal(s) have no ledger legs — RECONCILE", unledgered)
	}
	var owed int64
	if err := pool.QueryRow(ctx, `
		SELECT COALESCE(SUM(CASE WHEN l.direction='credit' THEN l.amount_piconero ELSE -l.amount_piconero END),0)
		FROM accounts a JOIN ledger_entries l ON l.account_id=a.id
		WHERE a.name LIKE 'vendor\_%'`).Scan(&owed); err != nil {
		return
	}
	var bal int64
	var berr error
	// U-98: read through the provider's self-healing GetBalance instead of a bare
	// walletPost, so a closed wallet is opened and retried rather than leaving
	// solvency permanently unverified. An unreadable balance is UNKNOWN, never a
	// measured zero (U-97); surface it once, deduped while unacked.
	if unlocked == nil {
		berr = fmt.Errorf("no wallet balance source wired")
	} else {
		bal, berr = unlocked(ctx)
	}
	switch solvencyOutcome(owed, bal, berr) {
	case "unverified":
		alertOnce("high", "money", "solvency-unverified",
			"solvency UNVERIFIED: vendor obligations %d, hot-wallet balance unreadable (%v)", owed, sanitizedErr(berr))
	case "shortfall":
		alertf("critical", "money", "vendor obligations %d exceed hot-wallet unlocked %d (shortfall %d)",
			owed, bal, owed-bal)
	}
}

// solvencyOutcome classifies the check with no I/O so all three outcomes are
// exhaustively testable: nothing owed, balance unknown, genuine shortfall.
// "unverified" and "shortfall" are deliberately distinct — conflating them is
// what produced five days of false critical alerts.
func solvencyOutcome(owed, bal int64, err error) string {
	if owed <= 0 {
		return "ok"
	}
	if err != nil {
		return "unverified"
	}
	if owed > bal {
		return "shortfall"
	}
	return "ok"
}

// walletPost calls the escrow wallet RPC using the same URL the provider uses.
func walletPost(ctx context.Context, method string, params any, out any) error {
	u := strings.TrimSpace(os.Getenv("XMR_WALLET_RPC_URL"))
	if u == "" {
		u = "http://monero-wallet-rpc:18083/json_rpc"
	}
	body, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": "0", "method": method, "params": params})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	c := &http.Client{Timeout: 30 * time.Second, Transport: walletTransport()}
	res, err := c.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("wallet rpc: status %d", res.StatusCode)
	}
	// U-97: monero-wallet-rpc answers HTTP 200 with a JSON-RPC error object.
	// Decoding that straight into out left every field at its zero value, so a
	// closed wallet looked like a measured balance of 0 and fired a false
	// critical solvency alert. An unreadable answer is UNKNOWN, never zero.
	var raw json.RawMessage
	if err := json.NewDecoder(res.Body).Decode(&raw); err != nil {
		return err
	}
	var rpcErr struct {
		Error *struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(raw, &rpcErr); err != nil {
		return err
	}
	if rpcErr.Error != nil {
		return fmt.Errorf("%s: %s (code %d)", method, rpcErr.Error.Message, rpcErr.Error.Code)
	}
	return json.Unmarshal(raw, out)
}
