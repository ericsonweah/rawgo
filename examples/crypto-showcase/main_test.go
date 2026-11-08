package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestCryptoShowcaseHandler(t *testing.T) {
	h, err := newShowcaseHandler()
	if err != nil {
		t.Fatalf("newShowcaseHandler failed: %v", err)
	}
	req := httptest.NewRequest(http.MethodGet, "/seal?value=Ada.Lovelace@Example.com&alg=chacha20-poly1305", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d: %s", rec.Code, rec.Body.String())
	}
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	env, _ := out["envelope"].(string)
	bidx, _ := out["blind_index"].(string)
	dec, _ := out["decrypted"].(string)
	if !strings.HasPrefix(env, "enc:v1:k2-2026:chacha20-poly1305:") {
		t.Fatalf("unexpected envelope: %q", env)
	}
	if !strings.HasPrefix(bidx, "bidx:v1:k2-2026:") {
		t.Fatalf("unexpected blind_index: %q", bidx)
	}
	if dec != "Ada.Lovelace@Example.com" {
		t.Fatalf("unexpected decrypted value: %q", dec)
	}
}
