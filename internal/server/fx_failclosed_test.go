package server

import "testing"

func TestGetRateFailClosed(t *testing.T) {
	e := NewExchangeRates()
	e.rates = map[string]float64{}
	if _, err := e.GetRate("EUR"); err == nil {
		t.Fatalf("missing EUR rate must error, not guess 1.0")
	}
	if r, err := e.GetRate("USD"); err != nil || r != 1.0 {
		t.Fatalf("USD identity must stay 1.0,nil got %v,%v", r, err)
	}
}

func TestUSDCentsToPiconeroFailClosed(t *testing.T) {
	e := NewExchangeRates()
	e.rates = map[string]float64{}
	if _, err := e.USDCentsToPiconero(1000); err == nil {
		t.Fatalf("missing XMR/USD must error, not divide by zero")
	}
	e.rates = map[string]float64{"XMR_USD": 150.0}
	p, err := e.USDCentsToPiconero(15000)
	if err != nil || p <= 0 {
		t.Fatalf("valid rate must price positively got %d,%v", p, err)
	}
}
