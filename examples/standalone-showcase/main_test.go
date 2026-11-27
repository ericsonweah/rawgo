package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestStandaloneDirectPrimitiveCompositionWithoutMVC(t *testing.T) {
	ctx := context.Background()
	h, cleanup, err := NewStandaloneApp(ctx, t.TempDir())
	if err != nil {
		t.Fatalf("NewStandaloneApp: %v", err)
	}
	defer cleanup()

	// 1. Invalid note rejected by primitives/validation with 422
	badRec := httptest.NewRecorder()
	h.ServeHTTP(badRec, httptest.NewRequest(http.MethodPost, "/notes", strings.NewReader(`{"id":"n-1","title":"a","author":""}`)))
	if badRec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("invalid POST status = %d, want 422", badRec.Code)
	}

	// 2. Valid note persisted via primitives/store
	okRec := httptest.NewRecorder()
	h.ServeHTTP(okRec, httptest.NewRequest(http.MethodPost, "/notes", strings.NewReader(`{"id":"n-1","title":"Standalone Note","author":"Alice"}`)))
	if okRec.Code != http.StatusCreated {
		t.Fatalf("valid POST status = %d, want 201 (%s)", okRec.Code, okRec.Body.String())
	}

	// 3. GET retrieves note and caches via primitives/cache
	getRec := httptest.NewRecorder()
	h.ServeHTTP(getRec, httptest.NewRequest(http.MethodGet, "/notes/n-1", nil))
	if getRec.Code != http.StatusOK || !strings.Contains(getRec.Body.String(), "Standalone Note") {
		t.Fatalf("GET status = %d, body = %s", getRec.Code, getRec.Body.String())
	}
	if getRec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Error("missing security header from primitives/security middleware")
	}
}
