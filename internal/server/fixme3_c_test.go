package server

import (
	"os"
	"strings"
	"testing"
)

func TestFixme3CPins(t *testing.T) {
	e, err := os.ReadFile("../../web/templates/page_pgp2fa_enrol.html")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(e), "name=\"current_password\"") {
		t.Fatalf("T-02: enrol form must carry the step-up password field")
	}
	ac, err := os.ReadFile("../../web/templates/page_account.html")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(ac), "backup-codes/regenerate") {
		t.Fatalf("T-01: account page must offer regenerate")
	}
	ph, err := os.ReadFile("product_handlers.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(ph), "if !a.requireFriction(w, r, productPurpose) {\n\t\ta.handleProductList(w, r)") {
		t.Fatalf("T-07: remove must require friction")
	}
	asx, err := os.ReadFile("account_security.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(asx), "left(replace(gen_random_uuid()::text,'-',''),4)") {
		t.Fatalf("T-10: delete username must avoid collisions")
	}
}
