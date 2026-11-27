package auth

import (
	"bytes"
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func testECPublicJWK(pub *ecdsa.PublicKey) map[string]any {
	xBytes := make([]byte, 32)
	yBytes := make([]byte, 32)
	pub.X.FillBytes(xBytes)
	pub.Y.FillBytes(yBytes)
	return map[string]any{
		"kty": "EC",
		"crv": "P-256",
		"x":   base64.RawURLEncoding.EncodeToString(xBytes),
		"y":   base64.RawURLEncoding.EncodeToString(yBytes),
	}
}

func testRSAPublicJWK(pub *rsa.PublicKey) map[string]any {
	eBig := make([]byte, 4)
	eVal := pub.E
	eBig[0] = byte(eVal >> 24)
	eBig[1] = byte(eVal >> 16)
	eBig[2] = byte(eVal >> 8)
	eBig[3] = byte(eVal)
	eTrim := bytes.TrimLeft(eBig, "\x00")
	return map[string]any{
		"kty": "RSA",
		"n":   base64.RawURLEncoding.EncodeToString(pub.N.Bytes()),
		"e":   base64.RawURLEncoding.EncodeToString(eTrim),
	}
}

func signTestDPoPES256(
	t testing.TB,
	priv *ecdsa.PrivateKey,
	jwkOverride map[string]any,
	htm, htu string,
	iat time.Time,
	jti, accessToken, nonce string,
	useASN1 bool,
) string {
	t.Helper()
	jwk := jwkOverride
	if jwk == nil {
		jwk = testECPublicJWK(&priv.PublicKey)
	}
	hdr := map[string]any{
		"typ": "dpop+jwt",
		"alg": "ES256",
		"jwk": jwk,
	}
	if jti == "" {
		var b [16]byte
		_, _ = rand.Read(b[:])
		jti = base64.RawURLEncoding.EncodeToString(b[:])
	}
	payload := map[string]any{
		"jti": jti,
		"htm": htm,
		"htu": htu,
		"iat": iat.Unix(),
	}
	if accessToken != "" {
		payload["ath"] = ComputeDPoPATH(accessToken)
	}
	if nonce != "" {
		payload["nonce"] = nonce
	}
	hdrB, err := json.Marshal(hdr)
	if err != nil {
		t.Fatalf("marshal header: %v", err)
	}
	plB, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}
	signingInput := base64.RawURLEncoding.EncodeToString(hdrB) + "." + base64.RawURLEncoding.EncodeToString(plB)
	sum := sha256.Sum256([]byte(signingInput))

	var sigBytes []byte
	if useASN1 {
		sigBytes, err = ecdsa.SignASN1(rand.Reader, priv, sum[:])
		if err != nil {
			t.Fatalf("ecdsa.SignASN1: %v", err)
		}
	} else {
		rInt, sInt, err := ecdsa.Sign(rand.Reader, priv, sum[:])
		if err != nil {
			t.Fatalf("ecdsa.Sign: %v", err)
		}
		sigBytes = make([]byte, 64)
		rInt.FillBytes(sigBytes[:32])
		sInt.FillBytes(sigBytes[32:])
	}
	return signingInput + "." + base64.RawURLEncoding.EncodeToString(sigBytes)
}

func signTestDPoPRS256(
	t *testing.T,
	priv *rsa.PrivateKey,
	htm, htu string,
	iat time.Time,
	jti, accessToken, nonce string,
) string {
	t.Helper()
	hdr := map[string]any{
		"typ": "dpop+jwt",
		"alg": "RS256",
		"jwk": testRSAPublicJWK(&priv.PublicKey),
	}
	if jti == "" {
		var b [16]byte
		_, _ = rand.Read(b[:])
		jti = base64.RawURLEncoding.EncodeToString(b[:])
	}
	payload := map[string]any{
		"jti": jti,
		"htm": htm,
		"htu": htu,
		"iat": iat.Unix(),
	}
	if accessToken != "" {
		payload["ath"] = ComputeDPoPATH(accessToken)
	}
	if nonce != "" {
		payload["nonce"] = nonce
	}
	hdrB, _ := json.Marshal(hdr)
	plB, _ := json.Marshal(payload)
	signingInput := base64.RawURLEncoding.EncodeToString(hdrB) + "." + base64.RawURLEncoding.EncodeToString(plB)
	sum := sha256.Sum256([]byte(signingInput))
	sigBytes, err := rsa.SignPKCS1v15(rand.Reader, priv, crypto.SHA256, sum[:])
	if err != nil {
		t.Fatalf("rsa.SignPKCS1v15: %v", err)
	}
	return signingInput + "." + base64.RawURLEncoding.EncodeToString(sigBytes)
}

