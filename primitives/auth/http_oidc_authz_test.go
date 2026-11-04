package auth

import (
	"context"
	"crypto"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestValidateReturnURL_OpenRedirectDefense(t *testing.T) {
	unsafe := []string{
		"//evil.example.com/phish",
		"///evil.example.com",
		`/\evil.example.com`,
		"https://evil.example.com/login",
		"javascript:alert(1)",
		"data:text/html,<script>alert(1)</script>",
		"/dashboard\r\nSet-Cookie: hacked=1",
		"relative-without-leading-slash",
	}
	for _, u := range unsafe {
		if got, err := ValidateReturnURL(u, "app.rawgo.example"); !errors.Is(err, ErrUnsafeRedirect) {
			t.Fatalf("expected ErrUnsafeRedirect for %q, got (%q, %v)", u, got, err)
		}
	}

	safe, err := ValidateReturnURL("/settings/security?mfa=1")
	if err != nil || safe != "/settings/security?mfa=1" {
		t.Fatalf("expected valid relative URL, got (%q, %v)", safe, err)
	}

	allowedExt, err := ValidateReturnURL("https://app.rawgo.example/callback", "app.rawgo.example")
	if err != nil || allowedExt != "https://app.rawgo.example/callback" {
		t.Fatalf("expected allowlisted host URL to pass, got (%q, %v)", allowedExt, err)
	}
}

func TestHTTPMiddleware_SessionFixationBearerEpochAndStepUp(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 11, 3, 19, 0, 0, 0, time.UTC)

	authn, _ := NewAuthenticator(Config{
		Store:        NewMemoryStore(),
		Hasher:       TestPasswordHasher(),
		StepUpWindow: 5 * time.Minute,
		Clock:        func() time.Time { return now },
	})

	reg, _ := authn.Register(ctx, RegisterInput{
		TenantID:    "acme",
		Email:       "web@acme.example",
		Password:    "BrowserSessionPass!2026",
		Roles:       []string{"admin"},
		Permissions: []string{"billing.manage"},
		AutoVerify:  true,
	})

	bridge := NewSignedCookieSessionBridge([]byte("cookie-signing-key-32-bytes-long!"), time.Hour, false)

	// 1. Pre-login anonymous session cookie (simulate session fixation attempt)
	wPre := httptest.NewRecorder()
	_ = bridge.EstablishSession(wPre, nil, &Principal{AccountID: "anon", TenantID: "acme"})
	preCookie := wPre.Result().Cookies()[0]

	// 2. Authenticate user and establish session passing request with preCookie
	loginRes, err := authn.AuthenticatePassword(ctx, LoginInput{
		TenantID:   "acme",
		Identifier: "web@acme.example",
		Password:   "BrowserSessionPass!2026",
		ClientIP:   "127.0.0.1",
	})
	if err != nil {
		t.Fatalf("AuthenticatePassword: %v", err)
	}

	reqLogin := httptest.NewRequest(http.MethodPost, "/login", nil)
	reqLogin.AddCookie(preCookie)
	wLogin := httptest.NewRecorder()
	if err := bridge.EstablishSession(wLogin, reqLogin, loginRes.Principal); err != nil {
		t.Fatalf("EstablishSession: %v", err)
	}
	authCookie := wLogin.Result().Cookies()[0]
	if authCookie.Value == preCookie.Value {
		t.Fatalf("EstablishSession must rotate session ID to prevent session fixation")
	}

	// Old preCookie must now be invalidated on the server!
	reqOld := httptest.NewRequest(http.MethodGet, "/me", nil)
	reqOld.AddCookie(preCookie)
	if _, err := bridge.LoadPrincipal(reqOld); err == nil {
		t.Fatalf("expected old session cookie to be invalidated after EstablishSession rotation")
	}

	// 3. Protected HTTP pipeline with VerifyAccountEpoch=true
	mux := http.NewServeMux()
	mux.Handle("/dashboard", RequireAuthMiddleware("/login")(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := MustPrincipalFromContext(r.Context())
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("hello:" + p.Email))
	})))
	mux.Handle("/sensitive", RequireStepUpMiddleware(5*time.Minute, func() time.Time { return now })(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})))
	mux.Handle("/mfa-only", RequireAAL2Middleware()(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})))

	handler := AuthenticateMiddleware(MiddlewareOptions{
		Authenticator:      authn,
		SessionBridge:      bridge,
		VerifyAccountEpoch: true,
	})(mux)

	// Unauthenticated HTML GET redirects to /login?return_to=...
	reqUnauthHTML := httptest.NewRequest(http.MethodGet, "/dashboard?tab=1", nil)
	reqUnauthHTML.Header.Set("Accept", "text/html")
	wUnauthHTML := httptest.NewRecorder()
	handler.ServeHTTP(wUnauthHTML, reqUnauthHTML)
	if wUnauthHTML.Code != http.StatusSeeOther || !strings.HasPrefix(wUnauthHTML.Header().Get("Location"), "/login?return_to=") {
		t.Fatalf("expected 303 redirect to /login, got %d (%s)", wUnauthHTML.Code, wUnauthHTML.Header().Get("Location"))
	}

	// Authenticated request with authCookie succeeds
	reqAuth := httptest.NewRequest(http.MethodGet, "/dashboard", nil)
	reqAuth.AddCookie(authCookie)
	wAuth := httptest.NewRecorder()
	handler.ServeHTTP(wAuth, reqAuth)
	if wAuth.Code != http.StatusOK || wAuth.Body.String() != "hello:web@acme.example" {
		t.Fatalf("expected 200 hello:web@acme.example, got %d %q", wAuth.Code, wAuth.Body.String())
	}

	// AAL1 session accessing /mfa-only must be rejected with 403 Forbidden
	reqMFAOnly := httptest.NewRequest(http.MethodGet, "/mfa-only", nil)
	reqMFAOnly.AddCookie(authCookie)
	wMFAOnly := httptest.NewRecorder()
	handler.ServeHTTP(wMFAOnly, reqMFAOnly)
	if wMFAOnly.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for AAL1 principal on RequireAAL2Middleware, got %d", wMFAOnly.Code)
	}

	// Step-up check: fresh at `now` (200), stale after 10 minutes (403)
	reqStepFresh := httptest.NewRequest(http.MethodPost, "/sensitive", nil)
	reqStepFresh.AddCookie(authCookie)
	wStepFresh := httptest.NewRecorder()
	handler.ServeHTTP(wStepFresh, reqStepFresh)
	if wStepFresh.Code != http.StatusOK {
		t.Fatalf("expected 200 on fresh step-up, got %d", wStepFresh.Code)
	}

	now = now.Add(10 * time.Minute)
	reqStepStale := httptest.NewRequest(http.MethodPost, "/sensitive", nil)
	reqStepStale.AddCookie(authCookie)
	wStepStale := httptest.NewRecorder()
	handler.ServeHTTP(wStepStale, reqStepStale)
	if wStepStale.Code != http.StatusForbidden {
		t.Fatalf("expected 403 on stale step-up, got %d", wStepStale.Code)
	}

	// 4. Bearer API Key authentication through the same middleware
	apiKey, _ := authn.IssueAPIKey(ctx, reg.Account.ID, "cli", []string{"billing.manage"}, time.Hour)
	reqBearer := httptest.NewRequest(http.MethodGet, "/dashboard", nil)
	reqBearer.Header.Set("Authorization", "Bearer "+apiKey.RawKey)
	wBearer := httptest.NewRecorder()
	handler.ServeHTTP(wBearer, reqBearer)
	if wBearer.Code != http.StatusOK {
		t.Fatalf("expected 200 for valid Bearer API key, got %d", wBearer.Code)
	}

	// 5. Global logout / password change increments SecurityEpoch -> active cookie session is immediately invalidated!
	_, err = authn.ChangePassword(ctx, loginRes.Principal, "BrowserSessionPass!2026", "ChangedBrowserPass!2027")
	if err != nil {
		t.Fatalf("ChangePassword: %v", err)
	}
	reqAfterEpochBump := httptest.NewRequest(http.MethodGet, "/dashboard", nil)
	reqAfterEpochBump.AddCookie(authCookie)
	wAfterEpochBump := httptest.NewRecorder()
	handler.ServeHTTP(wAfterEpochBump, reqAfterEpochBump)
	if wAfterEpochBump.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 after SecurityEpoch increment invalidated old session, got %d", wAfterEpochBump.Code)
	}
}

