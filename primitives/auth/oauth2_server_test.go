package auth

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestOAuth2ServerRedirectURIAndMandatoryPKCE(t *testing.T) {
	ctx := context.Background()

	badRedirectURIs := []string{
		"",
		"https://*.example.com/callback",
		"https://app.example.com/*",
		"https://app.example.com/callback#frag",
		"https://app.example.com/callback/../open",
		"https://user:pass@app.example.com/callback",
		"http://app.example.com/callback",
		"http://192.168.1.10:8080/callback",
		"javascript:alert(1)",
		"/relative/callback",
	}
	for _, bad := range badRedirectURIs {
		if err := ValidateOAuthRedirectURI(bad); !errors.Is(err, ErrInvalidRedirectURI) {
			t.Fatalf("expected ValidateOAuthRedirectURI(%q) -> ErrInvalidRedirectURI, got %v", bad, err)
		}
	}

	goodRedirectURIs := []string{
		"https://app.example.com/oauth/callback",
		"http://127.0.0.1:5173/callback",
		"http://[::1]:5173/callback",
		"http://localhost:3000/callback",
	}
	for _, good := range goodRedirectURIs {
		if err := ValidateOAuthRedirectURI(good); err != nil {
			t.Fatalf("expected ValidateOAuthRedirectURI(%q) to succeed, got %v", good, err)
		}
	}

	authn, err := NewAuthenticator(DefaultConfig())
	if err != nil {
		t.Fatalf("NewAuthenticator: %v", err)
	}
	reg, err := authn.Register(ctx, RegisterInput{
		Email:       "alice@example.com",
		Username:    "alice",
		Password:    "Correct-Horse-Battery-99!",
		Roles:       []string{"admin"},
		Permissions: []string{"orders:read", "orders:write", "users:delete"},
		AutoVerify:  true,
	})
	if err != nil {
		t.Fatalf("Register: %v", err)
	}

	srv, err := NewOAuth2Server(OAuth2ServerConfig{
		Issuer:          "https://auth.example.com",
		DefaultAudience: "https://api.example.com",
		Store:           authn.Store(),
		Hasher:          authn.Hasher(),
		Clients: []OAuthClientConfig{
			{
				ClientID:          "spa-public",
				Public:            true,
				RedirectURIs:      []string{"https://app.example.com/oauth/callback"},
				AllowedGrantTypes: []string{GrantTypeAuthorizationCode, GrantTypeRefreshToken},
				AllowedScopes:     []string{"orders:read", "orders:write"},
				Audiences:         []string{"https://api.example.com"},
			},
		},
	})
	if err != nil {
		t.Fatalf("NewOAuth2Server: %v", err)
	}

	verifier := "dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk_valid_verifier_12345"
	challenge := ComputePKCES256Challenge(verifier)

	// 1. Missing PKCE code_challenge -> ErrPKCERequired
	_, err = srv.Authorize(ctx, AuthorizeCodeRequest{
		ClientID:            "spa-public",
		AccountID:           reg.Account.ID,
		RedirectURI:         "https://app.example.com/oauth/callback",
		Scopes:              []string{"orders:read"},
		CodeChallengeMethod: "S256",
	})
	if !errors.Is(err, ErrPKCERequired) {
		t.Fatalf("expected ErrPKCERequired when code_challenge is missing, got %v", err)
	}

	// 2. PKCE plain or empty method -> ErrPKCEPlainForbidden
	for _, method := range []string{"", "plain", "PLAIN", "s256"} {
		_, err = srv.Authorize(ctx, AuthorizeCodeRequest{
			ClientID:            "spa-public",
			AccountID:           reg.Account.ID,
			RedirectURI:         "https://app.example.com/oauth/callback",
			Scopes:              []string{"orders:read"},
			CodeChallenge:       challenge,
			CodeChallengeMethod: method,
		})
		if !errors.Is(err, ErrPKCEPlainForbidden) {
			t.Fatalf("expected ErrPKCEPlainForbidden for method=%q, got %v", method, err)
		}
	}

	// 3. Exact byte-for-byte redirect_uri enforcement (rejects extra query param or trailing slash)
	for _, nonExact := range []string{
		"https://app.example.com/oauth/callback/",
		"https://app.example.com/oauth/callback?foo=bar",
		"https://APP.example.com/oauth/callback",
	} {
		_, err = srv.Authorize(ctx, AuthorizeCodeRequest{
			ClientID:            "spa-public",
			AccountID:           reg.Account.ID,
			RedirectURI:         nonExact,
			Scopes:              []string{"orders:read"},
			CodeChallenge:       challenge,
			CodeChallengeMethod: "S256",
		})
		if !errors.Is(err, ErrInvalidRedirectURI) {
			t.Fatalf("expected ErrInvalidRedirectURI for non-exact %q, got %v", nonExact, err)
		}
	}
}

