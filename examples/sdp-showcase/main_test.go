package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestSDPShowcaseHealthz(t *testing.T) {
	srv := httptest.NewServer(NewHandler())
	defer srv.Close()
	res, err := http.Get(srv.URL + "/healthz")
	if err != nil {
		t.Fatalf("GET /healthz: %v", err)
	}
	defer res.Body.Close()
	var payload map[string]any
	if err := json.NewDecoder(res.Body).Decode(&payload); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if payload["psd_and_gap_verified"] != true {
		t.Fatalf("unexpected healthz payload: %+v", payload)
	}
}
