package jwt

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestRemoteJWKSSource_CacheRateLimitAndHardening(t *testing.T) {
	now := time.Date(2026, 11, 3, 17, 0, 0, 0, time.UTC)
	var clockMu sync.Mutex
	currentClock := now
	advanceClock := func(d time.Duration) {
		clockMu.Lock()
		currentClock = currentClock.Add(d)
		clockMu.Unlock()
	}
	getClock := func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return currentClock
	}

	k1, err := GenerateKey("remote-k1", Ed25519)
	if err != nil {
		t.Fatalf("GenerateKey(k1): %v", err)
	}
	k2, err := GenerateKey("remote-k2", Ed25519)
	if err != nil {
		t.Fatalf("GenerateKey(k2): %v", err)
	}
	issuerRing, err := NewKeyRing(k1)
	if err != nil {
		t.Fatalf("NewKeyRing: %v", err)
	}

	srv := httptest.NewServer(issuerRing.JWKSHandler())
	defer srv.Close()

	// 1. Default config must reject insecure http:// URLs.
	if _, err := NewRemoteJWKSSource(RemoteJWKSConfig{URL: srv.URL}); !errors.Is(err, ErrRemoteJWKSConfig) {
		t.Fatalf("expected ErrRemoteJWKSConfig for http:// without AllowInsecureHTTP, got %v", err)
	}

	// 2. Construct hardened RemoteJWKSSource with AllowInsecureHTTP for local test server.
	remote, err := NewRemoteJWKSSource(RemoteJWKSConfig{
		URL:                srv.URL,
		AllowInsecureHTTP:  true,
		CacheTTL:           15 * time.Minute,
		MinRefreshInterval: 30 * time.Second,
		Now:                getClock,
	})
	if err != nil {
		t.Fatalf("NewRemoteJWKSSource: %v", err)
	}
	defer func() { _ = remote.Close() }()

	tok1, err := Sign(RegisteredClaims{
		Issuer:    "https://issuer.example",
		Subject:   "user-1",
		ExpiresAt: NewNumericDate(now.Add(1 * time.Hour)),
		IssuedAt:  NewNumericDate(now),
	}, k1)
	if err != nil {
		t.Fatalf("Sign(tok1): %v", err)
	}

	policy := NewAccessTokenPolicy("https://issuer.example", "", Ed25519)
	policy.Now = getClock

	// First verification triggers initial HTTP fetch (Fetches == 1).
	if _, err := VerifyContext[RegisteredClaims](context.Background(), tok1, remote, policy); err != nil {
		t.Fatalf("first VerifyContext via RemoteJWKSSource failed: %v", err)
	}
	stats := remote.Stats()
	if stats.Fetches != 1 || stats.KeyCount != 1 {
		t.Fatalf("expected Fetches=1, KeyCount=1, got %+v", stats)
	}

	// Second verification hits in-memory cache (Fetches == 1, CacheHits >= 1).
	if _, err := VerifyContext[RegisteredClaims](context.Background(), tok1, remote, policy); err != nil {
		t.Fatalf("cached VerifyContext failed: %v", err)
	}
	stats = remote.Stats()
	if stats.Fetches != 1 || stats.CacheHits < 1 {
		t.Fatalf("expected cache hit without additional fetch, got %+v", stats)
	}

	// 3. Rotate issuerRing to k2 and sign tok2. Immediately verifying tok2 (within
	// 30s MinRefreshInterval cooldown) MUST be rate-limited against unknown-kid floods!
	if err := issuerRing.RotatePrimary(k2); err != nil {
		t.Fatalf("RotatePrimary(k2): %v", err)
	}
	tok2, err := Sign(RegisteredClaims{
		Issuer:    "https://issuer.example",
		Subject:   "user-2",
		ExpiresAt: NewNumericDate(now.Add(1 * time.Hour)),
		IssuedAt:  NewNumericDate(now),
	}, k2)
	if err != nil {
		t.Fatalf("Sign(tok2): %v", err)
	}

	advanceClock(5 * time.Second) // Only 5s elapsed (< 30s cooldown)
	_, err = VerifyContext[RegisteredClaims](context.Background(), tok2, remote, policy)
	if !errors.Is(err, ErrRemoteJWKSRateLimited) {
		t.Fatalf("expected ErrRemoteJWKSRateLimited on unknown kid during cooldown, got %v", err)
	}
	if remote.Stats().Fetches != 1 || remote.Stats().RateLimitedMisses != 1 {
		t.Fatalf("expected Fetches=1, RateLimitedMisses=1, got %+v", remote.Stats())
	}

	// 4. Advance clock past the 30s cooldown: verifying tok2 now triggers a
	// refresh and succeeds!
	advanceClock(30 * time.Second)
	if _, err := VerifyContext[RegisteredClaims](context.Background(), tok2, remote, policy); err != nil {
		t.Fatalf("VerifyContext(tok2) after cooldown failed: %v", err)
	}
	if remote.Stats().Fetches != 2 || remote.Stats().KeyCount != 2 {
		t.Fatalf("expected Fetches=2, KeyCount=2 after rotation refresh, got %+v", remote.Stats())
	}
}