func TestOIDC_PKCEStateNonceAndVerifiedEmailLinking(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 11, 3, 20, 0, 0, 0, time.UTC)

	rsaPriv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("rsa.GenerateKey: %v", err)
	}

	authn, _ := NewAuthenticator(Config{
		Store:  NewMemoryStore(),
		Hasher: TestPasswordHasher(),
		Clock:  func() time.Time { return now },
	})

	// Create an existing local user with email "federated@acme.example"
	localReg, _ := authn.Register(ctx, RegisterInput{
		TenantID:   "acme",
		Email:      "federated@acme.example",
		Password:   "LocalAccountPass!2026",
		AutoVerify: true,
	})

	var currentNonce string
	var emailVerifiedFlag = true
	var expectedVerifier string

	// Mock OIDC Token Endpoint signing RS256 ID tokens
	idpServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		if r.FormValue("code_verifier") != expectedVerifier {
			http.Error(w, "invalid pkce verifier", http.StatusBadRequest)
			return
		}
		hdr := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"RS256","typ":"JWT"}`))
		claims := OIDCClaims{
			Issuer:        "https://idp.example.com",
			Subject:       "ext_sub_999",
			Audience:      "rawgo-client-id",
			ExpiresAt:     now.Add(10 * time.Minute).Unix(),
			IssuedAt:      now.Unix(),
			Nonce:         currentNonce,
			Email:         "federated@acme.example",
			EmailVerified: emailVerifiedFlag,
			Name:          "Federated User",
		}
		cb, _ := json.Marshal(claims)
		payload := base64.RawURLEncoding.EncodeToString(cb)
		signingInput := hdr + "." + payload
		digest := sha256.Sum256([]byte(signingInput))
		sig, _ := rsa.SignPKCS1v15(rand.Reader, rsaPriv, crypto.SHA256, digest[:])
		idToken := signingInput + "." + base64.RawURLEncoding.EncodeToString(sig)

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{
			"id_token":     idToken,
			"access_token": "mock_access_token",
		})
	}))
	defer idpServer.Close()

	oidcCfg := OIDCProviderConfig{
		ProviderName:               "corporate-sso",
		Issuer:                     "https://idp.example.com",
		ClientID:                   "rawgo-client-id",
		AuthURL:                    "https://idp.example.com/authorize",
		TokenURL:                   idpServer.URL + "/token",
		RedirectURL:                "https://app.example.com/auth/callback",
		RSAPublicKey:               &rsaPriv.PublicKey,
		AllowVerifiedEmailAutoLink: true,
		HTTPClient:                 idpServer.Client(),
	}

	// 1. Test that an UNVERIFIED external email is NEVER auto-linked to an existing local account!
	emailVerifiedFlag = false
	flowUnverified, err := authn.BeginOIDCFlow(ctx, oidcCfg, "acme", "/projects")
	if err != nil {
		t.Fatalf("BeginOIDCFlow: %v", err)
	}
	currentNonce = flowUnverified.Nonce
	expectedVerifier = flowUnverified.CodeVerifier

	_, _, err = authn.CompleteOIDCFlow(ctx, oidcCfg, flowUnverified.State, "auth_code_1")
	if !errors.Is(err, ErrAccountAlreadyExists) {
		t.Fatalf("expected unverified external email to be rejected from linking to existing account, got %v", err)
	}

	// Replaying the same OIDC state parameter must fail with ErrOIDCStateMismatch
	_, _, err = authn.CompleteOIDCFlow(ctx, oidcCfg, flowUnverified.State, "auth_code_1")
	if !errors.Is(err, ErrOIDCStateMismatch) {
		t.Fatalf("expected ErrOIDCStateMismatch on state replay, got %v", err)
	}

	// 2. Verified external email links cleanly when AllowVerifiedEmailAutoLink=true
	emailVerifiedFlag = true
	flowVerified, _ := authn.BeginOIDCFlow(ctx, oidcCfg, "acme", "/projects")
	currentNonce = flowVerified.Nonce
	expectedVerifier = flowVerified.CodeVerifier

	res, returnURL, err := authn.CompleteOIDCFlow(ctx, oidcCfg, flowVerified.State, "auth_code_2")
	if err != nil || res.Principal == nil || res.Principal.AccountID != localReg.Account.ID || returnURL != "/projects" {
		t.Fatalf("CompleteOIDCFlow failed: res=%v returnURL=%q err=%v", res, returnURL, err)
	}

	// 3. Nonce mismatch in ID token must fail with ErrOIDCNonceMismatch
	flowBadNonce, _ := authn.BeginOIDCFlow(ctx, oidcCfg, "acme", "/projects")
	currentNonce = "tampered-nonce-value"
	expectedVerifier = flowBadNonce.CodeVerifier
	_, _, err = authn.CompleteOIDCFlow(ctx, oidcCfg, flowBadNonce.State, "auth_code_3")
	if !errors.Is(err, ErrOIDCNonceMismatch) {
		t.Fatalf("expected ErrOIDCNonceMismatch, got %v", err)
	}

	// Also verify HS256 ID token support
	hmacSecret := []byte("shared-oidc-hmac-secret-32-bytes")
	hdr := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"HS256","typ":"JWT"}`))
	cb, _ := json.Marshal(OIDCClaims{
		Issuer:    "https://idp.example.com",
		Subject:   "sub_hs256",
		Audience:  "rawgo-client-id",
		ExpiresAt: now.Add(5 * time.Minute).Unix(),
		Nonce:     "n123",
	})
	signingInput := hdr + "." + base64.RawURLEncoding.EncodeToString(cb)
	mac := hmac.New(sha256.New, hmacSecret)
	mac.Write([]byte(signingInput))
	hsToken := signingInput + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	if _, err := verifyOIDCIDToken(hsToken, OIDCProviderConfig{
		Issuer:     "https://idp.example.com",
		ClientID:   "rawgo-client-id",
		HMACSecret: hmacSecret,
	}, "n123", now); err != nil {
		t.Fatalf("verifyOIDCIDToken HS256 failed: %v", err)
	}
}

