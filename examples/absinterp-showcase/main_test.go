package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/absinterp"
)

func TestAbsInterpShowcaseEndpoints(t *testing.T) {
	srv := httptest.NewServer(newAbsInterpShowcaseMux())
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/verify")
	if err != nil {
		t.Fatalf("GET /verify: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status=%d", resp.StatusCode)
	}
	var report absinterp.LoopFixpointReport
	if err := json.NewDecoder(resp.Body).Decode(&report); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if !report.ArrayBoundsSafe {
		t.Fatalf("expected ArrayBoundsSafe=true, got %+v", report)
	}
}
