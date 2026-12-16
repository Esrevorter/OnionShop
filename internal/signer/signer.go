// Package signer is a filtering reverse proxy in front of monero-wallet-rpc.
//
// Why it exists: the app used to hold the wallet RPC credential and could reach
// wallet-rpc directly, so an app compromise could call `transfer` and drain the
// wallet without touching the database — the app-level velocity hold and daily
// budget were bypassable by construction. Here the credential lives in a separate
// process the app cannot read, and the ceiling is enforced outside the app's trust
// domain with NO override path, so there is nothing to escalate through.
//
// Deliberately NOT a queue: an over-cap transfer is REFUSED with a definite error,
// the app's existing claim-revert returns the withdrawal to 'approved', and an
// app-side cron re-attempts it. If the signer sent later on its own, money would
// leave with no claim, no tx_hash and no ledger legs.
package signer

import (
	"bytes"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
)

// readOnly methods move no money. open_wallet is handled separately (filename pinned).
var readOnly = map[string]bool{
	"get_address": true, "get_transfers": true, "get_balance": true,
	"create_address": true, "get_version": true, "get_accounts": true,
}

// denied outright: these are drain primitives the app never uses.
var denied = map[string]bool{
	"sweep_all": true, "sweep_single": true, "sweep_dust": true,
	"transfer_split": true, "relay_tx": true, "submit_transfer": true,
}

// refusal messages MUST NOT contain any substring AmbiguousBroadcast matches
// ("timeout", "deadline exceeded", "eof", "connection reset", "broken pipe"),
// or the app would treat a refusal as an ambiguous broadcast and strand the
// claim at 'paid' with no transaction.
const refuseCeiling = "signer: rolling ceiling reached; retry later"
const refuseMethod = "signer: method refused by policy"

type rpcReq struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      string          `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

type rpcErr struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type rpcResp struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      string          `json:"id"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *rpcErr         `json:"error,omitempty"`
}

// entry is one append-only record. An intent carries the amount; its outcome
// carries amount 0 so the window sums each spend exactly once. Intents are
// counted PESSIMISTICALLY — an intent whose outcome never landed still counts,
// because a crash must make the ceiling stricter, never looser.
type entry struct {
	TS      int64  `json:"ts"`
	Amount  int64  `json:"amt"`
	Ref     string `json:"ref"`
	Outcome string `json:"out"`
}

type Log struct {
	mu      sync.Mutex
	f       *os.File
	entries []entry
}

func OpenLog(path string) (*Log, error) {
	l := &Log{}
	if b, err := os.ReadFile(path); err == nil {
		for _, line := range strings.Split(string(b), "\n") {
			line = strings.TrimSpace(line)
			if line == "" {
				continue
			}
			var e entry
			if json.Unmarshal([]byte(line), &e) == nil {
				l.entries = append(l.entries, e)
			}
		}
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	l.f = f
	return l, nil
}

func (l *Log) Close() error { return l.f.Close() }

func (l *Log) Append(e entry) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	b, err := json.Marshal(e)
	if err != nil {
		return err
	}
	if _, err := l.f.Write(append(b, '\n')); err != nil {
		return err
	}
	if err := l.f.Sync(); err != nil {
		return err
	}
	l.entries = append(l.entries, e)
	return nil
}

// Spent sums amounts inside the window, ignoring outcomes (pessimistic).
func (l *Log) Spent(now time.Time, window time.Duration) int64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	cut := now.Add(-window).Unix()
	var n int64
	for _, e := range l.entries {
		if e.TS > cut {
			n += e.Amount
		}
	}
	return n
}

type Signer struct {
	Upstream        string
	WalletRPCUser   string
	WalletRPCPass   string
	AppUser         string
	AppPass         string
	WalletName      string
	WalletFilePass  string
	CeilingPiconero int64
	Window          time.Duration
	Log             *Log
	Client          *http.Client
	Now             func() time.Time
}

func (s *Signer) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Signer) writeRPC(w http.ResponseWriter, id string, res json.RawMessage, rerr *rpcErr) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(rpcResp{JSONRPC: "2.0", ID: id, Result: res, Error: rerr})
}

func (s *Signer) refuse(w http.ResponseWriter, id, msg string) {
	s.writeRPC(w, id, nil, &rpcErr{Code: -32001, Message: msg})
}

