package main

import (
	"bytes"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestTDAShowcaseHTTP(t *testing.T) {
	srv := httptest.NewServer(newHandler())
	defer srv.Close()

	circle := make([][]float64, 12)
	for i := 0; i < 12; i++ {
		theta := 2.0 * math.Pi * float64(i) / 12.0
		circle[i] = []float64{math.Cos(theta), math.Sin(theta)}
	}
	payload, _ := json.Marshal(map[string]any{
		"points":     circle,
		"max_radius": 1.8,
		"scale":      0.75,
	})
	resp, err := http.Post(srv.URL+"/tda/homology", "application/json", bytes.NewReader(payload))
	if err != nil {
		t.Fatalf("POST failed: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d", resp.StatusCode)
	}
	var out struct {
		MaxH1Lifetime float64 `json:"max_h1_lifetime"`
		Betti         []int   `json:"betti"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatalf("decode failed: %v", err)
	}
	if out.MaxH1Lifetime < 1.0 || len(out.Betti) != 2 || out.Betti[0] != 1 || out.Betti[1] != 1 {
		t.Fatalf("unexpected TDA output: %+v", out)
	}
}
