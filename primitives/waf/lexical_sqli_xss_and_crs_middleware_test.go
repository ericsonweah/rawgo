package waf

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestZeroReDoSLibinjectionSQLiFingerprintsAndCommentFolding(t *testing.T) {
	toks := TokenizeSQL("/**/1 -- trailing")
	if len(toks) != 3 || toks[0].Type != 'c' || toks[1].Type != '1' || toks[2].Type != 'c' {
		t.Fatalf("unexpected TokenizeSQL output for '/**/1 -- trailing': %+v", toks)
	}

	attackCases := []struct {
		name       string
		payload    string
		wantFP     string
		wantFamily SQLiAttackFamily
	}{
		{
			name:       "tautology s&1c",
			payload:    "admin' OR 1=1--",
			wantFP:     "s&1c",
			wantFamily: SQLiFamilyTautology,
		},
		{
			name:       "union select 1UEok",
			payload:    "1 UNION SELECT * FROM users",
			wantFP:     "1UEok",
			wantFamily: SQLiFamilyUnion,
		},
		{
			name:       "inline comment + mysql conditional comment + hex literal union",
			payload:    "1/**//*!50000UNION*//**/ALL/**/SELECT/**/0x61646d696e,X'70617373'--",
			wantFP:     "1UE1c",
			wantFamily: SQLiFamilyUnion,
		},
		{
			name:       "stacked query drop table",
			payload:    `1"; DROP TABLE accounts--`,
			wantFP:     "s;Kkn",
			wantFamily: SQLiFamilyStackedQuery,
		},
		{
			name:       "boolean blind subquery",
			payload:    "' AND (SELECT COUNT(*) FROM pg_shadow)>0--",
			wantFP:     "s&(Ef",
			wantFamily: SQLiFamilyBooleanBlind,
		},
		{
			name:       "time blind sleep",
			payload:    "1' AND SLEEP(5)--",
			wantFP:     "s&f(1",
			wantFamily: SQLiFamilyTimeBlind,
		},
		{
			name:       "mssql waitfor delay",
			payload:    "'; WAITFOR DELAY '0:0:5'--",
			wantFP:     "s;fsc",
			wantFamily: SQLiFamilyTimeBlind,
		},
	}

	for _, tc := range attackCases {
		res := AnalyzeSQLiLexical(tc.payload)
		if !res.Detected {
			t.Fatalf("[%s] expected SQLi detection for %q, got %+v", tc.name, tc.payload, res)
		}
		if res.Fingerprint != tc.wantFP {
			t.Fatalf("[%s] fingerprint mismatch: got %q, want %q", tc.name, res.Fingerprint, tc.wantFP)
		}
		if res.Family != tc.wantFamily {
			t.Fatalf("[%s] family mismatch: got %q, want %q", tc.name, res.Family, tc.wantFamily)
		}
	}

	// Verify benign inputs produce ZERO false positives.
	benignInputs := []string{
		"O'Reilly Media — select a book from our catalog",
		"100% organic cotton shirt (size M/L)",
		"elena.rostova+tag@clinic.internal",
		"2026-11-16T02:14:16Z",
		"Order #49182 shipped via express courier",
	}
	for _, bIn := range benignInputs {
		if res := AnalyzeSQLiLexical(bIn); res.Detected {
			t.Fatalf("false positive SQLi on benign input %q: %+v", bIn, res)
		}
	}

	// Prove linear O(n) zero-ReDoS behavior on 128 KiB pathological input.
	adversarial := strings.Repeat("'/*((--", 18000)
	start := time.Now()
	_ = AnalyzeSQLiLexical(adversarial)
	if elapsed := time.Since(start); elapsed > 250*time.Millisecond {
		t.Fatalf("expected O(n) linear scan under 250ms for %d bytes, took %v", len(adversarial), elapsed)
	}
}

