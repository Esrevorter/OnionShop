package main

import (
	"os"
	"strings"
	"testing"
	"time"
)

// U-263: a single transient upstream 429 must not cost a full interval, because
// the staleness window fails checkout closed. The delay decision is pure so it is
// testable without a network or a 15-minute wait.
func TestRetryDelayBacksOffThenReverts(t *testing.T) {
	for _, c := range []struct{ fails, interval, want int }{
		{0, 900, 900}, {1, 900, 60}, {2, 900, 120}, {3, 900, 240},
		{4, 900, 900}, {9, 900, 900},
		{1, 30, 30}, // never wait longer than the configured cadence
	} {
		if got := retryDelay(c.fails, c.interval); got != time.Duration(c.want)*time.Second {
			t.Fatalf("U-263: retryDelay(%d,%d)=%s want %ds", c.fails, c.interval, got, c.want)
		}
	}
}

// The function existing is not enough — the loop must actually use it.
func TestRetryDelayIsWiredIntoTheLoop(t *testing.T) {
	b, err := os.ReadFile("main.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "d := retryDelay(fails, interval)") {
		t.Fatal("U-263: the fetch loop does not call retryDelay — backoff is dead code")
	}
	if !strings.Contains(string(b), `log.Printf("fx-feed: retrying in %s (failure %d)", d, fails)`) {
		t.Fatal("U-263: retries are not logged — an operator cannot see them")
	}
}
