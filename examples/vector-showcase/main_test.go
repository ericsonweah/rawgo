package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestStandaloneVectorShowcase_EndToEnd(t *testing.T) {
	h := NewShowcaseHandler()
	body := bytes.NewBufferString(`{"vector":[0.9,0.1,0,0],"top_k":1}`)
	req := httptest.NewRequest(http.MethodPost, "/search", body)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d: %s", rec.Code, rec.Body.String())
	}
	var payload struct {
		Hits []struct {
			ID string `json:"id"`
		} `json:"hits"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("unmarshal failed: %v", err)
	}
	if len(payload.Hits) != 1 || payload.Hits[0].ID != "doc-auth" {
		t.Fatalf("expected doc-auth, got %+v", payload)
	}

	batchBody := bytes.NewBufferString(`[{"id":"doc-raft","vector":[0,0,0.98,0.02],"metadata":{"title":"Raft Group Commit"}}]`)
	batchRec := httptest.NewRecorder()
	h.ServeHTTP(batchRec, httptest.NewRequest(http.MethodPost, "/batch", batchBody))
	if batchRec.Code != http.StatusOK {
		t.Fatalf("POST /batch failed %d: %s", batchRec.Code, batchRec.Body.String())
	}

	inspRec := httptest.NewRecorder()
	h.ServeHTTP(inspRec, httptest.NewRequest(http.MethodGet, "/inspect", nil))
	if inspRec.Code != http.StatusOK {
		t.Fatalf("GET /inspect failed %d: %s", inspRec.Code, inspRec.Body.String())
	}
}
