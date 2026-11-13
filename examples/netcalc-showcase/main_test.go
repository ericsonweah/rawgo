package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/netcalc"
)

func TestNetCalcShowcaseEndpoints(t *testing.T) {
	srv := httptest.NewServer(newNetCalcShowcaseMux())
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/pboo")
	if err != nil {
		t.Fatalf("GET /pboo: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status=%d", resp.StatusCode)
	}
	var cmp netcalc.PBOOComparison
	if err := json.NewDecoder(resp.Body).Decode(&cmp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if cmp.PBOOEndToEndDelay <= 0 || cmp.DelayReductionPct < 40.0 {
		t.Fatalf("unexpected PBOO comparison: %+v", cmp)
	}
}
