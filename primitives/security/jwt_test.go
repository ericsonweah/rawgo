package security_test

import (
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/security"
)

func TestRawGoJWTPillar1AllAlgorithmsKeyConfusionAndSealedJWTAEAD(t *testing.T) {
	secret := []byte("super-secret-hmac-key-at-least-32-bytes!!")
	hs256Key, err := security.NewHMACKey("k-hs256", security.AlgHS256, secret)
	if err != nil {
		t.Fatalf("NewHMACKey HS256: %v", err)
	}
	hs384Key, err := security.NewHMACKey("k-hs384", security.AlgHS384, secret)
	if err != nil {
		t.Fatalf("NewHMACKey HS384: %v", err)
	}
	hs512Key, err := security.NewHMACKey("k-hs512", security.AlgHS512, secret)
	if err != nil {
		t.Fatalf("NewHMACKey HS512: %v", err)
	}

	edPub, edPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("ed25519.GenerateKey: %v", err)
	}
	edKey, err := security.NewEdDSAKey("k-eddsa", edPriv, edPub)
	if err != nil {
		t.Fatalf("NewEdDSAKey: %v", err)
	}

	p256Priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("ecdsa P256: %v", err)
	}
	es256Key, err := security.NewECDSAKey("k-es256", security.AlgES256, p256Priv, &p256Priv.PublicKey)
	if err != nil {
		t.Fatalf("NewECDSAKey ES256: %v", err)
	}

	p384Priv, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	if err != nil {
		t.Fatalf("ecdsa P384: %v", err)
	}
	es384Key, err := security.NewECDSAKey("k-es384", security.AlgES384, p384Priv, &p384Priv.PublicKey)
	if err != nil {
		t.Fatalf("NewECDSAKey ES384: %v", err)
	}

	rsaPriv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("rsa.GenerateKey: %v", err)
	}
	rs256Key, err := security.NewRSAKey("k-rs256", security.AlgRS256, rsaPriv, &rsaPriv.PublicKey)
	if err != nil {
		t.Fatalf("NewRSAKey RS256: %v", err)
	}
	ps256Key, err := security.NewRSAKey("k-ps256", security.AlgPS256, rsaPriv, &rsaPriv.PublicKey)
	if err != nil {
		t.Fatalf("NewRSAKey PS256: %v", err)
	}

	allKeys := []security.JWTKey{hs256Key, hs384Key, hs512Key, edKey, es256Key, es384Key, rs256Key, ps256Key}
	ring := security.NewKeyRing(hs256Key, hs384Key, hs512Key, edKey, es256Key, es384Key, rs256Key, ps256Key)

	now := time.Now().UTC()
	for _, k := range allKeys {
		claims := security.RegisteredClaims{
			Issuer:    "rawgo.test",
			Subject:   "user-" + string(k.Alg),
			ExpiresAt: now.Add(5 * time.Minute).Unix(),
			IssuedAt:  now.Unix(),
		}
		tok, err := security.SignJWT(claims, k)
		if err != nil {
			t.Fatalf("SignJWT(%s) failed: %v", k.Alg, err)
		}
		verified, hdr, err := security.VerifyJWT[security.RegisteredClaims](tok, ring, security.VerifyOptions{
			Issuer: "rawgo.test",
		})
		if err != nil {
			t.Fatalf("VerifyJWT(%s) failed: %v", k.Alg, err)
		}
		if verified.Subject != claims.Subject || hdr.Alg != string(k.Alg) || hdr.KID != k.KID {
			t.Fatalf("VerifyJWT(%s) mismatch: got sub=%q hdr=%+v", k.Alg, verified.Subject, hdr)
		}
	}

	// 1. Reject "alg": "none"
	noneHdr := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"none","typ":"JWT"}`))
	nonePayload := base64.RawURLEncoding.EncodeToString([]byte(`{"sub":"admin"}`))
	noneTok := noneHdr + "." + nonePayload + ".sig"
	if _, _, err := security.VerifyJWT[security.RegisteredClaims](noneTok, ring, security.VerifyOptions{}); !errors.Is(err, security.ErrUnsupportedAlgorithm) {
		t.Fatalf("expected ErrUnsupportedAlgorithm for alg=none, got %v", err)
	}

	// 2. Reject algorithm confusion (token claims HS256 with asymmetric KID k-eddsa)
	confusedHdr := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"HS256","typ":"JWT","kid":"k-eddsa"}`))
	confusedTok := confusedHdr + "." + nonePayload + "." + base64.RawURLEncoding.EncodeToString(make([]byte, 32))
	if _, _, err := security.VerifyJWT[security.RegisteredClaims](confusedTok, ring, security.VerifyOptions{}); !errors.Is(err, security.ErrUnsupportedAlgorithm) {
		t.Fatalf("expected ErrUnsupportedAlgorithm for KID/alg mismatch, got %v", err)
	}

	// 3. Enforce AllowedAlgorithms whitelist
	edTok, _ := security.SignJWT(security.RegisteredClaims{Subject: "u1"}, edKey)
	if _, _, err := security.VerifyJWT[security.RegisteredClaims](edTok, ring, security.VerifyOptions{
		AllowedAlgorithms: []security.JWTAlgorithm{security.AlgES256},
	}); !errors.Is(err, security.ErrUnsupportedAlgorithm) {
		t.Fatalf("expected ErrUnsupportedAlgorithm when EdDSA not in AllowedAlgorithms, got %v", err)
	}

	// 4. Encrypted JWT (SealJWT / OpenJWT with AES-256-GCM)
	cipher, err := security.NewAESCipher([]byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatalf("NewAESCipher: %v", err)
	}
	sealedTok, err := security.SealJWT(security.RegisteredClaims{
		Subject:    "confidential-user",
		Attributes: map[string]string{"ssn_last4": "9876"},
		ExpiresAt:  now.Add(time.Minute).Unix(),
	}, edKey, cipher)
	if err != nil {
		t.Fatalf("SealJWT: %v", err)
	}
	// Ensure middle segment is encrypted (does not contain plaintext "confidential-user")
	parts := strings.Split(sealedTok, ".")
	rawMid, _ := base64.RawURLEncoding.DecodeString(parts[1])
	if strings.Contains(string(rawMid), "confidential-user") {
		t.Fatalf("expected encrypted JWT payload, but found plaintext in middle segment")
	}
	openedClaims, hdr, err := security.OpenJWT[security.RegisteredClaims](sealedTok, ring, cipher, security.VerifyOptions{})
	if err != nil {
		t.Fatalf("OpenJWT failed: %v", err)
	}
	if hdr.Typ != "JWT+AEAD" || hdr.Enc != "A256GCM" || openedClaims.Subject != "confidential-user" || openedClaims.Attributes["ssn_last4"] != "9876" {
		t.Fatalf("OpenJWT unexpected result: hdr=%+v claims=%+v", hdr, openedClaims)
	}
}

