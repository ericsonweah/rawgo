package security_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"rawgo.local/primitives/security"
)

func TestPasswordHasherPBKDF2(t *testing.T) {
	hasher := security.NewPasswordHasher(15000)
	hash, err := hasher.Hash("CorrectHorseBatteryStaple!99")
	if err != nil {
		t.Fatalf("Hash failed: %v", err)
	}
	if !strings.HasPrefix(hash, "$pbkdf2-sha256$i=15000$") {
		t.Fatalf("unexpected hash format: %s", hash)
	}
	ok, err := hasher.Verify(hash, "CorrectHorseBatteryStaple!99")
	if err != nil || !ok {
		t.Fatalf("Verify valid password = %v, err=%v", ok, err)
	}
	ok, err = hasher.Verify(hash, "WrongPassword!99")
	if err != nil || ok {
		t.Fatalf("Verify wrong password = %v, err=%v, want false", ok, err)
	}
	if _, err := hasher.Verify("$invalid$hash", "pass"); err == nil {
		t.Error("expected error for malformed hash format")
	}
}

func TestAESCipherAndTokenSigner(t *testing.T) {
	secret := []byte("0123456789abcdef0123456789abcdef")
	cipher, err := security.NewAESCipher(secret)
	if err != nil {
		t.Fatalf("NewAESCipher: %v", err)
	}
	sealed, err := cipher.Seal([]byte("confidential payload"), []byte("user-42"))
	if err != nil {
		t.Fatalf("Seal: %v", err)
	}
	opened, err := cipher.Open(sealed, []byte("user-42"))
	if err != nil || string(opened) != "confidential payload" {
		t.Fatalf("Open = %q, err=%v", opened, err)
	}
	// Wrong AAD must fail authentication
	if _, err := cipher.Open(sealed, []byte("user-99")); !errors.Is(err, security.ErrInvalidToken) {
		t.Errorf("expected ErrInvalidToken for wrong AAD, got %v", err)
	}

	signer, err := security.NewTokenSigner(secret)
	if err != nil {
		t.Fatalf("NewTokenSigner: %v", err)
	}
	tok, err := signer.Sign("user-42", time.Minute, map[string]string{"role": "admin"})
	if err != nil {
		t.Fatalf("Sign: %v", err)
	}
	claims, err := signer.Verify(tok)
	if err != nil || claims.Subject != "user-42" || claims.Metadata["role"] != "admin" {
		t.Fatalf("Verify = %+v, err=%v", claims, err)
	}
	// Tampered signature must fail
	if _, err := signer.Verify(tok + "tamper"); !errors.Is(err, security.ErrInvalidToken) {
		t.Errorf("expected ErrInvalidToken for tampered token, got %v", err)
	}
	// Expired token must fail
	expTok, _ := signer.Sign("user-42", -time.Second, nil)
	if _, err := signer.Verify(expTok); !errors.Is(err, security.ErrInvalidToken) {
		t.Errorf("expected ErrInvalidToken for expired token, got %v", err)
	}
}

