package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/pareto"
)

func TestParetoShowcaseHTTP(t *testing.T) {
	srv := httptest.NewServer(newHandler())
	defer srv.Close()

	payload, _ := json.Marshal(map[string]any{
		"ref_point": [2]float64{5.0, 5.0},
		"candidates": []pareto.Candidate{
			{ID: "c1", Objectives: []float64{1.0, 4.0}},
			{ID: "c2", Objectives: []float64{2.0, 2.0}},
			{ID: "c3", Objectives: []float64{4.0, 1.0}},
			{ID: "c4", Objectives: []float64{3.5, 3.5}},
		},
	})
	resp, err := http.Post(srv.URL+"/pareto/sort", "application/json", bytes.NewReader(payload))
	if err != nil {
		t.Fatalf("POST failed: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d", resp.StatusCode)
	}
	var out struct {
		NumFronts     int     `json:"num_fronts"`
		Rank0Count    int     `json:"rank0_count"`
		Hypervolume2D float64 `json:"hypervolume2d"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatalf("decode failed: %v", err)
	}
	if out.NumFronts != 2 || out.Rank0Count != 3 || out.Hypervolume2D <= 10.0 {
		t.Fatalf("unexpected pareto output: %+v", out)
	}
}
