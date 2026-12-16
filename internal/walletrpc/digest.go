// Package walletrpc holds the HTTP Digest transport for monero-wallet-rpc.
//
// It is shared so the app and the signer use the SAME implementation: monero-wallet-rpc
// requires Digest (plain Basic gets 401), and its nonces are bound to the TCP connection,
// so the challenge and the authenticated retry MUST share one connection. Duplicating
// this logic is how a signer silently loses the wallet read path.
package walletrpc

import (
	"crypto/md5"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// NewDigestTransport returns nil for an empty user so callers fall back to the default
// transport (preserving walletTransport's historical behaviour and the U-79 test).
func NewDigestTransport(user, pass string) http.RoundTripper {
	if user == "" {
		return nil
	}
	return &digestTransport{
		user: user,
		pass: pass,
		tr:   &http.Transport{MaxConnsPerHost: 1, MaxIdleConnsPerHost: 1, IdleConnTimeout: 90 * time.Second},
	}
}

type digestTransport struct {
	user, pass string
	tr         *http.Transport
}

func md5hex(s string) string { h := md5.Sum([]byte(s)); return hex.EncodeToString(h[:]) }

func (d *digestTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	res, err := d.tr.RoundTrip(req)
	if err != nil || res.StatusCode != http.StatusUnauthorized {
		return res, err
	}
	ch := res.Header.Get("WWW-Authenticate")
	if !strings.HasPrefix(strings.ToLower(ch), "digest") {
		return res, nil
	}
	_, _ = io.Copy(io.Discard, res.Body)
	_ = res.Body.Close()
	p := map[string]string{}
	for _, part := range strings.Split(ch[len("Digest"):], ",") {
		kv := strings.SplitN(strings.TrimSpace(part), "=", 2)
		if len(kv) == 2 {
			p[strings.ToLower(kv[0])] = strings.Trim(kv[1], `"`)
		}
	}
	nonce, realm, qop, opaque := p["nonce"], p["realm"], p["qop"], p["opaque"]
	if qop == "" {
		qop = "auth"
	}
	nc := "00000001"
	cb := make([]byte, 8)
	if _, err := rand.Read(cb); err != nil {
		return nil, fmt.Errorf("wallet digest: cnonce generation failed: %w", err)
	}
	cnonce := hex.EncodeToString(cb)
	uri := req.URL.RequestURI()
	ha1 := md5hex(d.user + ":" + realm + ":" + d.pass)
	ha2 := md5hex(req.Method + ":" + uri)
	resp := md5hex(ha1 + ":" + nonce + ":" + nc + ":" + cnonce + ":" + qop + ":" + ha2)
	auth := fmt.Sprintf(`Digest username="%s", realm="%s", nonce="%s", uri="%s", algorithm=MD5, response="%s", qop=%s, nc=%s, cnonce="%s"`,
		d.user, realm, nonce, uri, resp, qop, nc, cnonce)
	if opaque != "" {
		auth += fmt.Sprintf(`, opaque="%s"`, opaque)
	}
	req2 := req.Clone(req.Context())
	if req.GetBody != nil {
		b, err := req.GetBody()
		if err != nil {
			return nil, err
		}
		req2.Body = b
	}
	req2.Header.Set("Authorization", auth)
	return d.tr.RoundTrip(req2)
}
