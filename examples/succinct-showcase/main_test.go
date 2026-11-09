package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestSuccinctShowcaseEndpoints(t *testing.T) {
	srv := httptest.NewServer(newSuccinctShowcaseMux())
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/summary")
	if err != nil {
		t.Fatalf("GET /summary: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status=%d", resp.StatusCode)
	}
	var payload struct {
		NextGEQ100            uint64 `json:"next_geq_100"`
		WaveletRangeQuantile  int    `json:"wavelet_range_quantile"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if payload.NextGEQ100 != 130 || payload.WaveletRangeQuantile != 4 {
		t.Fatalf("unexpected succinct summary: %+v", payload)
	}
}
