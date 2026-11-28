package waf

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestWAFBPFVMOWASPCRSTaintJA3ScoringAndTarpitShield(t *testing.T) {
	shield := NewShield(ShieldOptions{
		BlockScoreThreshold:  50,
		TarpitScoreThreshold: 30,
		RateBucketCapacity:   10,
		RateRefillPerSecond:  5,
	})

	// Register a BPF bytecode program that blocks requests to /.git/config or scores large POST payloads
	shield.RegisterBPFProgram(BPFProgram{
		Name: "block-git-config-and-admin-probe",
		Instructions: []BPFInstruction{
			{Op: OpLoadField, Operand: "path"},
			{Op: OpJumpContains, Operand: "/.git/config", JumpTrue: 0, JumpFalse: 1},
			{Op: OpRetVerdict, Operand: "BLOCK", IntVal: 100, RuleID: "BPF-GIT-EXPOSURE"},
			{Op: OpJumpContains, Operand: "/wp-admin", JumpTrue: 0, JumpFalse: 1},
			{Op: OpAddScore, IntVal: 35, RuleID: "BPF-WP-PROBE"},
		},
	})

	// 1. Clean legitimate request -> ALLOW
	cleanEv := shield.Inspect(RequestPacket{
		ClientIP: "203.0.113.10",
		Method:   "GET",
		Path:     "/api/products",
		RawQuery: "category=books&page=1",
		Headers: map[string][]string{
			"User-Agent":      {"Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) Chrome/125.0.0.0 Safari/537.36"},
			"Accept-Language": {"en-US,en;q=0.9"},
		},
	}, &ClientFingerprint{
		TLSVersion:     0x0304,
		CipherSuites:   []uint16{0x1301, 0x1302},
		Extensions:     []uint16{0, 10, 11, 13, 43},
		EllipticCurves: []uint16{29, 23},
		UserAgent:      "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) Chrome/125.0.0.0 Safari/537.36",
		AcceptLanguage: "en-US,en;q=0.9",
	})
	if cleanEv.Verdict != VerdictAllow || cleanEv.AnomalyScore != 0 {
		t.Fatalf("expected clean request to be ALLOW with score 0, got %+v", cleanEv)
	}

	// 2. SQLi + XSS + SSRF + Path Traversal lexical taint detection (including URL double encoding)
	sqliEv := shield.Inspect(RequestPacket{
		ClientIP: "198.51.100.42",
		Method:   "GET",
		Path:     "/api/users",
		RawQuery: "id=1%2527%2520UNION%2520SELECT%2520username,password%2520FROM%2520users--",
	}, nil)
	if sqliEv.Verdict != VerdictBlock || len(sqliEv.Findings) == 0 || sqliEv.Findings[0].Category != CategorySQLi {
		t.Fatalf("expected SQLi request to be BLOCK, got %+v", sqliEv)
	}

	xssEv := shield.Inspect(RequestPacket{
		ClientIP: "198.51.100.43",
		Method:   "POST",
		Path:     "/comments",
		Body:     `{"comment":"<svg/onload=alert(document.cookie)>"}`,
	}, nil)
	if xssEv.Verdict != VerdictBlock || len(xssEv.Findings) == 0 {
		t.Fatalf("expected XSS request to be BLOCK, got %+v", xssEv)
	}

	ssrfEv := shield.Inspect(RequestPacket{
		ClientIP: "198.51.100.44",
		Method:   "POST",
		Path:     "/webhooks/test",
		Body:     `{"url":"http://169.254.169.254/latest/meta-data/iam/security-credentials/"}`,
	}, nil)
	if ssrfEv.Verdict != VerdictBlock || len(ssrfEv.Findings) == 0 || ssrfEv.Findings[0].Category != CategorySSRF {
		t.Fatalf("expected SSRF request to be BLOCK, got %+v", ssrfEv)
	}

	lfiEv := shield.Inspect(RequestPacket{
		ClientIP: "198.51.100.45",
		Method:   "GET",
		Path:     "/files/download",
		RawQuery: "file=../../../../etc/passwd",
	}, nil)
	if len(lfiEv.Findings) == 0 || lfiEv.Findings[0].Category != CategoryPathTraversal {
		t.Fatalf("expected Path Traversal finding, got %+v", lfiEv)
	}

	// 3. BPF VM direct block & tarpit score
	bpfBlock := shield.Inspect(RequestPacket{
		ClientIP: "198.51.100.50",
		Method:   "GET",
		Path:     "/.git/config",
	}, nil)
	if bpfBlock.Verdict != VerdictBlock || len(bpfBlock.BPFMatched) == 0 {
		t.Fatalf("expected BPF VM to block /.git/config, got %+v", bpfBlock)
	}

	bpfTarpit := shield.Inspect(RequestPacket{
		ClientIP: "198.51.100.51",
		Method:   "GET",
		Path:     "/wp-admin/setup-config.php",
	}, nil)
	if bpfTarpit.Verdict != VerdictTarpit || bpfTarpit.TarpitDelay <= 0 {
		t.Fatalf("expected /wp-admin probe to trigger TARPIT with delay > 0, got %+v", bpfTarpit)
	}

	// 4. Verify HTTP Middleware enforcement
	handler := shield.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/search?q=%27+OR+1=1--", nil)
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden from WAF middleware, got %d", rec.Code)
	}

	// 5. Same-origin / loopback browser Referer on localhost is allowed, while spoofed external Referer SSRF is blocked
	localNavEv := shield.Inspect(RequestPacket{
		ClientIP: "127.0.0.1",
		Method:   "POST",
		Path:     "/login",
		Headers: map[string][]string{
			"Host":            {"127.0.0.1:8097"},
			"Referer":         {"http://127.0.0.1:8097/login"},
			"User-Agent":      {"Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) Chrome/130.0.0.0 Safari/537.36"},
			"Accept-Language": {"en-US,en;q=0.9"},
		},
	}, nil)
	if localNavEv.Verdict != VerdictAllow || localNavEv.AnomalyScore != 0 {
		t.Fatalf("expected localhost same-origin Referer to be ALLOW with score 0, got %+v", localNavEv)
	}

	spoofedRefererEv := shield.Inspect(RequestPacket{
		ClientIP: "198.51.100.88",
		Method:   "GET",
		Path:     "/",
		Headers: map[string][]string{
			"Host":    {"cloud.example.com"},
			"Referer": {"http://127.0.0.1:8080/internal-admin"},
		},
	}, nil)
	if spoofedRefererEv.Verdict != VerdictBlock || len(spoofedRefererEv.Findings) == 0 || spoofedRefererEv.Findings[0].Category != CategorySSRF {
		t.Fatalf("expected external loopback Referer SSRF probe to be BLOCK, got %+v", spoofedRefererEv)
	}
}
