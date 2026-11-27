package security_test

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/security"
)

func TestBrowserAndHTTPSecurityHardening(t *testing.T) {
	auditor := security.NewSecurityAuditor(128, nil)

	// 1. CSRF BREACH XOR token masking + EnforceSameOrigin + Origin: null rejection
	csrf, err := security.NewCSRFProtector(security.CSRFOptions{
		Secret:            []byte("0123456789abcdef0123456789abcdef"),
		EnforceSameOrigin: true,
		Auditor:           auditor,
	})
	if err != nil {
		t.Fatalf("NewCSRFProtector: %v", err)
	}

	var maskedTok1, maskedTok2 string
	h := csrf.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		maskedTok1 = security.MaskedCSRFTokenFromContext(r.Context())
		maskedTok2 = security.MaskedCSRFTokenFromContext(r.Context())
		w.WriteHeader(http.StatusOK)
	}))

	getReq := httptest.NewRequest(http.MethodGet, "https://app.rawgo.local/settings", nil)
	getReq.Host = "app.rawgo.local"
	getRec := httptest.NewRecorder()
	h.ServeHTTP(getRec, getReq)
	if getRec.Code != http.StatusOK || maskedTok1 == "" || maskedTok2 == "" {
		t.Fatalf("GET status=%d, maskedTok1=%q", getRec.Code, maskedTok1)
	}
	if maskedTok1 == maskedTok2 {
		t.Fatalf("expected distinct BREACH-masked tokens per call, got identical %q", maskedTok1)
	}
	cookies := getRec.Result().Cookies()

	// POST with BREACH-masked token and matching same-origin succeeds
	postOK := httptest.NewRequest(http.MethodPost, "https://app.rawgo.local/settings", nil)
	postOK.Host = "app.rawgo.local"
	postOK.Header.Set("Origin", "https://app.rawgo.local")
	postOK.Header.Set("X-CSRF-Token", maskedTok1)
	postOK.AddCookie(cookies[0])
	recOK := httptest.NewRecorder()
	h.ServeHTTP(recOK, postOK)
	if recOK.Code != http.StatusOK {
		t.Fatalf("POST with BREACH-masked token status=%d, want 200", recOK.Code)
	}

	// POST with cross-origin Origin header fails when EnforceSameOrigin=true
	postCrossOrigin := httptest.NewRequest(http.MethodPost, "https://app.rawgo.local/settings", nil)
	postCrossOrigin.Host = "app.rawgo.local"
	postCrossOrigin.Header.Set("Origin", "https://evil.attacker.org")
	postCrossOrigin.Header.Set("X-CSRF-Token", maskedTok2)
	postCrossOrigin.AddCookie(cookies[0])
	recCross := httptest.NewRecorder()
	h.ServeHTTP(recCross, postCrossOrigin)
	if recCross.Code != http.StatusForbidden {
		t.Fatalf("cross-origin POST status=%d, want 403", recCross.Code)
	}

	// POST with sandboxed "Origin: null" fails
	postNullOrigin := httptest.NewRequest(http.MethodPost, "https://app.rawgo.local/settings", nil)
	postNullOrigin.Host = "app.rawgo.local"
	postNullOrigin.Header.Set("Origin", "null")
	postNullOrigin.Header.Set("X-CSRF-Token", maskedTok2)
	postNullOrigin.AddCookie(cookies[0])
	recNull := httptest.NewRecorder()
	h.ServeHTTP(recNull, postNullOrigin)
	if recNull.Code != http.StatusForbidden {
		t.Fatalf("Origin: null POST status=%d, want 403", recNull.Code)
	}

	// 2. SecurityHeadersMiddleware with HSTS, COOP/CORP/COEP, ReportOnly, and per-request CSP Nonce
	var capturedNonce string
	secHdrs := security.SecurityHeadersMiddleware(security.SecurityHeadersOptions{
		HSTSMaxAgeSeconds:         63072000,
		HSTSIncludeSubDomains:     true,
		HSTSPreload:               true,
		CrossOriginOpenerPolicy:   "same-origin",
		CrossOriginResourcePolicy: "same-origin",
		CrossOriginEmbedderPolicy: "require-corp",
		EnableCSPNonce:            true,
		ReportOnly:                true,
	})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		capturedNonce = security.CSPNonceFromContext(r.Context())
		w.WriteHeader(http.StatusOK)
	}))

	httpsReq := httptest.NewRequest(http.MethodGet, "https://app.rawgo.local/dashboard", nil)
	httpsRec := httptest.NewRecorder()
	secHdrs.ServeHTTP(httpsRec, httpsReq)
	if capturedNonce == "" {
		t.Fatal("expected non-empty per-request CSP nonce in context")
	}
	cspHeader := httpsRec.Header().Get("Content-Security-Policy")
	if !strings.Contains(cspHeader, "'nonce-"+capturedNonce+"'") {
		t.Errorf("CSP header %q missing nonce %q", cspHeader, capturedNonce)
	}
	if httpsRec.Header().Get("Content-Security-Policy-Report-Only") == "" {
		t.Error("expected Content-Security-Policy-Report-Only header when ReportOnly=true")
	}
	if httpsRec.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store on nonce-bearing response", httpsRec.Header().Get("Cache-Control"))
	}
	if !strings.Contains(httpsRec.Header().Get("Strict-Transport-Security"), "max-age=63072000; includeSubDomains; preload") {
		t.Errorf("unexpected HSTS header: %q", httpsRec.Header().Get("Strict-Transport-Security"))
	}
	if httpsRec.Header().Get("Cross-Origin-Opener-Policy") != "same-origin" {
		t.Errorf("unexpected COOP header: %q", httpsRec.Header().Get("Cross-Origin-Opener-Policy"))
	}

	// 3. CORSPolicy: reject AllowCredentials + "*", enforce wildcard subdomains & preflight
	if _, err := security.NewCORSPolicy(security.CORSOptions{
		AllowedOrigins:   []string{"*"},
		AllowCredentials: true,
	}); err == nil {
		t.Fatal("expected NewCORSPolicy to reject AllowCredentials=true with wildcard *")
	}

	cors, err := security.NewCORSPolicy(security.CORSOptions{
		AllowedOrigins:   []string{"https://*.rawgo.local", "https://admin.example.com"},
		AllowedMethods:   []string{"GET", "POST"},
		AllowedHeaders:   []string{"Authorization", "Content-Type"},
		ExposedHeaders:   []string{"X-Request-Id"},
		AllowCredentials: true,
		MaxAgeSeconds:    600,
		Auditor:          auditor,
	})
	if err != nil {
		t.Fatalf("NewCORSPolicy: %v", err)
	}
	corsHandler := cors.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	// Allowed subdomain preflight
	preOK := httptest.NewRequest(http.MethodOptions, "/api/data", nil)
	preOK.Header.Set("Origin", "https://tenant1.rawgo.local")
	preOK.Header.Set("Access-Control-Request-Method", "POST")
	preOK.Header.Set("Access-Control-Request-Headers", "Authorization")
	recPreOK := httptest.NewRecorder()
	corsHandler.ServeHTTP(recPreOK, preOK)
	if recPreOK.Code != http.StatusNoContent || recPreOK.Header().Get("Access-Control-Allow-Origin") != "https://tenant1.rawgo.local" {
		t.Fatalf("preflight status=%d, allow-origin=%q", recPreOK.Code, recPreOK.Header().Get("Access-Control-Allow-Origin"))
	}
	if !strings.Contains(recPreOK.Header().Get("Vary"), "Origin") {
		t.Errorf("missing Vary: Origin header: %v", recPreOK.Header().Values("Vary"))
	}

	// Disallowed deceptive origin suffix
	preEvil := httptest.NewRequest(http.MethodOptions, "/api/data", nil)
	preEvil.Header.Set("Origin", "https://rawgo.local.attacker.org")
	preEvil.Header.Set("Access-Control-Request-Method", "POST")
	recPreEvil := httptest.NewRecorder()
	corsHandler.ServeHTTP(recPreEvil, preEvil)
	if recPreEvil.Code != http.StatusForbidden {
		t.Fatalf("disallowed preflight status=%d, want 403", recPreEvil.Code)
	}

	// 4. TrustedProxyExtractor anti-spoofing right-to-left walk
	tpe, err := security.NewTrustedProxyExtractor("10.0.0.0/8", "127.0.0.1")
	if err != nil {
		t.Fatalf("NewTrustedProxyExtractor: %v", err)
	}
	untrustedReq := httptest.NewRequest(http.MethodGet, "/", nil)
	untrustedReq.RemoteAddr = "198.51.100.77:44321"
	untrustedReq.Header.Set("X-Forwarded-For", "1.2.3.4")
	untrustedReq.Header.Set("X-Forwarded-Proto", "https")
	if got := tpe.ExtractClientIP(untrustedReq); got != "198.51.100.77" {
		t.Errorf("untrusted peer ExtractClientIP = %q, want 198.51.100.77", got)
	}
	if tpe.IsSecureRequest(untrustedReq) {
		t.Error("untrusted peer should not be able to spoof X-Forwarded-Proto: https")
	}

	trustedReq := httptest.NewRequest(http.MethodGet, "/", nil)
	trustedReq.RemoteAddr = "10.1.2.3:8080"
	// Client spoofed 1.1.1.1, edge load balancer appended real client 203.0.113.99, internal proxy appended 10.1.2.2
	trustedReq.Header.Set("X-Forwarded-For", "1.1.1.1, 203.0.113.99, 10.1.2.2")
	trustedReq.Header.Set("X-Forwarded-Proto", "https")
	if got := tpe.ExtractClientIP(trustedReq); got != "203.0.113.99" {
		t.Errorf("trusted proxy right-to-left ExtractClientIP = %q, want 203.0.113.99", got)
	}
	if !tpe.IsSecureRequest(trustedReq) {
		t.Error("expected IsSecureRequest=true from trusted proxy with X-Forwarded-Proto: https")
	}

	// 5. HostValidationMiddleware
	hostMw := security.HostValidationMiddleware(
		[]string{"app.rawgo.local", "*.tenant.rawgo.local"},
		auditor,
	)
	hostHandler := hostMw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	goodHostReq := httptest.NewRequest(http.MethodGet, "/", nil)
	goodHostReq.Host = "alpha.tenant.rawgo.local:8443"
	goodHostRec := httptest.NewRecorder()
	hostHandler.ServeHTTP(goodHostRec, goodHostReq)
	if goodHostRec.Code != http.StatusOK {
		t.Errorf("valid host status=%d, want 200", goodHostRec.Code)
	}
	badHostReq := httptest.NewRequest(http.MethodGet, "/", nil)
	badHostReq.Host = "evil.attacker.org"
	badHostRec := httptest.NewRecorder()
	hostHandler.ServeHTTP(badHostRec, badHostReq)
	if badHostRec.Code != http.StatusBadRequest {
		t.Errorf("invalid host status=%d, want 400", badHostRec.Code)
	}

	// 6. ValidateAndHardenCookie (__Host- and __Secure-)
	hostCookie := &http.Cookie{Name: "__Host-session", Value: "s1", HttpOnly: true}
	if err := security.ValidateAndHardenCookie(hostCookie, true); err != nil {
		t.Fatalf("ValidateAndHardenCookie valid __Host-: %v", err)
	}
	if !hostCookie.Secure || !hostCookie.HttpOnly || hostCookie.Path != "/" {
		t.Errorf("unexpected hardened __Host- cookie: %+v", hostCookie)
	}
	badHostCookie := &http.Cookie{Name: "__Host-session", Value: "s1", Domain: "example.com"}
	if err := security.ValidateAndHardenCookie(badHostCookie, true); err == nil {
		t.Error("expected __Host- cookie with Domain set to be rejected")
	}

	// 7. Open-redirect protection (ValidateRedirectTarget & SafeRedirect)
	evilRedirects := []string{
		"https://evil.com/login",
		"//evil.com/path",
		"/\\evil.com",
		"///evil.com",
		"javascript:alert(1)",
		"https://app.rawgo.local@evil.com/",
		"/path\r\nSet-Cookie: hacked=1",
	}
	for _, target := range evilRedirects {
		if _, err := security.ValidateRedirectTarget(target, "app.rawgo.local"); !errors.Is(err, security.ErrUnsafeRedirect) {
			t.Errorf("ValidateRedirectTarget(%q) should fail with ErrUnsafeRedirect, got err=%v", target, err)
		}
	}
	if safe, err := security.ValidateRedirectTarget("/billing?plan=enterprise"); err != nil || safe != "/billing?plan=enterprise" {
		t.Errorf("ValidateRedirectTarget valid relative = %q, err=%v", safe, err)
	}

	// 8. VerifyWebSocketOrigin (CSWSH defense)
	wsReq := httptest.NewRequest(http.MethodGet, "https://app.rawgo.local/ws", nil)
	wsReq.Host = "app.rawgo.local"
	wsReq.Header.Set("Origin", "https://evil.example.org")
	if err := security.VerifyWebSocketOrigin(wsReq, nil, false); !errors.Is(err, security.ErrDisallowedOrigin) {
		t.Errorf("expected cross-origin WebSocket upgrade to fail with ErrDisallowedOrigin, got %v", err)
	}
	wsReq.Header.Set("Origin", "https://app.rawgo.local")
	if err := security.VerifyWebSocketOrigin(wsReq, nil, false); err != nil {
		t.Errorf("expected same-origin WebSocket upgrade to succeed, got %v", err)
	}
}

