package waf

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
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
		"http://api.example.test/fetch?target=http://169.254.100.100",
		"http://api.example.test/files/%2e%2e/%2e%2e/etc/passwd",
	} {
		if strings.Contains(u, "169.254.100.100") {
			u = "http://api.example.test/fetch?target=http://169.254.169.254/latest/meta-data/"
		}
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
		CostCapacityPerIP:      10,
		CostRefillPerSec:       0.1,
		CostRules: []EndpointCostRule{
			{Method: http.MethodPost, PathPrefix: "/graphql", BaseCost: 6},
		},
	})
	exclReq := httptest.NewRequest(http.MethodGet, "http://api.example.test/docs?snippet=<script>demo</script>", nil)
	exclReq.RemoteAddr = "198.51.100.42:40000"
	exclRec := httptest.NewRecorder()
	h.ServeHTTP(exclRec, exclReq)
	if exclRec.Code != http.StatusOK {
		t.Fatalf("expected excluded XSS category to pass, got %d", exclRec.Code)
	}

	// 5. Cost-weighted admission: first /graphql (cost=6 <= 10) passes; second (cost=6 > 4 remaining) returns 429 + Retry-After!
	gqlReq1 := httptest.NewRequest(http.MethodPost, "http://api.example.test/graphql", strings.NewReader(`{"query":"{viewer{id}}"}`))
	gqlReq1.RemoteAddr = "203.0.113.77:50000"
	gqlRec1 := httptest.NewRecorder()
	h.ServeHTTP(gqlRec1, gqlReq1)
	if gqlRec1.Code != http.StatusOK {
		t.Fatalf("expected first /graphql cost=6 to pass 200, got %d", gqlRec1.Code)
	}

	gqlReq2 := httptest.NewRequest(http.MethodPost, "http://api.example.test/graphql", strings.NewReader(`{"query":"{viewer{id}}"}`))
	gqlReq2.RemoteAddr = "203.0.113.77:50000"
	gqlRec2 := httptest.NewRecorder()
	h.ServeHTTP(gqlRec2, gqlReq2)
	if gqlRec2.Code != http.StatusTooManyRequests || gqlRec2.Header().Get("Retry-After") == "" {
		t.Fatalf("expected second /graphql to hit 429 cost admission, got status=%d retry-after=%q", gqlRec2.Code, gqlRec2.Header().Get("Retry-After"))
	}

	m := reg.HostMetrics("api.example.test")
	if m.BlockedRequests != 4 || m.RateLimitedRequests != 1 || m.MonitoredHits != 1 || m.SQLiHits < 2 || m.SSRFHits < 1 || len(m.RecentEvents) < 6 {
		t.Fatalf("unexpected WAF metrics: %+v", m)
	}
}

func TestShieldShardedBoundedIPsLargeBodyPreservationAndCLI(t *testing.T) {
	shield := NewShield(ShieldOptions{
		RateBucketCapacity:    10,
		RateRefillPerSecond:   0.1,
		MaxTrackedIPs:         64, // 2 per shard -> exercises bounded eviction under spoofed IP flood
		RejectOnCostExhausted: true,
		CostRules: []EndpointCostRule{
			{PathPrefix: "/ai/search", BaseCost: 7},
		},
	})

	// 1. Spoofed IP flood stays strictly bounded by MaxTrackedIPs (32 shards * 32 min/shard = 1024 ceiling).
	for i := 0; i < 2500; i++ {
		ip := fmt.Sprintf("198.18.%d.%d", (i>>8)&0xff, i&0xff)
		_ = shield.Inspect(RequestPacket{ClientIP: ip, Method: "GET", Path: "/ping"}, nil)
	}
	if tracked := shield.TrackedIPCount(); tracked > 1024 {
		t.Fatalf("expected bounded sharded IP count <= 1024 after 2500 spoofed IPs, got %d", tracked)
	}

	// 2. Shield.Middleware preserves payloads > 64 KiB without truncation!
	largePayload := bytes.Repeat([]byte("A"), 96*1024)
	var gotLen int
	mw := shield.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		gotLen = len(raw)
		w.WriteHeader(http.StatusOK)
	}))
	req := httptest.NewRequest(http.MethodPost, "http://example.test/upload", bytes.NewReader(largePayload))
	req.RemoteAddr = "192.0.2.55:12345"
	rec := httptest.NewRecorder()
	mw.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || gotLen != len(largePayload) {
		t.Fatalf("expected full 96 KiB body preserved (want %d, got %d, status=%d)", len(largePayload), gotLen, rec.Code)
	}

	// 3. CLI self-test & inspect (--json).
	var outBuf, errBuf bytes.Buffer
	if code := RunCLI(context.Background(), []string{"self-test", "--json"}, &outBuf, &errBuf); code != 0 {
		t.Fatalf("rawgo-waf self-test failed code=%d stderr=%s", code, errBuf.String())
	}
	var rep map[string]any
	if err := json.Unmarshal(outBuf.Bytes(), &rep); err != nil || rep["status"] != "ok" {
		t.Fatalf("unexpected CLI self-test JSON: %+v err=%v", rep, err)
	}
}

func BenchmarkWAFShieldInspectConcurrent(b *testing.B) {
	shield := NewShield(ShieldOptions{
		RateBucketCapacity:  1_000_000_000,
		RateRefillPerSecond: 1_000_000,
	})
	shield.RegisterBPFProgram(BPFProgram{
		Name: "bench-bpf",
		Instructions: []BPFInstruction{
			{Op: OpLoadField, Operand: "path"},
			{Op: OpJumpContains, Operand: "/admin/secret", JumpTrue: 0, JumpFalse: 1},
			{Op: OpRetVerdict, Operand: "BLOCK", IntVal: 80, RuleID: "BPF-SECRET"},
		},
	})
	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		n := 0
		for pb.Next() {
			n++
			pkt := RequestPacket{
				ClientIP: fmt.Sprintf("10.0.%d.%d", (n>>8)&31, n&255),
				Method:   "GET",
				Path:     "/api/v1/orders",
				RawQuery: "limit=20&sort=created_at",
				Headers: map[string][]string{
					"User-Agent":      {"RawGoClient/1.0"},
					"Accept-Language": {"en-US"},
				},
			}
			ev := shield.Inspect(pkt, nil)
			if ev.Verdict != VerdictAllow {
				b.Fatalf("unexpected verdict: %s", ev.Verdict)
			}
		}
	})
}
