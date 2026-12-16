package server

import (
	"net/http"
	"os"

	"github.com/example/onionshop/internal/walletrpc"
)

// walletTransport keeps the env-reading behaviour for the app's call sites. The digest
// implementation now lives in internal/walletrpc so wallet-signer reuses it verbatim.
func walletTransport() http.RoundTripper {
	return walletrpc.NewDigestTransport(os.Getenv("XMR_WALLET_RPC_USER"), os.Getenv("XMR_WALLET_RPC_PASSWORD"))
}