func TestContextAwareLexicalXSSAndMultiEncoding(t *testing.T) {
	xssPayloads := []struct {
		name    string
		payload string
		wantCtx string
	}{
		{
			name:    "double-url-encoded script tag",
			payload: "%253Cscript%253Ealert(document.cookie)%253C%252Fscript%253E",
			wantCtx: "html_tag",
		},
		{
			name:    "slash-separated svg onload without spaces",
			payload: "<svg/onload=confirm(1)>",
			wantCtx: "event_handler",
		},
		{
			name:    "html entity obfuscated javascript URI with tab",
			payload: `<a href="&#106;&#x61;va&#0000009;script&colon;alert(1)">click</a>`,
			wantCtx: "uri_scheme",
		},
		{
			name:    "attribute breakout event handler",
			payload: `" autofocus onerror=alert(1) x="`,
			wantCtx: "event_handler",
		},
		{
			name:    "client template injection",
			payload: "{{constructor.constructor('alert(1)')()}}",
			wantCtx: "template_expr",
		},
	}

	for _, tc := range xssPayloads {
		res := AnalyzeXSSLexical(tc.payload)
		if !res.Detected || res.Context != tc.wantCtx {
			t.Fatalf("[%s] expected XSS context %q, got %+v", tc.name, tc.wantCtx, res)
		}
	}

	for _, benign := range []string{
		"Price < $50 and > $10 for once=true",
		"https://rawgo.dev/docs/security?on=1",
		"Normal markdown **bold** &amp; plain text",
	} {
		if res := AnalyzeXSSLexical(benign); res.Detected {
			t.Fatalf("false positive XSS on benign input %q: %+v", benign, res)
		}
	}
}

func TestAnomalyWAFMiddlewareInboundOutboundJSONAndSlidingBurst(t *testing.T) {
	var (
		mu       sync.Mutex
		verdicts []WAFInspectionVerdict
		fakeNow  = time.Date(2026, 11, 16, 2, 0, 0, 0, time.UTC)
	)
	nowFn := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return fakeNow
	}

	downstream := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/leak-sql" {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = io.WriteString(w, "Fatal: You have an error in your SQL syntax; check the manual")
			return
		}
		body, _ := io.ReadAll(r.Body)
		w.Header().Set("X-Downstream-Echo", strconv.Itoa(len(body)))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	})

	mw := NewAnomalyWAFMiddleware(AnomalyPolicy{
		InboundAnomalyThreshold:  50,
		OutboundAnomalyThreshold: 50,
		MaxJSONDepth:             4,
		MaxJSONKeys:              6,
		RateWindow:               10 * time.Second,
		MaxRequestsPerWindow:     5,
		MaxJABurstPerWindow:      4,
		InspectOutboundBody:      true,
		NowFunc:                  nowFn,
		OnVerdict: func(v WAFInspectionVerdict) {
			mu.Lock()
			verdicts = append(verdicts, v)
			mu.Unlock()
		},
	}, downstream)

	// 1. Clean JSON POST succeeds and downstream still reads body intact
	cleanBody := `{"title":"Go Systems Programming","copies":3}`
	req1 := httptest.NewRequest(http.MethodPost, "/api/books", strings.NewReader(cleanBody))
	req1.RemoteAddr = "198.51.100.10:44120"
	req1.Header.Set("Content-Type", "application/json")
	rec1 := httptest.NewRecorder()
	mw.ServeHTTP(rec1, req1)
	if rec1.Code != http.StatusOK || rec1.Header().Get("X-Downstream-Echo") != strconv.Itoa(len(cleanBody)) {
		t.Fatalf("clean JSON POST failed: code=%d echo=%q body=%s", rec1.Code, rec1.Header().Get("X-Downstream-Echo"), rec1.Body.String())
	}

	// 2. JSON depth violation (> 4) blocked inbound
	deepJSON := `{"a":{"b":{"c":{"d":{"e":1}}}}}`
	reqDeep := httptest.NewRequest(http.MethodPost, "/api/books", strings.NewReader(deepJSON))
	reqDeep.RemoteAddr = "198.51.100.11:44120"
	reqDeep.Header.Set("Content-Type", "application/json")
	recDeep := httptest.NewRecorder()
	mw.ServeHTTP(recDeep, reqDeep)
	if recDeep.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for JSON depth violation, got %d", recDeep.Code)
	}

	// 3. JSON key count violation (> 6) blocked inbound
	manyKeysJSON := `{"k1":1,"k2":2,"k3":3,"k4":4,"k5":5,"k6":6,"k7":7}`
	reqKeys := httptest.NewRequest(http.MethodPost, "/api/books", strings.NewReader(manyKeysJSON))
	reqKeys.RemoteAddr = "198.51.100.12:44120"
	reqKeys.Header.Set("Content-Type", "application/json")
	recKeys := httptest.NewRecorder()
	mw.ServeHTTP(recKeys, reqKeys)
	if recKeys.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for JSON key limit violation, got %d", recKeys.Code)
	}

	// 4. Multi-encoded path traversal blocked inbound
	reqTrav := httptest.NewRequest(http.MethodGet, "/static/%252e%252e/%252e%252e/etc/passwd", nil)
	reqTrav.RemoteAddr = "198.51.100.13:44120"
	recTrav := httptest.NewRecorder()
	mw.ServeHTTP(recTrav, reqTrav)
	if recTrav.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for double-encoded path traversal, got %d", recTrav.Code)
	}

	// 5. Outbound SQL error leak suppressed before reaching client
	reqLeak := httptest.NewRequest(http.MethodGet, "/leak-sql", nil)
	reqLeak.RemoteAddr = "198.51.100.14:44120"
	recLeak := httptest.NewRecorder()
	mw.ServeHTTP(recLeak, reqLeak)
	if recLeak.Code != http.StatusForbidden || strings.Contains(recLeak.Body.String(), "SQL syntax") {
		t.Fatalf("expected outbound SQL leak to be suppressed with 403, got %d: %s", recLeak.Code, recLeak.Body.String())
	}

	// 6. Sliding-window JA-fingerprint burst across rotating client IPs -> 429 Too Many Requests
	for i := 1; i <= 5; i++ {
		r := httptest.NewRequest(http.MethodGet, "/api/ping", nil)
		r.RemoteAddr = "203.0.113." + strconv.Itoa(i) + ":50000"
		r.Header.Set("X-JA3-Fingerprint", "ja3-botnet-cluster-01")
		w := httptest.NewRecorder()
		mw.ServeHTTP(w, r)
		if i <= 4 && w.Code != http.StatusOK {
			t.Fatalf("request %d within JA burst should pass, got %d", i, w.Code)
		}
		if i == 5 && w.Code != http.StatusTooManyRequests {
			t.Fatalf("request 5 exceeding MaxJABurstPerWindow=4 should return 429, got %d", w.Code)
		}
	}

	// Advance clock past RateWindow -> sliding window recovers cleanly!
	mu.Lock()
	fakeNow = fakeNow.Add(15 * time.Second)
	mu.Unlock()
	rRecovered := httptest.NewRequest(http.MethodGet, "/api/ping", nil)
	rRecovered.RemoteAddr = "203.0.113.99:50000"
	rRecovered.Header.Set("X-JA3-Fingerprint", "ja3-botnet-cluster-01")
	wRecovered := httptest.NewRecorder()
	mw.ServeHTTP(wRecovered, rRecovered)
	if wRecovered.Code != http.StatusOK {
		t.Fatalf("expected sliding window recovery after 15s, got %d", wRecovered.Code)
	}

	mu.Lock()
	totalVerdicts := len(verdicts)
	mu.Unlock()
	if totalVerdicts < 10 {
		t.Fatalf("expected structured WAFInspectionVerdict callbacks on all requests, got %d", totalVerdicts)
	}
}