func TestDPoPJWKThumbprintAndProofVerification(t *testing.T) {
	now := time.Date(2026, 11, 14, 10, 0, 0, 0, time.UTC)

	// 1. Official RFC 7638 §3.1 RSA 2048 JWK Thumbprint vector
	rfc7638RSA := map[string]any{
		"kty": "RSA",
		"n": "0vx7agoebGcQSuuPiLJXZptN9nndrQmbXEps2aiAFbWhM78LhWx4cbbfAAt" +
			"VT86zwu1RK7aPFFxuhDR1L6tSoc_BJECPebWKRXjBZCiFV4n3oknjhMstn6" +
			"4tZ_2W-5JsGY4Hc5n9yBXArwl93lqt7_RN5w6Cf0h4QyQ5v-65YGjQR0_FD" +
			"W2QvzqY368QQMicAtaSqzs8KJZgnYb9c7d0zgdAZHzu6qMQvRL5hajrn1n9" +
			"1CbOpbISD08qNLyrdkt-bFTWhAI4vMQFh6WeZu0fM4lFd2NcRwr3XPksINH" +
			"aQ-G_xBniIqbw0Ls1jF44-csFCur-kEgU8awapJzKnqDKgw",
		"e":   "AQAB",
		"alg": "RS256",
		"kid": "2011-04-29",
	}
	gotRSAJKT, err := ComputeJWKThumbprintSHA256(rfc7638RSA)
	if err != nil {
		t.Fatalf("ComputeJWKThumbprintSHA256(RSA): %v", err)
	}
	if gotRSAJKT != "NzbLsXh8uDCcd-6MNwXF4W_7noWXFZAfHkxZsRGC9Xs" {
		t.Fatalf("RFC 7638 RSA thumbprint mismatch: got %q", gotRSAJKT)
	}

	// 2. Reject any JWK carrying private or symmetric key members
	ecPriv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("ecdsa.GenerateKey: %v", err)
	}
	baseECJWK := testECPublicJWK(&ecPriv.PublicKey)
	for _, privField := range []string{"d", "p", "q", "dp", "dq", "qi", "oth", "k"} {
		badJWK := map[string]any{
			"kty":     baseECJWK["kty"],
			"crv":     baseECJWK["crv"],
			"x":       baseECJWK["x"],
			"y":       baseECJWK["y"],
			privField: "secret",
		}
		if _, err := ComputeJWKThumbprintSHA256(badJWK); !errors.Is(err, ErrInvalidDPoPProof) {
			t.Fatalf("expected ComputeJWKThumbprintSHA256 to reject private member %q, got %v", privField, err)
		}

		// Also verify VerifyDPoPProof rejects embedded private key in JOSE header!
		badProof := signTestDPoPES256(t, ecPriv, badJWK, http.MethodPost, "https://api.example.com/orders", now, "", "", "", false)
		rBad := httptest.NewRequest(http.MethodPost, "https://api.example.com/orders", nil)
		rBad.Header.Set("DPoP", badProof)
		if _, err := VerifyDPoPProof(rBad, DPoPVerifyOptions{Now: func() time.Time { return now }}); !errors.Is(err, ErrInvalidDPoPProof) {
			t.Fatalf("expected VerifyDPoPProof to reject embedded private key %q, got %v", privField, err)
		}
	}

	// 3. ES256 (64-byte IEEE P1363 AND ASN.1 DER) + RS256 valid proof verification + query/fragment stripping on request URL
	cache := NewDPoPReplayCache(4)
	opts := DPoPVerifyOptions{
		Now:                 func() time.Time { return now },
		ReplayCache:         cache,
		ExpectedAccessToken: "sample-access-token-xyz",
	}

	p1363Proof := signTestDPoPES256(t, ecPriv, nil, http.MethodGet, "https://api.example.com/v1/items", now, "jti-es256-1", "sample-access-token-xyz", "", false)
	rES := httptest.NewRequest(http.MethodGet, "https://API.Example.com:443/v1/items?page=2&limit=50", nil)
	rES.Header.Set("DPoP", p1363Proof)
	claimsES, err := VerifyDPoPProof(rES, opts)
	if err != nil {
		t.Fatalf("VerifyDPoPProof ES256 P1363 failed: %v", err)
	}
	expECJKT, _ := ComputeJWKThumbprintSHA256(baseECJWK)
	if claimsES.JKT != expECJKT {
		t.Fatalf("expected JKT %q, got %q", expECJKT, claimsES.JKT)
	}

	// Replaying the exact same jti MUST be rejected!
	if _, err := VerifyDPoPProof(rES, opts); !errors.Is(err, ErrInvalidDPoPProof) {
		t.Fatalf("expected replayed DPoP jti to fail with ErrInvalidDPoPProof, got %v", err)
	}

	// ASN.1 DER ES256 signature also verifies cleanly
	asn1Proof := signTestDPoPES256(t, ecPriv, nil, http.MethodGet, "https://api.example.com/v1/items", now, "jti-es256-asn1", "sample-access-token-xyz", "", true)
	rASN1 := httptest.NewRequest(http.MethodGet, "https://api.example.com/v1/items", nil)
	rASN1.Header.Set("DPoP", asn1Proof)
	if _, err := VerifyDPoPProof(rASN1, opts); err != nil {
		t.Fatalf("VerifyDPoPProof ES256 ASN.1 failed: %v", err)
	}

	// RS256 2048-bit proof verification
	rsaPriv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("rsa.GenerateKey: %v", err)
	}
	rsaProof := signTestDPoPRS256(t, rsaPriv, http.MethodPost, "https://api.example.com/v1/items", now, "jti-rs256-1", "sample-access-token-xyz", "")
	rRSA := httptest.NewRequest(http.MethodPost, "https://api.example.com/v1/items", nil)
	rRSA.Header.Set("DPoP", rsaProof)
	if _, err := VerifyDPoPProof(rRSA, opts); err != nil {
		t.Fatalf("VerifyDPoPProof RS256 failed: %v", err)
	}

	// 4. Reject htm mismatch, htu mismatch, query inside proof htu, ath mismatch, and stale iat
	wrongHTM := signTestDPoPES256(t, ecPriv, nil, http.MethodGet, "https://api.example.com/v1/items", now, "", "sample-access-token-xyz", "", false)
	rWrongHTM := httptest.NewRequest(http.MethodPost, "https://api.example.com/v1/items", nil)
	rWrongHTM.Header.Set("DPoP", wrongHTM)
	if _, err := VerifyDPoPProof(rWrongHTM, opts); !errors.Is(err, ErrInvalidDPoPProof) {
		t.Fatalf("expected htm mismatch rejection, got %v", err)
	}

	wrongHTU := signTestDPoPES256(t, ecPriv, nil, http.MethodGet, "https://evil.example.com/v1/items", now, "", "sample-access-token-xyz", "", false)
	rWrongHTU := httptest.NewRequest(http.MethodGet, "https://api.example.com/v1/items", nil)
	rWrongHTU.Header.Set("DPoP", wrongHTU)
	if _, err := VerifyDPoPProof(rWrongHTU, opts); !errors.Is(err, ErrInvalidDPoPProof) {
		t.Fatalf("expected htu mismatch rejection, got %v", err)
	}

	queryInClaim := signTestDPoPES256(t, ecPriv, nil, http.MethodGet, "https://api.example.com/v1/items?foo=bar", now, "", "sample-access-token-xyz", "", false)
	rQueryInClaim := httptest.NewRequest(http.MethodGet, "https://api.example.com/v1/items?foo=bar", nil)
	rQueryInClaim.Header.Set("DPoP", queryInClaim)
	if _, err := VerifyDPoPProof(rQueryInClaim, opts); !errors.Is(err, ErrInvalidDPoPProof) {
		t.Fatalf("expected query inside DPoP htu claim to be rejected per RFC 9449 §4.3, got %v", err)
	}

	wrongATH := signTestDPoPES256(t, ecPriv, nil, http.MethodGet, "https://api.example.com/v1/items", now, "", "different-access-token", "", false)
	rWrongATH := httptest.NewRequest(http.MethodGet, "https://api.example.com/v1/items", nil)
	rWrongATH.Header.Set("DPoP", wrongATH)
	if _, err := VerifyDPoPProof(rWrongATH, opts); !errors.Is(err, ErrInvalidDPoPProof) {
		t.Fatalf("expected ath mismatch rejection, got %v", err)
	}

	staleIAT := signTestDPoPES256(t, ecPriv, nil, http.MethodGet, "https://api.example.com/v1/items", now.Add(-5*time.Minute), "", "sample-access-token-xyz", "", false)
	rStale := httptest.NewRequest(http.MethodGet, "https://api.example.com/v1/items", nil)
	rStale.Header.Set("DPoP", staleIAT)
	if _, err := VerifyDPoPProof(rStale, opts); !errors.Is(err, ErrInvalidDPoPProof) {
		t.Fatalf("expected stale iat rejection, got %v", err)
	}

	// 5. Server-issued HMAC DPoP-Nonce challenge & verification
	secret := []byte("0123456789abcdef0123456789abcdef")
	nonceOpts := DPoPVerifyOptions{
		Now:          func() time.Time { return now },
		RequireNonce: true,
		NonceSecret:  secret,
		NonceTTL:     5 * time.Minute,
	}
	noNonceProof := signTestDPoPES256(t, ecPriv, nil, http.MethodPost, "https://auth.example.com/oauth/token", now, "", "", "", false)
	rNoNonce := httptest.NewRequest(http.MethodPost, "https://auth.example.com/oauth/token", nil)
	rNoNonce.Header.Set("DPoP", noNonceProof)
	if _, err := VerifyDPoPProof(rNoNonce, nonceOpts); !errors.Is(err, ErrDPoPNonceRequired) {
		t.Fatalf("expected ErrDPoPNonceRequired when nonce missing, got %v", err)
	}

	issuedNonce, err := IssueDPoPNonce(secret, now)
	if err != nil {
		t.Fatalf("IssueDPoPNonce: %v", err)
	}
	withNonceProof := signTestDPoPES256(t, ecPriv, nil, http.MethodPost, "https://auth.example.com/oauth/token", now, "", "", issuedNonce, false)
	rWithNonce := httptest.NewRequest(http.MethodPost, "https://auth.example.com/oauth/token", nil)
	rWithNonce.Header.Set("DPoP", withNonceProof)
	if _, err := VerifyDPoPProof(rWithNonce, nonceOpts); err != nil {
		t.Fatalf("expected valid HMAC DPoP-Nonce to verify, got %v", err)
	}
}

