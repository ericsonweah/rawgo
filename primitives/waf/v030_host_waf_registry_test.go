package waf

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestHostWAFRegistryMonitorEnforceExclusionsAndBodyReplay(t *testing.T) {
	reg := NewHostWAFRegistry()
	var downstreamBody string
	h := reg.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		downstreamBody = string(raw)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	}))

	// 1. Monitor mode records forensic hit and forwards full request body without blocking.
	reg.SetPolicy(HostWAFPolicy{
		Host:                   "api.example.test",
		Enabled:                true,
		Mode:                   "monitor",
		ParanoiaScoreThreshold: 40,
		BlockCloudMetadataSSRF: true,
	})
	req1 := httptest.NewRequest(http.MethodPost, "http://api.example.test:8080/search?q=1'+OR+1=1--", strings.NewReader(`{"note":"preserve-full-body"}`))
	req1.RemoteAddr = "203.0.113.9:51234"
	rec1 := httptest.NewRecorder()
	h.ServeHTTP(rec1, req1)
	if rec1.Code != http.StatusOK || rec1.Header().Get("X-RawGo-WAF-Action") != "monitored" {
		t.Fatalf("expected monitor pass-through with X-RawGo-WAF-Action=monitored, got status=%d hdr=%s", rec1.Code, rec1.Header().Get("X-RawGo-WAF-Action"))
	}
	if downstreamBody != `{"note":"preserve-full-body"}` {
		t.Fatalf("expected downstream body preserved intact, got %q", downstreamBody)
	}

	// 2. Enforce mode blocks SQLi, XSS, path traversal, and cloud-metadata SSRF with 403.
	reg.SetPolicy(HostWAFPolicy{
		Host:                   "api.example.test",
		Enabled:                true,
		Mode:                   "enforce",
		ParanoiaScoreThreshold: 40,
		BlockCloudMetadataSSRF: true,
		AllowlistIPs:           []string{"10.99.0.0/16"},
	})
	for _, u := range []string{
		"http://api.example.test/users?id=1+UNION+SELECT+password+FROM+users",
		"http://api.example.test/comment?html=<script>alert(1)</script>",
		"http://api.example.test/fetch?target=http://169.254.169.254/latest/meta-data/",
		"http://api.example.test/files/%2e%2e/%2e%2e/etc/passwd",
	} {
		req := httptest.NewRequest(http.MethodGet, u, nil)
		req.RemoteAddr = "198.51.100.42:40000"
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("expected 403 Forbidden for %s, got %d", u, rec.Code)
		}
	}

	// 3. Allowlisted CIDR bypasses WAF cleanly.
	allowReq := httptest.NewRequest(http.MethodGet, "http://api.example.test/users?id=1+UNION+SELECT+1", nil)
	allowReq.RemoteAddr = "10.99.4.12:41111"
	allowRec := httptest.NewRecorder()
	h.ServeHTTP(allowRec, allowReq)
	if allowRec.Code != http.StatusOK || allowRec.Header().Get("X-RawGo-WAF-Action") != "bypass" {
		t.Fatalf("expected allowlisted CIDR bypass 200, got %d (%s)", allowRec.Code, allowRec.Header().Get("X-RawGo-WAF-Action"))
	}

	// 4. Category exclusion suppresses false positives for excluded category only.
	reg.SetPolicy(HostWAFPolicy{
		Host:                   "api.example.test",
		Enabled:                true,
		Mode:                   "enforce",
		ParanoiaScoreThreshold: 40,
		ExcludedCategories:     []string{"XSS"},
	})
	exclReq := httptest.NewRequest(http.MethodGet, "http://api.example.test/docs?snippet=<script>demo</script>", nil)
	exclReq.RemoteAddr = "198.51.100.42:40000"
	exclRec := httptest.NewRecorder()
	h.ServeHTTP(exclRec, exclReq)
	if exclRec.Code != http.StatusOK {
		t.Fatalf("expected excluded XSS category to pass, got %d", exclRec.Code)
	}

	m := reg.HostMetrics("api.example.test")
	if m.BlockedRequests != 4 || m.MonitoredHits != 1 || m.SQLiHits < 2 || m.SSRFHits < 1 || len(m.RecentEvents) < 5 {
		t.Fatalf("unexpected WAF metrics: %+v", m)
	}
}