type customTenantClaims struct {
	security.RegisteredClaims
	TenantID   string `json:"tenant_id"`
	CostCenter int    `json:"cost_center"`
}

func TestRawGoJWTPillar2GenericCustomClaimsLeewayAudienceAndDPoPBinding(t *testing.T) {
	key, _ := security.NewHMACKey("k1", security.AlgHS256, []byte("0123456789abcdef0123456789abcdef"))
	ring := security.NewKeyRing(key)

	fixedNow := time.Unix(1_700_000_000, 0).UTC()
	jktThumbprint := "dpop-sha256-thumbprint-xyz"

	claims := customTenantClaims{
		RegisteredClaims: security.RegisteredClaims{
			Issuer:       "auth.rawgo.local",
			Subject:      "u-42",
			Audience:     security.ClaimStrings{"api.rawgo.local", "billing.rawgo.local"},
			IssuedAt:     fixedNow.Unix(),
			NotBefore:    fixedNow.Add(10 * time.Second).Unix(),
			ExpiresAt:    fixedNow.Add(60 * time.Second).Unix(),
			Scopes:       []string{"incidents:read", "incidents:write"},
			Roles:        []string{"responder"},
			Confirmation: &security.JWTConfirmation{JKT: jktThumbprint},
		},
		TenantID:   "acme-corp",
		CostCenter: 404,
	}

	tok, err := security.SignJWT(claims, key)
	if err != nil {
		t.Fatalf("SignJWT custom claims: %v", err)
	}

	// 1. Without leeway at fixedNow, NotBefore (fixedNow+10s) fails with ErrTokenNotValidYet
	_, _, err = security.VerifyJWT[customTenantClaims](tok, ring, security.VerifyOptions{
		Now: func() time.Time { return fixedNow },
	})
	if !errors.Is(err, security.ErrTokenNotValidYet) {
		t.Fatalf("expected ErrTokenNotValidYet without leeway, got %v", err)
	}

	// 2. With 15s leeway, verification succeeds and preserves strongly-typed custom fields
	got, _, err := security.VerifyJWT[customTenantClaims](tok, ring, security.VerifyOptions{
		Now:            func() time.Time { return fixedNow },
		Leeway:         15 * time.Second,
		Issuer:         "auth.rawgo.local",
		Audience:       "billing.rawgo.local",
		RequiredScopes: []string{"incidents:read"},
		RequiredRoles:  []string{"responder"},
		ExpectedJKT:    jktThumbprint,
	})
	if err != nil {
		t.Fatalf("VerifyJWT with leeway failed: %v", err)
	}
	if got.TenantID != "acme-corp" || got.CostCenter != 404 || got.Subject != "u-42" {
		t.Fatalf("custom claims mismatch: %+v", got)
	}

	// 3. Wrong audience fails with ErrInvalidAudience
	_, _, err = security.VerifyJWT[customTenantClaims](tok, ring, security.VerifyOptions{
		Now:      func() time.Time { return fixedNow.Add(20 * time.Second) },
		Audience: "unknown-service",
	})
	if !errors.Is(err, security.ErrInvalidAudience) {
		t.Fatalf("expected ErrInvalidAudience, got %v", err)
	}

	// 4. Wrong DPoP JKT thumbprint fails
	_, _, err = security.VerifyJWT[customTenantClaims](tok, ring, security.VerifyOptions{
		Now:         func() time.Time { return fixedNow.Add(20 * time.Second) },
		ExpectedJKT: "wrong-thumbprint",
	})
	if !errors.Is(err, security.ErrInvalidToken) {
		t.Fatalf("expected ErrInvalidToken for mismatched JKT, got %v", err)
	}

	// 5. Expired token fails with ErrTokenExpired
	_, _, err = security.VerifyJWT[customTenantClaims](tok, ring, security.VerifyOptions{
		Now: func() time.Time { return fixedNow.Add(120 * time.Second) },
	})
	if !errors.Is(err, security.ErrTokenExpired) {
		t.Fatalf("expected ErrTokenExpired, got %v", err)
	}
}