func TestDPoPSenderConstrainedTokensBearerDowngradeAndRefreshBinding(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 11, 14, 11, 0, 0, 0, time.UTC)

	cfg := DefaultConfig()
	cfg.Clock = func() time.Time { return now }
	authn, err := NewAuthenticator(cfg)
	if err != nil {
		t.Fatalf("NewAuthenticator: %v", err)
	}
	reg, err := authn.Register(ctx, RegisterInput{
		Email:       "fapi@example.com",
		Username:    "fapiuser",
		Password:    "FAPI2-Strong-Passphrase-2026!",
		Permissions: []string{"payments:read", "payments:write"},
		AutoVerify:  true,
	})
	if err != nil {
		t.Fatalf("Register: %v", err)
	}

	srv, err := NewOAuth2Server(OAuth2ServerConfig{
		Issuer:           "https://auth.fapi.example",
		DefaultAudience:  "https://api.fapi.example",
		Store:            authn.Store(),
		Hasher:           authn.Hasher(),
		RequireDPoPNonce: true,
		Clock:            func() time.Time { return now },
		Clients: []OAuthClientConfig{
			{
				ClientID:          "fapi-spa",
				Public:            true,
				RequireDPoP:       true,
				RedirectURIs:      []string{"https://spa.fapi.example/cb"},
				AllowedGrantTypes: []string{GrantTypeAuthorizationCode, GrantTypeRefreshToken},
				AllowedScopes:     []string{"openid", "profile", "payments:read"},
				Audiences:         []string{"https://api.fapi.example"},
			},
		},
	})
	if err != nil {
		t.Fatalf("NewOAuth2Server: %v", err)
	}

	clientKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	attackerKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	clientJKT, _ := ComputeJWKThumbprintSHA256(testECPublicJWK(&clientKey.PublicKey))

	verifier := "fapi2_pkce_verifier_abcdefghijklmnopqrstuvwxyz_0123456789"
	authRes, err := srv.Authorize(ctx, AuthorizeCodeRequest{
		ClientID:            "fapi-spa",
		AccountID:           reg.Account.ID,
		RedirectURI:         "https://spa.fapi.example/cb",
		ResponseType:        "code",
		Scopes:              []string{"openid", "profile", "payments:read"},
		CodeChallenge:       ComputePKCES256Challenge(verifier),
		CodeChallengeMethod: "S256",
		DPoPJKT:             clientJKT,
	})
	if err != nil {
		t.Fatalf("Authorize: %v", err)
	}

	mux := srv.Handler()

	// 1. First /oauth/token attempt without nonce -> 400 use_dpop_nonce + DPoP-Nonce header
	tokenURL := "https://auth.fapi.example/oauth/token"
	form := url.Values{
		"grant_type":    {GrantTypeAuthorizationCode},
		"client_id":     {"fapi-spa"},
		"code":          {authRes.Code},
		"redirect_uri":  {"https://spa.fapi.example/cb"},
		"code_verifier": {verifier},
	}
	req1 := httptest.NewRequest(http.MethodPost, tokenURL, strings.NewReader(form.Encode()))
	req1.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req1.Header.Set("DPoP", signTestDPoPES256(t, clientKey, nil, http.MethodPost, tokenURL, now, "", "", "", false))
	rec1 := httptest.NewRecorder()
	mux.ServeHTTP(rec1, req1)
	if rec1.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 use_dpop_nonce, got %d (%s)", rec1.Code, rec1.Body.String())
	}
	serverNonce := rec1.Header().Get("DPoP-Nonce")
	if serverNonce == "" {
		t.Fatalf("expected server to issue DPoP-Nonce header on challenge")
	}

	// 2. Retry /oauth/token with server-issued DPoP-Nonce -> 200 OK with token_type="DPoP" & cnf.jkt
	req2 := httptest.NewRequest(http.MethodPost, tokenURL, strings.NewReader(form.Encode()))
	req2.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req2.Header.Set("DPoP", signTestDPoPES256(t, clientKey, nil, http.MethodPost, tokenURL, now, "", "", serverNonce, false))
	rec2 := httptest.NewRecorder()
	mux.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK {
		t.Fatalf("expected 200 OK on DPoP token exchange, got %d (%s)", rec2.Code, rec2.Body.String())
	}
	var tok TokenResponse
	if err := json.Unmarshal(rec2.Body.Bytes(), &tok); err != nil {
		t.Fatalf("decode TokenResponse: %v", err)
	}
	if tok.TokenType != "DPoP" {
		t.Fatalf("expected TokenType=\"DPoP\", got %q", tok.TokenType)
	}
	claims, err := srv.VerifyAccessToken(ctx, tok.AccessToken, "https://auth.fapi.example", "https://api.fapi.example", []string{"payments:read"})
	if err != nil {
		t.Fatalf("VerifyAccessToken: %v", err)
	}
	if claims.Confirmation == nil || claims.Confirmation.JKT != clientJKT {
		t.Fatalf("expected cnf.jkt=%q, got %+v", clientJKT, claims.Confirmation)
	}

	// 3. Resource server MUST reject Authorization: Bearer <dpopToken> (downgrade attack) EVEN when AllowBearer: true!
	resHandler := srv.DPoPResourceMiddleware(DPoPResourceOptions{
		RequiredIssuer:   "https://auth.fapi.example",
		RequiredAudience: "https://api.fapi.example",
		RequiredScopes:   []string{"payments:read"},
		AllowBearer:      true,
		RequireNonce:     true,
	})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p, _ := PrincipalFromContext(r.Context())
		dp, _ := DPoPProofFromContext(r.Context())
		_ = json.NewEncoder(w).Encode(map[string]string{
			"sub": p.AccountID,
			"jkt": dp.JKT,
		})
	}))

	rDowngrade := httptest.NewRequest(http.MethodGet, "https://api.fapi.example/payments", nil)
	rDowngrade.Header.Set("Authorization", "Bearer "+tok.AccessToken)
	wDowngrade := httptest.NewRecorder()
	resHandler.ServeHTTP(wDowngrade, rDowngrade)
	if wDowngrade.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 Unauthorized on Bearer downgrade of cnf.jkt token, got %d", wDowngrade.Code)
	}

	// Also verify SanctumGuardMiddleware rejects Bearer downgrade of cnf.jkt token!
	sanctumHandler := SanctumGuardMiddleware(SanctumGuardOptions{
		Authenticator:    authn,
		OAuth2Server:     srv,
		RequiredIssuer:   "https://auth.fapi.example",
		RequiredAudience: "https://api.fapi.example",
	})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	rSanctumDowngrade := httptest.NewRequest(http.MethodGet, "https://api.fapi.example/payments", nil)
	rSanctumDowngrade.Header.Set("Authorization", "Bearer "+tok.AccessToken)
	wSanctumDowngrade := httptest.NewRecorder()
	sanctumHandler.ServeHTTP(wSanctumDowngrade, rSanctumDowngrade)
	if wSanctumDowngrade.Code != http.StatusUnauthorized {
		t.Fatalf("expected SanctumGuardMiddleware to reject Bearer downgrade with 401, got %d", wSanctumDowngrade.Code)
	}

	// 4. Attacker presenting stolen DPoP token signed with attacker's key -> 401 invalid_dpop_proof!
	freshNonce := srv.NextDPoPNonce()
	rStolen := httptest.NewRequest(http.MethodGet, "https://api.fapi.example/payments", nil)
	rStolen.Header.Set("Authorization", "DPoP "+tok.AccessToken)
	rStolen.Header.Set("DPoP", signTestDPoPES256(t, attackerKey, nil, http.MethodGet, "https://api.fapi.example/payments", now, "", tok.AccessToken, freshNonce, false))
	wStolen := httptest.NewRecorder()
	resHandler.ServeHTTP(wStolen, rStolen)
	if wStolen.Code != http.StatusUnauthorized || !strings.Contains(wStolen.Header().Get("WWW-Authenticate"), `error="invalid_dpop_proof"`) {
		t.Fatalf("expected 401 WWW-Authenticate invalid_dpop_proof on mismatched key, got %d (%s)", wStolen.Code, wStolen.Header().Get("WWW-Authenticate"))
	}

	// 5. Legitimate holder-of-key request -> 200 OK
	rLegit := httptest.NewRequest(http.MethodGet, "https://api.fapi.example/payments?limit=5", nil)
	rLegit.Header.Set("Authorization", "DPoP "+tok.AccessToken)
	rLegit.Header.Set("DPoP", signTestDPoPES256(t, clientKey, nil, http.MethodGet, "https://api.fapi.example/payments", now, "", tok.AccessToken, freshNonce, false))
	wLegit := httptest.NewRecorder()
	resHandler.ServeHTTP(wLegit, rLegit)
	if wLegit.Code != http.StatusOK {
		t.Fatalf("expected 200 OK for valid DPoP resource request, got %d (%s)", wLegit.Code, wLegit.Body.String())
	}

	// 6. Refreshing a DPoP-bound refresh_token with a mismatched DPoP key MUST fail, and matching key MUST succeed!
	rtForm := url.Values{
		"grant_type":    {GrantTypeRefreshToken},
		"client_id":     {"fapi-spa"},
		"refresh_token": {tok.RefreshToken},
	}
	rBadRefresh := httptest.NewRequest(http.MethodPost, tokenURL, strings.NewReader(rtForm.Encode()))
	rBadRefresh.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rBadRefresh.Header.Set("DPoP", signTestDPoPES256(t, attackerKey, nil, http.MethodPost, tokenURL, now, "", "", srv.NextDPoPNonce(), false))
	wBadRefresh := httptest.NewRecorder()
	mux.ServeHTTP(wBadRefresh, rBadRefresh)
	if wBadRefresh.Code != http.StatusBadRequest {
		t.Fatalf("expected mismatched-JKT refresh attempt rejected with 400, got %d", wBadRefresh.Code)
	}

	rGoodRefresh := httptest.NewRequest(http.MethodPost, tokenURL, strings.NewReader(rtForm.Encode()))
	rGoodRefresh.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rGoodRefresh.Header.Set("DPoP", signTestDPoPES256(t, clientKey, nil, http.MethodPost, tokenURL, now, "", "", srv.NextDPoPNonce(), false))
	wGoodRefresh := httptest.NewRecorder()
	mux.ServeHTTP(wGoodRefresh, rGoodRefresh)
	if wGoodRefresh.Code != http.StatusOK {
		t.Fatalf("expected matching-JKT refresh to succeed, got %d (%s)", wGoodRefresh.Code, wGoodRefresh.Body.String())
	}
}

