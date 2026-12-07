package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

// Reproduces the live failure: get_transfers reports the account PRIMARY address
// while the payment went to subaddress 2. Matching on address alone misses it.
func TestCheckPaymentMatchesSubaddressIndex(t *testing.T) {
	const primary = "PRIMARY_ADDRESS"
	const sub = "SUBADDRESS_2"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Method string `json:"method"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		w.Header().Set("Content-Type", "application/json")
		switch req.Method {
		case "get_address":
			_, _ = w.Write([]byte(`{"result":{"address":"` + primary + `","addresses":[
				{"address":"` + primary + `","address_index":0},
				{"address":"` + sub + `","address_index":2}]}}`))
		case "get_transfers":
			_, _ = w.Write([]byte(`{"result":{"in":[{"txid":"abc","amount":66416000000,
				"confirmations":111,"address":"` + primary + `",
				"subaddr_index":{"major":0,"minor":2}}]}}`))
		default:
			_, _ = w.Write([]byte(`{"result":{}}`))
		}
	}))
	defer srv.Close()
	p := NewRPCProvider()
	p.rpcURL = srv.URL
	p.client = srv.Client()
	p.confirmations = 3
	ok, tx, err := p.CheckPayment(context.Background(), parseUUIDText("11111111-1111-1111-1111-111111111111"), sub, 66416000000)
	if err != nil || !ok || tx != "abc" {
		t.Fatalf("subaddress payment not detected: ok=%v tx=%q err=%v", ok, tx, err)
	}
	amt, _, confs, found, err := p.ObservedAmount(context.Background(), parseUUIDText("11111111-1111-1111-1111-111111111111"), sub)
	if err != nil || !found || amt != 66416000000 || confs != 111 {
		t.Fatalf("ObservedAmount missed it: amt=%d confs=%d found=%v err=%v", amt, confs, found, err)
	}
	// A different subaddress must NOT match.
	if ok, _, _ := p.CheckPayment(context.Background(), parseUUIDText("22222222-2222-2222-2222-222222222222"), "SUBADDRESS_9", 1); ok {
		t.Fatal("matched a payment belonging to another subaddress")
	}
}
