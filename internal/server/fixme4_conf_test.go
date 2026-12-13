package server

import (
	"os"
	"sync"
	"testing"
)

func TestFixme4U28ConfirmationPolicy(t *testing.T) {
	old := os.Getenv("XMR_CONFIRMATIONS_REQUIRED")
	defer func() { _ = os.Setenv("XMR_CONFIRMATIONS_REQUIRED", old) }()
	for _, tc := range []struct {
		in   string
		want int
	}{{"", 10}, {"3", 3}, {"10", 10}, {"0", 10}, {"-2", 10}, {"abc", 10}, {"101", 10}} {
		_ = os.Setenv("XMR_CONFIRMATIONS_REQUIRED", tc.in)
		confOnce = sync.Once{}
		if got := ConfirmationsRequired(); got != tc.want {
			t.Fatalf("U-28: env %q => %d, want %d", tc.in, got, tc.want)
		}
	}
}