func TestRawGoJWTPillar3KeyRingRotationJWKSExportImportAndHTTPHandler(t *testing.T) {
	edPub1, edPriv1, _ := ed25519.GenerateKey(rand.Reader)
	key1, _ := security.NewEdDSAKey("ed-2026-01", edPriv1, edPub1)

	ecPriv2, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	key2, _ := security.NewECDSAKey("es256-2026-02", security.AlgES256, ecPriv2, &ecPriv2.PublicKey)

	ring := security.NewKeyRing(key1)
	tok1, err := security.SignJWT(security.RegisteredClaims{Subject: "u-before-rotation"}, ring.Primary())
	if err != nil {
		t.Fatalf("SignJWT key1: %v", err)
	}

	// Rotate primary key to key2 (ES256)
	ring.RotatePrimary(key2)
	tok2, err := security.SignJWT(security.RegisteredClaims{Subject: "u-after-rotation"}, ring.Primary())
	if err != nil {
		t.Fatalf("SignJWT key2: %v", err)
	}

	// Serve JWKS over HTTP and verify ETag + 304 Not Modified
	jwksHandler := ring.JWKSHandler()
	req := httptest.NewRequest(http.MethodGet, "/.well-known/jwks.json", nil)
	rec := httptest.NewRecorder()
	jwksHandler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("JWKS GET status = %d", rec.Code)
	}
	etag := rec.Header().Get("ETag")
	if etag == "" {
		t.Fatal("expected ETag header on JWKS response")
	}

	// Conditional GET with If-None-Match returns 304
	req304 := httptest.NewRequest(http.MethodGet, "/.well-known/jwks.json", nil)
	req304.Header.Set("If-None-Match", etag)
	rec304 := httptest.NewRecorder()
	jwksHandler.ServeHTTP(rec304, req304)
	if rec304.Code != http.StatusNotModified {
		t.Fatalf("expected 304 Not Modified, got %d", rec304.Code)
	}

	// Import JWKS into a brand-new downstream verifier KeyRing (containing only public keys!)
	var parsedJWKS security.JWKS
	if err := json.Unmarshal(rec.Body.Bytes(), &parsedJWKS); err != nil || len(parsedJWKS.Keys) != 2 {
		t.Fatalf("expected 2 public keys in JWKS, got %+v (err=%v)", parsedJWKS, err)
	}
	for _, jwk := range parsedJWKS.Keys {
		tp, err := jwk.Thumbprint()
		if err != nil || len(tp) < 16 {
			t.Fatalf("JWK.Thumbprint(%s) failed: %q, err=%v", jwk.KID, tp, err)
		}
	}

	firstPubKey, err := parsedJWKS.Keys[0].ToJWTKey()
	if err != nil {
		t.Fatalf("ToJWTKey[0]: %v", err)
	}
	remoteVerifierRing := security.NewKeyRing(firstPubKey)
	added, err := remoteVerifierRing.ImportJWKS(rec.Body.Bytes())
	if err != nil || added != 2 {
		t.Fatalf("ImportJWKS added=%d, err=%v", added, err)
	}

	// Both tok1 (signed before rotation with EdDSA) and tok2 (signed after rotation with ES256) verify cleanly!
	c1, _, err := security.VerifyJWT[security.RegisteredClaims](tok1, remoteVerifierRing, security.VerifyOptions{})
	if err != nil || c1.Subject != "u-before-rotation" {
		t.Fatalf("remoteVerifierRing failed to verify tok1: %+v, err=%v", c1, err)
	}
	c2, _, err := security.VerifyJWT[security.RegisteredClaims](tok2, remoteVerifierRing, security.VerifyOptions{})
	if err != nil || c2.Subject != "u-after-rotation" {
		t.Fatalf("remoteVerifierRing failed to verify tok2: %+v, err=%v", c2, err)
	}
}