type failingLimiterStore struct{}

func (failingLimiterStore) AllowKey(ctx context.Context, key string, rate float64, burst int) (bool, float64, time.Duration, error) {
	return false, 0, 0, errors.New("redis store unreachable")
}

type hijackableRecorder struct {
	*httptest.ResponseRecorder
	hijacked bool
	flushed  bool
}

func (h *hijackableRecorder) Flush() {
	h.flushed = true
}

func (h *hijackableRecorder) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	h.hijacked = true
	c1, c2 := net.Pipe()
	_ = c2.Close()
	return c1, bufio.NewReadWriter(bufio.NewReader(c1), bufio.NewWriter(c1)), nil
}

func TestAbuseResistanceAndResourceProtection(t *testing.T) {
	auditor := security.NewSecurityAuditor(64, nil)

	// 1. 32-shard TokenBucketLimiter with O(1) LRU eviction under high-cardinality flood
	tbl := security.NewTokenBucketLimiter(security.TokenBucketOptions{
		RatePerSecond: 10,
		Burst:         2,
		MaxEntries:    512, // 16 per shard
		Auditor:       auditor,
	})
	for i := 0; i < 2000; i++ {
		allowed, _, _ := tbl.Allow("attacker-ip-" + string(rune(i)))
		if !allowed {
			t.Fatalf("first request for key %d should be allowed", i)
		}
	}
	if tbl.EvictedCount() == 0 {
		t.Fatal("expected O(1) LRU eviction under 2000-key flood with MaxEntries=512")
	}

	// Verify burst exhaustion and 429 + Retry-After on Middleware
	mw := tbl.Middleware()(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	for i := 1; i <= 3; i++ {
		req := httptest.NewRequest(http.MethodGet, "/api", nil)
		req.RemoteAddr = "203.0.113.5:9999"
		rec := httptest.NewRecorder()
		mw.ServeHTTP(rec, req)
		if i <= 2 && rec.Code != http.StatusOK {
			t.Fatalf("req %d status=%d, want 200", i, rec.Code)
		}
		if i == 3 {
			if rec.Code != http.StatusTooManyRequests || rec.Header().Get("Retry-After") == "" {
				t.Fatalf("req 3 status=%d, Retry-After=%q, want 429", rec.Code, rec.Header().Get("Retry-After"))
			}
		}
	}

	// Verify FailClosed (default) vs FailOpen on external LimiterStore error
	closedLimiter := security.NewTokenBucketLimiter(security.TokenBucketOptions{
		Store:    failingLimiterStore{},
		FailOpen: false,
	})
	recClosed := httptest.NewRecorder()
	closedLimiter.Middleware()(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})).ServeHTTP(recClosed, httptest.NewRequest(http.MethodGet, "/", nil))
	if recClosed.Code != http.StatusServiceUnavailable {
		t.Fatalf("fail-closed store error status=%d, want 503", recClosed.Code)
	}

	openLimiter := security.NewTokenBucketLimiter(security.TokenBucketOptions{
		Store:    failingLimiterStore{},
		FailOpen: true,
	})
	recOpen := httptest.NewRecorder()
	openLimiter.Middleware()(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})).ServeHTTP(recOpen, httptest.NewRequest(http.MethodGet, "/", nil))
	if recOpen.Code != http.StatusOK {
		t.Fatalf("fail-open store error status=%d, want 200", recOpen.Code)
	}

	// 2. ConcurrencyLimiter (Global + Per-Key Bulkhead)
	cl := security.NewConcurrencyLimiter(security.ConcurrencyLimitOptions{
		MaxInFlight: 2,
		MaxPerKey:   1,
		Auditor:     auditor,
	})
	rel1, ok1 := cl.Acquire("tenant-a")
	if !ok1 {
		t.Fatal("first acquire for tenant-a should succeed")
	}
	if _, okDup := cl.Acquire("tenant-a"); okDup {
		t.Fatal("second concurrent acquire for tenant-a should fail MaxPerKey=1")
	}
	rel2, ok2 := cl.Acquire("tenant-b")
	if !ok2 {
		t.Fatal("acquire for tenant-b should succeed")
	}
	if _, okGlobal := cl.Acquire("tenant-c"); okGlobal {
		t.Fatal("third concurrent acquire should fail MaxInFlight=2")
	}
	rel1()
	rel2()
	if cl.InFlight() != 0 {
		t.Fatalf("InFlight() = %d, want 0 after release", cl.InFlight())
	}

	// 3. DecompressionLimitReader zip-bomb defense + RequestBudgetMiddleware Flusher/Hijacker preservation
	bombStream := bytes.NewReader(bytes.Repeat([]byte("A"), 4096))
	limitedDecomp := security.NewDecompressionLimitReader(bombStream, 1024)
	buf := make([]byte, 2048)
	var readErr error
	for readErr == nil {
		_, readErr = limitedDecomp.Read(buf)
	}
	if !errors.Is(readErr, security.ErrDecompressionBomb) {
		t.Fatalf("expected ErrDecompressionBomb, got %v", readErr)
	}

	budgetMw := security.RequestBudgetMiddleware(security.RequestBudgetOptions{
		MaxBodyBytes:   64,
		MaxHeaderBytes: 256,
		RequestTimeout: 2 * time.Second,
		Auditor:        auditor,
	})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		if h, ok := w.(http.Hijacker); ok {
			conn, _, err := h.Hijack()
			if err == nil && conn != nil {
				_ = conn.Close()
			}
		}
		w.WriteHeader(http.StatusOK)
	}))

	hjRec := &hijackableRecorder{ResponseRecorder: httptest.NewRecorder()}
	budgetMw.ServeHTTP(hjRec, httptest.NewRequest(http.MethodGet, "/", nil))
	if !hjRec.flushed || !hjRec.hijacked {
		t.Fatalf("RequestBudgetMiddleware failed to preserve Flusher (%v) or Hijacker (%v)", hjRec.flushed, hjRec.hijacked)
	}

	tooLargeReq := httptest.NewRequest(http.MethodPost, "/upload", strings.NewReader(strings.Repeat("x", 128)))
	tooLargeRec := httptest.NewRecorder()
	budgetMw.ServeHTTP(tooLargeRec, tooLargeReq)
	if tooLargeRec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized body status=%d, want 413", tooLargeRec.Code)
	}
}

