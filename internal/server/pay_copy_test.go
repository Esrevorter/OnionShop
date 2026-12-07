package server

import (
	"bytes"
	"html/template"
	"path/filepath"
	"strings"
	"testing"
)

// TestPayPageRefreshCopy renders the REAL pay template through the REAL layout and
// asserts the auto-refresh is explained with the true interval, the lede is valid HTML
// (no nested <p>), and the address block renders. Permanent, DB-free, non-vacuous.
func TestPayPageRefreshCopy(t *testing.T) {
	dir := filepath.Join("..", "..", "web", "templates")
	all, err := filepath.Glob(filepath.Join(dir, "*.html"))
	if err != nil || len(all) == 0 {
		t.Fatalf("templates glob: %v", err)
	}
	// Per-page body define: layout + non-page extras + ONLY the pay page, exactly as
	// buildTemplates composes each page. Parsing every page_*.html together would let
	// the last file's {{define "body"}} override the pay page's.
	files := []string{filepath.Join(dir, "layout.html")}
	for _, f := range all {
		b := filepath.Base(f)
		if b == "layout.html" || strings.HasPrefix(b, "page_") {
			continue
		}
		files = append(files, f)
	}
	files = append(files, filepath.Join(dir, "page_pay.html"))
	tpl, err := template.New("page_pay.html").Funcs(templateFuncs).ParseFiles(files...)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	data := map[string]interface{}{
		"CsrfToken": "t", "IsSignedIn": true, "IsAuthenticated": true,
		"IsAdmin": false, "IsVendor": false, "PersonalPhrase": "",
		"PreferredCurrency": "USD", "MaintenanceOn": false, "HoneypotHidden": true,
		"MessagesUnread": int64(0), "DisputesOpen": int64(0), "FxNote": "",
		"MyTier":           map[string]interface{}{"Level": 1, "Name": "Silver"},
		"ShipsFromOptions": []string{}, "Error": "", "Flash": "",
		"Remaining": "11h 59m", "Expires": "2026-12-07 00:00",
		"OutstandingPiconero": int64(1000000000000), "LockedRate": 150.0,
		"Order": map[string]interface{}{
			"IDStr":        "00000000-0000-0000-0000-000000000001",
			"XmrAddress":   "44AFFq5kSiGBoZ4NMDwYtN18obc8AemS33DBLWs3H7otXft3XjrpDtQGv7SqSsaBYBb98uNbr2VBBEt7f2wfn3RVGQBEP3A",
			"XmrPaymentID": "", "Status": "awaiting_payment", "TotalUSDCents": int64(15000),
		},
	}
	var buf bytes.Buffer
	if err := tpl.ExecuteTemplate(&buf, "layout", data); err != nil {
		t.Fatalf("execute: %v", err)
	}
	out := buf.String()
	if !strings.Contains(out, "every 30 seconds") {
		t.Fatalf("pay page must explain the 30s auto-refresh")
	}
	if !strings.Contains(out, `http-equiv="refresh" content="30"`) {
		t.Fatalf("meta refresh interval missing")
	}
	if strings.Contains(out, `<p class="lede">Send the exact amount below to this order's private address. <p`) {
		t.Fatalf("nested <p> in lede is invalid HTML")
	}
	if !strings.Contains(out, "44AFFq5kSiGBoZ4NMDwYtN18obc8AemS33DBLWs3H7otXft3XjrpDtQGv7SqSsaBYBb98uNbr2VBBEt7f2wfn3RVGQBEP3A") {
		t.Fatalf("address block must render")
	}
	if !strings.Contains(out, "Refresh status") {
		t.Fatalf("manual refresh control must remain")
	}
}
