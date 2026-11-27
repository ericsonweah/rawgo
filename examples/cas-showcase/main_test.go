package main

import (
	"bytes"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestCASShowcaseHTTP(t *testing.T) {
	srv := httptest.NewServer(newHandler())
	defer srv.Close()

	resp, err := http.Post(srv.URL+"/cas/groebner", "application/json", bytes.NewReader([]byte(`{"eval_x":0.0}`)))
	if err != nil {
		t.Fatalf("POST failed: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d", resp.StatusCode)
	}
	var out struct {
		DerivativeVal float64  `json:"derivative_val"`
		BasisCount    int      `json:"basis_count"`
		GroebnerBasis []string `json:"groebner_basis"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatalf("decode failed: %v", err)
	}
	if math.Abs(out.DerivativeVal-2.0) > 1e-9 || out.BasisCount != 2 {
		t.Fatalf("unexpected CAS showcase output: %+v", out)
	}
}