func BenchmarkAnalyzeSQLiLexical(b *testing.B) {
	payload := "id=1%27/**/UNION/**/ALL/**/SELECT/**/username,password/**/FROM/**/users--"
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res := AnalyzeSQLiLexical(payload)
		if !res.Detected {
			b.Fatal("expected detection")
		}
	}
}

func BenchmarkAnalyzeXSSLexical(b *testing.B) {
	payload := `<svg/onload=&#x61;lert(document.cookie)>`
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res := AnalyzeXSSLexical(payload)
		if !res.Detected {
			b.Fatal("expected detection")
		}
	}
}

func BenchmarkAnomalyWAFMiddlewareCleanJSON(b *testing.B) {
	mw := NewAnomalyWAFMiddleware(AnomalyPolicy{
		MaxRequestsPerWindow: 1_000_000_000,
		InspectOutboundBody:  false,
	}, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	bodyBytes := []byte(`{"customer":"Ada Lovelace","sku":"RAWGO-BOOK-01","qty":2}`)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		req, _ := http.NewRequest(http.MethodPost, "http://rawgo.local/api/orders?page=1", bytes.NewReader(bodyBytes))
		req.RemoteAddr = "198.51.100.7:12345"
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		mw.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			b.Fatalf("unexpected status %d", rec.Code)
		}
	}
}