func TestOAuth2ServerAuthCodeReplayAndRefreshRotationFamilyRevocation(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 11, 13, 18, 0, 0, 0, time.UTC)
	var clockMu sync.Mutex
	clock := func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return now
	}
	advance := func(d time.Duration) {
		clockMu.Lock()
		now = now.Add(d)
		clockMu.Unlock()
	}

	cfg := DefaultConfig()
	cfg.Clock = clock
	authn, err := NewAuthenticator(cfg)
	if err != nil {
		t.Fatalf("NewAuthenticator: %v", err)
	}
	reg, err := authn.Register(ctx, RegisterInput{
		Email:       "dev@example.com",
		Username:    "devuser",
		Password:    "Strong-Passphrase-2026!",
		Permissions: []string{"repo:read", "repo:write"},
		AutoVerify:  true,
	})
	if err != nil {
		t.Fatalf("Register: %v", err)
	}

	argonSecretHash, err := HashClientSecretArgon2(ctx, authn.Hasher(), "top-secret-confidential-value")
	if err != nil {
		t.Fatalf("HashClientSecretArgon2: %v", err)
	}

	srv, err := NewOAuth2Server(OAuth2ServerConfig{
		Issuer:          "https://auth.rawgo.example",
		DefaultAudience: "https://api.rawgo.example",
		Store:           authn.Store(),
		Hasher:          authn.Hasher(),
		Clock:           clock,
		Clients: []OAuthClientConfig{
			{
				ClientID:          "web-conf",
				Public:            false,
				ClientSecretHash:  argonSecretHash,
				RedirectURIs:      []string{"https://web.rawgo.example/cb"},
				AllowedGrantTypes: []string{GrantTypeAuthorizationCode, GrantTypeRefreshToken},
				AllowedScopes:     []string{"repo:read", "repo:write"},
				Audiences:         []string{"https://api.rawgo.example"},
			},
			{
				ClientID:          "m2m-service",
				Public:            false,
				ClientSecretHash:  HashClientSecretSHA256("m2m-secret-key-999"),
				AllowedGrantTypes: []string{GrantTypeClientCredentials},
				AllowedScopes:     []string{"metrics:write"},
				Audiences:         []string{"https://telemetry.rawgo.example"},
			},
		},
	})
	if err != nil {
		t.Fatalf("NewOAuth2Server: %v", err)
	}

	// --- Scenario A: RFC 9700 §4.1.3 Consumed Authorization Code Replay revokes ENTIRE token family ---
	verifier1 := "verifier_one_abcdefghijklmnopqrstuvwxyz_0123456789_ABCD"
	authResp1, err := srv.Authorize(ctx, AuthorizeCodeRequest{
		ClientID:            "web-conf",
		AccountID:           reg.Account.ID,
		RedirectURI:         "https://web.rawgo.example/cb",
		Scopes:              []string{"repo:read", "repo:write"},
		State:               "xyz123",
		CodeChallenge:       ComputePKCES256Challenge(verifier1),
		CodeChallengeMethod: "S256",
	})
	if err != nil {
		t.Fatalf("Authorize 1 failed: %v", err)
	}

	tok1, err := srv.ExchangeToken(ctx, TokenExchangeRequest{
		GrantType:    GrantTypeAuthorizationCode,
		ClientID:     "web-conf",
		ClientSecret: "top-secret-confidential-value",
		Code:         authResp1.Code,
		RedirectURI:  "https://web.rawgo.example/cb",
		CodeVerifier: verifier1,
	})
	if err != nil {
		t.Fatalf("ExchangeToken 1 failed: %v", err)
	}

	// Rotate once so there are multiple tokens in the family (AT1, AT2, RT2)
	advance(10 * time.Second)
	tok1Rotated, err := srv.ExchangeToken(ctx, TokenExchangeRequest{
		GrantType:    GrantTypeRefreshToken,
		ClientID:     "web-conf",
		ClientSecret: "top-secret-confidential-value",
		RefreshToken: tok1.RefreshToken,
		Scopes:       []string{"repo:read"}, // valid downscope
	})
	if err != nil {
		t.Fatalf("refresh rotation failed: %v", err)
	}
	if _, err := srv.VerifyAccessToken(ctx, tok1Rotated.AccessToken, "https://auth.rawgo.example", "https://api.rawgo.example", []string{"repo:read"}); err != nil {
		t.Fatalf("expected rotated access token valid before replay, got %v", err)
	}

	// Replay the already-consumed authorization code -> MUST fail with ErrAuthorizationCodeReplay AND revoke AT1, AT2, RT2!
	_, replayErr := srv.ExchangeToken(ctx, TokenExchangeRequest{
		GrantType:    GrantTypeAuthorizationCode,
		ClientID:     "web-conf",
		ClientSecret: "top-secret-confidential-value",
		Code:         authResp1.Code,
		RedirectURI:  "https://web.rawgo.example/cb",
		CodeVerifier: verifier1,
	})
	if !errors.Is(replayErr, ErrAuthorizationCodeReplay) || !errors.Is(replayErr, ErrInvalidGrant) {
		t.Fatalf("expected ErrAuthorizationCodeReplay (unwrapping ErrInvalidGrant), got %v", replayErr)
	}

	if _, err := srv.VerifyAccessToken(ctx, tok1.AccessToken, "https://auth.rawgo.example", "https://api.rawgo.example", nil); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("expected initial AT1 revoked after consumed-code replay, got %v", err)
	}
	if _, err := srv.VerifyAccessToken(ctx, tok1Rotated.AccessToken, "https://auth.rawgo.example", "https://api.rawgo.example", nil); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("expected rotated AT2 in same family revoked after consumed-code replay, got %v", err)
	}
	if intro, err := srv.IntrospectToken(ctx, tok1Rotated.AccessToken); err != nil || intro.Active {
		t.Fatalf("expected IntrospectToken Active=false after family revocation, got %+v (err=%v)", intro, err)
	}
	if _, err := srv.ExchangeToken(ctx, TokenExchangeRequest{
		GrantType:    GrantTypeRefreshToken,
		ClientID:     "web-conf",
		ClientSecret: "top-secret-confidential-value",
		RefreshToken: tok1Rotated.RefreshToken,
	}); !errors.Is(err, ErrInvalidGrant) {
		t.Fatalf("expected RT2 in same family rejected after consumed-code replay, got %v", err)
	}

	// --- Scenario B: RFC 9700 §4.14.2 Rotated Refresh Token Reuse revokes ENTIRE token family ---
	verifier2 := "verifier_two_abcdefghijklmnopqrstuvwxyz_0123456789_EFGH"
	authResp2, err := srv.Authorize(ctx, AuthorizeCodeRequest{
		ClientID:            "web-conf",
		AccountID:           reg.Account.ID,
		RedirectURI:         "https://web.rawgo.example/cb",
		Scopes:              []string{"repo:read"},
		CodeChallenge:       ComputePKCES256Challenge(verifier2),
		CodeChallengeMethod: "S256",
	})
	if err != nil {
		t.Fatalf("Authorize 2 failed: %v", err)
	}
	tok2, err := srv.ExchangeToken(ctx, TokenExchangeRequest{
		GrantType:    GrantTypeAuthorizationCode,
		ClientID:     "web-conf",
		ClientSecret: "top-secret-confidential-value",
		Code:         authResp2.Code,
		RedirectURI:  "https://web.rawgo.example/cb",
		CodeVerifier: verifier2,
	})
	if err != nil {
		t.Fatalf("ExchangeToken 2 failed: %v", err)
	}

	// Upscoping on refresh must fail with ErrInvalidScope
	if _, err := srv.ExchangeToken(ctx, TokenExchangeRequest{
		GrantType:    GrantTypeRefreshToken,
		ClientID:     "web-conf",
		ClientSecret: "top-secret-confidential-value",
		RefreshToken: tok2.RefreshToken,
		Scopes:       []string{"repo:write"},
	}); !errors.Is(err, ErrInvalidScope) {
		t.Fatalf("expected ErrInvalidScope on refresh upscope, got %v", err)
	}

	// Legitimate rotation: RT_A -> RT_B + AT_B
	tok2B, err := srv.ExchangeToken(ctx, TokenExchangeRequest{
		GrantType:    GrantTypeRefreshToken,
		ClientID:     "web-conf",
		ClientSecret: "top-secret-confidential-value",
		RefreshToken: tok2.RefreshToken,
	})
	if err != nil {
		t.Fatalf("legitimate refresh failed: %v", err)
	}

	// Replay rotated RT_A -> MUST fail with ErrRefreshTokenReplay AND revoke AT_B and RT_B!
	_, rtReplayErr := srv.ExchangeToken(ctx, TokenExchangeRequest{
		GrantType:    GrantTypeRefreshToken,
		ClientID:     "web-conf",
		ClientSecret: "top-secret-confidential-value",
		RefreshToken: tok2.RefreshToken,
	})
	if !errors.Is(rtReplayErr, ErrRefreshTokenReplay) {
		t.Fatalf("expected ErrRefreshTokenReplay, got %v", rtReplayErr)
	}
	if _, err := srv.VerifyAccessToken(ctx, tok2B.AccessToken, "https://auth.rawgo.example", "https://api.rawgo.example", nil); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("expected AT_B revoked after refresh token reuse detection, got %v", err)
	}

	// --- Scenario C: HTTP Endpoints (/oauth/token, /oauth/introspect, /oauth/revoke), iss/aud/scope & SecurityEpoch ---
	httpMux := srv.Handler()

	// client_credentials via HTTP Basic Auth
	form := url.Values{}
	form.Set("grant_type", GrantTypeClientCredentials)
	form.Set("scope", "metrics:write")
	reqCC := httptest.NewRequest(http.MethodPost, "/oauth/token", strings.NewReader(form.Encode()))
	reqCC.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	reqCC.SetBasicAuth("m2m-service", "m2m-secret-key-999")
	recCC := httptest.NewRecorder()
	httpMux.ServeHTTP(recCC, reqCC)
	if recCC.Code != http.StatusOK {
		t.Fatalf("POST /oauth/token client_credentials failed (%d): %s", recCC.Code, recCC.Body.String())
	}
	var m2mTok TokenResponse
	if err := json.Unmarshal(recCC.Body.Bytes(), &m2mTok); err != nil {
		t.Fatalf("decode TokenResponse: %v", err)
	}
	if m2mTok.RefreshToken != "" {
		t.Fatalf("client_credentials MUST NOT issue refresh_token")
	}

	// Strict issuer / audience / scope checks on VerifyAccessToken
	if _, err := srv.VerifyAccessToken(ctx, m2mTok.AccessToken, "https://wrong-issuer.example", "https://telemetry.rawgo.example", nil); !errors.Is(err, ErrInvalidIssuer) {
		t.Fatalf("expected ErrInvalidIssuer, got %v", err)
	}
	if _, err := srv.VerifyAccessToken(ctx, m2mTok.AccessToken, "https://auth.rawgo.example", "https://wrong-aud.example", nil); !errors.Is(err, ErrInvalidAudience) {
		t.Fatalf("expected ErrInvalidAudience, got %v", err)
	}
	if _, err := srv.VerifyAccessToken(ctx, m2mTok.AccessToken, "https://auth.rawgo.example", "https://telemetry.rawgo.example", []string{"admin:all"}); !errors.Is(err, ErrInsufficientScope) {
		t.Fatalf("expected ErrInsufficientScope, got %v", err)
	}

	// HTTP /oauth/introspect -> Active=true, then HTTP /oauth/revoke -> Active=false
	introForm := url.Values{"token": {m2mTok.AccessToken}}
	reqIntro := httptest.NewRequest(http.MethodPost, "/oauth/introspect", strings.NewReader(introForm.Encode()))
	reqIntro.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	reqIntro.SetBasicAuth("m2m-service", "m2m-secret-key-999")
	recIntro := httptest.NewRecorder()
	httpMux.ServeHTTP(recIntro, reqIntro)
	var introBefore IntrospectionResponse
	_ = json.Unmarshal(recIntro.Body.Bytes(), &introBefore)
	if !introBefore.Active || introBefore.Scope != "metrics:write" {
		t.Fatalf("expected Active=true before revoke, got %+v", introBefore)
	}

	revForm := url.Values{"token": {m2mTok.AccessToken}}
	reqRev := httptest.NewRequest(http.MethodPost, "/oauth/revoke", strings.NewReader(revForm.Encode()))
	reqRev.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	reqRev.SetBasicAuth("m2m-service", "m2m-secret-key-999")
	recRev := httptest.NewRecorder()
	httpMux.ServeHTTP(recRev, reqRev)
	if recRev.Code != http.StatusOK {
		t.Fatalf("POST /oauth/revoke failed: %d", recRev.Code)
	}
	if introAfter, _ := srv.IntrospectToken(ctx, m2mTok.AccessToken); introAfter.Active {
		t.Fatalf("expected Active=false after RFC 7009 revocation")
	}

	// SecurityEpoch boundary check: issue user token, change user password (increments SecurityEpoch), verify token rejected!
	verifier3 := "verifier_three_abcdefghijklmnopqrstuvwxyz_0123456789_IJKL"
	authResp3, _ := srv.Authorize(ctx, AuthorizeCodeRequest{
		ClientID:            "web-conf",
		AccountID:           reg.Account.ID,
		RedirectURI:         "https://web.rawgo.example/cb",
		Scopes:              []string{"repo:read"},
		CodeChallenge:       ComputePKCES256Challenge(verifier3),
		CodeChallengeMethod: "S256",
	})
	tok3, err := srv.ExchangeToken(ctx, TokenExchangeRequest{
		GrantType:    GrantTypeAuthorizationCode,
		ClientID:     "web-conf",
		ClientSecret: "top-secret-confidential-value",
		Code:         authResp3.Code,
		RedirectURI:  "https://web.rawgo.example/cb",
		CodeVerifier: verifier3,
	})
	if err != nil {
		t.Fatalf("ExchangeToken 3: %v", err)
	}
	loginRes, err := authn.AuthenticatePassword(ctx, LoginInput{
		Identifier: "dev@example.com",
		Password:   "Strong-Passphrase-2026!",
		ClientIP:   "127.0.0.1",
	})
	if err != nil {
		t.Fatalf("AuthenticatePassword: %v", err)
	}
	if _, err := authn.ChangePassword(ctx, loginRes.Principal, "Strong-Passphrase-2026!", "Newer-Strong-Passphrase-2027!"); err != nil {
		t.Fatalf("ChangePassword: %v", err)
	}
	if _, err := srv.VerifyAccessToken(ctx, tok3.AccessToken, "https://auth.rawgo.example", "https://api.rawgo.example", nil); !errors.Is(err, ErrTokenRevoked) || !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("expected ErrTokenRevoked / ErrInvalidToken after SecurityEpoch increment, got %v", err)
	}
}