func TestWebhooksSignedRequestsAndSingleUseNonces(t *testing.T) {
	fixedNow := time.Unix(1_710_000_000, 0).UTC()
	nonceStore := security.NewNonceStore(1024)

	// 1. WebhookSigner & WebhookVerifier with secret rotation and replay defense
	oldSecret := []byte("webhook-retired-secret-key-00001")
	newSecret := []byte("webhook-active-secret-key-000002")

	oldSigner, err := security.NewWebhookSigner(oldSecret)
	if err != nil {
		t.Fatalf("NewWebhookSigner: %v", err)
	}
	verifier, err := security.NewWebhookVerifier(security.WebhookVerifierOptions{
		Secrets:    [][]byte{newSecret, oldSecret},
		Tolerance:  5 * time.Minute,
		NonceStore: nonceStore,
		Now:        func() time.Time { return fixedNow },
	})
	if err != nil {
		t.Fatalf("NewWebhookVerifier: %v", err)
	}

	payload := []byte(`{"event":"invoice.paid","amount":4900}`)
	sigHeader := oldSigner.SignPayloadWithID("evt_123", fixedNow.Add(-1*time.Minute), payload)

	req1 := httptest.NewRequest(http.MethodPost, "/webhooks/stripe", bytes.NewReader(payload))
	req1.Header.Set("X-Webhook-Signature", sigHeader)
	verifiedBody, err := verifier.VerifyRequest(req1)
	if err != nil || !bytes.Equal(verifiedBody, payload) {
		t.Fatalf("VerifyRequest valid rotated secret failed: %v", err)
	}

	// Replay of the exact same webhook delivery is rejected by NonceStore
	reqReplay := httptest.NewRequest(http.MethodPost, "/webhooks/stripe", bytes.NewReader(payload))
	reqReplay.Header.Set("X-Webhook-Signature", sigHeader)
	if _, err := verifier.VerifyRequest(reqReplay); !errors.Is(err, security.ErrNonceReplayed) {
		t.Fatalf("expected replayed webhook to fail with ErrNonceReplayed, got %v", err)
	}

	// Expired timestamp outside tolerance fails
	staleHeader := oldSigner.SignPayloadWithID("evt_124", fixedNow.Add(-10*time.Minute), payload)
	if err := verifier.VerifyHeaderAndPayload(staleHeader, payload); !errors.Is(err, security.ErrWebhookTimestampSkew) {
		t.Fatalf("expected stale webhook to fail with ErrWebhookTimestampSkew, got %v", err)
	}

	// 2. SignedRequestAuth canonical service-to-service request signing
	sreq, err := security.NewSignedRequestAuth(security.SignedRequestOptions{
		Keys: map[string][]byte{
			"svc-billing-v1": []byte("billing-service-hmac-secret-key!"),
		},
		Tolerance: 5 * time.Minute,
		Now:       func() time.Time { return fixedNow },
	})
	if err != nil {
		t.Fatalf("NewSignedRequestAuth: %v", err)
	}

	outReq := httptest.NewRequest(http.MethodPost, "https://internal.rawgo.local/v1/ledger?currency=USD", strings.NewReader(`{"debit":100}`))
	if err := sreq.SignRequest(outReq, "svc-billing-v1"); err != nil {
		t.Fatalf("SignRequest: %v", err)
	}

	// First verification succeeds
	keyID, err := sreq.VerifyRequest(outReq)
	if err != nil || keyID != "svc-billing-v1" {
		t.Fatalf("VerifyRequest = %q, err=%v", keyID, err)
	}

	// Replay of the same signed request fails
	if _, err := sreq.VerifyRequest(outReq); !errors.Is(err, security.ErrNonceReplayed) {
		t.Fatalf("expected replayed signed request to fail with ErrNonceReplayed, got %v", err)
	}

	// Tampering with query parameter invalidates canonical signature
	tamperedReq := httptest.NewRequest(http.MethodPost, "https://internal.rawgo.local/v1/ledger?currency=EUR", strings.NewReader(`{"debit":100}`))
	if err := sreq.SignRequest(tamperedReq, "svc-billing-v1"); err != nil {
		t.Fatalf("SignRequest: %v", err)
	}
	tamperedReq.URL.RawQuery = "currency=GBP"
	if _, err := sreq.VerifyRequest(tamperedReq); !errors.Is(err, security.ErrSignedRequestInvalid) {
		t.Fatalf("expected query-tampered signed request to fail, got %v", err)
	}
}

