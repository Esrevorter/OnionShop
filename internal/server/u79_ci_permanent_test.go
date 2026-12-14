package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

// U-79: the security invariant behind TestPGPSecondFactorEnforced, enforced in CI
// without the live stack. The gate at auth_handlers.go:941 redirects to /login/2fa
// and returns BEFORE userIDKey is set and BEFORE AuthRecordLogin runs, so a
// password-only POST must produce neither an authenticated redirect nor a login
// history write. The gate precedes any role branching, so a customer exercises the
// same path as the vendor the live harness uses.
//
// The control account (no PGP factor) is what makes this non-vacuous: it must reach
// /account AND record exactly one history write, proving the assertions can observe
// a completed login. Mutation-proven by disabling the production gate.
func TestU79PasswordOnlyCannotAuthenticate(t *testing.T) {
	warnLogTo(t)
	store := newFakeAuthStore(t)
	pwFactor, _ := store.seedUser(t, "u79factor", "customer")
	pwPlain, plainID := store.seedUser(t, "u79plain", "customer")
	store.mu.Lock()
	store.users["u79factor"].PGP2FAEnabled = true
	store.mu.Unlock()

	app := newAuthAppForTest(t, store)

	c := newHTTPClient(app)
	rec, _ := postForm(t, app, "/login", c, "/login", url.Values{
		"username": {"u79factor"},
		"password": {pwFactor},
	})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("U-79: password-only POST /login = %d, want 303 (body %q)", rec.Code, truncate(rec.Body.String()))
	}
	if loc := rec.Header().Get("Location"); loc != "/login/2fa" {
		t.Fatalf("U-79: PGP-enabled account redirected to %q, want /login/2fa — 2FA GATE BYPASSED", loc)
	}
	if _, n := store.history(); n != 0 {
		t.Fatalf("U-79: password-only login recorded %d login-history writes; the gate must return before AuthRecordLogin", n)
	}
	acct, body := c.get(t, "/account")
	if acct.Code == http.StatusOK && strings.Contains(body, "Log out") {
		t.Fatal("U-79: PASSWORD-ONLY LOGIN ESTABLISHED A SESSION (2FA bypassed)")
	}

	// Control: identical flow, no second factor. Must complete.
	c2 := newHTTPClient(app)
	rec2, _ := postForm(t, app, "/login", c2, "/login", url.Values{
		"username": {"u79plain"},
		"password": {pwPlain},
	})
	if rec2.Code != http.StatusSeeOther || rec2.Header().Get("Location") != "/account" {
		t.Fatalf("U-79: control login = %d Location=%q, want 303 /account — the bypass assertions would be vacuous",
			rec2.Code, rec2.Header().Get("Location"))
	}
	hist, n := store.history()
	if n != 1 {
		t.Fatalf("U-79: control login recorded %d history writes, want exactly 1", n)
	}
	if hist[0].userID != plainID {
		t.Fatalf("U-79: history user = %v, want %v", uuidString(hist[0].userID), uuidString(plainID))
	}
	acct2, body2 := c2.get(t, "/account")
	if acct2.Code == http.StatusOK {
		if !strings.Contains(body2, "Log out") {
			t.Fatal("U-79: control session did not render an authenticated /account; the bypass probe cannot detect a session")
		}
	} else {
		t.Logf("U-79: /account not served by this harness (code %d); redirect + login-history signals carry the proof", acct2.Code)
	}
}

// U-79: our WALLET CLIENT logic, enforced in CI without monerod. CheckXMRAddress is
// a wallet-RPC validate_address call (there is no local base58 validator), and
// walletPost/daemonURL read their endpoints from the environment at call time, so a
// fake RPC can drive the parsing, the nettype reporting and — most importantly —
// fail-closed behaviour on an RPC error or a non-200 status.
//
// This does NOT test the daemon's own address validation; that remains the labelled
// live-only TestCheckXMRAddressAgainstDaemon. Faking it would test the fake.
func TestU79WalletClientNettypeAndFailClosed(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/get_info" {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"nettype": "stagenet"})
			return
		}
		var req struct {
			Method string         `json:"method"`
			Params map[string]any `json:"params"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		if req.Method != "validate_address" {
			http.Error(w, "unexpected method", http.StatusBadRequest)
			return
		}
		addr, _ := req.Params["address"].(string)
		w.Header().Set("Content-Type", "application/json")
		switch addr {
		case "u79-addr-stagenet":
			_ = json.NewEncoder(w).Encode(map[string]any{"result": map[string]any{"valid": true, "nettype": "stagenet"}})
		case "u79-addr-mainnet":
			_ = json.NewEncoder(w).Encode(map[string]any{"result": map[string]any{"valid": true, "nettype": "mainnet"}})
		case "u79-rpc-error":
			_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"message": "u79 injected validate_address failure"}})
		case "u79-http-500":
			w.WriteHeader(http.StatusInternalServerError)
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{"result": map[string]any{"valid": false, "nettype": ""}})
		}
	}))
	t.Cleanup(srv.Close)
	t.Setenv("XMR_WALLET_RPC_URL", srv.URL)
	t.Setenv("XMR_DAEMON_URL", srv.URL)
	// walletTransport returns nil without a user, so no digest emulation is needed.
	t.Setenv("XMR_WALLET_RPC_USER", "")
	t.Setenv("XMR_WALLET_RPC_PASSWORD", "")

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	net, err := DaemonNettype(ctx)
	if err != nil || net != "stagenet" {
		t.Fatalf("U-79: DaemonNettype = %q err=%v, want stagenet", net, err)
	}
	ok, got, err := CheckXMRAddress(ctx, "u79-addr-stagenet")
	if err != nil || !ok || got != net {
		t.Fatalf("U-79: matching address = ok:%v net:%q err:%v, want ok:true net:%q", ok, got, err, net)
	}
	// A mainnet address on a stagenet stack must be REPORTED as mainnet, so a caller
	// comparing it against DaemonNettype can refuse. CheckXMRAddress only reports.
	ok, got, err = CheckXMRAddress(ctx, "u79-addr-mainnet")
	if err != nil || !ok {
		t.Fatalf("U-79: mainnet address = ok:%v err:%v, want ok:true", ok, err)
	}
	if got == net {
		t.Fatalf("U-79: nettype mismatch not observable (both %q) — refusal would be impossible", got)
	}
	// FAIL CLOSED: an RPC error object must surface as an error, never as a verdict.
	ok, _, err = CheckXMRAddress(ctx, "u79-rpc-error")
	if err == nil {
		t.Fatal("U-79: RPC error swallowed — CheckXMRAddress must fail closed, not return a verdict")
	}
	if ok {
		t.Fatal("U-79: RPC error returned ok=true")
	}
	// FAIL CLOSED: a non-200 status must also surface as an error.
	ok, _, err = CheckXMRAddress(ctx, "u79-http-500")
	if err == nil || ok {
		t.Fatalf("U-79: HTTP 500 = ok:%v err:%v, want ok:false and an error", ok, err)
	}
	ok, _, err = CheckXMRAddress(ctx, "not-an-address")
	if err != nil {
		t.Fatalf("U-79: garbage address produced a transport error: %v", err)
	}
	if ok {
		t.Fatal("U-79: garbage accepted as a valid address")
	}
}