func TestRegenerateRecoveryCodesInvalidatesOldCodes(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 11, 13, 19, 0, 0, 0, time.UTC)
	cfg := DefaultConfig()
	cfg.Clock = func() time.Time { return now }
	authn, err := NewAuthenticator(cfg)
	if err != nil {
		t.Fatalf("NewAuthenticator: %v", err)
	}

	reg, err := authn.Register(ctx, RegisterInput{
		Email:      "mfa@example.com",
		Username:   "mfauser",
		Password:   "Ultra-Safe-MFA-Pass-88!",
		AutoVerify: true,
	})
	if err != nil {
		t.Fatalf("Register: %v", err)
	}

	// Regenerate before MFA enabled -> ErrMFANotEnabled
	if _, err := authn.RegenerateRecoveryCodes(ctx, reg.Account.ID); !errors.Is(err, ErrMFANotEnabled) {
		t.Fatalf("expected ErrMFANotEnabled prior to enrollment, got %v", err)
	}

	ticket, err := authn.BeginMFAEnrollment(ctx, reg.Account.ID)
	if err != nil {
		t.Fatalf("BeginMFAEnrollment: %v", err)
	}
	totpCode, _, err := GenerateTOTPCode(ticket.Secret, now, ticket.Period, ticket.Digits)
	if err != nil {
		t.Fatalf("GenerateTOTPCode: %v", err)
	}
	oldCodes, err := authn.ConfirmMFAEnrollment(ctx, reg.Account.ID, totpCode)
	if err != nil || len(oldCodes) == 0 {
		t.Fatalf("ConfirmMFAEnrollment failed: %v", err)
	}

	newCodes, err := authn.RegenerateRecoveryCodes(ctx, reg.Account.ID)
	if err != nil || len(newCodes) != len(oldCodes) {
		t.Fatalf("RegenerateRecoveryCodes failed: len=%d err=%v", len(newCodes), err)
	}

	// Old recovery code MUST fail
	step1, err := authn.AuthenticatePassword(ctx, LoginInput{
		Identifier: "mfa@example.com",
		Password:   "Ultra-Safe-MFA-Pass-88!",
		ClientIP:   "127.0.0.1",
	})
	if err != nil || step1.Stage != StageMFARequired {
		t.Fatalf("expected StageMFARequired, got %+v err=%v", step1, err)
	}
	if _, err := authn.VerifyMFALogin(ctx, step1.MFAPendingTicket, oldCodes[0], "127.0.0.1", "TestUA", false); !errors.Is(err, ErrInvalidMFACode) {
		t.Fatalf("expected old recovery code invalidated after RegenerateRecoveryCodes, got %v", err)
	}

	// New recovery code MUST succeed once, then fail on reuse
	step2, _ := authn.AuthenticatePassword(ctx, LoginInput{
		Identifier: "mfa@example.com",
		Password:   "Ultra-Safe-MFA-Pass-88!",
		ClientIP:   "127.0.0.1",
	})
	done, err := authn.VerifyMFALogin(ctx, step2.MFAPendingTicket, newCodes[0], "127.0.0.1", "TestUA", false)
	if err != nil || done.Stage != StageAuthenticated || !done.Principal.IsMFAVerified() {
		t.Fatalf("expected new recovery code to complete MFA login, got %+v err=%v", done, err)
	}

	step3, _ := authn.AuthenticatePassword(ctx, LoginInput{
		Identifier: "mfa@example.com",
		Password:   "Ultra-Safe-MFA-Pass-88!",
		ClientIP:   "127.0.0.1",
	})
	if _, err := authn.VerifyMFALogin(ctx, step3.MFAPendingTicket, newCodes[0], "127.0.0.1", "TestUA", false); !errors.Is(err, ErrInvalidMFACode) {
		t.Fatalf("expected consumed new recovery code rejected on second use, got %v", err)
	}
}