func TestGate_AuthorizationRBACPoliciesScopesAndTenants(t *testing.T) {
	ctx := context.Background()
	gate := NewGate()
	gate.GrantRolePermissions("editor", "articles.read", "articles.write")
	gate.GrantRolePermissions("admin", "*")

	type Article struct {
		ID       string
		AuthorID string
	}
	gate.RegisterPolicy("article", func(ctx context.Context, p *Principal, action string, resource any) (bool, error) {
		art, ok := resource.(Article)
		if !ok {
			return false, nil
		}
		if p.HasRole("admin") {
			return true, nil
		}
		return action == "edit" && art.AuthorID == p.AccountID, nil
	})

	editor := &Principal{
		AccountID: "usr_editor_1",
		TenantID:  "acme",
		Roles:     []string{"editor"},
		Method:    MethodPassword,
		Assurance: AssuranceAAL1,
	}

	// 1. Role-granted permission in same tenant succeeds
	if err := gate.Authorize(ctx, editor, "articles.write", "acme"); err != nil {
		t.Fatalf("expected editor to be authorized for articles.write in acme, got %v", err)
	}

	// 2. Cross-tenant access must fail with ErrTenantMismatch
	if err := gate.Authorize(ctx, editor, "articles.read", "globex"); !errors.Is(err, ErrTenantMismatch) {
		t.Fatalf("expected ErrTenantMismatch for cross-tenant access, got %v", err)
	}

	// 3. Missing permission must fail with ErrForbidden
	if err := gate.Authorize(ctx, editor, "users.delete", "acme"); !errors.Is(err, ErrForbidden) {
		t.Fatalf("expected ErrForbidden for missing permission, got %v", err)
	}

	// 4. Resource policy check (owner vs non-owner)
	ownArticle := Article{ID: "art_1", AuthorID: "usr_editor_1"}
	otherArticle := Article{ID: "art_2", AuthorID: "usr_someone_else"}
	if err := gate.AuthorizeResource(ctx, editor, "article", "edit", ownArticle, "acme"); err != nil {
		t.Fatalf("expected author to be allowed to edit own article, got %v", err)
	}
	if err := gate.AuthorizeResource(ctx, editor, "article", "edit", otherArticle, "acme"); !errors.Is(err, ErrForbidden) {
		t.Fatalf("expected non-author to be forbidden from editing other article, got %v", err)
	}

	// 5. Scoped API key Principal must ALSO possess the required token scope even if the account has the role!
	scopedPrincipal := editor.Clone()
	scopedPrincipal.Method = MethodAPIKey
	scopedPrincipal.Scopes = []string{"articles.read"}
	if err := gate.Authorize(ctx, scopedPrincipal, "articles.write", "acme"); !errors.Is(err, ErrInsufficientScope) {
		t.Fatalf("expected ErrInsufficientScope when API key lacks articles.write scope, got %v", err)
	}
}

