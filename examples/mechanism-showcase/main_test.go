package main

import (
	"bytes"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/mechanism"
)

func TestMechanismShowcaseHTTP(t *testing.T) {
	srv := httptest.NewServer(newHandler())
	defer srv.Close()

	payload, _ := json.Marshal(map[string]any{
		"num_items": 2,
		"bids": []mechanism.BundleBid{
			{BidderID: "A", BundleMask: 1, Valuation: 60},
			{BidderID: "B", BundleMask: 2, Valuation: 70},
			{BidderID: "C", BundleMask: 3, Valuation: 110},
		},
	})
	resp, err := http.Post(srv.URL+"/mechanism/vcg", "application/json", bytes.NewReader(payload))
	if err != nil {
		t.Fatalf("POST failed: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d", resp.StatusCode)
	}
	var out mechanism.VCGResult
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatalf("decode failed: %v", err)
	}
	if math.Abs(out.SocialWelfare-130.0) > 1e-9 || math.Abs(out.TotalRevenue-90.0) > 1e-9 {
		t.Fatalf("unexpected VCG output: %+v", out)
	}
}
