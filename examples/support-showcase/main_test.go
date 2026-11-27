package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestStandaloneSupportShowcaseEndpoints(t *testing.T) {
	handler := NewShowcaseServer()

	// 1. GET /api/releases?env=prod&page=1&per_page=1
	req1 := httptest.NewRequest(http.MethodGet, "/api/releases?env=prod&page=1&per_page=1", nil)
	rec1 := httptest.NewRecorder()
	handler.ServeHTTP(rec1, req1)
	if rec1.Code != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d: %s", rec1.Code, rec1.Body.String())
	}
	var relResp struct {
		Page struct {
			Items      []ReleaseAsset `json:"items"`
			TotalItems int            `json:"total_items"`
			TotalPages int            `json:"total_pages"`
			HasNext    bool           `json:"has_next"`
		} `json:"page"`
		EnvCounts map[string]int `json:"env_counts"`
	}
	if err := json.Unmarshal(rec1.Body.Bytes(), &relResp); err != nil {
		t.Fatalf("failed to decode releases response: %v", err)
	}
	if relResp.Page.TotalItems != 2 || len(relResp.Page.Items) != 1 || !relResp.Page.HasNext {
		t.Fatalf("unexpected paginated slice result: %+v", relResp.Page)
	}
	if relResp.EnvCounts["prod"] != 2 || relResp.EnvCounts["staging"] != 1 {
		t.Fatalf("unexpected env counts: %+v", relResp.EnvCounts)
	}

	// 2. POST /api/transform
	payload := map[string]any{
		"raw_service": "HTTPGatewayService",
		"secret_key":  "sk_live_998877665544",
		"size_bytes":  2097152,
		"tags":        []string{"security", "edge", "security"},
		"metadata": map[string]any{
			"region": map[string]any{"primary": "us-east-1"},
		},
	}
	body, _ := json.Marshal(payload)
	req2 := httptest.NewRequest(http.MethodPost, "/api/transform", bytes.NewReader(body))
	rec2 := httptest.NewRecorder()
	handler.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d: %s", rec2.Code, rec2.Body.String())
	}
	var transResp map[string]any
	if err := json.Unmarshal(rec2.Body.Bytes(), &transResp); err != nil {
		t.Fatalf("failed to decode transform response: %v", err)
	}
	if transResp["service_snake"] != "http_gateway_service" || transResp["human_size"] != "2.00 MiB" {
		t.Fatalf("unexpected transform output: %+v", transResp)
	}

	// 3. GET /api/parallel-verify
	req3 := httptest.NewRequest(http.MethodGet, "/api/parallel-verify", nil)
	rec3 := httptest.NewRecorder()
	handler.ServeHTTP(rec3, req3)
	if rec3.Code != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d", rec3.Code)
	}
}