func TestRawGoJWTPillar4TokenPairLifecycleReuseDetectionRevocationAndMiddleware(t *testing.T) {
	edPub, edPriv, _ := ed25519.GenerateKey(rand.Reader)
	edKey, _ := security.NewEdDSAKey("primary-ed", edPriv, edPub)
	ring := security.NewKeyRing(edKey)

	mgr, err := security.NewJWTManager(security.JWTManagerOptions{
		KeyRing:    ring,
		Issuer:     "opsboard.rawgo.local",
		Audience:   "opsboard-api",
		AccessTTL:  5 * time.Minute,
		RefreshTTL: 24 * time.Hour,
	})
	if err != nil {
		t.Fatalf("NewJWTManager: %v", err)
	}

	alice := &security.Principal{
		ID:       "u-alice",
		Username: "alice",
		Email:    "alice@rawgo.local",
		Roles:    []string{"admin", "responder"},
	}

	// 1. Issue initial Access + Refresh token pair
	pair1, err := mgr.IssueTokenPair(alice, []string{"incidents:read", "incidents:write"})
	if err != nil {
		t.Fatalf("IssueTokenPair: %v", err)
	}
	if pair1.AccessToken == "" || pair1.RefreshToken == "" || pair1.FamilyID == "" {
		t.Fatalf("incomplete TokenPair: %+v", pair1)
	}

	// 2. Verify HTTP AuthMiddleware + RequireScopesMiddleware + Gate RBAC integration
	gate := security.NewGate("admin")
	protectedHandler := mgr.AuthMiddleware(security.JWTMiddlewareOptions{
		CookieName: "rawgo_jwt",
	})(
		security.RequireScopesMiddleware("incidents:write")(
			gate.RequirePermissionMiddleware("incidents.delete")(
				http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					p, ok := security.PrincipalFromContext(r.Context())
					rc, okJWT := security.JWTClaimsFromContext(r.Context())
					if !ok || !okJWT || p.ID != "u-alice" || rc.FamilyID != pair1.FamilyID {
						http.Error(w, "context principal mismatch", http.StatusInternalServerError)
						return
					}
					w.WriteHeader(http.StatusOK)
					_, _ = w.Write([]byte("authorized:" + p.Username))
				}),
			),
		),
	)

	reqValid := httptest.NewRequest(http.MethodDelete, "/api/incidents/1", nil)
	reqValid.Header.Set("Authorization", "Bearer "+pair1.AccessToken)
	recValid := httptest.NewRecorder()
	protectedHandler.ServeHTTP(recValid, reqValid)
	if recValid.Code != http.StatusOK || recValid.Body.String() != "authorized:alice" {
		t.Fatalf("protectedHandler status=%d body=%q", recValid.Code, recValid.Body.String())
	}

	// Refresh tokens MUST NOT be accepted as Access tokens by AuthMiddleware!
	reqRefreshAsAccess := httptest.NewRequest(http.MethodDelete, "/api/incidents/1", nil)
	reqRefreshAsAccess.Header.Set("Authorization", "Bearer "+pair1.RefreshToken)
	recRefreshAsAccess := httptest.NewRecorder()
	protectedHandler.ServeHTTP(recRefreshAsAccess, reqRefreshAsAccess)
	if recRefreshAsAccess.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 when using refresh token as access token, got %d", recRefreshAsAccess.Code)
	}

	// 3. Rotate Refresh Token -> issues pair2 in the same FamilyID
	pair2, err := mgr.RefreshTokenPair(pair1.RefreshToken)
	if err != nil {
		t.Fatalf("RefreshTokenPair(pair1): %v", err)
	}
	if pair2.FamilyID != pair1.FamilyID || pair2.RefreshJTI == pair1.RefreshJTI {
		t.Fatalf("expected same family and new RefreshJTI: pair1=%+v pair2=%+v", pair1, pair2)
	}

	// 4. Replay the already-consumed pair1.RefreshToken -> triggers Reuse Detection & revokes entire FamilyID!
	_, err = mgr.RefreshTokenPair(pair1.RefreshToken)
	if !errors.Is(err, security.ErrRefreshTokenReused) {
		t.Fatalf("expected ErrRefreshTokenReused on replayed refresh token, got %v", err)
	}

	// Now both pair2.RefreshToken AND pair2.AccessToken belonging to the compromised FamilyID are revoked!
	if _, err := mgr.RefreshTokenPair(pair2.RefreshToken); !errors.Is(err, security.ErrTokenRevoked) {
		t.Fatalf("expected pair2.RefreshToken to be revoked after family reuse detection, got %v", err)
	}
	reqCompromised := httptest.NewRequest(http.MethodDelete, "/api/incidents/1", nil)
	reqCompromised.Header.Set("Authorization", "Bearer "+pair2.AccessToken)
	recCompromised := httptest.NewRecorder()
	protectedHandler.ServeHTTP(recCompromised, reqCompromised)
	if recCompromised.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for access token from compromised family, got %d", recCompromised.Code)
	}

	// 5. Issue pair3 and test single-JTI revocation
	pair3, err := mgr.IssueTokenPair(alice, []string{"incidents:read", "incidents:write"})
	if err != nil {
		t.Fatalf("IssueTokenPair pair3: %v", err)
	}
	mgr.RevokeJTI(pair3.AccessJTI, pair3.AccessExpiresAt)
	if _, _, err := mgr.VerifyRegistered(pair3.AccessToken); !errors.Is(err, security.ErrTokenRevoked) {
		t.Fatalf("expected ErrTokenRevoked for revoked JTI, got %v", err)
	}

	st := mgr.Stats()
	if st.IssuedPairs != 2 || st.RefreshedPairs != 1 || st.ReuseDetections != 1 || st.RevokedFamilies != 1 {
		t.Fatalf("unexpected JWTStats: %+v", st)
	}
}

