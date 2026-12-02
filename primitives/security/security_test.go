package security_test

import (
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/security"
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

func TestKeyringRotationTOTPPKCEAndAsymmetricJWS(t *testing.T) {
	oldKey := []byte("old-secret-key-at-least-16-bytes!")
	newKey := []byte("new-secret-key-at-least-16-bytes!")

	// 1. AESCipherRing zero-downtime rotation
	oldCipher, _ := security.NewAESCipher(oldKey)
	legacyCiphertext, err := oldCipher.Seal([]byte("legacy-data"), []byte("ctx-1"))
	if err != nil {
		t.Fatalf("oldCipher.Seal: %v", err)
	}
	ringCipher, err := security.NewAESCipherRing(newKey, oldKey)
	if err != nil {
		t.Fatalf("NewAESCipherRing: %v", err)
	}
	decryptedLegacy, err := ringCipher.Open(legacyCiphertext, []byte("ctx-1"))
	if err != nil || string(decryptedLegacy) != "legacy-data" {
		t.Fatalf("ringCipher.Open legacy: %q, err=%v", decryptedLegacy, err)
	}
	freshCiphertext, _ := ringCipher.Seal([]byte("fresh-data"), []byte("ctx-1"))
	// oldCipher cannot open freshCiphertext encrypted with newKey
	if _, err := oldCipher.Open(freshCiphertext, []byte("ctx-1")); !errors.Is(err, security.ErrInvalidToken) {
		t.Errorf("oldCipher should not decrypt newKey ciphertext, err=%v", err)
	}

	// 2. TokenSignerRing zero-downtime rotation
	oldSigner, _ := security.NewTokenSigner(oldKey)
	legacyTok, _ := oldSigner.Sign("user-legacy", time.Minute, nil)
	ringSigner, err := security.NewTokenSignerRing(newKey, oldKey)
	if err != nil {
		t.Fatalf("NewTokenSignerRing: %v", err)
	}
	claims, err := ringSigner.Verify(legacyTok)
	if err != nil || claims.Subject != "user-legacy" {
		t.Fatalf("ringSigner.Verify legacy: %+v, err=%v", claims, err)
	}

	// 3. RFC 6238 TOTP MFA + Replay Protection + Recovery Codes
	totp := security.NewTOTPManager("RawGo OpsBoard")
	secret, err := totp.GenerateSecret()
	if err != nil || len(secret) < 16 {
		t.Fatalf("GenerateSecret: %q, err=%v", secret, err)
	}
	uri := totp.ProvisionURI("admin@rawgo.local", secret)
	if !strings.HasPrefix(uri, "otpauth://totp/") || !strings.Contains(uri, "secret="+secret) {
		t.Errorf("unexpected ProvisionURI: %s", uri)
	}
	fixedNow := time.Unix(1_700_000_000, 0).UTC()
	code, err := totp.GenerateCodeAt(secret, fixedNow)
	if err != nil || len(code) != 6 {
		t.Fatalf("GenerateCodeAt: %q, err=%v", code, err)
	}
	// First verification within +15s clock skew succeeds
	if !totp.VerifyCodeAt(secret, code, fixedNow.Add(15*time.Second)) {
		t.Fatal("expected first TOTP verification to succeed")
	}
	// Immediate replay of the exact same code within the window MUST be rejected!
	if totp.VerifyCodeAt(secret, code, fixedNow.Add(16*time.Second)) {
		t.Fatal("expected replayed TOTP code in same time window to be rejected")
	}

	plainCodes, hashedCodes, err := security.GenerateRecoveryCodes(4)
	if err != nil || len(plainCodes) != 4 {
		t.Fatalf("GenerateRecoveryCodes: %v", err)
	}
	idx, ok := security.VerifyRecoveryCode(plainCodes[2], hashedCodes)
	if !ok || idx != 2 {
		t.Errorf("VerifyRecoveryCode: idx=%d, ok=%v, want 2/true", idx, ok)
	}
	if _, ok := security.VerifyRecoveryCode("0000-0000", hashedCodes); ok {
		t.Error("VerifyRecoveryCode should reject invalid code")
	}

	// 4. OAuth2 PKCE (RFC 7636)
	verifier, challenge, err := security.GeneratePKCE()
	if err != nil {
		t.Fatalf("GeneratePKCE: %v", err)
	}
	if !security.VerifyPKCE(verifier, challenge) {
		t.Error("VerifyPKCE failed on valid verifier/challenge pair")
	}
	if security.VerifyPKCE(verifier+"tamper", challenge) {
		t.Error("VerifyPKCE accepted tampered verifier")
	}

	// 5. Asymmetric JWS (EdDSA and ES256)
	edPub, edPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("ed25519.GenerateKey: %v", err)
	}
	edJWS, err := security.SignJWSWithPrivateKey([]byte(`{"sub":"svc-1"}`), edPriv)
	if err != nil {
		t.Fatalf("SignJWSWithPrivateKey(EdDSA): %v", err)
	}
	edPayload, err := security.VerifyJWSWithPublicKey(edJWS, edPub)
	if err != nil || string(edPayload) != `{"sub":"svc-1"}` {
		t.Fatalf("VerifyJWSWithPublicKey(EdDSA): %q, err=%v", edPayload, err)
	}

	ecPriv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("ecdsa.GenerateKey: %v", err)
	}
	ecJWS, err := security.SignJWSWithPrivateKey([]byte(`{"sub":"svc-2"}`), ecPriv)
	if err != nil {
		t.Fatalf("SignJWSWithPrivateKey(ES256): %v", err)
	}
	ecPayload, err := security.VerifyJWSWithPublicKey(ecJWS, &ecPriv.PublicKey)
	if err != nil || string(ecPayload) != `{"sub":"svc-2"}` {
		t.Fatalf("VerifyJWSWithPublicKey(ES256): %q, err=%v", ecPayload, err)
	}
	if _, err := security.VerifyJWSWithPublicKey(ecJWS+"x", &ecPriv.PublicKey); !errors.Is(err, security.ErrInvalidToken) {
		t.Errorf("expected tampered ES256 JWS to fail with ErrInvalidToken, got %v", err)
	}
}

