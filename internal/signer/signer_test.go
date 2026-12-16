package signer

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type upstream struct {
	mu    sync.Mutex
	calls []string
	names []string
	auth  []string
	srv   *httptest.Server
}

func newUpstream(t *testing.T) *upstream {
	t.Helper()
	u := &upstream{}
	u.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req rpcReq
		_ = json.NewDecoder(r.Body).Decode(&req)
		user, pass, _ := r.BasicAuth()
		u.mu.Lock()
		u.calls = append(u.calls, req.Method)
		u.auth = append(u.auth, user+":"+pass)
		if req.Method == "open_wallet" {
			var p struct{ Filename string }
			_ = json.Unmarshal(req.Params, &p)
			u.names = append(u.names, p.Filename)
		}
		u.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":"0","result":{"tx_hash":"deadbeef","balance":7}}`))
	}))
	t.Cleanup(u.srv.Close)
	return u
}

func (u *upstream) n() int { u.mu.Lock(); defer u.mu.Unlock(); return len(u.calls) }

func newSigner(t *testing.T, u *upstream, ceiling int64) (*Signer, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "spends.jsonl")
	l, err := OpenLog(path)
	if err != nil {
		t.Fatalf("open log: %v", err)
	}
	t.Cleanup(func() { _ = l.Close() })
	s := &Signer{
		Upstream: u.srv.URL, WalletRPCUser: "realuser", WalletRPCPass: "realpass",
		AppUser: "app", AppPass: "apptoken", WalletName: "escrow2", WalletFilePass: "filepass",
		CeilingPiconero: ceiling, Window: 24 * time.Hour, Log: l,
		Client: u.srv.Client(), Now: func() time.Time { return time.Unix(1700000000, 0) },
	}
	return s, path
}

func call(t *testing.T, s *Signer, method, params string) rpcResp {
	t.Helper()
	body := fmt.Sprintf(`{"jsonrpc":"2.0","id":"1","method":%q,"params":%s}`, method, params)
	r := httptest.NewRequest(http.MethodPost, "/json_rpc", strings.NewReader(body))
	r.SetBasicAuth("app", "apptoken")
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, r)
	var out rpcResp
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode response %q: %v", rec.Body.String(), err)
	}
	return out
}

func transferParams(amt int64) string {
	return fmt.Sprintf(`{"destinations":[{"address":"4TEST","amount":%d}],"priority":0}`, amt)
}

func TestSignerRefusalsAreDefiniteAndNeverReachTheWallet(t *testing.T) {
	u := newUpstream(t)
	s, _ := newSigner(t, u, 1000)
	for _, m := range []string{"sweep_all", "sweep_single", "transfer_split", "frobnicate"} {
		out := call(t, s, m, `{}`)
		if out.Error == nil {
			t.Fatalf("method %q was allowed", m)
		}
		msg := strings.ToLower(out.Error.Message)
		for _, bad := range []string{"timeout", "deadline exceeded", "eof", "connection reset", "broken pipe"} {
			if strings.Contains(msg, bad) {
				t.Fatalf("refusal for %q contains %q - the app would treat it as AMBIGUOUS", m, bad)
			}
		}
	}
	if u.n() != 0 {
		t.Fatalf("refused methods reached the wallet %d time(s)", u.n())
	}
	out := call(t, s, "transfer", transferParams(5000))
	if out.Error == nil || !strings.Contains(out.Error.Message, "ceiling") {
		t.Fatalf("over-ceiling transfer not refused: %+v", out.Error)
	}
	msg := strings.ToLower(out.Error.Message)
	for _, bad := range []string{"timeout", "deadline exceeded", "eof", "connection reset", "broken pipe"} {
		if strings.Contains(msg, bad) {
			t.Fatalf("ceiling refusal contains %q - would strand the claim", bad)
		}
	}
	if u.n() != 0 {
		t.Fatalf("an over-ceiling transfer reached the wallet %d time(s)", u.n())
	}
}

