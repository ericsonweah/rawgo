package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSecurityShowcaseEndToEnd(t *testing.T) {
	if err := runSmoke(); err != nil {
		t.Fatalf("runSmoke failed: %v", err)
	}

	bundle, err := NewSecurityShowcase()
	if err != nil {
		t.Fatalf("NewSecurityShowcase: %v", err)
	}

	// Verify /security/metrics returns recorded security events and counters
	req := httptest.NewRequest(http.MethodGet, "https://app.rawgo.local/security/metrics", nil)
	req.Host = "app.rawgo.local"
	rec := httptest.NewRecorder()
	bundle.Handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"decisions_allowed"`) {
		t.Fatalf("unexpected /security/metrics response: %d %s", rec.Code, rec.Body.String())
	}
}
