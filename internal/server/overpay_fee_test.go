package server

import (
	"context"
	"os"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

func TestOverpayFeeDeterministicAcrossPolls(t *testing.T) {
	url := os.Getenv("DATABASE_URL")
	if url == "" {
		t.Skip("DATABASE_URL not set; runs against disposable clone")
	}
	pool, err := pgxpool.New(context.Background(), url)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	a := overpayFeeEstimate(context.Background(), pool)
	b := overpayFeeEstimate(context.Background(), pool)
	if a != b || a <= 0 {
		t.Fatalf("fee estimate must be stable and positive across polls: %d vs %d", a, b)
	}
}