func TestSignerCeilingRefusesWithoutConsumingWindow(t *testing.T) {
	u := newUpstream(t)
	s, _ := newSigner(t, u, 1000)
	if out := call(t, s, "transfer", transferParams(600)); out.Error != nil {
		t.Fatalf("first transfer refused: %+v", out.Error)
	}
	if u.n() != 1 {
		t.Fatalf("upstream calls = %d, want 1", u.n())
	}
	if out := call(t, s, "transfer", transferParams(600)); out.Error == nil {
		t.Fatal("second transfer would breach the ceiling but was allowed")
	}
	if u.n() != 1 {
		t.Fatalf("refused transfer reached the wallet (calls=%d)", u.n())
	}
	if got := s.Log.Spent(s.now(), s.Window); got != 600 {
		t.Fatalf("spent = %d, want 600 - a REFUSAL must not consume the window", got)
	}
	if out := call(t, s, "transfer", transferParams(400)); out.Error != nil {
		t.Fatalf("exactly-at-ceiling transfer refused: %+v", out.Error)
	}
	if got := s.Log.Spent(s.now(), s.Window); got != 1000 {
		t.Fatalf("spent = %d, want 1000", got)
	}
}

func TestSignerWindowSurvivesRestart(t *testing.T) {
	u := newUpstream(t)
	s, path := newSigner(t, u, 1000)
	if out := call(t, s, "transfer", transferParams(700)); out.Error != nil {
		t.Fatalf("transfer refused: %+v", out.Error)
	}
	before := s.Log.Spent(s.now(), s.Window)
	if before != 700 {
		t.Fatalf("recorded spend = %d, want 700 - the intent must record the amount", before)
	}
	_ = s.Log.Close()
	l2, err := OpenLog(path)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer func() { _ = l2.Close() }()
	if got := l2.Spent(s.now(), s.Window); got != before {
		t.Fatalf("after restart spent = %d, want %d - the ceiling reset", got, before)
	}
	s2 := *s
	s2.Log = l2
	if out := call(t, &s2, "transfer", transferParams(400)); out.Error == nil {
		t.Fatal("after restart the ceiling was forgotten and an over-cap transfer was allowed")
	}
}

func TestSignerPinsOpenWalletFilename(t *testing.T) {
	u := newUpstream(t)
	s, _ := newSigner(t, u, 1000)
	call(t, s, "open_wallet", `{"filename":"evil","password":"whatever"}`)
	u.mu.Lock()
	defer u.mu.Unlock()
	if len(u.names) != 1 || u.names[0] != "escrow2" {
		t.Fatalf("upstream saw filenames %v, want [escrow2]", u.names)
	}
	if u.auth[0] != "realuser:realpass" {
		t.Fatalf("upstream auth = %q, want the REAL wallet credential", u.auth[0])
	}
}

func TestSignerRequiresAppCredential(t *testing.T) {
	u := newUpstream(t)
	s, _ := newSigner(t, u, 1000)
	r := httptest.NewRequest(http.MethodPost, "/json_rpc", strings.NewReader(`{"method":"get_balance","id":"1"}`))
	r.SetBasicAuth("app", "wrong")
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, r)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("bad credential = %d, want 401", rec.Code)
	}
	if u.n() != 0 {
		t.Fatal("an unauthenticated request reached the wallet")
	}
}

func TestSignerPreservesAmbiguityOnTransportError(t *testing.T) {
	u := newUpstream(t)
	s, _ := newSigner(t, u, 1000)
	s.Upstream = "http://127.0.0.1:1/json_rpc"
	s.Client = &http.Client{Timeout: 2 * time.Second}
	out := call(t, s, "transfer", transferParams(100))
	if out.Error == nil {
		t.Fatal("transport failure produced no error")
	}
	if !strings.Contains(strings.ToLower(out.Error.Message), "connection refused") {
		t.Fatalf("transport error lost its ambiguity marker: %q", out.Error.Message)
	}
}