func TestSanctumGuardMiddlewareStatefulCSRFOriginAndStatelessEmptyScopeConfinement(t *testing.T) {
	ctx := context.Background()
	authn, err := NewAuthenticator(DefaultConfig())
	if err != nil {
		t.Fatalf("NewAuthenticator: %v", err)
	}
	reg, err := authn.Register(ctx, RegisterInput{
		Email:       "spa@example.com",
		Username:    "spauser",
		Password:    "Sanctum-Test-Pass-2026!",
		Roles:       []string{"superadmin"},
		Permissions: []string{"billing:write", "posts:write"},
		AutoVerify:  true,
	})
	if err != nil {
		t.Fatalf("Register: %v", err)
	}

	oauthSrv, err := NewOAuth2Server(OAuth2ServerConfig{
		Issuer:          "https://auth.spa.example",
		DefaultAudience: "https://api.spa.example",
		Store:           authn.Store(),
		Hasher:          authn.Hasher(),
		Clients: []OAuthClientConfig{
			{
				ClientID:          "mobile-cli",
				Public:            true,
				RedirectURIs:      []string{"http://127.0.0.1:8910/cb"},
				AllowedGrantTypes: []string{GrantTypeAuthorizationCode},
				AllowedScopes:     []string{"posts:write"},
				Audiences:         []string{"https://api.spa.example"},
			},
		},
	})
	if err != nil {
		t.Fatalf("NewOAuth2Server: %v", err)
	}

	cookieBridge := NewSignedCookieSessionBridge([]byte("0123456789abcdef0123456789abcdef"), time.Hour, false)

	gate := NewGate()
	gate.GrantRolePermissions("superadmin", "*")

	guard := SanctumGuardMiddleware(SanctumGuardOptions{
		Authenticator:    authn,
		OAuth2Server:     oauthSrv,
		SessionBridge:    cookieBridge,
		StatefulOrigins:  []string{"https://spa.example.com"},
		RequiredIssuer:   "https://auth.spa.example",
		RequiredAudience: "https://api.spa.example",
		CSRFVerifier: func(r *http.Request) error {
			if r.Header.Get("X-CSRF-Token") != "valid-csrf-123" {
				return errors.New("csrf token mismatch")
			}
			return nil
		},
	})

	protected := guard(gate.RequirePermissionMiddleware("posts:write", nil)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	})))

	// Establish a stateful browser session cookie
	loginRes, err := authn.AuthenticatePassword(ctx, LoginInput{
		Identifier: "spa@example.com",
		Password:   "Sanctum-Test-Pass-2026!",
		ClientIP:   "127.0.0.1",
	})
	if err != nil {
		t.Fatalf("AuthenticatePassword: %v", err)
	}
	sessRec := httptest.NewRecorder()
	if err := cookieBridge.EstablishSession(sessRec, nil, loginRes.Principal); err != nil {
		t.Fatalf("EstablishSession: %v", err)
	}
	sessCookie := sessRec.Result().Cookies()[0]

	// 1. Stateful cookie POST with cross-origin Origin -> 403 Forbidden
	rCross := httptest.NewRequest(http.MethodPost, "https://api.spa.example/posts", nil)
	rCross.AddCookie(sessCookie)
	rCross.Header.Set("Origin", "https://evil.attacker.example")
	rCross.Header.Set("X-CSRF-Token", "valid-csrf-123")
	wCross := httptest.NewRecorder()
	protected.ServeHTTP(wCross, rCross)
	if wCross.Code != http.StatusForbidden {
		t.Fatalf("expected 403 on cross-origin stateful cookie POST, got %d", wCross.Code)
	}

	// 2. Stateful cookie POST with first-party Origin but missing CSRF -> 403 Forbidden
	rNoCSRF := httptest.NewRequest(http.MethodPost, "https://api.spa.example/posts", nil)
	rNoCSRF.AddCookie(sessCookie)
	rNoCSRF.Header.Set("Origin", "https://spa.example.com")
	wNoCSRF := httptest.NewRecorder()
	protected.ServeHTTP(wNoCSRF, rNoCSRF)
	if wNoCSRF.Code != http.StatusForbidden {
		t.Fatalf("expected 403 on missing CSRF token for stateful cookie POST, got %d", wNoCSRF.Code)
	}

	// 3. Stateful cookie POST with first-party Origin AND valid CSRF -> 200 OK
	rValidStateful := httptest.NewRequest(http.MethodPost, "https://api.spa.example/posts", nil)
	rValidStateful.AddCookie(sessCookie)
	rValidStateful.Header.Set("Origin", "https://spa.example.com")
	rValidStateful.Header.Set("X-CSRF-Token", "valid-csrf-123")
	wValidStateful := httptest.NewRecorder()
	protected.ServeHTTP(wValidStateful, rValidStateful)
	if wValidStateful.Code != http.StatusOK {
		t.Fatalf("expected 200 OK for valid first-party stateful POST, got %d (%s)", wValidStateful.Code, wValidStateful.Body.String())
	}

	// 4. Stateless Bearer token with EMPTY scopes -> 0 permissions (MUST fail 403 even though Account has superadmin role!)
	verEmpty := "verifier_empty_scope_abcdefghijklmnopqrstuvwxyz_0123456"
	acEmpty, err := oauthSrv.Authorize(ctx, AuthorizeCodeRequest{
		ClientID:            "mobile-cli",
		AccountID:           reg.Account.ID,
		RedirectURI:         "http://127.0.0.1:8910/cb",
		Scopes:              nil, // EMPTY SCOPES!
		CodeChallenge:       ComputePKCES256Challenge(verEmpty),
		CodeChallengeMethod: "S256",
	})
	if err != nil {
		t.Fatalf("Authorize empty scopes: %v", err)
	}
	tokEmpty, err := oauthSrv.ExchangeToken(ctx, TokenExchangeRequest{
		GrantType:    GrantTypeAuthorizationCode,
		ClientID:     "mobile-cli",
		Code:         acEmpty.Code,
		RedirectURI:  "http://127.0.0.1:8910/cb",
		CodeVerifier: verEmpty,
	})
	if err != nil {
		t.Fatalf("ExchangeToken empty scopes: %v", err)
	}

	rBearerEmpty := httptest.NewRequest(http.MethodPost, "https://api.spa.example/posts", nil)
	rBearerEmpty.Header.Set("Authorization", "Bearer "+tokEmpty.AccessToken)
	// Notice: no Origin and no X-CSRF-Token needed for stateless Bearer, yet empty scopes MUST grant 0 permissions!
	wBearerEmpty := httptest.NewRecorder()
	protected.ServeHTTP(wBearerEmpty, rBearerEmpty)
	if wBearerEmpty.Code != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden for Bearer token with empty scopes, got %d (%s)", wBearerEmpty.Code, wBearerEmpty.Body.String())
	}

	// 5. Stateless Bearer token with explicit "posts:write" scope -> 200 OK WITHOUT Origin or CSRF headers,
	//    while still denied "billing:write" (strict scope confinement)!
	verScoped := "verifier_scoped_token_abcdefghijklmnopqrstuvwxyz_012345"
	acScoped, err := oauthSrv.Authorize(ctx, AuthorizeCodeRequest{
		ClientID:            "mobile-cli",
		AccountID:           reg.Account.ID,
		RedirectURI:         "http://127.0.0.1:8910/cb",
		Scopes:              []string{"posts:write"},
		CodeChallenge:       ComputePKCES256Challenge(verScoped),
		CodeChallengeMethod: "S256",
	})
	if err != nil {
		t.Fatalf("Authorize scoped: %v", err)
	}
	tokScoped, err := oauthSrv.ExchangeToken(ctx, TokenExchangeRequest{
		GrantType:    GrantTypeAuthorizationCode,
		ClientID:     "mobile-cli",
		Code:         acScoped.Code,
		RedirectURI:  "http://127.0.0.1:8910/cb",
		CodeVerifier: verScoped,
	})
	if err != nil {
		t.Fatalf("ExchangeToken scoped: %v", err)
	}

	rBearerScoped := httptest.NewRequest(http.MethodPost, "https://api.spa.example/posts", nil)
	rBearerScoped.Header.Set("Authorization", "Bearer "+tokScoped.AccessToken)
	wBearerScoped := httptest.NewRecorder()
	protected.ServeHTTP(wBearerScoped, rBearerScoped)
	if wBearerScoped.Code != http.StatusOK {
		t.Fatalf("expected 200 OK for stateless Bearer token with posts:write scope, got %d (%s)", wBearerScoped.Code, wBearerScoped.Body.String())
	}

	billingProtected := guard(gate.RequirePermissionMiddleware("billing:write", nil)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})))
	rBearerBilling := httptest.NewRequest(http.MethodPost, "https://api.spa.example/billing", nil)
	rBearerBilling.Header.Set("Authorization", "Bearer "+tokScoped.AccessToken)
	wBearerBilling := httptest.NewRecorder()
	billingProtected.ServeHTTP(wBearerBilling, rBearerBilling)
	if wBearerBilling.Code != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden when Bearer token lacks billing:write scope, got %d", wBearerBilling.Code)
	}
}