func TestPARSingleUseExpiryClientBindingAndRequirePAR(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 11, 14, 12, 0, 0, 0, time.UTC)
	var mu sync.Mutex
	clock := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	}
	advance := func(d time.Duration) {
		mu.Lock()
		now = now.Add(d)
		mu.Unlock()
	}

	cfg := DefaultConfig()
	cfg.Clock = clock
	authn, _ := NewAuthenticator(cfg)
	reg, err := authn.Register(ctx, RegisterInput{
		Email:      "par@example.com",
		Username:   "paruser",
		Password:   "PAR-Secure-Passphrase-99!",
		AutoVerify: true,
	})
	if err != nil {
		t.Fatalf("Register: %v", err)
	}

	srv, err := NewOAuth2Server(OAuth2ServerConfig{
		Issuer:          "https://auth.par.example",
		DefaultAudience: "https://api.par.example",
		Store:           authn.Store(),
		Hasher:          authn.Hasher(),
		Clock:           clock,
		Clients: []OAuthClientConfig{
			{
				ClientID:          "par-conf",
				Public:            false,
				ClientSecretHash:  HashClientSecretSHA256("par-client-secret-123"),
				RequirePAR:        true,
				RedirectURIs:      []string{"https://app.par.example/cb"},
				AllowedGrantTypes: []string{GrantTypeAuthorizationCode},
				AllowedScopes:     []string{"openid", "orders:read"},
			},
			{
				ClientID:          "other-client",
				Public:            true,
				RedirectURIs:      []string{"https://other.par.example/cb"},
				AllowedGrantTypes: []string{GrantTypeAuthorizationCode},
				AllowedScopes:     []string{"openid"},
			},
		},
	})
	if err != nil {
		t.Fatalf("NewOAuth2Server: %v", err)
	}

	verifier := "par_pkce_verifier_abcdefghijklmnopqrstuvwxyz_0123456789"
	challenge := ComputePKCES256Challenge(verifier)

	// 1. Direct /oauth/authorize WITHOUT PAR must fail when RequirePAR is true!
	if _, err := srv.Authorize(ctx, AuthorizeCodeRequest{
		ClientID:            "par-conf",
		AccountID:           reg.Account.ID,
		RedirectURI:         "https://app.par.example/cb",
		ResponseType:        "code",
		Scopes:              []string{"orders:read"},
		CodeChallenge:       challenge,
		CodeChallengeMethod: "S256",
	}); !errors.Is(err, ErrPARRequired) {
		t.Fatalf("expected ErrPARRequired when calling Authorize without PAR, got %v", err)
	}

	// 2. POST /oauth/par returns 201 Created with urn:ietf:params:oauth:request_uri:...
	mux := srv.Handler()
	parForm := url.Values{
		"response_type":         {"code"},
		"redirect_uri":          {"https://app.par.example/cb"},
		"scope":                 {"openid orders:read"},
		"state":                 {"par-state-abc"},
		"code_challenge":        {challenge},
		"code_challenge_method": {"S256"},
	}
	reqPAR := httptest.NewRequest(http.MethodPost, "https://auth.par.example/oauth/par", strings.NewReader(parForm.Encode()))
	reqPAR.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	reqPAR.SetBasicAuth("par-conf", "par-client-secret-123")
	wPAR := httptest.NewRecorder()
	mux.ServeHTTP(wPAR, reqPAR)
	if wPAR.Code != http.StatusCreated {
		t.Fatalf("expected 201 Created from /oauth/par, got %d (%s)", wPAR.Code, wPAR.Body.String())
	}
	var parResp PushedAuthorizationResponse
	_ = json.Unmarshal(wPAR.Body.Bytes(), &parResp)
	if !strings.HasPrefix(parResp.RequestURI, PARRequestURIPrefix) || parResp.ExpiresIn != 60 {
		t.Fatalf("unexpected PAR response: %+v", parResp)
	}

	// 3. Single-use consumption: first Authorize succeeds, second Authorize with same request_uri fails!
	auth1, err := srv.AuthorizeCode(ctx, AuthorizeCodeRequest{
		ClientID:   "par-conf",
		AccountID:  reg.Account.ID,
		RequestURI: parResp.RequestURI,
	})
	if err != nil || auth1.Code == "" || auth1.State != "par-state-abc" {
		t.Fatalf("expected first PAR redemption to succeed, got %+v err=%v", auth1, err)
	}
	if _, err := srv.AuthorizeCode(ctx, AuthorizeCodeRequest{
		ClientID:   "par-conf",
		AccountID:  reg.Account.ID,
		RequestURI: parResp.RequestURI,
	}); !errors.Is(err, ErrInvalidRequestURI) {
		t.Fatalf("expected replayed PAR request_uri to fail with ErrInvalidRequestURI, got %v", err)
	}

	// 4. Client binding check: other-client cannot redeem par-conf's request_uri
	par2, err := srv.PushAuthorizationRequest(ctx, PushedAuthorizationRequest{
		ClientID:            "par-conf",
		ClientSecret:        "par-client-secret-123",
		RedirectURI:         "https://app.par.example/cb",
		ResponseType:        "code",
		Scopes:              []string{"openid"},
		CodeChallenge:       challenge,
		CodeChallengeMethod: "S256",
	})
	if err != nil {
		t.Fatalf("PushAuthorizationRequest 2: %v", err)
	}
	if _, err := srv.Authorize(ctx, AuthorizeCodeRequest{
		ClientID:   "other-client",
		AccountID:  reg.Account.ID,
		RequestURI: par2.RequestURI,
	}); !errors.Is(err, ErrInvalidRequestURI) {
		t.Fatalf("expected cross-client PAR redemption to fail with ErrInvalidRequestURI, got %v", err)
	}

	// 5. Expiry check: PAR ticket expires after 60s
	par3, err := srv.PushAuthorizationRequest(ctx, PushedAuthorizationRequest{
		ClientID:            "par-conf",
		ClientSecret:        "par-client-secret-123",
		RedirectURI:         "https://app.par.example/cb",
		ResponseType:        "code",
		Scopes:              []string{"openid"},
		CodeChallenge:       challenge,
		CodeChallengeMethod: "S256",
	})
	if err != nil {
		t.Fatalf("PushAuthorizationRequest 3: %v", err)
	}
	advance(61 * time.Second)
	if _, err := srv.Authorize(ctx, AuthorizeCodeRequest{
		ClientID:   "par-conf",
		AccountID:  reg.Account.ID,
		RequestURI: par3.RequestURI,
	}); !errors.Is(err, ErrInvalidRequestURI) {
		t.Fatalf("expected expired PAR request_uri to fail with ErrInvalidRequestURI, got %v", err)
	}
}