// forward sends the (possibly rewritten) request upstream with the REAL credential.
// Transport errors are returned VERBATIM so AmbiguousBroadcast still fires; a
// non-200 is definite, matching the app's existing behaviour.
func (s *Signer) forward(ctx *http.Request, id string, method string, params json.RawMessage) (json.RawMessage, *rpcErr) {
	body, err := json.Marshal(rpcReq{JSONRPC: "2.0", ID: "0", Method: method, Params: params})
	if err != nil {
		return nil, &rpcErr{Code: -32002, Message: "signer: " + err.Error()}
	}
	req, err := http.NewRequestWithContext(ctx.Context(), http.MethodPost, s.Upstream, bytes.NewReader(body))
	if err != nil {
		return nil, &rpcErr{Code: -32002, Message: "signer: " + err.Error()}
	}
	req.SetBasicAuth(s.WalletRPCUser, s.WalletRPCPass)
	req.Header.Set("Content-Type", "application/json")
	resp, err := s.Client.Do(req)
	if err != nil {
		return nil, &rpcErr{Code: -32003, Message: "signer: upstream: " + err.Error()}
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, &rpcErr{Code: -32004, Message: fmt.Sprintf("signer: upstream status %d", resp.StatusCode)}
	}
	var rr rpcResp
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&rr); err != nil {
		return nil, &rpcErr{Code: -32005, Message: "signer: decode: " + err.Error()}
	}
	if rr.Error != nil {
		return nil, rr.Error
	}
	return rr.Result, nil
}

func transferAmount(params json.RawMessage) (int64, error) {
	var p struct {
		Destinations []struct {
			Amount int64 `json:"amount"`
		} `json:"destinations"`
	}
	if err := json.Unmarshal(params, &p); err != nil {
		return 0, err
	}
	if len(p.Destinations) == 0 {
		return 0, fmt.Errorf("no destinations")
	}
	var n int64
	for _, d := range p.Destinations {
		if d.Amount <= 0 {
			return 0, fmt.Errorf("non-positive amount")
		}
		n += d.Amount
	}
	return n, nil
}

func (s *Signer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	u, p, ok := r.BasicAuth()
	want := s.AppUser + ":" + s.AppPass
	if !ok || subtle.ConstantTimeCompare([]byte(u+":"+p), []byte(want)) != 1 {
		w.Header().Set("WWW-Authenticate", `Basic realm="signer"`)
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	var req rpcReq
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
		s.refuse(w, "0", "signer: malformed request")
		return
	}
	switch {
	case denied[req.Method]:
		s.refuse(w, req.ID, refuseMethod)
		return
	case req.Method == "open_wallet":
		// Pin the filename: a compromised app must not open a different wallet file.
		pinned, _ := json.Marshal(map[string]any{"filename": s.WalletName, "password": s.WalletFilePass})
		res, rerr := s.forward(r, req.ID, "open_wallet", pinned)
		s.writeRPC(w, req.ID, res, rerr)
		return
	case readOnly[req.Method]:
		res, rerr := s.forward(r, req.ID, req.Method, req.Params)
		s.writeRPC(w, req.ID, res, rerr)
		return
	case req.Method == "transfer":
		amt, err := transferAmount(req.Params)
		if err != nil {
			s.refuse(w, req.ID, "signer: malformed transfer")
			return
		}
		now := s.now()
		if s.Log.Spent(now, s.Window)+amt > s.CeilingPiconero {
			// Refusals do NOT consume the window.
			s.refuse(w, req.ID, refuseCeiling)
			return
		}
		ref := fmt.Sprintf("%d", now.UnixNano())
		// Intent is durable BEFORE the money can move, so a crash cannot lose it.
		if err := s.Log.Append(entry{TS: now.Unix(), Amount: amt, Ref: ref, Outcome: "intent"}); err != nil {
			s.refuse(w, req.ID, "signer: state unavailable")
			return
		}
		res, rerr := s.forward(r, req.ID, "transfer", req.Params)
		out := "sent"
		if rerr != nil {
			out = "error"
		}
		_ = s.Log.Append(entry{TS: s.now().Unix(), Amount: 0, Ref: ref, Outcome: out})
		s.writeRPC(w, req.ID, res, rerr)
		return
	default:
		// Default-deny: an unknown method is refused, never forwarded.
		s.refuse(w, req.ID, refuseMethod)
		return
	}
}
