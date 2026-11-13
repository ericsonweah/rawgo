package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"time"

	"github.com/ericsonweah/rawgo/primitives/jwt"
)

// ShowcaseReport summarizes the standalone jwt-showcase execution.
type ShowcaseReport struct {
	Algorithm          string   `json:"algorithm"`
	PrimaryKID         string   `json:"primary_kid"`
	RotatedKID         string   `json:"rotated_kid"`
	KeyThumbprint      string   `json:"key_thumbprint"`
	Subject            string   `json:"subject"`
	VerifiedScopes     []string `json:"verified_scopes"`
	JWKSKeyCount       int      `json:"jwks_key_count"`
	RemoteCacheHits    uint64   `json:"remote_cache_hits"`
	ReplayBlocked      bool     `json:"replay_blocked"`
	NoneAttackRejected bool     `json:"none_attack_rejected"`
}

func runShowcase() (*ShowcaseReport, error) {
	now := time.Date(2026, 11, 3, 17, 0, 0, 0, time.UTC)

	// 1. Generate an Ed25519 signing key and initialize a KeyRing.
	k1, err := jwt.GenerateKey("ed25519-2026-10", jwt.Ed25519)
	if err != nil {
		return nil, err
	}
	thumbprint, err := k1.Thumbprint()
	if err != nil {
		return nil, err
	}
	ring, err := jwt.NewKeyRing(k1)
	if err != nil {
		return nil, err
	}

	// 2. Rotate to a new primary key while preserving k1 for zero-downtime verification.
	k2, err := jwt.GenerateKey("ed25519-2026-11", jwt.Ed25519)
	if err != nil {
		return nil, err
	}
	if err := ring.RotatePrimary(k2); err != nil {
		return nil, err
	}

	// 3. Publish public keys via an RFC 7517 JWKS endpoint and connect a
	// hardened RemoteJWKSSource to verify tokens.
	jwksServer := httptest.NewServer(ring.JWKSHandler())
	defer jwksServer.Close()

	remoteSource, err := jwt.NewRemoteJWKSSource(jwt.RemoteJWKSConfig{
		URL:               jwksServer.URL,
		AllowInsecureHTTP: true, // Local loopback test server
		Now:               func() time.Time { return now },
	})
	if err != nil {
		return nil, err
	}
	defer func() { _ = remoteSource.Close() }()

	// 4. Configure a Manager with refresh-token reuse detection and JTI revocation.
	reuseDetector := jwt.NewRefreshReuseDetector()
	revocations := jwt.NewMemoryRevocationList()
	mgr, err := jwt.NewManager(jwt.ManagerConfig{
		KeyRing:              ring,
		VerificationSource:   remoteSource,
		Issuer:               "https://auth.rawgo.local",
		Audience:             "https://api.rawgo.local",
		AccessTTL:            15 * time.Minute,
		RefreshTTL:           24 * time.Hour,
		RevocationList:       revocations,
		RefreshReuseDetector: reuseDetector,
		Now:                  func() time.Time { return now },
	})
	if err != nil {
		return nil, err
	}

	// 5. Issue a coordinated Access + Refresh TokenPair and verify via HTTP BearerMiddleware.
	pair1, err := mgr.IssueTokenPair("user-standalone-1", []string{"developer"}, []string{"tokens:read", "tokens:write"})
	if err != nil {
		return nil, err
	}

	var verifiedScopes []string
	protected := mgr.BearerMiddleware(nil)(
		jwt.RequireScopes("tokens:write")(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			vt, _ := jwt.ClaimsFromContext(r.Context())
			verifiedScopes = vt.Claims.Scopes
			w.WriteHeader(http.StatusOK)
		})),
	)

	for i := 0; i < 2; i++ {
		req := httptest.NewRequest(http.MethodGet, "/v1/resource", nil)
		req.Header.Set("Authorization", "Bearer "+pair1.AccessToken)
		rec := httptest.NewRecorder()
		protected.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			return nil, fmt.Errorf("unexpected HTTP status %d", rec.Code)
		}
	}

	// 6. Rotate the refresh token and verify that replaying the old refresh token is blocked.
	_, err = mgr.RotateTokenPair(context.Background(), pair1.RefreshToken, []string{"developer"}, []string{"tokens:read", "tokens:write"})
	if err != nil {
		return nil, err
	}
	replayErr := reuseDetector.ConsumeAndRotate(pair1.FamilyID, pair1.RefreshJTI, "forged-jti")

	// 7. Verify that an unsecured "alg":"none" token is unconditionally rejected.
	_, noneErr := mgr.VerifyAccessToken(context.Background(), "eyJhbGciOiJub25lIiwidHlwIjoiSldUIn0.eyJzdWIiOiJhZG1pbiJ9.sig")

	return &ShowcaseReport{
		Algorithm:          string(k2.Alg),
		PrimaryKID:         k1.KID,
		RotatedKID:         k2.KID,
		KeyThumbprint:      thumbprint,
		Subject:            "user-standalone-1",
		VerifiedScopes:     verifiedScopes,
		JWKSKeyCount:       len(ring.ExportJWKS().Keys),
		RemoteCacheHits:    remoteSource.Stats().CacheHits,
		ReplayBlocked:      replayErr != nil,
		NoneAttackRejected: noneErr != nil,
	}, nil
}

func main() {
	report, err := runShowcase()
	if err != nil {
		fmt.Fprintf(os.Stderr, "jwt-showcase error: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(report)
}