func TestDeviceAuthorizationGrantLifecycleAndSlowDown(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 11, 14, 13, 0, 0, 0, time.UTC)
	var mu sync.Mutex
	clock := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	}
	advance := func(d time.Duration) {
		mu.Lock()
		now = now.Add(d)
		mu.Unlock()
	}

	cfg := DefaultConfig()
	cfg.Clock = clock
	authn, _ := NewAuthenticator(cfg)
	_, err := authn.Register(ctx, RegisterInput{
		Email:       "tv@example.com",
		Username:    "tvuser",
		Password:    "SmartTV-Device-Flow-2026!",
		Permissions: []string{"media:play"},
		AutoVerify:  true,
	})
	if err != nil {
		t.Fatalf("Register: %v", err)
	}
	loginRes, err := authn.AuthenticatePassword(ctx, LoginInput{
		Identifier: "tv@example.com",
		Password:   "SmartTV-Device-Flow-2026!",
		ClientIP:   "127.0.0.1",
	})
	if err != nil {
		t.Fatalf("AuthenticatePassword: %v", err)
	}

	srv, err := NewOAuth2Server(OAuth2ServerConfig{
		Issuer:          "https://auth.tv.example",
		DefaultAudience: "https://api.tv.example",
		Store:           authn.Store(),
		Hasher:          authn.Hasher(),
		Clock:           clock,
		Clients: []OAuthClientConfig{
			{
				ClientID:          "smart-tv-cli",
				Public:            true,
				AllowedGrantTypes: []string{GrantTypeDeviceCode, GrantTypeRefreshToken},
				AllowedScopes:     []string{"openid", "profile", "offline_access", "media:play"},
			},
		},
	})
	if err != nil {
		t.Fatalf("NewOAuth2Server: %v", err)
	}
	mux := srv.Handler()

	// --- Lifecycle 1: Pending -> slow_down (+5s interval escalation) -> Approve -> Token issuance ---
	devForm := url.Values{
		"client_id": {"smart-tv-cli"},
		"scope":     {"openid profile offline_access media:play"},
	}
	rDev := httptest.NewRequest(http.MethodPost, "https://auth.tv.example/oauth/device_authorization", strings.NewReader(devForm.Encode()))
	rDev.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	wDev := httptest.NewRecorder()
	mux.ServeHTTP(wDev, rDev)
	if wDev.Code != http.StatusOK {
		t.Fatalf("POST /oauth/device_authorization failed (%d): %s", wDev.Code, wDev.Body.String())
	}
	var devResp DeviceAuthorizationResponse
	_ = json.Unmarshal(wDev.Body.Bytes(), &devResp)
	if devResp.ExpiresIn != 600 || devResp.Interval != 5 || devResp.DeviceCode == "" || devResp.VerificationURIComplete == "" {
		t.Fatalf("unexpected DeviceAuthorizationResponse: %+v", devResp)
	}
	if len(devResp.UserCode) != 9 || devResp.UserCode[4] != '-' {
		t.Fatalf("expected XXXX-XXXX user_code format, got %q", devResp.UserCode)
	}
	for i, ch := range devResp.UserCode {
		if i == 4 {
			continue
		}
		if !strings.ContainsRune(deviceUserCodeCharset, ch) {
			t.Fatalf("user_code %q contains ambiguous character %q outside RFC 8628 §6.1 consonant set", devResp.UserCode, ch)
		}
	}

	pollDevice := func(dc string) (int, string) {
		f := url.Values{
			"grant_type":  {GrantTypeDeviceCode},
			"client_id":   {"smart-tv-cli"},
			"device_code": {dc},
		}
		req := httptest.NewRequest(http.MethodPost, "https://auth.tv.example/oauth/token", strings.NewReader(f.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		var errBody map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &errBody)
		errStr, _ := errBody["error"].(string)
		return w.Code, errStr
	}

	// Poll #1 at t=0 -> authorization_pending
	if status, code := pollDevice(devResp.DeviceCode); status != 400 || code != "authorization_pending" {
		t.Fatalf("expected 400 authorization_pending on poll #1, got %d %q", status, code)
	}

	// Poll #2 at t+2s (< 5s interval) -> slow_down (required interval becomes 5s + 5s = 10s!)
	advance(2 * time.Second)
	if status, code := pollDevice(devResp.DeviceCode); status != 400 || code != "slow_down" {
		t.Fatalf("expected 400 slow_down on premature poll #2, got %d %q", status, code)
	}

	// Poll #3 at t+8s (only 6s elapsed since poll #2, which is >= 5s old interval but < 10s escalated interval!)
	// MUST STILL return slow_down and escalate interval to 15s!
	advance(6 * time.Second)
	if status, code := pollDevice(devResp.DeviceCode); status != 400 || code != "slow_down" {
		t.Fatalf("expected 400 slow_down when polling after 6s (< 10s escalated interval), got %d %q", status, code)
	}

	// Poll #4 after waiting 15s -> back to authorization_pending
	advance(15 * time.Second)
	if status, code := pollDevice(devResp.DeviceCode); status != 400 || code != "authorization_pending" {
		t.Fatalf("expected 400 authorization_pending after respecting 15s interval, got %d %q", status, code)
	}

	// Approve using lowercase/space-formatted user_code via ApproveDeviceAuthorization
	humanInput := strings.ToLower(strings.ReplaceAll(devResp.UserCode, "-", " "))
	if err := srv.ApproveDeviceAuthorization(ctx, humanInput, loginRes.Principal, nil); err != nil {
		t.Fatalf("ApproveDeviceAuthorization: %v", err)
	}

	advance(15 * time.Second)
	fApprove := url.Values{
		"grant_type":  {GrantTypeDeviceCode},
		"client_id":   {"smart-tv-cli"},
		"device_code": {devResp.DeviceCode},
	}
	reqOK := httptest.NewRequest(http.MethodPost, "https://auth.tv.example/oauth/token", strings.NewReader(fApprove.Encode()))
	reqOK.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	wOK := httptest.NewRecorder()
	mux.ServeHTTP(wOK, reqOK)
	if wOK.Code != http.StatusOK {
		t.Fatalf("expected 200 OK after device approval, got %d (%s)", wOK.Code, wOK.Body.String())
	}
	var devTok TokenResponse
	_ = json.Unmarshal(wOK.Body.Bytes(), &devTok)
	if devTok.AccessToken == "" || devTok.IDToken == "" || devTok.RefreshToken == "" {
		t.Fatalf("expected access_token + id_token + refresh_token, got %+v", devTok)
	}

	// --- Lifecycle 2: DenyDeviceAuthorization -> access_denied ---
	devDeny, err := srv.StartDeviceAuthorization(ctx, DeviceAuthorizationRequest{
		ClientID: "smart-tv-cli",
		Scopes:   []string{"media:play"},
	})
	if err != nil {
		t.Fatalf("StartDeviceAuthorization deny: %v", err)
	}
	if err := srv.DenyDeviceAuthorization(ctx, devDeny.UserCode); err != nil {
		t.Fatalf("DenyDeviceAuthorization: %v", err)
	}
	if status, code := pollDevice(devDeny.DeviceCode); status != 400 || code != "access_denied" {
		t.Fatalf("expected 400 access_denied after user denial, got %d %q", status, code)
	}

	// --- Lifecycle 3: Expiration -> expired_token ---
	devExp, err := srv.StartDeviceAuthorization(ctx, DeviceAuthorizationRequest{
		ClientID: "smart-tv-cli",
		Scopes:   []string{"media:play"},
	})
	if err != nil {
		t.Fatalf("StartDeviceAuthorization expire: %v", err)
	}
	advance(601 * time.Second)
	if status, code := pollDevice(devExp.DeviceCode); status != 400 || code != "expired_token" {
		t.Fatalf("expected 400 expired_token after TTL, got %d %q", status, code)
	}
}

