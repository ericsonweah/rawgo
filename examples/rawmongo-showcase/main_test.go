package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/rawmongo"
)

func TestStandaloneRawMongoShowcase(t *testing.T) {
	srv, err := rawmongo.StartMiniMongo()
	if err != nil {
		t.Fatalf("StartMiniMongo: %v", err)
	}
	defer func() { _ = srv.Close() }()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	client, err := rawmongo.Connect(ctx, srv.URI())
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	defer func() { _ = client.Close(ctx) }()

	handler := NewHandler(client, "showcase_test_db")
	req := httptest.NewRequest(http.MethodGet, "/showcase", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d: %s", rec.Code, rec.Body.String())
	}

	var payload map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode response JSON: %v", err)
	}
	if payload["organization_slug"] != "rawgo-cloud" {
		t.Fatalf("expected organization_slug=rawgo-cloud, got %v", payload["organization_slug"])
	}
	if payload["project_count"] != float64(2) {
		t.Fatalf("expected project_count=2, got %v", payload["project_count"])
	}
}
