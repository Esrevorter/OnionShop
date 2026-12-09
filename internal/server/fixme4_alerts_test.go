package server

import (
	"context"
	"os"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

func TestFixme4U27AlertPersistsAndDedupes(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL unset")
	}
	p, err := pgxpool.New(context.Background(), dsn)
	if err != nil {
		t.Skipf("clone unreachable: %v", err)
	}
	defer p.Close()
	SetAlertPool(p)
	defer SetAlertPool(nil)
	alertf("critical", "money", "unit probe shortfall %d", 42)
	alertf("critical", "money", "unit probe shortfall %d", 42)
	var n int
	if err := p.QueryRow(context.Background(), `SELECT COUNT(*) FROM operator_alerts WHERE message='unit probe shortfall 42'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("U-27: dedupe failed, %d rows", n)
	}
	var sev string
	if err := p.QueryRow(context.Background(), `SELECT severity FROM operator_alerts WHERE message='unit probe shortfall 42'`).Scan(&sev); err != nil || sev != "critical" {
		t.Fatalf("U-27: severity wrong: %q %v", sev, err)
	}
}