func TestOAuth2DynamicClientRegistrationAndDiscovery(t *testing.T) {
	// 1. When DCR is disabled, registration_endpoint is omitted from discovery and POST /oauth/register returns 403
	srvDisabled, err := NewOAuth2Server(OAuth2ServerConfig{
		Issuer: "https://auth.dcr.example",
	})
	if err != nil {
		t.Fatalf("NewOAuth2Server: %v", err)
	}
	docDisabled := srvDisabled.DiscoveryMetadata()
	if docDisabled.RegistrationEndpoint != "" {
		t.Fatalf("expected RegistrationEndpoint omitted when DCR disabled, got %q", docDisabled.RegistrationEndpoint)
	}
	if !slices.Equal(docDisabled.DPoPSigningAlgValuesSupported, []string{"ES256", "RS256"}) {
		t.Fatalf("unexpected dpop_signing_alg_values_supported: %v", docDisabled.DPoPSigningAlgValuesSupported)
	}

	// 2. Enable DCR with InitialRegistrationToken
	srv, err := NewOAuth2Server(OAuth2ServerConfig{
		Issuer:                          "https://auth.dcr.example",
		DefaultAudience:                 "https://api.dcr.example",
		EnableDynamicClientRegistration: true,
		InitialRegistrationToken:        "initial-registrar-bearer-secret",
	})
	if err != nil {
		t.Fatalf("NewOAuth2Server DCR: %v", err)
	}
	mux := srv.Handler()

	// Discovery JSON check via HTTP GET /.well-known/openid-configuration
	rDisc := httptest.NewRequest(http.MethodGet, "https://auth.dcr.example/.well-known/openid-configuration", nil)
	wDisc := httptest.NewRecorder()
	mux.ServeHTTP(wDisc, rDisc)
	if wDisc.Code != http.StatusOK {
		t.Fatalf("GET /.well-known/openid-configuration failed: %d", wDisc.Code)
	}
	var disc OIDCDiscoveryDocument
	_ = json.Unmarshal(wDisc.Body.Bytes(), &disc)
	if disc.RegistrationEndpoint != "https://auth.dcr.example/oauth/register" ||
		disc.PushedAuthorizationRequestEndpoint != "https://auth.dcr.example/oauth/par" ||
		disc.DeviceAuthorizationEndpoint != "https://auth.dcr.example/oauth/device_authorization" {
		t.Fatalf("unexpected discovery endpoints: %+v", disc)
	}

	// Missing InitialRegistrationToken -> 401
	rUnauth := httptest.NewRequest(http.MethodPost, "https://auth.dcr.example/oauth/register", strings.NewReader(`{"client_name":"Test","redirect_uris":["https://client.example/cb"]}`))
	rUnauth.Header.Set("Content-Type", "application/json")
	wUnauth := httptest.NewRecorder()
	mux.ServeHTTP(wUnauth, rUnauth)
	if wUnauth.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 when InitialRegistrationToken missing, got %d", wUnauth.Code)
	}

	// Invalid redirect_uri -> 400 invalid_redirect_uri
	rBadURI := httptest.NewRequest(http.MethodPost, "https://auth.dcr.example/oauth/register", strings.NewReader(`{"client_name":"Bad","redirect_uris":["http://nonloopback.example/cb"]}`))
	rBadURI.Header.Set("Content-Type", "application/json")
	rBadURI.Header.Set("Authorization", "Bearer initial-registrar-bearer-secret")
	wBadURI := httptest.NewRecorder()
	mux.ServeHTTP(wBadURI, rBadURI)
	if wBadURI.Code != http.StatusBadRequest || !strings.Contains(wBadURI.Body.String(), "invalid_redirect_uri") {
		t.Fatalf("expected 400 invalid_redirect_uri, got %d (%s)", wBadURI.Code, wBadURI.Body.String())
	}

	// Register confidential client -> 201 Created, stores ONLY HashClientSecretSHA256!
	confPayload := `{
		"client_name": "Confidential Partner App",
		"redirect_uris": ["https://partner.example.com/oauth/cb"],
		"grant_types": ["authorization_code", "client_credentials"],
		"token_endpoint_auth_method": "client_secret_basic",
		"scope": "openid partner:sync"
	}`
	rConf := httptest.NewRequest(http.MethodPost, "https://auth.dcr.example/oauth/register", strings.NewReader(confPayload))
	rConf.Header.Set("Content-Type", "application/json")
	rConf.Header.Set("Authorization", "Bearer initial-registrar-bearer-secret")
	wConf := httptest.NewRecorder()
	mux.ServeHTTP(wConf, rConf)
	if wConf.Code != http.StatusCreated {
		t.Fatalf("expected 201 Created for confidential DCR, got %d (%s)", wConf.Code, wConf.Body.String())
	}
	var confReg DynamicClientRegistrationResponse
	_ = json.Unmarshal(wConf.Body.Bytes(), &confReg)
	if confReg.ClientID == "" || confReg.ClientSecret == "" {
		t.Fatalf("expected non-empty client_id and client_secret, got %+v", confReg)
	}
	storedClient, ok := srv.GetClient(confReg.ClientID)
	if !ok || storedClient.Public {
		t.Fatalf("expected registered confidential client in server registry")
	}
	if storedClient.ClientSecretHash != HashClientSecretSHA256(confReg.ClientSecret) {
		t.Fatalf("expected server to store only HashClientSecretSHA256, got %q", storedClient.ClientSecretHash)
	}

	// Authenticate with dynamically issued client_secret on client_credentials grant
	tokResp, err := srv.ExchangeToken(context.Background(), TokenExchangeRequest{
		GrantType:    GrantTypeClientCredentials,
		ClientID:     confReg.ClientID,
		ClientSecret: confReg.ClientSecret,
		Scopes:       []string{"partner:sync"},
	})
	if err != nil || tokResp.AccessToken == "" {
		t.Fatalf("expected dynamically registered confidential client to exchange token, got %v", err)
	}

	// Register public client (token_endpoint_auth_method="none") -> 201 Created, no client_secret
	pubPayload := `{
		"client_name": "Native CLI",
		"redirect_uris": ["http://127.0.0.1:8765/cb"],
		"grant_types": ["authorization_code"],
		"token_endpoint_auth_method": "none",
		"scope": "openid profile"
	}`
	rPub := httptest.NewRequest(http.MethodPost, "https://auth.dcr.example/oauth/register", strings.NewReader(pubPayload))
	rPub.Header.Set("Content-Type", "application/json")
	rPub.Header.Set("Authorization", "Bearer initial-registrar-bearer-secret")
	wPub := httptest.NewRecorder()
	mux.ServeHTTP(wPub, rPub)
	if wPub.Code != http.StatusCreated {
		t.Fatalf("expected 201 Created for public DCR, got %d (%s)", wPub.Code, wPub.Body.String())
	}
	var pubReg DynamicClientRegistrationResponse
	_ = json.Unmarshal(wPub.Body.Bytes(), &pubReg)
	if pubReg.ClientSecret != "" || pubReg.TokenEndpointAuthMethod != "none" {
		t.Fatalf("public DCR client must not receive client_secret: %+v", pubReg)
	}
}