func TestOutboundSSRFAndUploadBoundaryGuards(t *testing.T) {
	// 1. Outbound SSRF policy: block loopback, private, link-local metadata, and IPv4-mapped IPv6
	policy, err := security.NewSSRFSafePolicy(security.SSRFSafeOptions{})
	if err != nil {
		t.Fatalf("NewSSRFSafePolicy: %v", err)
	}

	blockedTargets := []string{
		"http://127.0.0.1/admin",
		"http://localhost/admin",
		"http://[::1]/admin",
		"http://[::ffff:127.0.0.1]/admin",
		"http://[::ffff:169.254.169.254]/latest/meta-data/",
		"http://169.254.169.254/latest/meta-data/iam/security-credentials/",
		"http://10.0.0.1/internal",
		"http://172.16.0.1/internal",
		"http://192.168.1.1/internal",
		"http://100.64.0.1/cgnat",
		"file:///etc/passwd",
		"https://example.com:6379/redis",
		"https://user:pass@example.com/secret",
	}
	for _, u := range blockedTargets {
		if _, err := policy.ValidateURL(u); !errors.Is(err, security.ErrSSRFBlocked) {
			t.Errorf("ValidateURL(%q) should be blocked with ErrSSRFBlocked, got %v", u, err)
		}
	}

	// Test SSRF redirect hop defense using a local server explicitly permitted via AllowedCIDRs
	// that attempts to redirect the client to cloud metadata 169.254.169.254!
	evilRedirectSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://169.254.169.254/latest/meta-data/", http.StatusFound)
	}))
	defer evilRedirectSrv.Close()

	ssrfClient, err := security.NewSSRFSafeHTTPClient(security.SSRFSafeOptions{
		AllowAnyPort: true,
		AllowedCIDRs: []string{"127.0.0.1/32"},
	})
	if err != nil {
		t.Fatalf("NewSSRFSafeHTTPClient: %v", err)
	}
	resp, err := ssrfClient.Get(evilRedirectSrv.URL)
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	if !errors.Is(err, security.ErrSSRFBlocked) {
		t.Fatalf("expected redirect to 169.254.169.254 to be blocked with ErrSSRFBlocked, got %v", err)
	}

	// 2. File path traversal & upload magic-byte verification
	unsafePaths := []string{
		"",
		"../etc/passwd",
		"reports/../../etc/shadow",
		"/etc/passwd",
		"C:\\Windows\\System32\\cmd.exe",
		"subdir\\file.txt",
		"uploads/%2e%2e/secret.key",
		"uploads/file\x00.png",
	}
	for _, p := range unsafePaths {
		if _, err := security.ValidateSafeRelativePath(p); !errors.Is(err, security.ErrUnsafePath) {
			t.Errorf("ValidateSafeRelativePath(%q) should fail with ErrUnsafePath, got %v", p, err)
		}
	}
	if clean, err := security.ValidateSafeRelativePath("tenant-a/2026/invoice_01.pdf"); err != nil || clean != "tenant-a/2026/invoice_01.pdf" {
		t.Errorf("ValidateSafeRelativePath valid path = %q, err=%v", clean, err)
	}

	// Genuine PNG magic bytes succeed
	pngBytes := append([]byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}, bytes.Repeat([]byte{0}, 64)...)
	mimeType, safeName, err := security.VerifyUploadContent("../../my avatar!.png", "image/png", pngBytes, security.UploadPolicyOptions{
		AllowedExtensions:    []string{".png", ".jpg"},
		AllowedMIMETypes:     []string{"image/png", "image/jpeg"},
		RequireDeclaredMatch: true,
		RejectEmpty:          true,
		MaxBytes:             1024,
	})
	if err != nil || mimeType != "image/png" || safeName != "my_avatar_.png" {
		t.Fatalf("VerifyUploadContent valid PNG: mime=%q, safeName=%q, err=%v", mimeType, safeName, err)
	}

	// HTML/XSS disguised as .png with declared Content-Type: image/png is rejected by magic-byte sniffing
	htmlDisguisedAsPNG := []byte("<!DOCTYPE html><html><body><script>alert(document.cookie)</script></body></html>")
	if _, _, err := security.VerifyUploadContent("avatar.png", "image/png", htmlDisguisedAsPNG, security.UploadPolicyOptions{
		AllowedExtensions:    []string{".png"},
		AllowedMIMETypes:     []string{"image/png"},
		RequireDeclaredMatch: true,
	}); !errors.Is(err, security.ErrUploadPolicyDenied) {
		t.Fatalf("expected HTML disguised as PNG to fail with ErrUploadPolicyDenied, got %v", err)
	}
}

