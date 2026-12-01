package proxy

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestEdgeShieldRateLimitCIDRBodyCapAndWAF(t *testing.T) {
	shield := NewEdgeShield()
	err := shield.SetHostPolicy(EdgeShieldPolicy{
		Enabled:        true,
		RequestsPerSec: 1,
		Burst:          2,
		AllowedCIDRs:   []string{"10.0.0.0/8", "127.0.0.1/32"},
		DeniedCIDRs:    []string{"10.9.9.9/32"},
		MaxBodyBytes:   32,
		BlockSQLiXSS:   true,
	}, "api.mesh.local")
	if err != nil {
		t.Fatalf("SetHostPolicy: %v", err)
	}

	upstream := shield.Wrap(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Body != nil {
			if _, err := io.ReadAll(r.Body); err != nil {
				http.Error(w, "body too large", http.StatusRequestEntityTooLarge)
				return
			}
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	}))

	// 1. Denied CIDR -> 403
	r1 := httptest.NewRequest(http.MethodGet, "http://api.mesh.local/v1/ping", nil)
	r1.RemoteAddr = "10.9.9.9:51234"
	w1 := httptest.NewRecorder()
	upstream.ServeHTTP(w1, r1)
	if w1.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for denied CIDR, got %d", w1.Code)
	}

	// 2. Outside AllowedCIDRs -> 403
	r2 := httptest.NewRequest(http.MethodGet, "http://api.mesh.local/v1/ping", nil)
	r2.RemoteAddr = "203.0.113.7:51234"
	w2 := httptest.NewRecorder()
	upstream.ServeHTTP(w2, r2)
	if w2.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for unlisted CIDR, got %d", w2.Code)
	}

	// 3. Lexical SQLi/XSS blocked -> 403
	r3 := httptest.NewRequest(http.MethodGet, "http://api.mesh.local/search?q=%3Cscript%3Ealert(1)%3C/script%3E", nil)
	r3.RemoteAddr = "127.0.0.1:41000"
	w3 := httptest.NewRecorder()
	upstream.ServeHTTP(w3, r3)
	if w3.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for XSS query, got %d", w3.Code)
	}

	// 4. Oversized body -> 413
	r4 := httptest.NewRequest(http.MethodPost, "http://api.mesh.local/upload", bytes.NewReader(bytes.Repeat([]byte("a"), 128)))
	r4.RemoteAddr = "127.0.0.1:41000"
	w4 := httptest.NewRecorder()
	upstream.ServeHTTP(w4, r4)
	if w4.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected 413 for oversized body, got %d", w4.Code)
	}

	// 5. Burst=2 allows 2 requests then 3rd returns 429, while ACME HTTP-01 bypasses rate limit
	for i := 0; i < 2; i++ {
		req := httptest.NewRequest(http.MethodGet, "http://api.mesh.local/v1/ok", nil)
		req.RemoteAddr = "10.1.2.3:42000"
		rec := httptest.NewRecorder()
		upstream.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200 on request %d, got %d", i+1, rec.Code)
		}
	}
	rLimited := httptest.NewRequest(http.MethodGet, "http://api.mesh.local/v1/ok", nil)
	rLimited.RemoteAddr = "10.1.2.3:42000"
	wLimited := httptest.NewRecorder()
	upstream.ServeHTTP(wLimited, rLimited)
	if wLimited.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429 after burst exhausted, got %d", wLimited.Code)
	}

	rACME := httptest.NewRequest(http.MethodGet, "http://api.mesh.local/.well-known/acme-challenge/tok123", nil)
	rACME.RemoteAddr = "10.1.2.3:42000"
	wACME := httptest.NewRecorder()
	upstream.ServeHTTP(wACME, rACME)
	if wACME.Code != http.StatusOK {
		t.Fatalf("expected ACME challenge bypass 200, got %d", wACME.Code)
	}

	m := shield.Metrics("api.mesh.local")
	if m.AllowedTotal != 2 || m.RateLimitedTotal != 1 || m.CIDRBlockedTotal != 2 || m.WAFBlockedTotal != 1 || m.OversizedBodyTotal != 1 {
		t.Fatalf("unexpected shield metrics: %+v", m)
	}
}