func TestDPoPWebCryptoLiveGoInterop(t *testing.T) {
	ctx := context.Background()
	authn, err := NewAuthenticator(DefaultConfig())
	if err != nil {
		t.Fatalf("NewAuthenticator: %v", err)
	}
	_, err = authn.Register(ctx, RegisterInput{
		Email:       "webcrypto@example.com",
		Username:    "webcryptouser",
		Password:    "WebCrypto-Interop-Pass-2026!",
		Permissions: []string{"orders:read"},
		AutoVerify:  true,
	})
	if err != nil {
		t.Fatalf("Register: %v", err)
	}
	loginRes, err := authn.AuthenticatePassword(ctx, LoginInput{
		Identifier: "webcrypto@example.com",
		Password:   "WebCrypto-Interop-Pass-2026!",
		ClientIP:   "127.0.0.1",
	})
	if err != nil {
		t.Fatalf("AuthenticatePassword: %v", err)
	}

	topMux := http.NewServeMux()
	ts := httptest.NewServer(topMux)
	defer ts.Close()

	srv, err := NewOAuth2Server(OAuth2ServerConfig{
		Issuer:           ts.URL,
		DefaultAudience:  ts.URL + "/api",
		Store:            authn.Store(),
		Hasher:           authn.Hasher(),
		RequireDPoPNonce: true,
		Clients: []OAuthClientConfig{
			{
				ClientID:          "spa-fapi2",
				Public:            true,
				RequireDPoP:       true,
				RequirePAR:        true,
				RedirectURIs:      []string{"http://127.0.0.1:5173/callback"},
				AllowedGrantTypes: []string{GrantTypeAuthorizationCode, GrantTypeRefreshToken},
				AllowedScopes:     []string{"openid", "profile", "orders:read", "offline_access"},
				Audiences:         []string{ts.URL + "/api"},
			},
		},
	})
	if err != nil {
		t.Fatalf("NewOAuth2Server: %v", err)
	}

	oauthHandler := srv.Handler()
	topMux.Handle("/.well-known/", oauthHandler)
	topMux.Handle("/oauth/par", srv.PARHandler())
	topMux.Handle("/oauth/token", srv.TokenHandler())
	topMux.Handle("/oauth/authorize", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		srv.AuthorizeHandler().ServeHTTP(w, r.WithContext(WithPrincipal(r.Context(), loginRes.Principal)))
	}))
	topMux.Handle("/api/orders", srv.DPoPResourceMiddleware(DPoPResourceOptions{
		RequiredIssuer:   ts.URL,
		RequiredAudience: ts.URL + "/api",
		RequiredScopes:   []string{"orders:read"},
		RequireNonce:     true,
	})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p, _ := PrincipalFromContext(r.Context())
		dp, _ := DPoPProofFromContext(r.Context())
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"account_id": p.AccountID,
			"method":     string(p.Method),
			"jkt":        dp.JKT,
		})
	})))

	// Pure-Go RFC 9449 + FAPI 2.0 PAR + PKCE + DPoP-Nonce + Resource Server end-to-end flow (zero sibling dependencies)
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	expectedJKT, err := ComputeJWKThumbprintSHA256(testECPublicJWK(&priv.PublicKey))
	if err != nil {
		t.Fatalf("ComputeJWKThumbprintSHA256: %v", err)
	}
	verifier := "dpop-fapi2-pkce-verifier-0123456789abcdefghijklmnopqrstuvwxyz"
	s256 := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(s256[:])

	parForm := url.Values{
		"client_id":             {"spa-fapi2"},
		"response_type":         {"code"},
		"redirect_uri":          {"http://127.0.0.1:5173/callback"},
		"scope":                 {"openid profile orders:read"},
		"code_challenge":        {challenge},
		"code_challenge_method": {"S256"},
		"state":                 {"state-fapi2-1"},
	}

	// 1. PAR without nonce -> 400 use_dpop_nonce + DPoP-Nonce header
	parProof1 := signTestDPoPES256(t, priv, nil, http.MethodPost, ts.URL+"/oauth/par", time.Now().UTC(), "jti-par-1", "", "", false)
	parReq1, _ := http.NewRequest(http.MethodPost, ts.URL+"/oauth/par", strings.NewReader(parForm.Encode()))
	parReq1.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	parReq1.Header.Set("DPoP", parProof1)
	parResp1, err := ts.Client().Do(parReq1)
	if err != nil {
		t.Fatalf("PAR 1 Do: %v", err)
	}
	_ = parResp1.Body.Close()
	nonce1 := strings.TrimSpace(parResp1.Header.Get("DPoP-Nonce"))
	if parResp1.StatusCode != http.StatusBadRequest || nonce1 == "" {
		t.Fatalf("expected 400 + DPoP-Nonce on initial PAR, got status=%d nonce=%q", parResp1.StatusCode, nonce1)
	}

	// 2. Retry PAR with server-issued DPoP-Nonce -> 201 Created
	parProof2 := signTestDPoPES256(t, priv, nil, http.MethodPost, ts.URL+"/oauth/par", time.Now().UTC(), "jti-par-2", "", nonce1, false)
	parReq2, _ := http.NewRequest(http.MethodPost, ts.URL+"/oauth/par", strings.NewReader(parForm.Encode()))
	parReq2.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	parReq2.Header.Set("DPoP", parProof2)
	parResp2, err := ts.Client().Do(parReq2)
	if err != nil {
		t.Fatalf("PAR 2 Do: %v", err)
	}
	var parOut struct {
		RequestURI string `json:"request_uri"`
	}
	_ = json.NewDecoder(parResp2.Body).Decode(&parOut)
	_ = parResp2.Body.Close()
	if parResp2.StatusCode != http.StatusCreated || parOut.RequestURI == "" {
		t.Fatalf("expected 201 + request_uri on PAR retry, got status=%d out=%+v", parResp2.StatusCode, parOut)
	}

	// 3. Authorize using PAR request_uri -> 302 with authorization code
	noRedir := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	authzURL := ts.URL + "/oauth/authorize?client_id=spa-fapi2&request_uri=" + url.QueryEscape(parOut.RequestURI)
	authzResp, err := noRedir.Get(authzURL)
	if err != nil {
		t.Fatalf("Authorize GET: %v", err)
	}
	_ = authzResp.Body.Close()
	loc, err := url.Parse(authzResp.Header.Get("Location"))
	if err != nil || loc.Query().Get("code") == "" {
		t.Fatalf("expected redirect with code, got status=%d loc=%q", authzResp.StatusCode, authzResp.Header.Get("Location"))
	}
	authCode := loc.Query().Get("code")

	// 4. Token exchange with DPoP proof + nonce -> sender-constrained access token
	tokForm := url.Values{
		"grant_type":    {GrantTypeAuthorizationCode},
		"client_id":     {"spa-fapi2"},
		"code":          {authCode},
		"redirect_uri":  {"http://127.0.0.1:5173/callback"},
		"code_verifier": {verifier},
	}
	tokNonce := strings.TrimSpace(parResp2.Header.Get("DPoP-Nonce"))
	if tokNonce == "" {
		tokNonce = nonce1
	}
	tokProof := signTestDPoPES256(t, priv, nil, http.MethodPost, ts.URL+"/oauth/token", time.Now().UTC(), "jti-tok-1", "", tokNonce, false)
	tokReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/oauth/token", strings.NewReader(tokForm.Encode()))
	tokReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	tokReq.Header.Set("DPoP", tokProof)
	tokResp, err := ts.Client().Do(tokReq)
	if err != nil {
		t.Fatalf("Token Do: %v", err)
	}
	var tokOut struct {
		AccessToken string `json:"access_token"`
		TokenType   string `json:"token_type"`
	}
	_ = json.NewDecoder(tokResp.Body).Decode(&tokOut)
	_ = tokResp.Body.Close()
	if tokResp.StatusCode != http.StatusOK || !strings.EqualFold(tokOut.TokenType, "DPoP") || tokOut.AccessToken == "" {
		t.Fatalf("expected 200 DPoP token, got status=%d out=%+v", tokResp.StatusCode, tokOut)
	}

	// 5. Call DPoP-protected resource server (challenge for resource nonce if required, then 200 OK)
	resNonce := strings.TrimSpace(tokResp.Header.Get("DPoP-Nonce"))
	callOrders := func(jti, n string) (*http.Response, map[string]any) {
		p := signTestDPoPES256(t, priv, nil, http.MethodGet, ts.URL+"/api/orders", time.Now().UTC(), jti, tokOut.AccessToken, n, false)
		r, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/orders", nil)
		r.Header.Set("Authorization", "DPoP "+tokOut.AccessToken)
		r.Header.Set("DPoP", p)
		resp, dErr := ts.Client().Do(r)
		if dErr != nil {
			t.Fatalf("GET /api/orders: %v", dErr)
		}
		var body map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&body)
		_ = resp.Body.Close()
		return resp, body
	}
	resResp, resBody := callOrders("jti-api-1", resNonce)
	if resResp.StatusCode == http.StatusUnauthorized && resResp.Header.Get("DPoP-Nonce") != "" {
		resResp, resBody = callOrders("jti-api-2", resResp.Header.Get("DPoP-Nonce"))
	}
	if resResp.StatusCode != http.StatusOK || resBody["jkt"] != expectedJKT || resBody["account_id"] != loginRes.Principal.AccountID {
		t.Fatalf("expected 200 OK from /api/orders with matching JKT, got status=%d body=%+v", resResp.StatusCode, resBody)
	}
}

