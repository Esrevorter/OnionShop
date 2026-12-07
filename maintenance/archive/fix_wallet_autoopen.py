#!/usr/bin/env python3
import subprocess, sys, os, base64, json

def run(cmd, **kw): return subprocess.run(cmd, capture_output=True, text=True, **kw)
def plog(m): print(m, flush=True)

cred = [l.strip() for l in open("CRED") if l.strip()]
BASIC = base64.b64encode((cred[0]+":"+cred[1]).encode()).decode()
GIT_AUTH = ["-c", "http.extraHeader=Authorization: Basic " + BASIC]

# ---- 1) confirm the root cause from app logs ----
plog("🔍 Recent checkout RPC errors:")
logs = run(["docker", "compose", "logs", "--tail", "300", "app"])
hits = [l for l in (logs.stdout or "").splitlines() if "XMR address" in l or "create_address" in l or "rpc error" in l.lower()]
for h in hits[-5:]:
    plog("  | " + h)
if not hits:
    plog("  (none found — proceeding anyway)")

# ---- 2) immediate remediation: ensure a wallet is open NOW ----
plog("\n🔑 Ensuring 'onionshop' wallet is open in wallet-rpc...")
NET = run("docker network ls --filter name=internal_net --format {{.Name}}", shell=True).stdout.strip().splitlines()[0]
def wrpc(method, params):
    payload = json.dumps({"jsonrpc": "2.0", "id": "0", "method": method, "params": params})
    return run(["docker", "run", "--rm", "--network", NET, "curlimages/curl", "-s", "-X", "POST",
                "-H", "Content-Type: application/json", "-d", payload,
                "http://monero-wallet-rpc:18083/json_rpc"]).stdout
probe = wrpc("get_address", {"account_index": 0})
if "error" in probe:
    r = wrpc("open_wallet", {"filename": "onionshop", "password": "testpass123"})
    probe = wrpc("get_address", {"account_index": 0})
    if "error" in probe:
        plog("❌ still no wallet open: " + probe[:200]); sys.exit(1)
    plog("  ✅ opened 'onionshop'")
else:
    plog("  ℹ️  a wallet was already open")

