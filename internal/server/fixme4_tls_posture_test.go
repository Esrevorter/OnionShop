package server

import (
	"os"
	"strings"
	"testing"
)

// U-41: TLS 1.3 posture pinned at the config source: strongest suite only,
// P-384 group, and cert generation signs SHA-384 over a P-384 key.
func TestFixme4U41TLSPosturePinned(t *testing.T) {
	n, err := os.ReadFile("../../nginx/nginx.conf")
	if err != nil {
		t.Skip("nginx.conf not reachable from test wd")
	}
	ns := string(n)
	if !strings.Contains(ns, "ssl_conf_command Ciphersuites TLS_AES_256_GCM_SHA384;") {
		t.Fatal("U-41: TLS 1.3 suites must be AES-256-GCM-SHA384 only")
	}
	if !strings.Contains(ns, "ssl_conf_command Groups secp384r1;") {
		t.Fatal("U-41: key exchange group must be secp384r1")
	}
	if !strings.Contains(ns, "ssl_protocols TLSv1.3;") {
		t.Fatal("U-41: TLS 1.3 only")
	}
	g, err := os.ReadFile("../../scripts/gen-certs.sh")
	if err != nil {
		t.Skip("gen-certs.sh not reachable")
	}
	gs := string(g)
	if !strings.Contains(gs, "ec_paramgen_curve:secp384r1") || !strings.Contains(gs, "-sha384") {
		t.Fatal("U-41: cert must be P-384 key signed SHA-384")
	}
	if !strings.Contains(gs, "subjectAltName=DNS:$HOST") {
		t.Fatal("U-41: cert SAN must be the exact onion hostname")
	}
}
