package main

import (
	"encoding/csv"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/faker"
)

func TestStandaloneFakerShowcaseEndpoints(t *testing.T) {
	srv := NewShowcaseServer(2026, faker.LocaleEnUS)

	// 1. Deterministic /api/profiles across repeated requests
	req1 := httptest.NewRequest(http.MethodGet, "/api/profiles?seed=4242&locale=fr_FR&count=6", nil)
	rec1 := httptest.NewRecorder()
	srv.ServeHTTP(rec1, req1)
	if rec1.Code != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d: %s", rec1.Code, rec1.Body.String())
	}

	req2 := httptest.NewRequest(http.MethodGet, "/api/profiles?seed=4242&locale=fr_FR&count=6", nil)
	rec2 := httptest.NewRecorder()
	srv.ServeHTTP(rec2, req2)
	if rec1.Body.String() != rec2.Body.String() {
		t.Fatal("expected identical JSON response for identical seed and locale")
	}

	// 2. Relational dataset endpoint with verified foreign-key integrity
	dsReq := httptest.NewRequest(http.MethodGet, "/api/dataset?seed=9001&locale=de_DE", nil)
	dsRec := httptest.NewRecorder()
	srv.ServeHTTP(dsRec, dsReq)
	if dsRec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK on /api/dataset, got %d", dsRec.Code)
	}
	var ds faker.RelationalDataset
	if err := json.Unmarshal(dsRec.Body.Bytes(), &ds); err != nil {
		t.Fatalf("unmarshal dataset failed: %v", err)
	}
	if err := ds.VerifyIntegrity(); err != nil {
		t.Fatalf("dataset integrity failed: %v", err)
	}

	// 3. Streaming JSONL export
	jsonlReq := httptest.NewRequest(http.MethodGet, "/api/export.jsonl?seed=77", nil)
	jsonlRec := httptest.NewRecorder()
	srv.ServeHTTP(jsonlRec, jsonlReq)
	if jsonlRec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK on /api/export.jsonl, got %d", jsonlRec.Code)
	}
	lines := strings.Split(strings.TrimSpace(jsonlRec.Body.String()), "\n")
	if len(lines) != 10 {
		t.Fatalf("expected 10 JSONL lines, got %d", len(lines))
	}

	// 4. Streaming CSV export
	csvReq := httptest.NewRequest(http.MethodGet, "/api/export.csv?seed=77", nil)
	csvRec := httptest.NewRecorder()
	srv.ServeHTTP(csvRec, csvReq)
	if csvRec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK on /api/export.csv, got %d", csvRec.Code)
	}
	rows, err := csv.NewReader(strings.NewReader(csvRec.Body.String())).ReadAll()
	if err != nil || len(rows) != 11 {
		t.Fatalf("expected 11 CSV rows (1 header + 10 records), got %d (err=%v)", len(rows), err)
	}
}