type failingStore struct {
	*MemoryStore
}

func (f failingStore) GetAccountByEmail(ctx context.Context, tenantID, email string) (*Account, error) {
	return nil, errors.New("connection refused: database offline")
}

func (f failingStore) GetAPIKeyByID(ctx context.Context, id string) (*APIKeyRecord, error) {
	return nil, errors.New("connection refused: token store offline")
}

func TestBackingStoreOutage_FailsClosedAndRedactsSecrets(t *testing.T) {
	ctx := context.Background()
	authn, _ := NewAuthenticator(Config{
		Store:  failingStore{NewMemoryStore()},
		Hasher: TestPasswordHasher(),
	})

	// 1. Login during DB outage fails closed with ErrStoreUnavailable
	_, err := authn.AuthenticatePassword(ctx, LoginInput{
		Identifier: "user@example.com",
		Password:   "SomePassword!2026",
		ClientIP:   "127.0.0.1",
	})
	if !errors.Is(err, ErrStoreUnavailable) {
		t.Fatalf("expected ErrStoreUnavailable on DB outage, got %v", err)
	}

	// 2. API key verification during store outage fails closed with ErrStoreUnavailable (HTTP 503)
	mux := http.NewServeMux()
	mux.HandleFunc("/api", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	h := AuthenticateMiddleware(MiddlewareOptions{Authenticator: authn})(mux)
	req := httptest.NewRequest(http.MethodGet, "/api", nil)
	req.Header.Set("Authorization", "Bearer rgo_live_1234567890abcdef_secretvalue1234567890")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 ServiceUnavailable when token store fails, got %d", w.Code)
	}

	// 3. Verify sensitive values are never leaked in String(), GoString(), or JSON output
	secretStr := "SENSITIVE_SECRET_VALUE_DO_NOT_LEAK_999"
	acct := Account{
		ID:                   "acc_1",
		Email:                "sec@example.com",
		PasswordHash:         secretStr,
		MFASecretCiphertext:  secretStr,
		MFAPendingCiphertext: secretStr,
		MFARecoveryHashes:    []string{secretStr},
	}
	jb, _ := json.Marshal(acct)
	combined := fmt.Sprintf("%s %#v %s %s %s %s %s",
		acct.String(),
		acct,
		 string(jb),
		MFAEnrollmentTicket{Secret: secretStr, OTPAuthURI: secretStr}.String(),
		IssuedAPIKey{RawKey: secretStr}.String(),
		IssuedRememberToken{RawToken: secretStr}.String(),
		ChallengeNotification{RawToken: secretStr}.String(),
	)
	if strings.Contains(combined, secretStr) {
		t.Fatalf("secret leaked in formatted or JSON output: %s", combined)
	}
}
