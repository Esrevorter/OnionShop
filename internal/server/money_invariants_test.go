package server

import (
	"context"
	"testing"
	"time"
)

// The daemon is the authority on address validity and network. A mainnet address
// must be reported as mainnet so the request can be refused on a testnet stack.
func TestCheckXMRAddressAgainstDaemon(t *testing.T) {
	recordLiveGate(t)
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	want, err := DaemonNettype(ctx)
	if err != nil {
		t.Skipf("daemon unreachable: %v", err)
	}
	cases := map[string]string{
		"4AdUndXHHZ6cfufTMvppY6JwXNouMBzSkbLYfpAV5Usx3skxNgYeYTRJ5UzqtReoS44qo9mtmXCqY45DJ852K5Jv2684Rge": "mainnet",
	}
	for addr, net := range cases {
		ok, got, err := CheckXMRAddress(ctx, addr)
		if err != nil {
			t.Skipf("validate_address unavailable: %v", err)
		}
		if !ok {
			t.Fatalf("a well-formed address reported invalid")
		}
		if got != net {
			t.Fatalf("nettype = %q, want %q", got, net)
		}
		if want != net {
			t.Logf("stack runs %s; address is %s — request must be refused", want, got)
		}
	}
	if ok, _, err := CheckXMRAddress(ctx, "not-an-address"); err == nil && ok {
		t.Fatal("garbage accepted as a valid address")
	}
}