func TestCSRFProtectionAndCrossSiteDenial(t *testing.T) {
	csrf, err := security.NewCSRFProtector(security.CSRFOptions{
		Secret:         []byte("csrf-secret-key-at-least-16-bytes"),
		TrustedOrigins: []string{"https://ops.example.com"},
	})
	if err != nil {
		t.Fatalf("NewCSRFProtector: %v", err)
	}

	var issuedToken string
	handler := csrf.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		issuedToken = security.CSRFTokenFromContext(r.Context())
		w.WriteHeader(http.StatusOK)
	}))

	// 1. Safe GET issues cookie and token
	getReq := httptest.NewRequest(http.MethodGet, "/form", nil)
	getRec := httptest.NewRecorder()
	handler.ServeHTTP(getRec, getReq)
	if getRec.Code != http.StatusOK || issuedToken == "" {
		t.Fatalf("GET status=%d, token=%q", getRec.Code, issuedToken)
	}
	cookies := getRec.Result().Cookies()
	if len(cookies) == 0 {
		t.Fatal("expected CSRF cookie on GET")
	}

	// 2. POST without token is rejected with 403
	postNoTok := httptest.NewRequest(http.MethodPost, "/form", nil)
	postNoTok.AddCookie(cookies[0])
	recNoTok := httptest.NewRecorder()
	handler.ServeHTTP(recNoTok, postNoTok)
	if recNoTok.Code != http.StatusForbidden {
		t.Errorf("POST without CSRF token status=%d, want 403", recNoTok.Code)
	}

	// 3. POST with valid token in form succeeds
	form := url.Values{"_csrf": {issuedToken}}
	postValid := httptest.NewRequest(http.MethodPost, "/form", strings.NewReader(form.Encode()))
	postValid.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	postValid.Header.Set("Origin", "https://ops.example.com")
	postValid.Header.Set("Sec-Fetch-Site", "same-origin")
	postValid.AddCookie(cookies[0])
	recValid := httptest.NewRecorder()
	handler.ServeHTTP(recValid, postValid)
	if recValid.Code != http.StatusOK {
		t.Errorf("POST with valid CSRF token status=%d, want 200", recValid.Code)
	}

	// 4. POST with cross-site Sec-Fetch-Site is rejected even with valid token
	postCrossSite := httptest.NewRequest(http.MethodPost, "/form", strings.NewReader(form.Encode()))
	postCrossSite.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	postCrossSite.Header.Set("Sec-Fetch-Site", "cross-site")
	postCrossSite.AddCookie(cookies[0])
	recCrossSite := httptest.NewRecorder()
	handler.ServeHTTP(recCrossSite, postCrossSite)
	if recCrossSite.Code != http.StatusForbidden {
		t.Errorf("cross-site POST status=%d, want 403", recCrossSite.Code)
	}
}

func TestGateRBACAndCrossUserResourcePolicy(t *testing.T) {
	type document struct {
		ID      string
		OwnerID string
	}

	gate := security.NewGate("admin")
	gate.GrantRolePermissions("member", "doc.create", "doc.view")
	gate.DefinePolicy("doc.edit", func(ctx context.Context, p *security.Principal, res any) bool {
		if p.HasRole("admin") {
			return true
		}
		doc, ok := res.(document)
		return ok && doc.OwnerID == p.ID
	})

	alice := &security.Principal{ID: "u-alice", Username: "alice", Roles: []string{"member"}}
	bob := &security.Principal{ID: "u-bob", Username: "bob", Roles: []string{"member"}}
	admin := &security.Principal{ID: "u-admin", Username: "root", Roles: []string{"admin"}}

	aliceDoc := document{ID: "d-1", OwnerID: "u-alice"}

	if err := gate.Authorize(context.Background(), nil, "doc.view", aliceDoc); !errors.Is(err, security.ErrUnauthenticated) {
		t.Errorf("nil principal err = %v, want ErrUnauthenticated", err)
	}
	if err := gate.Authorize(context.Background(), alice, "doc.edit", aliceDoc); err != nil {
		t.Errorf("owner alice should be allowed to edit her doc: %v", err)
	}
	if err := gate.Authorize(context.Background(), bob, "doc.edit", aliceDoc); !errors.Is(err, security.ErrForbidden) {
		t.Errorf("cross-user bob should be forbidden from editing alice's doc, got: %v", err)
	}
	if err := gate.Authorize(context.Background(), admin, "doc.edit", aliceDoc); err != nil {
		t.Errorf("admin should be allowed: %v", err)
	}
}

func TestRateLimiterAndSecurityHeaders(t *testing.T) {
	rl := security.NewRateLimiter(2, time.Minute, 10)
	h := security.SecurityHeadersMiddleware(security.SecurityHeadersOptions{})(
		rl.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
		})),
	)

	for i := 1; i <= 3; i++ {
		req := httptest.NewRequest(http.MethodGet, "/api", nil)
		req.RemoteAddr = "192.0.2.10:12345"
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if i <= 2 && rec.Code != http.StatusOK {
			t.Fatalf("request %d status = %d, want 200", i, rec.Code)
		}
		if i == 3 && rec.Code != http.StatusTooManyRequests {
			t.Fatalf("request 3 status = %d, want 429", rec.Code)
		}
		if rec.Header().Get("X-Content-Type-Options") != "nosniff" {
			t.Error("missing X-Content-Type-Options: nosniff")
		}
		if rec.Header().Get("Content-Security-Policy") == "" {
			t.Error("missing Content-Security-Policy header")
		}
	}
}