# ---- 3) permanent fix: self-healing RPC provider ----
plog("\n🔧 Rewriting xmr_provider.go with auto-reopen on no-wallet errors...")
open("internal/server/xmr_provider.go", "w").write(r'''package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
)

// MoneroProvider defines the interface for XMR operations.
type MoneroProvider interface {
	CreatePaymentAddress(ctx context.Context, orderID pgtype.UUID) (addr, paymentID string, err error)
	CheckPayment(ctx context.Context, orderID pgtype.UUID, expectedPiconero int64) (paid bool, txHash string, err error)
	GetBalance(ctx context.Context) (int64, error)
	SendTransaction(ctx context.Context, destAddr string, piconero int64) (txHash string, err error)
}

// RPCProvider implements MoneroProvider using monero-wallet-rpc JSON-RPC.
// It self-heals: if wallet-rpc has no wallet open (e.g. after a container
// restart in --wallet-dir mode), the failing call re-opens the configured
// wallet once and retries.
type RPCProvider struct {
	rpcURL        string
	rpcUser       string
	rpcPass       string
	walletName    string
	walletPass    string
	confirmations int
	client        *http.Client
}

func NewRPCProvider() *RPCProvider {
	get := func(key, def string) string {
		if v := os.Getenv(key); v != "" {
			return v
		}
		return def
	}
	confirmations := 3
	if c := os.Getenv("XMR_CONFIRMATIONS_REQUIRED"); c != "" {
		if n, err := strconv.Atoi(c); err == nil && n > 0 {
			confirmations = n
		}
	}
	return &RPCProvider{
		rpcURL:        get("XMR_WALLET_RPC_URL", "http://monero-wallet-rpc:18083/json_rpc"),
		rpcUser:       get("XMR_WALLET_RPC_USER", ""),
		rpcPass:       get("XMR_WALLET_RPC_PASSWORD", ""),
		walletName:    get("XMR_WALLET_NAME", "onionshop"),
		walletPass:    get("XMR_WALLET_PASSWORD", "testpass123"),
		confirmations: confirmations,
		client:        &http.Client{Timeout: 10 * time.Second},
	}
}

type jsonRPCRequest struct {
	JSONRPC string      `json:"jsonrpc"`
	ID      string      `json:"id"`
	Method  string      `json:"method"`
	Params  interface{} `json:"params"`
}

type jsonRPCResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      string          `json:"id"`
	Result  json.RawMessage `json:"result"`
	Error   *jsonRPCError   `json:"error"`
}

type jsonRPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (p *RPCProvider) doRPC(ctx context.Context, method string, params interface{}) (json.RawMessage, error) {
	body, err := json.Marshal(jsonRPCRequest{JSONRPC: "2.0", ID: "0", Method: method, Params: params})
	if err != nil {
		return nil, fmt.Errorf("marshal request: %w", err)
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, p.rpcURL, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	if p.rpcUser != "" || p.rpcPass != "" {
		httpReq.SetBasicAuth(p.rpcUser, p.rpcPass)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	resp, err := p.client.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("rpc call failed: %w", err)
	}
	defer resp.Body.Close()
	var rpcResp jsonRPCResponse
	if err := json.NewDecoder(resp.Body).Decode(&rpcResp); err != nil {
		return nil, fmt.Errorf("decode response: %w", err)
	}
	if rpcResp.Error != nil {
		return nil, fmt.Errorf("rpc error %d: %s", rpcResp.Error.Code, rpcResp.Error.Message)
	}
	return rpcResp.Result, nil
}

func isNoWalletErr(err error) bool {
	if err == nil {
		return false
	}
	m := strings.ToLower(err.Error())
	return strings.Contains(m, "no wallet") || strings.Contains(m, "not open") || strings.Contains(m, "must be open")
}

func (p *RPCProvider) openDefaultWallet(ctx context.Context) error {
	_, err := p.doRPC(ctx, "open_wallet", map[string]interface{}{
		"filename": p.walletName, "password": p.walletPass,
	})
	if err != nil {
		log.Printf("xmr: auto open_wallet %q failed: %v", p.walletName, err)
	}
	return err
}

// callRPC wraps doRPC with a single self-heal retry when no wallet is open.
func (p *RPCProvider) callRPC(ctx context.Context, method string, params interface{}) (json.RawMessage, error) {
	res, err := p.doRPC(ctx, method, params)
	if err != nil && method != "open_wallet" && isNoWalletErr(err) {
		log.Printf("xmr: no wallet open; auto-opening %q and retrying %s", p.walletName, method)
		if oerr := p.openDefaultWallet(ctx); oerr == nil {
			return p.doRPC(ctx, method, params)
		}
	}
	return res, err
}

func (p *RPCProvider) CreatePaymentAddress(ctx context.Context, orderID pgtype.UUID) (string, string, error) {
	result, err := p.callRPC(ctx, "create_address", map[string]interface{}{
		"account_index": 0,
		"label":         "order-" + uuidString(orderID)[:8],
	})
	if err != nil {
		return "", "", fmt.Errorf("create_address: %w", err)
	}
	var resp struct {
		Address      string `json:"address"`
		AddressIndex int    `json:"address_index"`
	}
	if err := json.Unmarshal(result, &resp); err != nil {
		return "", "", fmt.Errorf("unmarshal response: %w", err)
	}
	return resp.Address, strconv.Itoa(resp.AddressIndex), nil
}

func (p *RPCProvider) CheckPayment(ctx context.Context, orderID pgtype.UUID, expectedPiconero int64) (bool, string, error) {
	result, err := p.callRPC(ctx, "get_transfers", map[string]interface{}{
		"in":               true,
		"account_index":    0,
		"filter_by_height": false,
	})
	if err != nil {
		return false, "", fmt.Errorf("get_transfers: %w", err)
	}
	var resp struct {
		In []struct {
			TxID          string `json:"txid"`
			Amount        int64  `json:"amount"`
			Confirmations int    `json:"confirmations"`
		} `json:"in"`
	}
	if err := json.Unmarshal(result, &resp); err != nil {
		return false, "", fmt.Errorf("unmarshal transfers: %w", err)
	}
	for _, t := range resp.In {
		if t.Amount >= expectedPiconero && t.Confirmations >= p.confirmations {
			return true, t.TxID, nil
		}
	}
	return false, "", nil
}

func (p *RPCProvider) GetBalance(ctx context.Context) (int64, error) {
	result, err := p.callRPC(ctx, "get_balance", map[string]interface{}{"account_index": 0})
	if err != nil {
		return 0, fmt.Errorf("get_balance: %w", err)
	}
	var resp struct {
		UnlockedBalance int64 `json:"unlocked_balance"`
	}
	if err := json.Unmarshal(result, &resp); err != nil {
		return 0, fmt.Errorf("unmarshal balance: %w", err)
	}
	return resp.UnlockedBalance, nil
}

func (p *RPCProvider) SendTransaction(ctx context.Context, destAddr string, piconero int64) (string, error) {
	result, err := p.callRPC(ctx, "transfer", map[string]interface{}{
		"destinations": []map[string]interface{}{{"address": destAddr, "amount": piconero}},
		"priority":     0,
		"get_tx_key":   true,
	})
	if err != nil {
		return "", fmt.Errorf("transfer: %w", err)
	}
	var resp struct {
		TxHash string `json:"tx_hash"`
	}
	if err := json.Unmarshal(result, &resp); err != nil {
		return "", fmt.Errorf("unmarshal transfer response: %w", err)
	}
	return resp.TxHash, nil
}

// MockProvider for testing/fallback.
type MockProvider struct{}

func (m *MockProvider) CreatePaymentAddress(ctx context.Context, orderID pgtype.UUID) (string, string, error) {
	return "4" + strings.Repeat("0", 94), "mock_pid", nil
}
func (m *MockProvider) CheckPayment(ctx context.Context, orderID pgtype.UUID, expectedPiconero int64) (bool, string, error) {
	return false, "", nil
}
func (m *MockProvider) GetBalance(ctx context.Context) (int64, error) { return 0, nil }
func (m *MockProvider) SendTransaction(ctx context.Context, destAddr string, piconero int64) (string, error) {
	return "mock_tx_hash", nil
}

// NewMoneroProvider factory: returns RPC or Mock based on XMR_MODE env var.
func NewMoneroProvider() MoneroProvider {
	if os.Getenv("XMR_MODE") == "rpc" {
		return NewRPCProvider()
	}
	return &MockProvider{}
}
''')
plog("  ✅ xmr_provider.go rewritten (self-healing)")

# ---- 4) gates + commit ----
plog("\n🧪 Gates...")
for c in (["go","build","./..."],["go","vet","./internal/server"],["go","test","./internal/server/...","-count=1"]):
    g = run(c)
    if g.returncode != 0:
        plog("❌ "+" ".join(c)); plog((g.stdout or "")+(g.stderr or "")); sys.exit(1)
d = run(["docker","compose","build","app"])
if d.returncode != 0: plog("❌ docker"); plog((d.stdout or "")+(d.stderr or "")); sys.exit(1)
subprocess.run(["docker","compose","up","-d","--force-recreate","app"], check=True)
plog("  ✅ gates pass, app recreated")

subprocess.run(["git","add","internal/server/xmr_provider.go"], check=True)
if run(["git","diff","--cached","--quiet"]).returncode != 0:
    subprocess.run(["git","commit","-m","fix(xmr): provider auto-reopens wallet on no-wallet RPC errors (checkout resilience)"], check=True)
    if run(["git"]+GIT_AUTH+["push"]).returncode != 0: plog("❌ push"); sys.exit(1)
    plog("  ✅ committed + pushed")

plog("\n✅ Wallet open + provider self-healing deployed.")
plog("Retry the checkout now — the payment address should generate.")
