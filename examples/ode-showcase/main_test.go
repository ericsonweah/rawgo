package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestODEShowcaseEndpoints(t *testing.T) {
	srv := httptest.NewServer(newODEShowcaseMux())
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/simulate")
	if err != nil {
		t.Fatalf("GET /simulate: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status=%d", resp.StatusCode)
	}
	var payload struct {
		MaxEnergyDrift float64 `json:"max_energy_drift"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if payload.MaxEnergyDrift > 1e-2 {
		t.Fatalf("expected small symplectic drift, got %f", payload.MaxEnergyDrift)
	}
}
