package proxy

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestEdgeShieldMaintenanceCurtainOperatorBypassAndACMEPassThrough(t *testing.T) {
	shield := NewEdgeShield()
	err := shield.SetHostPolicy(EdgeShieldPolicy{
		Enabled:                  false, // Maintenance curtain works independently even if WAF/rate-limiting is off
		MaintenanceMode:          true,
		MaintenanceTitle:         "Database Schema Upgrade",
		MaintenanceMessage:       "Cutover in progress; public traffic paused.",
		MaintenanceRetryAfterSec: 120,
		MaintenanceBypassCIDRs:   []string{"10.42.0.0/16", "203.0.113.7"},
		MaintenanceStatusURL:     "/status/acme",
	}, "app.acme.test")
	if err != nil {
		t.Fatalf("SetHostPolicy: %v", err)
	}

	upstream := shield.Wrap(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("LIVE_UPSTREAM:" + r.URL.Path))
	}))

	// 1. Public browser visitor gets 503 HTML + Retry-After: 120
	pubReq := httptest.NewRequest(http.MethodGet, "http://app.acme.test/dashboard", nil)
	pubReq.RemoteAddr = "198.51.100.25:51234"
	pubReq.Header.Set("Accept", "text/html,application/xhtml+xml")
	pubRec := httptest.NewRecorder()
	upstream.ServeHTTP(pubRec, pubReq)
	if pubRec.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 for public IP, got %d", pubRec.Code)
	}
	if pubRec.Header().Get("Retry-After") != "120" {
		t.Fatalf("expected Retry-After=120, got %q", pubRec.Header().Get("Retry-After"))
	}
	if !strings.Contains(pubRec.Body.String(), "Database Schema Upgrade") || !strings.Contains(pubRec.Body.String(), "/status/acme") {
		t.Fatalf("unexpected maintenance HTML: %s", pubRec.Body.String())
	}

	// 2. Public API client gets 503 JSON
	apiReq := httptest.NewRequest(http.MethodGet, "http://app.acme.test/api/v1/orders", nil)
	apiReq.RemoteAddr = "198.51.100.25:51235"
	apiReq.Header.Set("Accept", "application/json")
	apiRec := httptest.NewRecorder()
	upstream.ServeHTTP(apiRec, apiReq)
	if apiRec.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 JSON for public API client, got %d", apiRec.Code)
	}
	var payload map[string]any
	if err := json.Unmarshal(apiRec.Body.Bytes(), &payload); err != nil || payload["maintenance"] != true {
		t.Fatalf("expected structured maintenance JSON, got %s (err=%v)", apiRec.Body.String(), err)
	}

	// 3. Operator CIDR bypass reaches live upstream (200 OK)
	opReq := httptest.NewRequest(http.MethodGet, "http://app.acme.test/dashboard", nil)
	opReq.RemoteAddr = "10.42.9.14:60111"
	opRec := httptest.NewRecorder()
	upstream.ServeHTTP(opRec, opReq)
	if opRec.Code != http.StatusOK || !strings.Contains(opRec.Body.String(), "LIVE_UPSTREAM:/dashboard") {
		t.Fatalf("expected operator CIDR bypass 200 OK, got %d (%s)", opRec.Code, opRec.Body.String())
	}

	// 4. ACME HTTP-01 challenge path ALWAYS bypasses maintenance curtain even from public IPs
	acmeReq := httptest.NewRequest(http.MethodGet, "http://app.acme.test/.well-known/acme-challenge/token123", nil)
	acmeReq.RemoteAddr = "198.51.100.99:44123"
	acmeRec := httptest.NewRecorder()
	upstream.ServeHTTP(acmeRec, acmeReq)
	if acmeRec.Code != http.StatusOK {
		t.Fatalf("expected ACME HTTP-01 challenge 200 OK during maintenance, got %d", acmeRec.Code)
	}

	m := shield.Metrics("app.acme.test")
	if m.MaintenanceServedTotal != 2 || m.MaintenanceBypassedTotal != 1 {
		t.Fatalf("unexpected maintenance metrics: %+v", m)
	}
}