func TestRemoteJWKSSource_RedirectAndSizeDefense(t *testing.T) {
	// 1. Redirect defense: a 302 redirect response is not followed by default.
	redirectSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://127.0.0.1:1/jwks.json", http.StatusFound)
	}))
	defer redirectSrv.Close()

	remoteRedirect, err := NewRemoteJWKSSource(RemoteJWKSConfig{
		URL:               redirectSrv.URL,
		AllowInsecureHTTP: true,
	})
	if err != nil {
		t.Fatalf("NewRemoteJWKSSource: %v", err)
	}
	if err := remoteRedirect.Refresh(context.Background()); !errors.Is(err, ErrRemoteJWKSFetchFailed) {
		t.Fatalf("expected ErrRemoteJWKSFetchFailed on 302 redirect, got %v", err)
	}

	// 2. Oversized response defense.
	oversizedSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"keys":[` + strings.Repeat(" ", 4096) + `]}`))
	}))
	defer oversizedSrv.Close()

	remoteOversized, err := NewRemoteJWKSSource(RemoteJWKSConfig{
		URL:               oversizedSrv.URL,
		AllowInsecureHTTP: true,
		MaxResponseBytes:  1024,
	})
	if err != nil {
		t.Fatalf("NewRemoteJWKSSource: %v", err)
	}
	if err := remoteOversized.Refresh(context.Background()); !errors.Is(err, ErrTokenTooLarge) {
		t.Fatalf("expected ErrTokenTooLarge on oversized JWKS body, got %v", err)
	}
}

func TestManager_TokenPairRotationReuseDetectionAndHTTPMiddleware(t *testing.T) {
	now := time.Date(2026, 11, 3, 17, 0, 0, 0, time.UTC)
	k1, err := GenerateKey("mgr-k1", Ed25519)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	ring, err := NewKeyRing(k1)
	if err != nil {
		t.Fatalf("NewKeyRing: %v", err)
	}

	revocations := NewMemoryRevocationList()
	reuseDetector := NewRefreshReuseDetector()

	mgr, err := NewManager(ManagerConfig{
		KeyRing:              ring,
		Issuer:               "https://auth.rawgo.local",
		Audience:             "https://api.rawgo.local",
		AccessTTL:            15 * time.Minute,
		RefreshTTL:           24 * time.Hour,
		ClockSkew:            10 * time.Second,
		RevocationList:       revocations,
		RefreshReuseDetector: reuseDetector,
		Now:                  func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}

	// 1. Issue initial token pair.
	pair1, err := mgr.IssueTokenPair("user-777", []string{"editor"}, []string{"posts:read", "posts:write"})
	if err != nil {
		t.Fatalf("IssueTokenPair: %v", err)
	}

	// 2. Refresh token MUST NOT be accepted by VerifyAccessToken (purpose isolation).
	if _, err := mgr.VerifyAccessToken(context.Background(), pair1.RefreshToken); !errors.Is(err, ErrInvalidTokenType) {
		t.Fatalf("expected ErrInvalidTokenType when passing refresh token to VerifyAccessToken, got %v", err)
	}
	// Access token MUST NOT be accepted by VerifyRefreshToken.
	if _, err := mgr.VerifyRefreshToken(context.Background(), pair1.AccessToken); !errors.Is(err, ErrInvalidTokenType) {
		t.Fatalf("expected ErrInvalidTokenType when passing access token to VerifyRefreshToken, got %v", err)
	}

	// 3. Test HTTP BearerMiddleware and RequireScopes.
	protectedHandler := mgr.BearerMiddleware(nil)(
		RequireScopes("posts:write")(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			vt, ok := ClaimsFromContext(r.Context())
			if !ok {
				http.Error(w, "missing claims", http.StatusInternalServerError)
				return
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("hello " + vt.Registered.Subject))
		})),
	)

	req := httptest.NewRequest(http.MethodGet, "/posts", nil)
	req.Header.Set("Authorization", "Bearer "+pair1.AccessToken)
	rec := httptest.NewRecorder()
	protectedHandler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || rec.Body.String() != "hello user-777" {
		t.Fatalf("BearerMiddleware failed: status=%d body=%q", rec.Code, rec.Body.String())
	}

	// Missing scope -> 403 Forbidden.
	adminScopeHandler := mgr.BearerMiddleware(nil)(
		RequireScopes("admin:delete")(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
		})),
	)
	recForbidden := httptest.NewRecorder()
	adminScopeHandler.ServeHTTP(recForbidden, req)
	if recForbidden.Code != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden for insufficient scope, got %d", recForbidden.Code)
	}

	// 4. Rotate refresh token legitimately -> pair2.
	pair2, err := mgr.RotateTokenPair(context.Background(), pair1.RefreshToken, []string{"editor"}, []string{"posts:read", "posts:write"})
	if err != nil {
		t.Fatalf("RotateTokenPair: %v", err)
	}
	if pair2.FamilyID != pair1.FamilyID {
		t.Fatalf("expected FamilyID %q to be preserved across rotation, got %q", pair1.FamilyID, pair2.FamilyID)
	}

	// 5. Replay the already-consumed pair1.RefreshToken!
	// Note: because revocations also revoked pair1.RefreshJTI, let's test reuseDetector directly
	// or test that replaying a consumed token revokes the entire family.
	if err := reuseDetector.ConsumeAndRotate(pair1.FamilyID, pair1.RefreshJTI, "attacker-jti"); !errors.Is(err, ErrRefreshTokenReused) {
		t.Fatalf("expected ErrRefreshTokenReused on refresh token replay, got %v", err)
	}
	// Now even pair2.AccessToken (from the compromised token family!) is rejected!
	if _, err := mgr.VerifyAccessToken(context.Background(), pair2.AccessToken); !errors.Is(err, ErrTokenRevoked) {
		t.Fatalf("expected ErrTokenRevoked for access token in compromised family, got %v", err)
	}
}
