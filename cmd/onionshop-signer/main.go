// onionshop-signer holds the wallet RPC credential and enforces a hard rolling
// ceiling on outbound money, outside the app's trust domain. No override path.
package main

import (
	"log"
	"net/http"
	"os"
	"strconv"
	"time"

	"github.com/example/onionshop/internal/signer"
	"github.com/example/onionshop/internal/walletrpc"
)

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func main() {
	ceil, err := strconv.ParseInt(env("SIGNER_CEILING_PICONERO", "10000000000000"), 10, 64)
	if err != nil || ceil <= 0 {
		log.Fatal("signer: SIGNER_CEILING_PICONERO must be a positive integer")
	}
	hours, err := strconv.Atoi(env("SIGNER_WINDOW_HOURS", "24"))
	if err != nil || hours <= 0 {
		log.Fatal("signer: SIGNER_WINDOW_HOURS must be a positive integer")
	}
	appUser, appPass := env("SIGNER_APP_USER", ""), env("SIGNER_APP_PASSWORD", "")
	if appUser == "" || appPass == "" {
		log.Fatal("signer: SIGNER_APP_USER/PASSWORD required (the app presents these)")
	}
	l, err := signer.OpenLog(env("SIGNER_STATE", "/var/lib/signer/spends.jsonl"))
	if err != nil {
		log.Fatalf("signer: state: %v", err)
	}
	defer func() { _ = l.Close() }()
	s := &signer.Signer{
		Upstream:        env("WALLET_RPC_URL", "http://monero-wallet-rpc:18083/json_rpc"),
		WalletRPCUser:   env("WALLET_RPC_USER", ""),
		WalletRPCPass:   env("WALLET_RPC_PASSWORD", ""),
		AppUser:         appUser,
		AppPass:         appPass,
		WalletName:      env("XMR_WALLET_NAME", "onionshop"),
		WalletFilePass:  env("XMR_WALLET_PASSWORD", ""),
		CeilingPiconero: ceil,
		Window:          time.Duration(hours) * time.Hour,
		Log:             l,
		// monero-wallet-rpc demands HTTP Digest with connection-bound nonces; a plain
		// Basic client gets 401 and the whole wallet read path dies.
		Client: &http.Client{Timeout: 60 * time.Second,
			Transport: walletrpc.NewDigestTransport(env("WALLET_RPC_USER", ""), env("WALLET_RPC_PASSWORD", ""))},
	}
	addr := env("SIGNER_BIND", ":18085")
	log.Printf("signer: listening %s ceiling=%d window=%dh upstream=%s", addr, ceil, hours, s.Upstream)
	srv := &http.Server{Addr: addr, Handler: s, ReadHeaderTimeout: 10 * time.Second}
	log.Fatal(srv.ListenAndServe())
}