func BenchmarkComputeJWKThumbprintSHA256(b *testing.B) {
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		b.Fatalf("GenerateKey: %v", err)
	}
	jwkMap := testECPublicJWK(&priv.PublicKey)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		jkt, err := ComputeJWKThumbprintSHA256(jwkMap)
		if err != nil || jkt == "" {
			b.Fatalf("ComputeJWKThumbprintSHA256: %v", err)
		}
	}
}

func BenchmarkVerifyDPoPProofES256(b *testing.B) {
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		b.Fatalf("GenerateKey: %v", err)
	}
	expectedJKT, err := ComputeJWKThumbprintSHA256(testECPublicJWK(&priv.PublicKey))
	if err != nil {
		b.Fatalf("ComputeJWKThumbprintSHA256: %v", err)
	}
	fixedNow := time.Date(2026, 11, 14, 15, 0, 0, 0, time.UTC)
	secret := []byte("rawgo-dpop-bench-nonce-secret-32b")
	nonce, err := IssueDPoPNonce(secret, fixedNow)
	if err != nil {
		b.Fatalf("IssueDPoPNonce: %v", err)
	}
	accessTok := "eyJhbGciOiJFUzI1NiIsInR5cCI6ImF0K2p3dCJ9.bench.sig"
	proof := signTestDPoPES256(
		b,
		priv,
		nil,
		http.MethodGet,
		"https://api.rawgo.example/v1/portfolio",
		fixedNow,
		"bench-jti-0001",
		accessTok,
		nonce,
		false,
	)
	req := httptest.NewRequest(http.MethodGet, "https://api.rawgo.example/v1/portfolio?page=1", nil)
	req.Header.Set("DPoP", proof)
	opts := DPoPVerifyOptions{
		ExpectedMethod:      http.MethodGet,
		ExpectedHTU:         "https://api.rawgo.example/v1/portfolio",
		ExpectedAccessToken: accessTok,
		ExpectedJKT:         expectedJKT,
		RequireNonce:        true,
		NonceSecret:         secret,
		DisableReplayCache:  true,
		Now:                 func() time.Time { return fixedNow },
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		claims, err := VerifyDPoPProof(req, opts)
		if err != nil || claims.JKT != expectedJKT {
			b.Fatalf("VerifyDPoPProof failed: %v", err)
		}
	}
}
