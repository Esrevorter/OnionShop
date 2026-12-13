package server

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

// U-56: alertOnce must collapse repeats into ONE unacked row and re-arm only
// after an operator acks. Counting rows, not merely "no error".
func TestFixme4U56AlertOnceUntilAcked(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL unset")
	}
	ctx := context.Background()
	p, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Skipf("clone unreachable: %v", err)
	}
	defer p.Close()
	prev := alertPool
	SetAlertPool(p)
	defer SetAlertPool(prev)
	key := "u56-test-key"
	defer func() { _, _ = p.Exec(ctx, `DELETE FROM operator_alerts WHERE message LIKE 'u56 alertOnce probe%'`) }()
	n := func() int {
		var c int
		if err := p.QueryRow(ctx, `SELECT count(*) FROM operator_alerts WHERE message LIKE 'u56 alertOnce probe%'`).Scan(&c); err != nil {
			t.Fatal(err)
		}
		return c
	}
	alertOnce("high", "ops", key, "u56 alertOnce probe first")
	alertOnce("high", "ops", key, "u56 alertOnce probe second")
	alertOnce("high", "ops", key, "u56 alertOnce probe third")
	if got := n(); got != 1 {
		t.Fatalf("U-56: repeats must collapse to one unacked row, got %d", got)
	}
	if _, err := p.Exec(ctx, `UPDATE operator_alerts SET acked_at=now() WHERE message LIKE 'u56 alertOnce probe%'`); err != nil {
		t.Fatal(err)
	}
	alertOnce("high", "ops", key, "u56 alertOnce probe after ack")
	if got := n(); got != 2 {
		t.Fatalf("U-56: an ack must re-arm the alert, got %d rows", got)
	}
}

// U-56: the definite branch must alert, and must NOT set the ambiguity latch.
func TestFixme4U56DefiniteFailureWired(t *testing.T) {
	b, err := os.ReadFile("order_notifications.go")
	if err != nil {
		t.Skip("source not reachable from test wd")
	}
	s := string(b)
	i := strings.Index(s, "func refundOrder(")
	if i < 0 {
		t.Fatal("refundOrder missing")
	}
	j := strings.Index(s[i+10:], "\nfunc ")
	body := s[i:]
	if j >= 0 {
		body = s[i : i+10+j]
	}
	if !strings.Contains(body, "refund-definite-failure:") {
		t.Fatal("U-56: definite send failure must raise a stable-key alert")
	}
	amb := strings.Index(body, "if AmbiguousBroadcast(err) {")
	els := strings.Index(body, "} else {")
	once := strings.Index(body, "alertOnce(")
	if amb < 0 || els < 0 || once < 0 || !(amb < els && els < once) {
		t.Fatal("U-56: alertOnce must sit in the ELSE branch (definite), not the ambiguity branch")
	}
}
