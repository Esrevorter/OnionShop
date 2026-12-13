package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
)

// MoneroProvider defines the interface for XMR operations.
type MoneroProvider interface {
	CreatePaymentAddress(ctx context.Context, orderID pgtype.UUID) (addr, paymentID string, err error)
	CheckPayment(ctx context.Context, orderID pgtype.UUID, address string, expectedPiconero int64) (paid bool, txHash string, err error)
	ObservedAmount(ctx context.Context, orderID pgtype.UUID, address string) (amount int64, txHash string, confirmations int, found bool, err error)
	GetBalance(ctx context.Context) (int64, error)
	SendTransaction(ctx context.Context, destAddr string, piconero int64) (txHash string, err error)
	// RefundTransfer reports an outgoing wallet transfer paying exactly piconero
	// to destAddr. Wallet truth for ambiguous-broadcast reconcile; never sends.
	RefundTransfer(ctx context.Context, destAddr string, piconero int64) (txHash string, found bool, err error)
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
	idxMu         sync.Mutex
	idxCache      map[string]int
}

func NewRPCProvider() *RPCProvider {
	get := func(key, def string) string {
		if v := os.Getenv(key); v != "" {
			return v
		}
		return def
	}
	confirmations := ConfirmationsRequired()
	return &RPCProvider{
		rpcURL:        get("XMR_WALLET_RPC_URL", "http://monero-wallet-rpc:18083/json_rpc"),
		rpcUser:       get("XMR_WALLET_RPC_USER", ""),
		rpcPass:       get("XMR_WALLET_RPC_PASSWORD", ""),
		walletName:    get("XMR_WALLET_NAME", "onionshop"),
		walletPass:    get("XMR_WALLET_PASSWORD", "testpass123"),
		confirmations: confirmations,
		client:        &http.Client{Timeout: 60 * time.Second, Transport: walletTransport()},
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
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("rpc: HTTP status %d", resp.StatusCode)
	}
	var rpcResp jsonRPCResponse
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&rpcResp); err != nil {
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

// subaddrIndex resolves the wallet subaddress index for an order address so
// transfer queries can be scoped. An unbounded get_transfers returns every
// incoming transfer ever (tens of thousands of coinbase outputs on a long-lived
// chain); that body exceeded the client timeout and silently blinded detection.
func (p *RPCProvider) subaddrIndex(ctx context.Context, address string) (int, bool) {
	p.idxMu.Lock()
	if idx, ok := p.idxCache[address]; ok {
		p.idxMu.Unlock()
		return idx, true
	}
	p.idxMu.Unlock()
	result, err := p.callRPC(ctx, "get_address", map[string]interface{}{"account_index": 0})
	if err != nil {
		return 0, false
	}
	var resp struct {
		Addresses []struct {
			Address      string `json:"address"`
			AddressIndex int    `json:"address_index"`
		} `json:"addresses"`
	}
	if err := json.Unmarshal(result, &resp); err != nil {
		return 0, false
	}
	p.idxMu.Lock()
	if p.idxCache == nil {
		p.idxCache = map[string]int{}
	}
	for _, a := range resp.Addresses {
		p.idxCache[a.Address] = a.AddressIndex
	}
	idx, ok := p.idxCache[address]
	p.idxMu.Unlock()
	return idx, ok
}

// inTransfersParams scopes incoming-transfer queries to one subaddress when its
// index is known, keeping responses small regardless of chain height.
func (p *RPCProvider) inTransfersParams(ctx context.Context, address string) map[string]interface{} {
	params := map[string]interface{}{"in": true, "account_index": 0, "filter_by_height": false}
	if idx, ok := p.subaddrIndex(ctx, address); ok {
		params["subaddr_indices"] = []int{idx}
	} else {
		// U-04: unscoped fallback can miss subaddress payments; surface it and retry once.
		log.Printf("ALERT xmr: subaddress index unresolved; retrying get_address once")
		if idx2, ok2 := p.subaddrIndex(ctx, address); ok2 {
			params["subaddr_indices"] = []int{idx2}
		}
	}
	return params
}

// incomingTransfer is one incoming wallet entry. The RPC's address field is not
// dependable for subaddress payments — it can report the account's primary
// address — so subaddr_index is authoritative. Matching on the address string
// alone silently missed every subaddress payment.
type incomingTransfer struct {
	TxID          string `json:"txid"`
	Amount        int64  `json:"amount"`
	Confirmations int    `json:"confirmations"`
	Address       string `json:"address"`
	SubaddrIndex  struct {
		Major int `json:"major"`
		Minor int `json:"minor"`
	} `json:"subaddr_index"`
}

// incomingFor returns entries belonging to this order's subaddress, matched by
// index when known and by address as a fallback.
func (p *RPCProvider) incomingFor(ctx context.Context, address string) ([]incomingTransfer, error) {
	result, err := p.callRPC(ctx, "get_transfers", p.inTransfersParams(ctx, address))
	if err != nil {
		return nil, err
	}
	var resp struct {
		In []incomingTransfer `json:"in"`
	}
	if err := json.Unmarshal(result, &resp); err != nil {
		return nil, err
	}
	idx, known := p.subaddrIndex(ctx, address)
	out := make([]incomingTransfer, 0, len(resp.In))
	for _, t := range resp.In {
		if t.Address == address || (known && t.SubaddrIndex.Major == 0 && t.SubaddrIndex.Minor == idx) {
			out = append(out, t)
		}
	}
	return out, nil
}

func (p *RPCProvider) ObservedAmount(ctx context.Context, orderID pgtype.UUID, address string) (int64, string, int, bool, error) {
	ts, err := p.incomingFor(ctx, address)
	if err != nil {
		return 0, "", 0, false, err
	}
	sum, minConf, tx, found := observedTotals(ts)
	return sum, tx, minConf, found, nil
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
	return resp.Address, uuidString(orderID), nil
}

func (p *RPCProvider) CheckPayment(ctx context.Context, orderID pgtype.UUID, address string, expectedPiconero int64) (bool, string, error) {
	ts, err := p.incomingFor(ctx, address)
	if err != nil {
		return false, "", fmt.Errorf("get_transfers: %w", err)
	}
	sum, minConf, tx, _ := observedTotals(ts)
	if paidFromTotals(sum, minConf, expectedPiconero, p.confirmations) {
		return true, tx, nil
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

func (m *MockProvider) ObservedAmount(ctx context.Context, orderID pgtype.UUID, address string) (int64, string, int, bool, error) {
	return 0, "", 0, false, nil
}

func (m *MockProvider) CreatePaymentAddress(ctx context.Context, orderID pgtype.UUID) (string, string, error) {
	return "4" + strings.Repeat("0", 94), uuidString(orderID), nil
}
func (m *MockProvider) CheckPayment(ctx context.Context, orderID pgtype.UUID, address string, expectedPiconero int64) (bool, string, error) {
	return false, "", nil
}
func (m *MockProvider) GetBalance(ctx context.Context) (int64, error) { return 0, nil }
func (m *MockProvider) SendTransaction(ctx context.Context, destAddr string, piconero int64) (string, error) {
	return "mock_tx_hash", nil
}
func (m *MockProvider) RefundTransfer(ctx context.Context, destAddr string, piconero int64) (string, bool, error) {
	return "", false, nil
}

// NewMoneroProvider factory: returns RPC or Mock based on XMR_MODE env var.
func NewMoneroProvider() MoneroProvider {
	if os.Getenv("APP_ENV") == "production" && strings.ToLower(strings.TrimSpace(os.Getenv("XMR_MODE"))) != "rpc" {
		return failClosedProvider{}
	}
	// Only an RPC provider touches real money. MockProvider.SendTransaction returns
	// "mock_tx_hash" with no error, so a silent fallback would mark payouts paid,
	// debit the vendor ledger and never move a coin. Accept the mode tolerantly but
	// make the fallback impossible to miss.
	switch strings.ToLower(strings.TrimSpace(os.Getenv("XMR_MODE"))) {
	case "rpc":
		return NewRPCProvider()
	default:
		mockWarn.Do(func() {
			log.Printf("XMR: MOCK PROVIDER ACTIVE — no real payments, escrow or payouts. " +
				"Set XMR_MODE=rpc for real settlement. Startup refuses this against a mainnet daemon.")
		})
		return &MockProvider{}
	}
}

var mockWarn sync.Once

// failClosedProvider refuses every operation when production runs without a real RPC
// provider; a mode typo must never mark payouts/refunds as broadcast.
type failClosedProvider struct{}

var errProviderClosed = errors.New("server: monero provider unavailable (fail-closed)")

func (failClosedProvider) CreatePaymentAddress(ctx context.Context, orderID pgtype.UUID) (addr, paymentID string, err error) {
	log.Printf("server: monero provider fail-closed (production without RPC); CreatePaymentAddress refused")
	return "", "", errProviderClosed
}

func (failClosedProvider) CheckPayment(ctx context.Context, orderID pgtype.UUID, address string, expectedPiconero int64) (paid bool, txHash string, err error) {
	log.Printf("server: monero provider fail-closed (production without RPC); CheckPayment refused")
	return false, "", errProviderClosed
}

func (failClosedProvider) ObservedAmount(ctx context.Context, orderID pgtype.UUID, address string) (amount int64, txHash string, confirmations int, found bool, err error) {
	log.Printf("server: monero provider fail-closed (production without RPC); ObservedAmount refused")
	return 0, "", 0, false, errProviderClosed
}

func (failClosedProvider) GetBalance(ctx context.Context) (int64, error) {
	log.Printf("server: monero provider fail-closed (production without RPC); GetBalance refused")
	return 0, errProviderClosed
}

func (failClosedProvider) SendTransaction(ctx context.Context, destAddr string, piconero int64) (txHash string, err error) {
	log.Printf("server: monero provider fail-closed (production without RPC); SendTransaction refused")
	return "", errProviderClosed
}
func (failClosedProvider) RefundTransfer(ctx context.Context, destAddr string, piconero int64) (txHash string, found bool, err error) {
	log.Printf("server: monero provider fail-closed (production without RPC); RefundTransfer refused")
	return "", false, errProviderClosed
}

// observedTotals sums incoming transfers and reports the MIN confirmations across them
// (U-01): one unconfirmed leg must gate the whole sum, or a reorg of that leg leaves the
// order credited against money that never settled. tx is the most-confirmed leg's hash.
func observedTotals(ts []incomingTransfer) (sum int64, minConf int, tx string, found bool) {
	maxConf := -1
	for _, t := range ts {
		sum += t.Amount
		if !found || t.Confirmations < minConf {
			minConf = t.Confirmations
		}
		if t.Confirmations > maxConf {
			maxConf = t.Confirmations
			tx = t.TxID
		}
		found = true
	}
	return sum, minConf, tx, found
}

// paidFromTotals is the shared paid predicate (U-03): split payments count once their
// SLOWEST leg reaches the required depth.
func paidFromTotals(sum int64, minConf int, expected int64, req int) bool {
	return sum >= expected && minConf >= req
}

// AmbiguousBroadcast reports whether a send error may still have moved coins: timeouts,
// EOF and resets happen AFTER the request was written, so the wallet may have broadcast.
// Dial/refusal/RPC-level errors mean nothing left the wallet and retry is safe (U-02).
func AmbiguousBroadcast(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	m := strings.ToLower(err.Error())
	for _, s := range []string{"timeout", "deadline exceeded", "eof", "connection reset", "broken pipe"} {
		if strings.Contains(m, s) {
			return true
		}
	}
	return false
}

// confOnce caches the parsed confirmation policy (U-28). Invalid configuration is
// loud and fails SAFE (higher, never lower); mainnet below 10 refuses startup in main.
var confOnce sync.Once
var confVal int

func ConfirmationsRequired() int {
	confOnce.Do(func() {
		confVal = 10
		v := strings.TrimSpace(os.Getenv("XMR_CONFIRMATIONS_REQUIRED"))
		if v == "" {
			return
		}
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 100 {
			alertf("high", "ops", "XMR_CONFIRMATIONS_REQUIRED invalid (%q); failing safe to 10", v)
			return
		}
		confVal = n
	})
	return confVal
}

// outTransfer is one outgoing wallet entry. Destinations carries the actual
// payees; the top-level amount is not a reliable per-destination figure.
type outTransfer struct {
	TxID         string `json:"txid"`
	Amount       int64  `json:"amount"`
	Destinations []struct {
		Address string `json:"address"`
		Amount  int64  `json:"amount"`
	} `json:"destinations"`
}

// RefundTransfer is the wallet-truth lookup for ambiguous refund broadcasts:
// an outgoing transfer paying exactly piconero to destAddr. Read-only; it
// never sends. A lookup error is returned as an error so callers fail closed
// rather than treating "cannot see the wallet" as "nothing was sent".
func (p *RPCProvider) RefundTransfer(ctx context.Context, destAddr string, piconero int64) (string, bool, error) {
	// out alone is not wallet truth: a broadcast that never confirmed lives in
	// pending/pool. Missing it would tell an operator "nothing was sent" and
	// invite a second refund, so all three states are searched.
	result, err := p.callRPC(ctx, "get_transfers", map[string]interface{}{
		"out": true, "pending": true, "pool": true,
		"account_index": 0, "filter_by_height": false,
	})
	if err != nil {
		return "", false, fmt.Errorf("get_transfers out/pending/pool: %w", err)
	}
	var resp struct {
		Out     []outTransfer `json:"out"`
		Pending []outTransfer `json:"pending"`
		Pool    []outTransfer `json:"pool"`
	}
	if err := json.Unmarshal(result, &resp); err != nil {
		return "", false, err
	}
	for _, group := range [][]outTransfer{resp.Out, resp.Pending, resp.Pool} {
		for _, t := range group {
			for _, d := range t.Destinations {
				if d.Address == destAddr && d.Amount == piconero {
					return t.TxID, true, nil
				}
			}
		}
	}
	return "", false, nil
}