func BenchmarkJWTSignAndVerifyHS256(b *testing.B) {
	key, _ := security.NewHMACKey("k-bench", security.AlgHS256, []byte("0123456789abcdef0123456789abcdef"))
	ring := security.NewKeyRing(key)
	claims := security.RegisteredClaims{
		Issuer:    "rawgo.local",
		Subject:   "u-bench",
		ExpiresAt: time.Now().Add(time.Hour).Unix(),
	}
	opts := security.VerifyOptions{Issuer: "rawgo.local"}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		tok, err := security.SignJWT(claims, key)
		if err != nil {
			b.Fatal(err)
		}
		if _, _, err := security.VerifyJWT[security.RegisteredClaims](tok, ring, opts); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkJWTSignAndVerifyEdDSA(b *testing.B) {
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	key, _ := security.NewEdDSAKey("k-ed", priv, pub)
	ring := security.NewKeyRing(key)
	claims := security.RegisteredClaims{
		Issuer:    "rawgo.local",
		Subject:   "u-bench",
		ExpiresAt: time.Now().Add(time.Hour).Unix(),
	}
	opts := security.VerifyOptions{Issuer: "rawgo.local"}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		tok, err := security.SignJWT(claims, key)
		if err != nil {
			b.Fatal(err)
		}
		if _, _, err := security.VerifyJWT[security.RegisteredClaims](tok, ring, opts); err != nil {
			b.Fatal(err)
		}
	}
}