func TestPolicyEngineAndSecurityAuditorRedaction(t *testing.T) {
	var hookMu sync.Mutex
	var hookedEvents []security.SecurityEvent

	auditor := security.NewSecurityAuditor(32, func(ev security.SecurityEvent) {
		hookMu.Lock()
		hookedEvents = append(hookedEvents, ev)
		hookMu.Unlock()
		if ev.PolicyID == "panic-hook-test" {
			panic("simulated observer hook panic")
		}
	})

	engine, err := security.NewPolicyEngine(
		auditor,
		// Rule 1: Report-Only rule on /api/legacy
		security.PolicyRule{
			ID:           "legacy-api-audit",
			PathPrefixes: []string{"/api/legacy"},
			Mode:         security.ModeReportOnly,
			Evaluate: func(r *http.Request) error {
				return errors.New("missing_modern_header")
			},
		},
		// Rule 2: Enforce tenant isolation on /api/tenant, excluding /api/tenant/health
		security.PolicyRule{
			ID:           "tenant-admin-gate",
			PathPrefixes: []string{"/api/tenant"},
			ExcludePaths: []string{"/api/tenant/health"},
			TenantIDs:    []string{"tenant-acme"},
			Mode:         security.ModeEnforce,
			Evaluate: func(r *http.Request) error {
				p, ok := security.PrincipalFromContext(r.Context())
				if !ok || !p.HasRole("tenant_admin") {
					return security.ErrForbidden
				}
				return nil
			},
		},
		// Rule 3: Fail-closed when a custom check panics
		security.PolicyRule{
			ID:           "panicking-rule",
			PathPrefixes: []string{"/api/broken"},
			Mode:         security.ModeEnforce,
			Evaluate: func(r *http.Request) error {
				panic("unexpected nil pointer in custom rule")
			},
		},
	)
	if err != nil {
		t.Fatalf("NewPolicyEngine: %v", err)
	}

	handler := engine.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	// 1. Report-only rule allows request through while recording DecisionsReportOnly
	recLegacy := httptest.NewRecorder()
	handler.ServeHTTP(recLegacy, httptest.NewRequest(http.MethodGet, "/api/legacy/items", nil))
	if recLegacy.Code != http.StatusOK {
		t.Fatalf("ModeReportOnly status=%d, want 200", recLegacy.Code)
	}

	// 2. Excluded health path bypasses tenant-admin-gate
	reqHealth := httptest.NewRequest(http.MethodGet, "/api/tenant/health", nil)
	reqHealth = reqHealth.WithContext(security.WithTenantID(reqHealth.Context(), "tenant-acme"))
	recHealth := httptest.NewRecorder()
	handler.ServeHTTP(recHealth, reqHealth)
	if recHealth.Code != http.StatusOK {
		t.Fatalf("excluded path status=%d, want 200", recHealth.Code)
	}

	// 3. Unauthenticated request to /api/tenant/billing for tenant-acme is blocked (403)
	reqDenied := httptest.NewRequest(http.MethodGet, "/api/tenant/billing", nil)
	reqDenied = reqDenied.WithContext(security.WithTenantID(reqDenied.Context(), "tenant-acme"))
	recDenied := httptest.NewRecorder()
	handler.ServeHTTP(recDenied, reqDenied)
	if recDenied.Code != http.StatusForbidden {
		t.Fatalf("enforced rule without principal status=%d, want 403", recDenied.Code)
	}

	// 4. Panicking rule fails closed with 403
	recPanic := httptest.NewRecorder()
	handler.ServeHTTP(recPanic, httptest.NewRequest(http.MethodGet, "/api/broken/op", nil))
	if recPanic.Code != http.StatusForbidden {
		t.Fatalf("panicking rule fail-closed status=%d, want 403", recPanic.Code)
	}

	// 5. Verify RedactHeaders and RedactMetadataMap never leak secrets
	hdrs := http.Header{
		"Authorization": []string{"Bearer eyJhbGciOi..."},
		"Cookie":        []string{"rawgo_session=secret123"},
		"X-Request-Id":  []string{"req-999"},
	}
	redactedHdrs := security.RedactHeaders(hdrs)
	if redactedHdrs["Authorization"] != "[REDACTED]" || redactedHdrs["Cookie"] != "[REDACTED]" || redactedHdrs["X-Request-Id"] != "req-999" {
		t.Fatalf("unexpected RedactHeaders output: %+v", redactedHdrs)
	}

	auditor.Record(security.SecurityEvent{
		Control:  "custom",
		PolicyID: "panic-hook-test",
		Outcome:  security.OutcomeDeny,
		Metadata: map[string]string{
			"client_secret": "top-secret-value",
			"route":         "/login",
		},
	})

	snap := auditor.Snapshot()
	if snap.DecisionsReportOnly == 0 || snap.DecisionsDenied == 0 || snap.EventsDropped == 0 {
		t.Fatalf("unexpected SecurityMetricsSnapshot: %+v", snap)
	}
	events := auditor.RecentEvents()
	last := events[len(events)-1]
	if last.Metadata["client_secret"] != "[REDACTED]" || last.Metadata["route"] != "/login" {
		t.Fatalf("expected Metadata secret redaction, got %+v", last.Metadata)
	}
	_ = url.Values{}
}
