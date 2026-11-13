package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/analytics"
)

func TestAnalyticsShowcase(t *testing.T) {
	srv := httptest.NewServer(NewShowcaseHandler())
	defer srv.Close()

	// 1. Query pre-aggregated materialized rollup
	body, _ := json.Marshal(analytics.QueryRequest{
		Where: []analytics.Filter{
			{Column: "region", Operator: "=", Value: "us-east"},
		},
	})
	resp, err := http.Post(srv.URL+"/rollup/query", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatalf("POST /rollup/query failed: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d", resp.StatusCode)
	}
	var res analytics.QueryResult
	if err := json.NewDecoder(resp.Body).Decode(&res); err != nil {
		t.Fatalf("decode failed: %v", err)
	}
	if !res.FromRollup || len(res.Rows) != 1 || res.Rows[0]["revenue"] != 300.0 {
		t.Fatalf("unexpected rollup result: %+v", res)
	}
}