func TestSecurityHeadersAndCORSDownstreamHeaderSliceMutationIsolation(t *testing.T) {
	secMW := security.SecurityHeadersMiddleware(security.SecurityHeadersOptions{
		FrameOptions: "DENY",
		ForceHSTS:    true,
	})
	corsPol, err := security.NewCORSPolicy(security.CORSOptions{
		AllowedOrigins: []string{"https://app.example.com"},
		AllowedMethods: []string{"GET", "POST"},
	})
	if err != nil {
		t.Fatalf("NewCORSPolicy: %v", err)
	}

	mutatingHandler := corsPol.Middleware(secMW(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		// Downstream middleware mutating header slice slot [0] in-place must never poison global/policy slices or race!
		w.Header()["X-Frame-Options"][0] = "ALLOWALL"
		w.Header()["Vary"][0] = "Origin, Accept-Encoding"
		w.WriteHeader(http.StatusOK)
	})))

	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 100; i++ {
				req := httptest.NewRequest(http.MethodGet, "/api/data", nil)
				req.Header.Set("Origin", "https://app.example.com")
				rec := httptest.NewRecorder()
				mutatingHandler.ServeHTTP(rec, req)
			}
		}()
	}
	wg.Wait()

	cleanHandler := corsPol.Middleware(secMW(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})))
	cleanRec := httptest.NewRecorder()
	cleanHandler.ServeHTTP(cleanRec, httptest.NewRequest(http.MethodGet, "/api/data", nil))
	if got := cleanRec.Header().Get("X-Frame-Options"); got != "DENY" {
		t.Fatalf("global/middleware X-Frame-Options slice was poisoned: got %q, want DENY", got)
	}
	if got := cleanRec.Header().Get("Vary"); got != "Origin" {
		t.Fatalf("global CORS Vary slice was poisoned: got %q, want Origin", got)
	}
}

func TestGateAtomicSnapshotConcurrentReadsAndMutations(t *testing.T) {
	gate := security.NewGate("superadmin")
	gate.GrantRolePermissions("reader", "item.read")
	alice := &security.Principal{ID: "u-1", Roles: []string{"reader"}}

	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 200; i++ {
				if id == 0 && i%25 == 0 {
					gate.GrantRolePermissions("writer", "item.write")
					gate.DefinePolicy("item.custom", func(ctx context.Context, p *security.Principal, resource any) bool {
						return p.ID == "u-1"
					})
				}
				if !gate.Allows(context.Background(), alice, "item.read", nil) {
					t.Errorf("expected reader to retain item.read")
				}
			}
		}(g)
	}
	wg.Wait()
}

func TestSecurityCLISelfTestJSON(t *testing.T) {
	var out, errBuf strings.Builder
	code := security.RunCLI(context.Background(), []string{"self-test", "--json"}, &out, &errBuf)
	if code != 0 {
		t.Fatalf("RunCLI exit=%d stderr=%s stdout=%s", code, errBuf.String(), out.String())
	}
	if !strings.Contains(out.String(), `"ok":true`) {
		t.Fatalf("expected ok:true in JSON output, got %s", out.String())
	}
}
