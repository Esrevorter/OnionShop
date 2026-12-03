package server

import (
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
)

// A NULL address must be skipped, not abort the scan: pgx ends row iteration on
// a scan error, which silently discarded every payable order site-wide.
func TestPayableRejectsUnpayableRows(t *testing.T) {
	good := pgtype.Text{String: "BdDcT3B2", Valid: true}
	if !payable(good, 66416000000) {
		t.Fatal("a real order was rejected")
	}
	if payable(pgtype.Text{Valid: false}, 1000) {
		t.Fatal("NULL address accepted")
	}
	if payable(pgtype.Text{String: "", Valid: true}, 1000) {
		t.Fatal("empty address accepted")
	}
	if payable(good, 0) {
		t.Fatal("zero-amount order accepted")
	}
	if payable(good, -1) {
		t.Fatal("negative amount accepted")
	}
}
