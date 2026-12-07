package server

import (
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
)

func TestCheckoutLandsOnTheInvoice(t *testing.T) {
	id := parseUUIDText("11111111-1111-1111-1111-111111111111")
	ref := parseUUIDText("22222222-2222-2222-2222-222222222222")
	if got := checkoutLandingPath([]pgtype.UUID{id}, ref); got != "/orders/"+uuidString(id)+"/pay" {
		t.Fatalf("single order landed on %q, want the pay page", got)
	}
	two := []pgtype.UUID{id, parseUUIDText("33333333-3333-3333-3333-333333333333")}
	if got := checkoutLandingPath(two, ref); !strings.HasPrefix(got, "/orders?ref=") {
		t.Fatalf("multi-vendor cart landed on %q, want the reference list", got)
	}
	if got := checkoutLandingPath(nil, ref); !strings.HasPrefix(got, "/orders?ref=") {
		t.Fatalf("empty cart landed on %q", got)
	}
	if got := checkoutLandingPath([]pgtype.UUID{{}}, ref); !strings.HasPrefix(got, "/orders?ref=") {
		t.Fatalf("invalid order id landed on %q; must not build a broken pay URL", got)
	}
}
