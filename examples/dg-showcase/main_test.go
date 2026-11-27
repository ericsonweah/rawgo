package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestDGShowcaseHealthz(t *testing.T) {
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
	if payload["high_order_verified"] != true || payload["shock_tvb_verified"] != true {
		t.Fatalf("unexpected healthz payload: %+v", payload)
	}
}
