package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// U-97: monero-wallet-rpc answers HTTP 200 with a JSON-RPC error object. walletPost
// only inspected the HTTP status, so decoding straight into the caller's struct left
// every field at its zero value: a CLOSED wallet looked like a measured balance of 0
// and checkMoneyInvariants fired a false critical solvency alert (49 rows over five
// days). An unreadable balance must surface as an error — unknown, never zero.
//
// The self-heal path must survive: isNoWalletErr matches on the message text, so the
// wrapped error still has to say "no wallet".
func TestU97WalletPostSurfacesJSONRPCError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.Header.Get("X-U97-Case") {
		case "http500":
			w.WriteHeader(http.StatusInternalServerError)
		default:
			// Default: the real closed-wallet answer, HTTP 200 + error object.
			_, _ = w.Write([]byte(`{"id":"0","jsonrpc":"2.0","error":{"code":-13,"message":"No wallet file"}}`))
		}
	}))
	t.Cleanup(srv.Close)
	t.Setenv("XMR_WALLET_RPC_URL", srv.URL)
	t.Setenv("XMR_WALLET_RPC_USER", "")
	t.Setenv("XMR_WALLET_RPC_PASSWORD", "")

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	var bal struct {
		Result struct {
			UnlockedBalance int64 `json:"unlocked_balance"`
		} `json:"result"`
	}
	err := walletPost(ctx, "get_balance", map[string]any{"account_index": 0}, &bal)
	if err == nil {
		t.Fatalf("U-97: JSON-RPC error swallowed; balance decoded as %d — unknown reported as zero", bal.Result.UnlockedBalance)
	}
	if !strings.Contains(strings.ToLower(err.Error()), "no wallet") {
		t.Fatalf("U-97: error must still match isNoWalletErr for the self-heal retry, got %q", err)
	}
	if !isNoWalletErr(err) {
		t.Fatalf("U-97: isNoWalletErr no longer recognises the closed-wallet error: %q", err)
	}
	if bal.Result.UnlockedBalance != 0 {
		t.Fatalf("U-97: out must not be populated on error, got %d", bal.Result.UnlockedBalance)
	}
}

// Positive control: a well-formed success response must still decode, so the fix
// cannot be "return an error for everything".
func TestU97WalletPostStillDecodesSuccess(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"0","jsonrpc":"2.0","result":{"unlocked_balance":4502975850000}}`))
	}))
	t.Cleanup(srv.Close)
	t.Setenv("XMR_WALLET_RPC_URL", srv.URL)
	t.Setenv("XMR_WALLET_RPC_USER", "")
	t.Setenv("XMR_WALLET_RPC_PASSWORD", "")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var bal struct {
		Result struct {
			UnlockedBalance int64 `json:"unlocked_balance"`
		} `json:"result"`
	}
	if err := walletPost(ctx, "get_balance", map[string]any{"account_index": 0}, &bal); err != nil {
		t.Fatalf("U-97: success response rejected: %v", err)
	}
	if bal.Result.UnlockedBalance != 4502975850000 {
		t.Fatalf("U-97: success decode = %d, want 4502975850000", bal.Result.UnlockedBalance)
	}
}
