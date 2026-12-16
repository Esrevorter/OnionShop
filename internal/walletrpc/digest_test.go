package walletrpc

import (
	"crypto/md5"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func h(s string) string { x := md5.Sum([]byte(s)); return hex.EncodeToString(x[:]) }

// digestServer emulates monero-wallet-rpc: 401 + Digest challenge, and the nonce is
// bound to the client's TCP peer, so a retry on a DIFFERENT connection is rejected.
func digestServer(t *testing.T, user, pass string) *httptest.Server {
	t.Helper()
	nonces := map[string]string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		peer := r.RemoteAddr
		auth := r.Header.Get("Authorization")
		if !strings.HasPrefix(strings.ToLower(auth), "digest") {
			n := fmt.Sprintf("n%d", len(nonces)+1)
			nonces[n] = peer
			_, _ = io.Copy(io.Discard, r.Body)
			w.Header().Set("WWW-Authenticate",
				fmt.Sprintf(`Digest realm="monero", qop="auth", nonce="%s", opaque="op"`, n))
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte("challenge"))
			return
		}
		p := map[string]string{}
		for _, part := range strings.Split(auth[len("Digest"):], ",") {
			kv := strings.SplitN(strings.TrimSpace(part), "=", 2)
			if len(kv) == 2 {
				p[strings.ToLower(kv[0])] = strings.Trim(kv[1], `"`)
			}
		}
		if nonces[p["nonce"]] != peer {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte("nonce not bound to this connection"))
			return
		}
		ha1 := h(user + ":monero:" + pass)
		ha2 := h(r.Method + ":" + p["uri"])
		want := h(ha1 + ":" + p["nonce"] + ":" + p["nc"] + ":" + p["cnonce"] + ":auth:" + ha2)
		if p["response"] != want || p["username"] != user {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte("bad digest"))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"result":{"balance":42}}`))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestDigestTransportCompletesTheChallenge(t *testing.T) {
	srv := digestServer(t, "rpcuser", "rpcpass")
	c := &http.Client{Transport: NewDigestTransport("rpcuser", "rpcpass")}
	res, err := c.Post(srv.URL+"/json_rpc", "application/json", strings.NewReader(`{"method":"get_balance"}`))
	if err != nil {
		t.Fatalf("post: %v", err)
	}
	defer func() { _ = res.Body.Close() }()
	b, _ := io.ReadAll(res.Body)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %q) - the signer would lose the wallet read path", res.StatusCode, b)
	}
	if !strings.Contains(string(b), "balance") {
		t.Fatalf("body = %q", b)
	}
}

func TestDigestTransportRejectsWrongPassword(t *testing.T) {
	srv := digestServer(t, "rpcuser", "rpcpass")
	c := &http.Client{Transport: NewDigestTransport("rpcuser", "wrong")}
	res, err := c.Post(srv.URL+"/json_rpc", "application/json", strings.NewReader(`{}`))
	if err != nil {
		t.Fatalf("post: %v", err)
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("wrong password got %d, want 401", res.StatusCode)
	}
}

func TestDigestTransportNilWithoutUser(t *testing.T) {
	if NewDigestTransport("", "x") != nil {
		t.Fatal("empty user must yield a nil RoundTripper (default transport)")
	}
}
