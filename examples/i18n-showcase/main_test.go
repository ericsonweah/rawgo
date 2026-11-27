package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestStandaloneI18nShowcase_EndToEnd(t *testing.T) {
	h := NewShowcaseHandler()

	req := httptest.NewRequest(http.MethodGet, "/translate?name=%3Cscript%3E&role=admin&count=3", nil)
	req.Header.Set("Accept-Language", "ar-EG;q=0.9, en-US;q=0.7")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d", rec.Code)
	}
	var payload map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("unmarshal failed: %v", err)
	}
	if payload["locale"] != "ar-EG" || payload["direction"] != "rtl" {
		t.Fatalf("expected ar-EG rtl, got %+v", payload)
	}
	welcome := payload["welcome"].(string)
	if strings.Contains(welcome, "<script>") || !strings.Contains(welcome, "&lt;script&gt;") {
		t.Fatalf("expected HTML-escaped welcome, got %q", welcome)
	}
}
