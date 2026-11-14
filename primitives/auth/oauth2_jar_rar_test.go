package auth

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

var (
	sharedJARRSAMu   sync.Once
	sharedJARRSAPriv *rsa.PrivateKey
	sharedJARRSAErr  error
)

func getSharedJARRSAKey(tb testing.TB) *rsa.PrivateKey {
	tb.Helper()
	sharedJARRSAMu.Do(func() {
		sharedJARRSAPriv, sharedJARRSAErr = rsa.GenerateKey(rand.Reader, 2048)
	})
	if sharedJARRSAErr != nil {
		tb.Fatalf("rsa.GenerateKey: %v", sharedJARRSAErr)
	}
	return sharedJARRSAPriv
}

func jarECPublicJWK(pub *ecdsa.PublicKey, kid string) map[string]any {
	var xBuf, yBuf [32]byte
	pub.X.FillBytes(xBuf[:])
	pub.Y.FillBytes(yBuf[:])
	jwk := map[string]any{
		"kty": "EC",
		"crv": "P-256",
		"use": "sig",
		"x":   base64.RawURLEncoding.EncodeToString(xBuf[:]),
		"y":   base64.RawURLEncoding.EncodeToString(yBuf[:]),
	}
	if kid != "" {
		jwk["kid"] = kid
	}
	return jwk
}

func jarRSAPublicJWK(pub *rsa.PublicKey, kid string) map[string]any {
	eBig := big.NewInt(int64(pub.E))
	jwk := map[string]any{
		"kty": "RSA",
		"use": "sig",
		"n":   base64.RawURLEncoding.EncodeToString(pub.N.Bytes()),
		"e":   base64.RawURLEncoding.EncodeToString(eBig.Bytes()),
	}
	if kid != "" {
		jwk["kid"] = kid
	}
	return jwk
}

func jarEd25519PublicJWK(pub ed25519.PublicKey, kid string) map[string]any {
	jwk := map[string]any{
		"kty": "OKP",
		"crv": "Ed25519",
		"use": "sig",
		"x":   base64.RawURLEncoding.EncodeToString(pub),
	}
	if kid != "" {
		jwk["kid"] = kid
	}
	return jwk
}

func signJARRequestJWT(tb testing.TB, alg, typ, kid string, signer any, claims map[string]any) string {
	tb.Helper()
	hdr := map[string]any{"alg": alg}
	if typ != "" {
		hdr["typ"] = typ
	}
	if kid != "" {
		hdr["kid"] = kid
	}
	return signJARCustomHeaderJWT(tb, hdr, signer, claims)
}

func signJARCustomHeaderJWT(tb testing.TB, hdr map[string]any, signer any, claims map[string]any) string {
	tb.Helper()
	hdrJSON, err := json.Marshal(hdr)
	if err != nil {
		tb.Fatalf("marshal JAR header: %v", err)
	}
	claimsJSON, err := json.Marshal(claims)
	if err != nil {
		tb.Fatalf("marshal JAR claims: %v", err)
	}
	hEnc := base64.RawURLEncoding.EncodeToString(hdrJSON)
	pEnc := base64.RawURLEncoding.EncodeToString(claimsJSON)
	signingInput := hEnc + "." + pEnc

	alg, _ := hdr["alg"].(string)
	switch alg {
	case "ES256":
		priv := signer.(*ecdsa.PrivateKey)
		digest := sha256.Sum256([]byte(signingInput))
		rInt, sInt, err := ecdsa.Sign(rand.Reader, priv, digest[:])
		if err != nil {
			tb.Fatalf("ecdsa.Sign JAR: %v", err)
		}
		var sig [64]byte
		rInt.FillBytes(sig[:32])
		sInt.FillBytes(sig[32:])
		return signingInput + "." + base64.RawURLEncoding.EncodeToString(sig[:])

	case "RS256":
		priv := signer.(*rsa.PrivateKey)
		digest := sha256.Sum256([]byte(signingInput))
		sig, err := rsa.SignPKCS1v15(rand.Reader, priv, crypto.SHA256, digest[:])
		if err != nil {
			tb.Fatalf("rsa.SignPKCS1v15 JAR: %v", err)
		}
		return signingInput + "." + base64.RawURLEncoding.EncodeToString(sig)

	case "EdDSA":
		priv := signer.(ed25519.PrivateKey)
		sig := ed25519.Sign(priv, []byte(signingInput))
		return signingInput + "." + base64.RawURLEncoding.EncodeToString(sig)

	case "HS256":
		secret := signer.([]byte)
		mac := hmac.New(sha256.New, secret)
		_, _ = mac.Write([]byte(signingInput))
		return signingInput + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))

	case "none":
		if sigStr, ok := signer.(string); ok && sigStr != "" {
			return signingInput + "." + sigStr
		}
		return signingInput + "."

	default:
		tb.Fatalf("unsupported test JAR signing alg %q", alg)
		return ""
	}
}

func signClientAssertionEdDSA(tb testing.TB, key ed25519.PrivateKey, kid, clientID, audience, jti string, now time.Time) string {
	tb.Helper()
	hdr := map[string]any{"alg": "EdDSA", "typ": "JWT"}
	if kid != "" {
		hdr["kid"] = kid
	}
	return signJARCustomHeaderJWT(tb, hdr, key, map[string]any{
		"iss": clientID,
		"sub": clientID,
		"aud": audience,
		"jti": jti,
		"iat": now.Unix(),
		"exp": now.Add(2 * time.Minute).Unix(),
	})
}

func signDPoPProofES256ForJARTest(
	tb testing.TB,
	key *ecdsa.PrivateKey,
	htm, htu string,
	now time.Time,
	jti, accessToken, nonce string,
) string {
	tb.Helper()
	hdr := map[string]any{
		"typ": "dpop+jwt",
		"alg": "ES256",
		"jwk": ecdsaPublicJWK(key.PublicKey),
	}
	claims := map[string]any{
		"jti": jti,
		"htm": htm,
		"htu": htu,
		"iat": now.Unix(),
	}
	if accessToken != "" {
		claims["ath"] = ComputeDPoPATH(accessToken)
	}
	if nonce != "" {
		claims["nonce"] = nonce
	}
	return signJARCustomHeaderJWT(tb, hdr, key, claims)
}

// ============================================================================
// 1. RFC 9101 JAR Unit & Security Negative Tests
// ============================================================================

func TestJARAsymmetricJWKSAndSecurityNegatives(t *testing.T) {
	now := time.Date(2026, 11, 14, 15, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }

	// Verify RFC 8037 Appendix A.3 official Ed25519 JWK Thumbprint vector.
	rfc8037OKP := map[string]any{
		"kty": "OKP",
		"crv": "Ed25519",
		"x":   "11qYAYKxCrfVS_7TyWQHOg7hcvPapiMlrwIaaPcHURo",
	}
	gotOKPJKT, err := ComputeJWKThumbprintSHA256(rfc8037OKP)
	if err != nil {
		t.Fatalf("ComputeJWKThumbprintSHA256(OKP): %v", err)
	}
	if gotOKPJKT != "kPrK_qmxVWaYVA9wwBF6Iuo3vVzz7TxHCTwXBygrS4k" {
		t.Fatalf("RFC 8037 Ed25519 thumbprint mismatch: got %q", gotOKPJKT)
	}

	ecKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("ecdsa.GenerateKey: %v", err)
	}
	wrongECKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("ecdsa.GenerateKey wrong: %v", err)
	}
	rsaKey := getSharedJARRSAKey(t)
	edPub, edPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("ed25519.GenerateKey: %v", err)
	}
	_, wrongEdPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("ed25519.GenerateKey wrong: %v", err)
	}

	pkceChallenge := ComputePKCES256Challenge("jar_unit_pkce_verifier_0123456789_abcdefghijklmnop")
	issuer := "https://auth.jar-unit.example"

	srv, err := NewOAuth2Server(OAuth2ServerConfig{
		Issuer:                             issuer,
		DefaultAudience:                    "https://api.jar-unit.example",
		AuthorizationDetailsTypesSupported: []string{"payment_initiation", "fx_quote"},
		Clock:                              clock,
		Clients: []OAuthClientConfig{
			{
				ClientID:     "jar-multi-alg-client",
				Public:       true,
				RedirectURIs: []string{"https://app.jar-unit.example/cb"},
				AllowedGrantTypes: []string{
					GrantTypeAuthorizationCode,
					GrantTypeRefreshToken,
				},
				AllowedScopes: []string{"openid", "profile", "payments:write"},
				JWKS: []map[string]any{
					jarECPublicJWK(&ecKey.PublicKey, "ec-k1"),
					jarRSAPublicJWK(&rsaKey.PublicKey, "rsa-k1"),
					jarEd25519PublicJWK(edPub, "ed-k1"),
				},
			},
			{
				ClientID:                "jar-pinned-eddsa-client",
				Public:                  true,
				RequestObjectSigningAlg: "EdDSA",
				RedirectURIs:            []string{"https://app.jar-unit.example/cb"},
				AllowedGrantTypes:       []string{GrantTypeAuthorizationCode},
				AllowedScopes:           []string{"openid"},
				JWKS: []map[string]any{
					jarECPublicJWK(&ecKey.PublicKey, "ec-k1"),
					jarEd25519PublicJWK(edPub, "ed-k1"),
				},
			},
			{
				ClientID:                "secret-only-no-jwks",
				ClientSecretHash:        HashClientSecretSHA256("super-secret-value-123"),
				TokenEndpointAuthMethod: "client_secret_basic",
				RedirectURIs:            []string{"https://app.jar-unit.example/cb"},
				AllowedGrantTypes:       []string{GrantTypeAuthorizationCode},
				AllowedScopes:           []string{"openid"},
			},
		},
	})
	if err != nil {
		t.Fatalf("NewOAuth2Server: %v", err)
	}

	// Reject registering a client JWKS containing private key material ("d") or unsupported signing alg.
	badPrivJWK := jarEd25519PublicJWK(edPub, "bad-priv")
	badPrivJWK["d"] = base64.RawURLEncoding.EncodeToString(edPriv.Seed())
	if err := srv.RegisterClient(OAuthClientConfig{
		ClientID:          "bad-priv-jwk-client",
		Public:            true,
		RedirectURIs:      []string{"https://app.jar-unit.example/cb"},
		AllowedGrantTypes: []string{GrantTypeAuthorizationCode},
		JWKS:              []map[string]any{badPrivJWK},
	}); !errors.Is(err, ErrInvalidClientMetadata) {
		t.Fatalf("expected ErrInvalidClientMetadata for private JWK member 'd', got %v", err)
	}
	if err := srv.RegisterClient(OAuthClientConfig{
		ClientID:                "bad-alg-client",
		Public:                  true,
		RequestObjectSigningAlg: "HS256",
		RedirectURIs:            []string{"https://app.jar-unit.example/cb"},
		AllowedGrantTypes:       []string{GrantTypeAuthorizationCode},
		JWKS:                    []map[string]any{jarECPublicJWK(&ecKey.PublicKey, "ec-k1")},
	}); !errors.Is(err, ErrInvalidClientMetadata) {
		t.Fatalf("expected ErrInvalidClientMetadata for symmetric RequestObjectSigningAlg HS256, got %v", err)
	}

	baseClaims := func(jti string) map[string]any {
		return map[string]any{
			"iss":                   "jar-multi-alg-client",
			"aud":                   issuer,
			"client_id":             "jar-multi-alg-client",
			"response_type":         "code",
			"redirect_uri":          "https://app.jar-unit.example/cb",
			"scope":                 "openid payments:write",
			"state":                 "st-jar-1",
			"nonce":                 "nn-jar-1",
			"code_challenge":        pkceChallenge,
			"code_challenge_method": "S256",
			"jti":                   jti,
			"iat":                   now.Unix(),
			"nbf":                   now.Add(-5 * time.Second).Unix(),
			"exp":                   now.Add(5 * time.Minute).Unix(),
		}
	}

	// 1. Positive verification across ES256, RS256, and EdDSA + typ "oauth-authz-req+jwt", "application/oauth-authz-req+jwt", and "JWT"
	positiveCases := []struct {
		name   string
		alg    string
		typ    string
		kid    string
		signer any
		aud    any
	}{
		{"ES256 oauth-authz-req+jwt", "ES256", "oauth-authz-req+jwt", "ec-k1", ecKey, issuer},
		{"ES256 application/oauth-authz-req+jwt", "ES256", "application/oauth-authz-req+jwt", "ec-k1", ecKey, []string{"https://secondary.example", issuer}},
		{"ES256 JWT", "ES256", "JWT", "ec-k1", ecKey, issuer},
		{"RS256 oauth-authz-req+jwt", "RS256", "oauth-authz-req+jwt", "rsa-k1", rsaKey, issuer},
		{"RS256 JWT", "RS256", "JWT", "rsa-k1", rsaKey, issuer},
		{"EdDSA oauth-authz-req+jwt", "EdDSA", "oauth-authz-req+jwt", "ed-k1", edPriv, issuer},
		{"EdDSA JWT", "EdDSA", "JWT", "ed-k1", edPriv, issuer},
	}
	for i, tc := range positiveCases {
		cl := baseClaims(fmt.Sprintf("pos-jti-%d", i))
		cl["aud"] = tc.aud
		cl["login_hint"] = "secret-hint@example.com"
		cl["client_notification_token"] = "secret_notif_token_0123456789"
		rawJWT := signJARRequestJWT(t, tc.alg, tc.typ, tc.kid, tc.signer, cl)

		verified, err := srv.VerifyAuthorizationRequestObject(rawJWT, "jar-multi-alg-client")
		if err != nil {
			t.Fatalf("%s failed verification: %v", tc.name, err)
		}
		if verified.ClientID != "jar-multi-alg-client" || verified.RedirectURI != "https://app.jar-unit.example/cb" || verified.State != "st-jar-1" {
			t.Fatalf("%s unexpected claims: %+v", tc.name, verified)
		}
		// Ensure String() / GoString() redact sensitive hints and notification tokens.
		if strings.Contains(verified.String(), "secret-hint") || strings.Contains(verified.GoString(), "secret_notif_token") {
			t.Fatalf("AuthorizationRequestClaims leaked sensitive fields in String/GoString: %s", verified.String())
		}
	}

	// Verify algorithm pinning on jar-pinned-eddsa-client: EdDSA succeeds, ES256 (even with valid key in JWKS) fails!
	pinnedOK := signJARRequestJWT(t, "EdDSA", "oauth-authz-req+jwt", "ed-k1", edPriv, map[string]any{
		"iss": "jar-pinned-eddsa-client",
		"aud": issuer,
		"iat": now.Unix(),
		"exp": now.Add(2 * time.Minute).Unix(),
	})
	if _, err := srv.VerifyAuthorizationRequestObject(pinnedOK, "jar-pinned-eddsa-client"); err != nil {
		t.Fatalf("expected EdDSA JAR to verify for jar-pinned-eddsa-client, got %v", err)
	}
	pinnedWrongAlg := signJARRequestJWT(t, "ES256", "oauth-authz-req+jwt", "ec-k1", ecKey, map[string]any{
		"iss": "jar-pinned-eddsa-client",
		"aud": issuer,
		"iat": now.Unix(),
		"exp": now.Add(2 * time.Minute).Unix(),
	})
	if _, err := srv.VerifyAuthorizationRequestObject(pinnedWrongAlg, "jar-pinned-eddsa-client"); !errors.Is(err, ErrInvalidRequestObject) {
		t.Fatalf("expected ES256 JAR to fail for EdDSA-pinned client, got %v", err)
	}

	// 2. Comprehensive Security Negative Tests
	// 2a. alg: "none" (both empty signature segment and forged non-empty 3rd segment)
	noneEmpty := signJARRequestJWT(t, "none", "oauth-authz-req+jwt", "", "", baseClaims("neg-none-1"))
	if _, err := srv.VerifyAuthorizationRequestObject(noneEmpty, "jar-multi-alg-client"); !errors.Is(err, ErrInvalidRequestObject) {
		t.Fatalf("SECURITY FAILURE: alg=none (empty sig) was not rejected: %v", err)
	}
	noneForged := signJARRequestJWT(t, "none", "oauth-authz-req+jwt", "", "e30", baseClaims("neg-none-2"))
	if _, err := srv.VerifyAuthorizationRequestObject(noneForged, "jar-multi-alg-client"); !errors.Is(err, ErrInvalidRequestObject) {
		t.Fatalf("SECURITY FAILURE: alg=none (non-empty sig) was not rejected: %v", err)
	}

	// 2b. Symmetric HS256 algorithm confusion (using public JWK bytes or client secret)
	pubJWKBytes, _ := json.Marshal(jarECPublicJWK(&ecKey.PublicKey, "ec-k1"))
	hs256Confused := signJARRequestJWT(t, "HS256", "oauth-authz-req+jwt", "ec-k1", pubJWKBytes, baseClaims("neg-hs256-1"))
	if _, err := srv.VerifyAuthorizationRequestObject(hs256Confused, "jar-multi-alg-client"); !errors.Is(err, ErrInvalidRequestObject) {
		t.Fatalf("SECURITY FAILURE: symmetric HS256 key confusion was not rejected: %v", err)
	}
	hs256SecretClient := signJARRequestJWT(t, "HS256", "JWT", "", []byte("super-secret-value-123"), map[string]any{
		"iss": "secret-only-no-jwks",
		"aud": issuer,
		"iat": now.Unix(),
		"exp": now.Add(time.Minute).Unix(),
	})
	if _, err := srv.VerifyAuthorizationRequestObject(hs256SecretClient, "secret-only-no-jwks"); !errors.Is(err, ErrInvalidRequestObject) {
		t.Fatalf("SECURITY FAILURE: HS256 with client secret was not rejected: %v", err)
	}

	// 2c. Unsupported critical header ("crit") & wrong JOSE "typ"
	critJWT := signJARCustomHeaderJWT(t, map[string]any{
		"alg":  "ES256",
		"typ":  "oauth-authz-req+jwt",
		"kid":  "ec-k1",
		"crit": []string{"b64"},
	}, ecKey, baseClaims("neg-crit"))
	if _, err := srv.VerifyAuthorizationRequestObject(critJWT, "jar-multi-alg-client"); !errors.Is(err, ErrInvalidRequestObject) {
		t.Fatalf("expected unsupported crit header rejection, got %v", err)
	}
	wrongTypJWT := signJARRequestJWT(t, "ES256", "dpop+jwt", "ec-k1", ecKey, baseClaims("neg-typ"))
	if _, err := srv.VerifyAuthorizationRequestObject(wrongTypJWT, "jar-multi-alg-client"); !errors.Is(err, ErrInvalidRequestObject) {
		t.Fatalf("expected wrong typ=dpop+jwt rejection, got %v", err)
	}

	// 2d. Wrong key, unknown kid, tampered signature, and tampered payload
	wrongECJWT := signJARRequestJWT(t, "ES256", "oauth-authz-req+jwt", "ec-k1", wrongECKey, baseClaims("neg-wrong-ec"))
	if _, err := srv.VerifyAuthorizationRequestObject(wrongECJWT, "jar-multi-alg-client"); !errors.Is(err, ErrInvalidRequestObject) {
		t.Fatalf("expected wrong EC key rejection, got %v", err)
	}
	wrongEdJWT := signJARRequestJWT(t, "EdDSA", "oauth-authz-req+jwt", "ed-k1", wrongEdPriv, baseClaims("neg-wrong-ed"))
	if _, err := srv.VerifyAuthorizationRequestObject(wrongEdJWT, "jar-multi-alg-client"); !errors.Is(err, ErrInvalidRequestObject) {
		t.Fatalf("expected wrong Ed25519 key rejection, got %v", err)
	}
	unknownKidJWT := signJARRequestJWT(t, "ES256", "oauth-authz-req+jwt", "nonexistent-kid", ecKey, baseClaims("neg-kid"))
	if _, err := srv.VerifyAuthorizationRequestObject(unknownKidJWT, "jar-multi-alg-client"); !errors.Is(err, ErrInvalidRequestObject) {
		t.Fatalf("expected unknown kid rejection, got %v", err)
	}

	validForTamper := signJARRequestJWT(t, "ES256", "oauth-authz-req+jwt", "ec-k1", ecKey, baseClaims("neg-tamper"))
	seg := strings.Split(validForTamper, ".")
	sigRaw, _ := base64.RawURLEncoding.DecodeString(seg[2])
	sigRaw[0] ^= 0xff
	tamperedSigJWT := seg[0] + "." + seg[1] + "." + base64.RawURLEncoding.EncodeToString(sigRaw)
	if _, err := srv.VerifyAuthorizationRequestObject(tamperedSigJWT, "jar-multi-alg-client"); !errors.Is(err, ErrInvalidRequestObject) {
		t.Fatalf("expected tampered signature rejection, got %v", err)
	}
	tamperedClaims := baseClaims("neg-tamper")
	tamperedClaims["scope"] = "openid profile payments:write"
	tamperedPayloadBytes, _ := json.Marshal(tamperedClaims)
	tamperedPayloadJWT := seg[0] + "." + base64.RawURLEncoding.EncodeToString(tamperedPayloadBytes) + "." + seg[2]
	if _, err := srv.VerifyAuthorizationRequestObject(tamperedPayloadJWT, "jar-multi-alg-client"); !errors.Is(err, ErrInvalidRequestObject) {
		t.Fatalf("expected tampered payload rejection, got %v", err)
	}

	// 2e. Claim & protocol invariant failures
	claimFailureCases := []struct {
		name           string
		mutate         func(m map[string]any)
		expectedClient string
	}{
		{
			name:           "missing iss",
			mutate:         func(m map[string]any) { delete(m, "iss") },
			expectedClient: "jar-multi-alg-client",
		},
		{
			name:           "inner iss != client_id",
			mutate:         func(m map[string]any) { m["client_id"] = "jar-pinned-eddsa-client" },
			expectedClient: "jar-multi-alg-client",
		},
		{
			name:           "outer client_id != iss",
			mutate:         func(_ map[string]any) {},
			expectedClient: "jar-pinned-eddsa-client",
		},
		{
			name:           "missing aud",
			mutate:         func(m map[string]any) { delete(m, "aud") },
			expectedClient: "jar-multi-alg-client",
		},
		{
			name:           "wrong string aud != server.Issuer",
			mutate:         func(m map[string]any) { m["aud"] = "https://wrong-issuer.example" },
			expectedClient: "jar-multi-alg-client",
		},
		{
			name:           "wrong array aud excluding server.Issuer",
			mutate:         func(m map[string]any) { m["aud"] = []string{"https://other1.example", "https://other2.example"} },
			expectedClient: "jar-multi-alg-client",
		},
		{
			name:           "missing exp",
			mutate:         func(m map[string]any) { delete(m, "exp") },
			expectedClient: "jar-multi-alg-client",
		},
		{
			name:           "expired exp",
			mutate:         func(m map[string]any) { m["exp"] = now.Add(-1 * time.Second).Unix() },
			expectedClient: "jar-multi-alg-client",
		},
		{
			name: "excessive lifetime exp - iat > 3600s (from now)",
			mutate: func(m map[string]any) {
				m["iat"] = now.Unix()
				m["exp"] = now.Add(3601 * time.Second).Unix()
			},
			expectedClient: "jar-multi-alg-client",
		},
		{
			name: "excessive lifetime exp - iat > 3600s (backdated iat within age window)",
			mutate: func(m map[string]any) {
				m["iat"] = now.Add(-600 * time.Second).Unix()
				m["exp"] = now.Add(3100 * time.Second).Unix() // exp - iat == 3700s > 3600s
			},
			expectedClient: "jar-multi-alg-client",
		},
		{
			name:           "stale iat (> 900s old)",
			mutate:         func(m map[string]any) { m["iat"] = now.Add(-901 * time.Second).Unix() },
			expectedClient: "jar-multi-alg-client",
		},
		{
			name: "future iat beyond clock skew",
			mutate: func(m map[string]any) {
				m["iat"] = now.Add(2 * time.Minute).Unix()
				m["exp"] = now.Add(5 * time.Minute).Unix()
			},
			expectedClient: "jar-multi-alg-client",
		},
		{
			name:           "future nbf beyond clock skew",
			mutate:         func(m map[string]any) { m["nbf"] = now.Add(2 * time.Minute).Unix() },
			expectedClient: "jar-multi-alg-client",
		},
		{
			name:           "nested request inside JAR payload (RFC 9101 §5)",
			mutate:         func(m map[string]any) { m["request"] = "eyJhbGciOiJub25lIn0.e30." },
			expectedClient: "jar-multi-alg-client",
		},
		{
			name:           "nested request_uri inside JAR payload (RFC 9101 §5)",
			mutate:         func(m map[string]any) { m["request_uri"] = "urn:ietf:params:oauth:request_uri:nested" },
			expectedClient: "jar-multi-alg-client",
		},
	}

	for idx, tc := range claimFailureCases {
		cl := baseClaims(fmt.Sprintf("neg-claim-%d", idx))
		tc.mutate(cl)
		badJWT := signJARRequestJWT(t, "ES256", "oauth-authz-req+jwt", "ec-k1", ecKey, cl)
		if _, err := srv.VerifyAuthorizationRequestObject(badJWT, tc.expectedClient); !errors.Is(err, ErrInvalidRequestObject) {
			t.Fatalf("%s: expected ErrInvalidRequestObject, got %v", tc.name, err)
		}
	}

	// 2f. Single-use jti replay protection
	replayClaims := baseClaims("jti-single-use-99")
	replayJWT := signJARRequestJWT(t, "EdDSA", "oauth-authz-req+jwt", "ed-k1", edPriv, replayClaims)
	if _, err := srv.VerifyAuthorizationRequestObject(replayJWT, "jar-multi-alg-client"); err != nil {
		t.Fatalf("first presentation of JAR jti failed: %v", err)
	}
	if _, err := srv.VerifyAuthorizationRequestObject(replayJWT, "jar-multi-alg-client"); !errors.Is(err, ErrInvalidRequestObject) {
		t.Fatalf("replayed JAR jti should fail with ErrInvalidRequestObject, got %v", err)
	}

	// 2g. Unregistered redirect_uri inside a cryptographically valid JAR fails Authorize & PushAuthorizationRequest
	unregClaims := baseClaims("jti-unreg-redir")
	unregClaims["redirect_uri"] = "https://attacker.evil.example/steal-code"
	unregJAR := signJARRequestJWT(t, "ES256", "oauth-authz-req+jwt", "ec-k1", ecKey, unregClaims)
	if _, err := srv.Authorize(context.Background(), AuthorizeCodeRequest{
		ClientID:      "jar-multi-alg-client",
		AccountID:     "acct-test-1",
		RequestObject: unregJAR,
	}); !errors.Is(err, ErrInvalidRedirectURI) {
		t.Fatalf("expected ErrInvalidRedirectURI from Authorize for unregistered JAR redirect_uri, got %v", err)
	}
	unregClaims["jti"] = "jti-unreg-redir-par"
	unregPARJAR := signJARRequestJWT(t, "ES256", "oauth-authz-req+jwt", "ec-k1", ecKey, unregClaims)
	if _, err := srv.PushAuthorizationRequest(context.Background(), PushedAuthorizationRequest{
		ClientID:      "jar-multi-alg-client",
		RequestObject: unregPARJAR,
	}); !errors.Is(err, ErrInvalidRedirectURI) {
		t.Fatalf("expected ErrInvalidRedirectURI from PushAuthorizationRequest for unregistered JAR redirect_uri, got %v", err)
	}
}

// ============================================================================
// 2. RFC 9101 End-to-End HTTP Flows (/oauth/par, /oauth/authorize, /oauth/bc-authorize),
//    RequireSignedRequestObject Enforcement, and Discovery Metadata
// ============================================================================

func TestJAREndToEndHTTPFlowsPolicyAndDiscovery(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 11, 14, 16, 0, 0, 0, time.UTC)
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

	pki := newTestPKIBundle(t, now)
	cibaLeaf := pki.issueClientCert(
		t,
		301,
		pkix.Name{CommonName: "ciba-jar.bank.example"},
		[]string{"ciba-jar.bank.example"},
		nil,
		nil,
		nil,
		now.Add(-time.Hour),
		now.Add(12*time.Hour),
	)

	ecKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("ecdsa.GenerateKey: %v", err)
	}
	rsaKey := getSharedJARRSAKey(t)
	edPub, edPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("ed25519.GenerateKey: %v", err)
	}

	authCfg := DefaultConfig()
	authCfg.Clock = clock
	authn, err := NewAuthenticator(authCfg)
	if err != nil {
		t.Fatalf("NewAuthenticator: %v", err)
	}
	regUser, err := authn.Register(ctx, RegisterInput{
		Email:       "jar.user@bank.example",
		Username:    "jaruser",
		DisplayName: "JAR Tester",
		Password:    "JAR-FAPI2-Strong-Pass-2026!",
		Permissions: []string{"accounts:read", "payments:initiate"},
		AutoVerify:  true,
	})
	if err != nil {
		t.Fatalf("Register user: %v", err)
	}
	loginRes, err := authn.AuthenticatePassword(ctx, LoginInput{
		Identifier: "jar.user@bank.example",
		Password:   "JAR-FAPI2-Strong-Pass-2026!",
		ClientIP:   "127.0.0.1",
	})
	if err != nil {
		t.Fatalf("AuthenticatePassword: %v", err)
	}

	issuer := "https://auth.fapi-jar.example"
	srv, err := NewOAuth2Server(OAuth2ServerConfig{
		Issuer:                             issuer,
		DefaultAudience:                    "https://api.fapi-jar.example",
		Store:                              authn.Store(),
		Hasher:                             authn.Hasher(),
		TrustedClientCAs:                   pki.caPool,
		EnableDynamicClientRegistration:    true,
		AuthorizationDetailsTypesSupported: []string{"payment_initiation", "account_information"},
		Clock:                              clock,
		Clients: []OAuthClientConfig{
			{
				// Inline /oauth/authorize ES256 client with per-client RequireSignedRequestObject
				ClientID:                   "fapi-inline-es256",
				Public:                     true,
				RequireSignedRequestObject: true,
				RequestObjectSigningAlg:    "ES256",
				RedirectURIs:               []string{"https://spa.fapi-jar.example/cb"},
				AllowedGrantTypes:          []string{GrantTypeAuthorizationCode, GrantTypeRefreshToken},
				AllowedScopes:              []string{"openid", "profile", "accounts:read", "payments:initiate"},
				JWKS:                       []map[string]any{jarECPublicJWK(&ecKey.PublicKey, "es256-1")},
			},
			{
				// Confidential EdDSA private_key_jwt + PAR + RequireSignedRequestObject client
				ClientID:                   "fapi-par-eddsa",
				TokenEndpointAuthMethod:    ClientAuthPrivateKeyJWT,
				RequirePAR:                 true,
				RequireSignedRequestObject: true,
				RequestObjectSigningAlg:    "EdDSA",
				RedirectURIs:               []string{"https://app.fapi-jar.example/cb"},
				AllowedGrantTypes:          []string{GrantTypeAuthorizationCode, GrantTypeRefreshToken},
				AllowedScopes:              []string{"openid", "profile", "accounts:read", "payments:initiate"},
				JWKS:                       []map[string]any{jarEd25519PublicJWK(edPub, "eddsa-1")},
			},
			{
				// Confidential mTLS + RS256 signed CIBA client
				ClientID:                              "fapi-ciba-rs256",
				TokenEndpointAuthMethod:               ClientAuthTLSClientAuth,
				TLSClientAuthSANDNS:                   "ciba-jar.bank.example",
				TLSClientCertificateBoundAccessTokens: true,
				BackchannelTokenDeliveryMode:          CIBADeliveryPoll,
				RequireSignedRequestObject:            true,
				RequestObjectSigningAlg:               "RS256",
				AllowedGrantTypes:                     []string{GrantTypeCIBA, GrantTypeRefreshToken},
				AllowedScopes:                         []string{"openid", "payments:initiate"},
				JWKS:                                  []map[string]any{jarRSAPublicJWK(&rsaKey.PublicKey, "rs256-1")},
			},
			{
				// Ordinary non-JAR client on the same server (RequireSignedRequestObject == false)
				ClientID:          "plain-pkce-client",
				Public:            true,
				RedirectURIs:      []string{"https://plain.fapi-jar.example/cb"},
				AllowedGrantTypes: []string{GrantTypeAuthorizationCode},
				AllowedScopes:     []string{"openid", "accounts:read"},
			},
		},
	})
	if err != nil {
		t.Fatalf("NewOAuth2Server: %v", err)
	}
	mux := srv.Handler()

	// 1. Discovery metadata checks (default, server-wide RequireSignedRequestObject, and DisableRequestObject)
	for _, endpoint := range []string{"/.well-known/openid-configuration", "/.well-known/oauth-authorization-server"} {
		rDisc := httptest.NewRequest(http.MethodGet, issuer+endpoint, nil)
		wDisc := httptest.NewRecorder()
		mux.ServeHTTP(wDisc, rDisc)
		if wDisc.Code != http.StatusOK {
			t.Fatalf("GET %s expected 200 OK, got %d", endpoint, wDisc.Code)
		}
		var doc OIDCDiscoveryDocument
		if err := json.Unmarshal(wDisc.Body.Bytes(), &doc); err != nil {
			t.Fatalf("unmarshal discovery %s: %v", endpoint, err)
		}
		if !doc.RequestParameterSupported || !doc.RequestURIParameterSupported || doc.RequireSignedRequestObject {
			t.Fatalf("unexpected JAR discovery flags on %s: %+v", endpoint, doc)
		}
		if !slices.Equal(doc.RequestObjectSigningAlgValuesSupported, []string{"ES256", "RS256", "EdDSA"}) {
			t.Fatalf("unexpected request_object_signing_alg_values_supported: %v", doc.RequestObjectSigningAlgValuesSupported)
		}
		if !slices.Equal(doc.AuthorizationDetailsTypesSupported, []string{"payment_initiation", "account_information"}) {
			t.Fatalf("unexpected authorization_details_types_supported: %v", doc.AuthorizationDetailsTypesSupported)
		}
	}

	// 2. Inline JAR over GET /oauth/authorize + per-client RequireSignedRequestObject enforcement
	pkceInline := "inline_jar_pkce_verifier_0123456789_abcdefghijklmnopqrstuv"
	// 2a. Unsigned request for fapi-inline-es256 MUST fail with 400 invalid_request_object
	unsignedAuthorize := url.Values{
		"client_id":             {"fapi-inline-es256"},
		"response_type":         {"code"},
		"redirect_uri":          {"https://spa.fapi-jar.example/cb"},
		"scope":                 {"openid accounts:read"},
		"code_challenge":        {ComputePKCES256Challenge(pkceInline)},
		"code_challenge_method": {"S256"},
	}
	rUnsigned := httptest.NewRequest(http.MethodGet, issuer+"/oauth/authorize?"+unsignedAuthorize.Encode(), nil)
	rUnsigned = rUnsigned.WithContext(WithPrincipal(rUnsigned.Context(), loginRes.Principal))
	wUnsigned := httptest.NewRecorder()
	mux.ServeHTTP(wUnsigned, rUnsigned)
	if wUnsigned.Code != http.StatusBadRequest || !strings.Contains(wUnsigned.Body.String(), `"invalid_request_object"`) {
		t.Fatalf("expected 400 invalid_request_object for unsigned authorize on RequireSignedRequestObject client, got %d %s", wUnsigned.Code, wUnsigned.Body.String())
	}

	// Meanwhile plain-pkce-client (RequireSignedRequestObject == false) succeeds with unsigned PKCE
	plainAuthorize := url.Values{
		"client_id":             {"plain-pkce-client"},
		"response_type":         {"code"},
		"redirect_uri":          {"https://plain.fapi-jar.example/cb"},
		"scope":                 {"openid accounts:read"},
		"code_challenge":        {ComputePKCES256Challenge(pkceInline)},
		"code_challenge_method": {"S256"},
	}
	rPlain := httptest.NewRequest(http.MethodGet, issuer+"/oauth/authorize?"+plainAuthorize.Encode(), nil)
	rPlain = rPlain.WithContext(WithPrincipal(rPlain.Context(), loginRes.Principal))
	wPlain := httptest.NewRecorder()
	mux.ServeHTTP(wPlain, rPlain)
	if wPlain.Code != http.StatusFound {
		t.Fatalf("expected 302 Found for unsigned plain-pkce-client, got %d %s", wPlain.Code, wPlain.Body.String())
	}

	// 2b. Missing outer client_id query param or mismatched outer client_id MUST fail with 400 invalid_request_object
	inlineJAR := signJARRequestJWT(t, "ES256", "oauth-authz-req+jwt", "es256-1", ecKey, map[string]any{
		"iss":                   "fapi-inline-es256",
		"aud":                   issuer,
		"client_id":             "fapi-inline-es256",
		"response_type":         "code",
		"redirect_uri":          "https://spa.fapi-jar.example/cb",
		"scope":                 "openid accounts:read",
		"state":                 "signed-state-inline",
		"nonce":                 "signed-nonce-inline",
		"code_challenge":        ComputePKCES256Challenge(pkceInline),
		"code_challenge_method": "S256",
		"jti":                   "jti-inline-1",
		"iat":                   clock().Unix(),
		"exp":                   clock().Add(3 * time.Minute).Unix(),
	})

	rNoOuterCID := httptest.NewRequest(http.MethodGet, issuer+"/oauth/authorize?request="+url.QueryEscape(inlineJAR), nil)
	rNoOuterCID = rNoOuterCID.WithContext(WithPrincipal(rNoOuterCID.Context(), loginRes.Principal))
	wNoOuterCID := httptest.NewRecorder()
	mux.ServeHTTP(wNoOuterCID, rNoOuterCID)
	if wNoOuterCID.Code != http.StatusBadRequest || !strings.Contains(wNoOuterCID.Body.String(), `"invalid_request_object"`) {
		t.Fatalf("expected 400 invalid_request_object when outer client_id is missing, got %d %s", wNoOuterCID.Code, wNoOuterCID.Body.String())
	}

	rWrongOuterCID := httptest.NewRequest(http.MethodGet, issuer+"/oauth/authorize?client_id=plain-pkce-client&request="+url.QueryEscape(inlineJAR), nil)
	rWrongOuterCID = rWrongOuterCID.WithContext(WithPrincipal(rWrongOuterCID.Context(), loginRes.Principal))
	wWrongOuterCID := httptest.NewRecorder()
	mux.ServeHTTP(wWrongOuterCID, rWrongOuterCID)
	if wWrongOuterCID.Code != http.StatusBadRequest || !strings.Contains(wWrongOuterCID.Body.String(), `"invalid_request_object"`) {
		t.Fatalf("expected 400 invalid_request_object when outer client_id mismatches JAR iss, got %d %s", wWrongOuterCID.Code, wWrongOuterCID.Body.String())
	}

	// 2c. Unregistered redirect_uri inside JAR on GET /oauth/authorize MUST return 400 JSON (never open-redirect!)
	evilRedirJAR := signJARRequestJWT(t, "ES256", "oauth-authz-req+jwt", "es256-1", ecKey, map[string]any{
		"iss":                   "fapi-inline-es256",
		"aud":                   issuer,
		"response_type":         "code",
		"redirect_uri":          "https://evil.attacker.example/cb",
		"scope":                 "openid",
		"code_challenge":        ComputePKCES256Challenge(pkceInline),
		"code_challenge_method": "S256",
		"jti":                   "jti-inline-evil-redir",
		"iat":                   clock().Unix(),
		"exp":                   clock().Add(3 * time.Minute).Unix(),
	})
	rEvilRedir := httptest.NewRequest(http.MethodGet, issuer+"/oauth/authorize?client_id=fapi-inline-es256&request="+url.QueryEscape(evilRedirJAR), nil)
	rEvilRedir = rEvilRedir.WithContext(WithPrincipal(rEvilRedir.Context(), loginRes.Principal))
	wEvilRedir := httptest.NewRecorder()
	mux.ServeHTTP(wEvilRedir, rEvilRedir)
	if wEvilRedir.Code != http.StatusBadRequest || wEvilRedir.Header().Get("Location") != "" {
		t.Fatalf("SECURITY FAILURE: unregistered redirect_uri in JAR was not blocked with 400: status=%d loc=%q", wEvilRedir.Code, wEvilRedir.Header().Get("Location"))
	}

	// 2d. Valid inline GET /oauth/authorize ignores unsigned outer scope/state tampering when RequireSignedRequestObject is true!
	tamperedOuterQuery := url.Values{
		"client_id": {"fapi-inline-es256"},
		"scope":     {"openid payments:initiate escalated:admin"}, // Unsigned outer escalation attempt
		"state":     {"unsigned-attacker-state"},                  // Unsigned outer state override attempt
		"request":   {inlineJAR},
	}
	rInlineOK := httptest.NewRequest(http.MethodGet, issuer+"/oauth/authorize?"+tamperedOuterQuery.Encode(), nil)
	rInlineOK = rInlineOK.WithContext(WithPrincipal(rInlineOK.Context(), loginRes.Principal))
	wInlineOK := httptest.NewRecorder()
	mux.ServeHTTP(wInlineOK, rInlineOK)
	if wInlineOK.Code != http.StatusFound {
		t.Fatalf("expected 302 Found for valid inline JAR, got %d (%s)", wInlineOK.Code, wInlineOK.Body.String())
	}
	locURL, err := url.Parse(wInlineOK.Header().Get("Location"))
	if err != nil {
		t.Fatalf("parse redirect Location: %v", err)
	}
	if locURL.Query().Get("state") != "signed-state-inline" || locURL.Query().Get("code") == "" {
		t.Fatalf("expected signed state 'signed-state-inline' and code, got %s", locURL.String())
	}

	tokFormInline := url.Values{
		"grant_type":    {GrantTypeAuthorizationCode},
		"client_id":     {"fapi-inline-es256"},
		"code":          {locURL.Query().Get("code")},
		"redirect_uri":  {"https://spa.fapi-jar.example/cb"},
		"code_verifier": {pkceInline},
	}
	rInlineTok := httptest.NewRequest(http.MethodPost, issuer+"/oauth/token", strings.NewReader(tokFormInline.Encode()))
	rInlineTok.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	wInlineTok := httptest.NewRecorder()
	mux.ServeHTTP(wInlineTok, rInlineTok)
	if wInlineTok.Code != http.StatusOK {
		t.Fatalf("expected 200 OK exchanging inline JAR code, got %d %s", wInlineTok.Code, wInlineTok.Body.String())
	}
	var inlineTokResp TokenResponse
	_ = json.Unmarshal(wInlineTok.Body.Bytes(), &inlineTokResp)
	if inlineTokResp.Scope != "openid accounts:read" {
		t.Fatalf("expected strictly signed scope 'openid accounts:read', got %q", inlineTokResp.Scope)
	}

	// 3. Signed EdDSA JAR over POST /oauth/par -> GET /oauth/authorize (request_uri) -> POST /oauth/token
	pkcePAR := "par_eddsa_jar_pkce_verifier_0123456789_abcdefghijklmnopqrstuv"
	parAssertion1 := signClientAssertionEdDSA(t, edPriv, "eddsa-1", "fapi-par-eddsa", issuer+"/oauth/par", "ca-par-1", clock())

	// Unsigned PAR for fapi-par-eddsa MUST fail with 400 invalid_request_object
	unsignedPARForm := url.Values{
		"client_id":             {"fapi-par-eddsa"},
		"client_assertion_type": {"urn:ietf:params:oauth:client-assertion-type:jwt-bearer"},
		"client_assertion":      {parAssertion1},
		"response_type":         {"code"},
		"redirect_uri":          {"https://app.fapi-jar.example/cb"},
		"scope":                 {"openid payments:initiate"},
		"code_challenge":        {ComputePKCES256Challenge(pkcePAR)},
		"code_challenge_method": {"S256"},
	}
	rPARUnsigned := httptest.NewRequest(http.MethodPost, issuer+"/oauth/par", strings.NewReader(unsignedPARForm.Encode()))
	rPARUnsigned.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	wPARUnsigned := httptest.NewRecorder()
	mux.ServeHTTP(wPARUnsigned, rPARUnsigned)
	if wPARUnsigned.Code != http.StatusBadRequest || !strings.Contains(wPARUnsigned.Body.String(), `"invalid_request_object"`) {
		t.Fatalf("expected 400 invalid_request_object on unsigned PAR for RequireSignedRequestObject client, got %d %s", wPARUnsigned.Code, wPARUnsigned.Body.String())
	}

	parAssertion2 := signClientAssertionEdDSA(t, edPriv, "eddsa-1", "fapi-par-eddsa", issuer+"/oauth/par", "ca-par-2", clock())
	parJAR := signJARRequestJWT(t, "EdDSA", "oauth-authz-req+jwt", "eddsa-1", edPriv, map[string]any{
		"iss":                   "fapi-par-eddsa",
		"aud":                   issuer,
		"client_id":             "fapi-par-eddsa",
		"response_type":         "code",
		"redirect_uri":          "https://app.fapi-jar.example/cb",
		"scope":                 "openid payments:initiate",
		"state":                 "par-eddsa-state",
		"nonce":                 "par-eddsa-nonce",
		"code_challenge":        ComputePKCES256Challenge(pkcePAR),
		"code_challenge_method": "S256",
		"authorization_details": []map[string]any{
			{
				"type":             "payment_initiation",
				"actions":          []string{"initiate", "status"},
				"locations":        []string{"https://api.fapi-jar.example/payments"},
				"instructedAmount": map[string]any{"currency": "EUR", "amount": "450.00"},
			},
		},
		"jti": "jti-par-eddsa-1",
		"iat": clock().Unix(),
		"exp": clock().Add(2 * time.Minute).Unix(),
	})
	signedPARForm := url.Values{
		"client_assertion_type": {"urn:ietf:params:oauth:client-assertion-type:jwt-bearer"},
		"client_assertion":      {parAssertion2},
		"request":               {parJAR},
	}
	rPAROK := httptest.NewRequest(http.MethodPost, issuer+"/oauth/par", strings.NewReader(signedPARForm.Encode()))
	rPAROK.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	wPAROK := httptest.NewRecorder()
	mux.ServeHTTP(wPAROK, rPAROK)
	if wPAROK.Code != http.StatusCreated {
		t.Fatalf("expected 201 Created from signed EdDSA /oauth/par, got %d %s", wPAROK.Code, wPAROK.Body.String())
	}
	var parOut PushedAuthorizationResponse
	_ = json.Unmarshal(wPAROK.Body.Bytes(), &parOut)
	if !strings.HasPrefix(parOut.RequestURI, PARRequestURIPrefix) {
		t.Fatalf("unexpected PAR request_uri: %+v", parOut)
	}

	rPARAuthz := httptest.NewRequest(http.MethodGet, issuer+"/oauth/authorize?client_id=fapi-par-eddsa&request_uri="+url.QueryEscape(parOut.RequestURI), nil)
	rPARAuthz = rPARAuthz.WithContext(WithPrincipal(rPARAuthz.Context(), loginRes.Principal))
	wPARAuthz := httptest.NewRecorder()
	mux.ServeHTTP(wPARAuthz, rPARAuthz)
	if wPARAuthz.Code != http.StatusFound {
		t.Fatalf("expected 302 Found consuming signed PAR request_uri, got %d %s", wPARAuthz.Code, wPARAuthz.Body.String())
	}
	parRedirURL, _ := url.Parse(wPARAuthz.Header().Get("Location"))

	tokAssertion := signClientAssertionEdDSA(t, edPriv, "eddsa-1", "fapi-par-eddsa", issuer+"/oauth/token", "ca-tok-1", clock())
	parTokForm := url.Values{
		"grant_type":            {GrantTypeAuthorizationCode},
		"client_assertion_type": {"urn:ietf:params:oauth:client-assertion-type:jwt-bearer"},
		"client_assertion":      {tokAssertion},
		"code":                  {parRedirURL.Query().Get("code")},
		"redirect_uri":          {"https://app.fapi-jar.example/cb"},
		"code_verifier":         {pkcePAR},
	}
	rPARTok := httptest.NewRequest(http.MethodPost, issuer+"/oauth/token", strings.NewReader(parTokForm.Encode()))
	rPARTok.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	wPARTok := httptest.NewRecorder()
	mux.ServeHTTP(wPARTok, rPARTok)
	if wPARTok.Code != http.StatusOK {
		t.Fatalf("expected 200 OK exchanging EdDSA PAR code, got %d %s", wPARTok.Code, wPARTok.Body.String())
	}
	var parTokResp TokenResponse
	_ = json.Unmarshal(wPARTok.Body.Bytes(), &parTokResp)
	if len(parTokResp.AuthorizationDetails) != 1 || parTokResp.AuthorizationDetails[0].Type != "payment_initiation" {
		t.Fatalf("expected RAR payment_initiation on token response, got %+v", parTokResp.AuthorizationDetails)
	}

	// 4. Signed RS256 JAR over OpenID CIBA POST /oauth/bc-authorize
	// 4a. Unsigned CIBA request for fapi-ciba-rs256 MUST fail with 400 invalid_request_object
	unsignedCIBA := url.Values{
		"client_id":  {"fapi-ciba-rs256"},
		"scope":      {"openid payments:initiate"},
		"login_hint": {"jar.user@bank.example"},
	}
	rCIBAUnsigned := httptest.NewRequest(http.MethodPost, issuer+"/oauth/bc-authorize", strings.NewReader(unsignedCIBA.Encode()))
	rCIBAUnsigned.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rCIBAUnsigned.TLS = &tls.ConnectionState{PeerCertificates: []*x509.Certificate{cibaLeaf.cert}}
	wCIBAUnsigned := httptest.NewRecorder()
	mux.ServeHTTP(wCIBAUnsigned, rCIBAUnsigned)
	if wCIBAUnsigned.Code != http.StatusBadRequest || !strings.Contains(wCIBAUnsigned.Body.String(), `"invalid_request_object"`) {
		t.Fatalf("expected 400 invalid_request_object for unsigned CIBA on RequireSignedRequestObject client, got %d %s", wCIBAUnsigned.Code, wCIBAUnsigned.Body.String())
	}

	// 4b. Signed RS256 CIBA request (with typ: "JWT" and omitted form client_id resolved from mTLS + JAR iss)
	cibaJAR := signJARRequestJWT(t, "RS256", "JWT", "rs256-1", rsaKey, map[string]any{
		"iss":              "fapi-ciba-rs256",
		"aud":              issuer,
		"scope":            "openid payments:initiate",
		"login_hint":       "jaruser",
		"binding_message":  "Approve EUR 450.00 SEPA Wire",
		"requested_expiry": 120,
		"authorization_details": []map[string]any{
			{
				"type":             "payment_initiation",
				"actions":          []string{"initiate"},
				"instructedAmount": map[string]any{"currency": "EUR", "amount": "450.00"},
			},
		},
		"jti": "jti-ciba-rs256-1",
		"iat": clock().Unix(),
		"nbf": clock().Unix(),
		"exp": clock().Add(2 * time.Minute).Unix(),
	})
	rCIBASigned := httptest.NewRequest(http.MethodPost, issuer+"/oauth/bc-authorize", strings.NewReader(url.Values{"request": {cibaJAR}}.Encode()))
	rCIBASigned.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rCIBASigned.TLS = &tls.ConnectionState{PeerCertificates: []*x509.Certificate{cibaLeaf.cert}}
	wCIBASigned := httptest.NewRecorder()
	mux.ServeHTTP(wCIBASigned, rCIBASigned)
	if wCIBASigned.Code != http.StatusOK {
		t.Fatalf("expected 200 OK from signed RS256 /oauth/bc-authorize, got %d %s", wCIBASigned.Code, wCIBASigned.Body.String())
	}
	var cibaResp BackchannelAuthResponse
	_ = json.Unmarshal(wCIBASigned.Body.Bytes(), &cibaResp)
	if cibaResp.AuthReqID == "" || cibaResp.ExpiresIn != 120 {
		t.Fatalf("unexpected signed CIBA response: %+v", cibaResp)
	}

	if err := srv.ApproveBackchannelAuth(ctx, cibaResp.AuthReqID, nil); err != nil {
		t.Fatalf("ApproveBackchannelAuth: %v", err)
	}
	advance(6 * time.Second)
	cibaTokForm := url.Values{
		"grant_type":  {GrantTypeCIBA},
		"client_id":   {"fapi-ciba-rs256"},
		"auth_req_id": {cibaResp.AuthReqID},
	}
	rCIBATok := httptest.NewRequest(http.MethodPost, issuer+"/oauth/token", strings.NewReader(cibaTokForm.Encode()))
	rCIBATok.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rCIBATok.TLS = &tls.ConnectionState{PeerCertificates: []*x509.Certificate{cibaLeaf.cert}}
	wCIBATok := httptest.NewRecorder()
	mux.ServeHTTP(wCIBATok, rCIBATok)
	if wCIBATok.Code != http.StatusOK {
		t.Fatalf("expected 200 OK redeeming signed CIBA auth_req_id, got %d %s", wCIBATok.Code, wCIBATok.Body.String())
	}
	var cibaTokResp TokenResponse
	_ = json.Unmarshal(wCIBATok.Body.Bytes(), &cibaTokResp)
	if cibaTokResp.AccessToken == "" || cibaTokResp.IDToken == "" || len(cibaTokResp.AuthorizationDetails) != 1 {
		t.Fatalf("unexpected CIBA token response: %+v", cibaTokResp)
	}

	// 5. Dynamic Client Registration with JAR & RAR metadata
	dcrPayload, _ := json.Marshal(DynamicClientRegistrationRequest{
		ClientName:                 "DCR FAPI EdDSA Client",
		RedirectURIs:               []string{"https://dcr.fapi-jar.example/cb"},
		GrantTypes:                 []string{GrantTypeAuthorizationCode},
		TokenEndpointAuthMethod:    ClientAuthPrivateKeyJWT,
		RequirePushedAuthReq:       true,
		RequireSignedRequestObject: true,
		RequestObjectSigningAlg:    "EdDSA",
		AuthorizationDetailsTypes:  []string{"payment_initiation"},
		JWKS:                       &JWKSet{Keys: []map[string]any{jarEd25519PublicJWK(edPub, "dcr-ed-1")}},
	})
	rDCR := httptest.NewRequest(http.MethodPost, issuer+"/oauth/register", strings.NewReader(string(dcrPayload)))
	rDCR.Header.Set("Content-Type", "application/json")
	wDCR := httptest.NewRecorder()
	mux.ServeHTTP(wDCR, rDCR)
	if wDCR.Code != http.StatusCreated {
		t.Fatalf("expected 201 Created for EdDSA JAR/RAR DCR, got %d %s", wDCR.Code, wDCR.Body.String())
	}
	var dcrResp DynamicClientRegistrationResponse
	_ = json.Unmarshal(wDCR.Body.Bytes(), &dcrResp)
	if !dcrResp.RequireSignedRequestObject || dcrResp.RequestObjectSigningAlg != "EdDSA" || !slices.Equal(dcrResp.AuthorizationDetailsTypes, []string{"payment_initiation"}) {
		t.Fatalf("unexpected DCR JAR/RAR response: %+v", dcrResp)
	}

	// 6. Server-wide RequireSignedRequestObject == true AND DisableRequestObject == true
	strictSrv, err := NewOAuth2Server(OAuth2ServerConfig{
		Issuer:                     "https://strict-fapi.example",
		Store:                      authn.Store(),
		RequireSignedRequestObject: true,
		Clock:                      clock,
		Clients: []OAuthClientConfig{
			{
				ClientID:          "client-inherits-server-jar",
				Public:            true,
				RedirectURIs:      []string{"https://app.strict-fapi.example/cb"},
				AllowedGrantTypes: []string{GrantTypeAuthorizationCode},
				AllowedScopes:     []string{"openid"},
				JWKS:              []map[string]any{jarECPublicJWK(&ecKey.PublicKey, "ec-strict")},
			},
		},
	})
	if err != nil {
		t.Fatalf("NewOAuth2Server strict: %v", err)
	}
	if !strictSrv.DiscoveryMetadata().RequireSignedRequestObject {
		t.Fatalf("expected require_signed_request_object=true in discovery metadata")
	}
	// Unsigned PAR and Authorize MUST be rejected even though cl.RequireSignedRequestObject == false!
	if _, err := strictSrv.PushAuthorizationRequest(ctx, PushedAuthorizationRequest{
		ClientID:            "client-inherits-server-jar",
		RedirectURI:         "https://app.strict-fapi.example/cb",
		ResponseType:        "code",
		Scopes:              []string{"openid"},
		CodeChallenge:       ComputePKCES256Challenge(pkcePAR),
		CodeChallengeMethod: "S256",
	}); !errors.Is(err, ErrInvalidRequestObject) {
		t.Fatalf("expected server-wide RequireSignedRequestObject to reject unsigned PAR, got %v", err)
	}
	if _, err := strictSrv.Authorize(ctx, AuthorizeCodeRequest{
		ClientID:            "client-inherits-server-jar",
		AccountID:           regUser.Account.ID,
		RedirectURI:         "https://app.strict-fapi.example/cb",
		ResponseType:        "code",
		Scopes:              []string{"openid"},
		CodeChallenge:       ComputePKCES256Challenge(pkcePAR),
		CodeChallengeMethod: "S256",
	}); !errors.Is(err, ErrInvalidRequestObject) {
		t.Fatalf("expected server-wide RequireSignedRequestObject to reject unsigned Authorize, got %v", err)
	}

	disabledSrv, err := NewOAuth2Server(OAuth2ServerConfig{
		Issuer:               "https://no-jar.example",
		DisableRequestObject: true,
		Clock:                clock,
		Clients: []OAuthClientConfig{
			{
				ClientID:          "no-jar-client",
				Public:            true,
				RedirectURIs:      []string{"https://app.no-jar.example/cb"},
				AllowedGrantTypes: []string{GrantTypeAuthorizationCode},
				JWKS:              []map[string]any{jarECPublicJWK(&ecKey.PublicKey, "ec-1")},
			},
		},
	})
	if err != nil {
		t.Fatalf("NewOAuth2Server DisableRequestObject: %v", err)
	}
	disabledDisc := disabledSrv.DiscoveryMetadata()
	if disabledDisc.RequestParameterSupported || len(disabledDisc.RequestObjectSigningAlgValuesSupported) != 0 {
		t.Fatalf("expected request_parameter_supported=false and empty signing algs when disabled, got %+v", disabledDisc)
	}
	disabledJAR := signJARRequestJWT(t, "ES256", "oauth-authz-req+jwt", "ec-1", ecKey, map[string]any{
		"iss": "no-jar-client",
		"aud": "https://no-jar.example",
		"iat": clock().Unix(),
		"exp": clock().Add(time.Minute).Unix(),
	})
	rDisabled := httptest.NewRequest(http.MethodPost, "https://no-jar.example/oauth/par", strings.NewReader(url.Values{
		"client_id": {"no-jar-client"},
		"request":   {disabledJAR},
	}.Encode()))
	rDisabled.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	wDisabled := httptest.NewRecorder()
	disabledSrv.Handler().ServeHTTP(wDisabled, rDisabled)
	if wDisabled.Code != http.StatusBadRequest || !strings.Contains(wDisabled.Body.String(), `"request_not_supported"`) {
		t.Fatalf("expected 400 request_not_supported when DisableRequestObject=true, got %d %s", wDisabled.Code, wDisabled.Body.String())
	}
}

// ============================================================================
// 3. RFC 9396 RAR Parsing, Validation, Custom Domain Fields Round-Trip & Bounds
// ============================================================================

func TestRARParsingValidationRoundTripAndBounds(t *testing.T) {
	// 1. Lossless round-trip of standard RFC 9396 fields + custom domain fields (including >2^53 minor-unit int64!)
	rawJSON := `[
		{
			"type": "payment_initiation",
			"locations": ["https://api.bank.example/v2/payments"],
			"actions": ["initiate", "status", "cancel"],
			"datatypes": ["sepa_instant", "iso20022_pain001"],
			"identifier": "iban:DE89370400440532013000",
			"privileges": ["high_value_wire"],
			"instructedAmount": {"currency": "EUR", "amount": "12500.50"},
			"counterpartyBIC": "DEUTDEFFXXX",
			"creditorName": "Acme Treasury GmbH"
		},
		{
			"type": "fx_spot_limit",
			"locations": ["https://fx.bank.example/v1/orders"],
			"actions": ["quote", "execute"],
			"sellCurrency": "USD",
			"buyCurrency": "CHF",
			"maxSellAmountMinor": 9007199254740993,
			"slippageBps": 15
		}
	]`

	parsed, err := ParseAuthorizationDetailsJSON(rawJSON)
	if err != nil {
		t.Fatalf("ParseAuthorizationDetailsJSON failed: %v", err)
	}
	if len(parsed) != 2 {
		t.Fatalf("expected 2 AuthorizationDetail items, got %d", len(parsed))
	}

	// Verify deep Clone isolation
	cloned := parsed[0].Clone()
	cloned.Actions[0] = "mutated"
	cloned.Fields["instructedAmount"].(map[string]any)["amount"] = "0.01"
	if parsed[0].Actions[0] != "initiate" || parsed[0].Fields["instructedAmount"].(map[string]any)["amount"] != "12500.50" {
		t.Fatalf("AuthorizationDetail.Clone failed to deep-copy slices/maps: %+v", parsed[0])
	}

	// Re-marshal and re-parse -> verify 100% lossless preservation including 9007199254740993!
	reEncoded, err := json.Marshal(parsed)
	if err != nil {
		t.Fatalf("json.Marshal(parsed) failed: %v", err)
	}
	if !strings.Contains(string(reEncoded), "9007199254740993") ||
		!strings.Contains(string(reEncoded), `"counterpartyBIC":"DEUTDEFFXXX"`) ||
		!strings.Contains(string(reEncoded), `"sellCurrency":"USD"`) {
		t.Fatalf("lossy JSON round-trip: %s", string(reEncoded))
	}
	reparsed, err := ParseAuthorizationDetailsJSON(string(reEncoded))
	if err != nil {
		t.Fatalf("re-parse failed: %v", err)
	}
	if !equalAuthorizationDetailsSlice(parsed, reparsed) {
		t.Fatalf("round-trip inequality:\nparsed=%+v\nreparsed=%+v", parsed, reparsed)
	}

	// Reserved field names placed in Fields must never overwrite top-level struct fields when marshaling
	dReserved := AuthorizationDetail{
		Type:    "payment_initiation",
		Actions: []string{"initiate"},
		Fields: map[string]any{
			"type":            "evil_override",
			"actions":         []string{"escalate"},
			"counterpartyBIC": "BNPAFRPPXXX",
		},
	}
	bReserved, err := json.Marshal(dReserved)
	if err != nil {
		t.Fatalf("MarshalJSON reserved check: %v", err)
	}
	var unmarshaledReserved AuthorizationDetail
	if err := json.Unmarshal(bReserved, &unmarshaledReserved); err != nil {
		t.Fatalf("UnmarshalJSON reserved check: %v", err)
	}
	if unmarshaledReserved.Type != "payment_initiation" || !slices.Equal(unmarshaledReserved.Actions, []string{"initiate"}) || unmarshaledReserved.Fields["counterpartyBIC"] != "BNPAFRPPXXX" {
		t.Fatalf("unexpected reserved field merge: %+v", unmarshaledReserved)
	}

	// 2. Prototype-pollution, duplicate-key, control-char, and bounds rejections
	for _, protoKey := range []string{"__proto__", "constructor", "prototype"} {
		topJSON := fmt.Sprintf(`[{"type":"payment_initiation",%q:{"polluted":true}}]`, protoKey)
		if _, err := ParseAuthorizationDetailsJSON(topJSON); !errors.Is(err, ErrInvalidAuthorizationDetails) {
			t.Fatalf("expected top-level %q rejection, got %v", protoKey, err)
		}
		nestedJSON := fmt.Sprintf(`[{"type":"payment_initiation","instructedAmount":{"currency":"EUR",%q:"bad"}}]`, protoKey)
		if _, err := ParseAuthorizationDetailsJSON(nestedJSON); !errors.Is(err, ErrInvalidAuthorizationDetails) {
			t.Fatalf("expected nested %q rejection, got %v", protoKey, err)
		}
		if err := ValidateAuthorizationDetail(AuthorizationDetail{
			Type:   "payment_initiation",
			Fields: map[string]any{"nested": map[string]any{protoKey: "bad"}},
		}); !errors.Is(err, ErrInvalidAuthorizationDetails) {
			t.Fatalf("expected ValidateAuthorizationDetail to reject nested %q, got %v", protoKey, err)
		}
	}

	// Duplicate keys (top-level & nested)
	for _, dupJSON := range []string{
		`[{"type":"payment_initiation","type":"fx_spot_limit"}]`,
		`[{"type":"payment_initiation","instructedAmount":{"amount":"10.00","amount":"99999.00"}}]`,
	} {
		if _, err := ParseAuthorizationDetailsJSON(dupJSON); !errors.Is(err, ErrInvalidAuthorizationDetails) {
			t.Fatalf("expected duplicate JSON key rejection for %s, got %v", dupJSON, err)
		}
	}

	// Structural & malformed JSON negatives
	for _, badJSON := range []string{
		``,
		`   `,
		`{}`,
		`[]`,
		`[{}]`,
		`[{"type":""}]`,
		`[{"type":"  leading_space"}]`,
		`[{"type":"ctrl\nchar"}]`,
		`[{"type":"payment_initiation","actions":["bad\x00action"]}]`,
		`[{"type":"payment_initiation"}]trailing`,
	} {
		if _, err := ParseAuthorizationDetailsJSON(badJSON); !errors.Is(err, ErrInvalidAuthorizationDetails) {
			t.Fatalf("expected ErrInvalidAuthorizationDetails for %q, got %v", badJSON, err)
		}
	}

	// Excessive byte size (> 16 KiB)
	oversized := `[{"type":"payment_initiation","memo":"` + strings.Repeat("A", MaxAuthorizationDetailsBytes) + `"}]`
	if _, err := ParseAuthorizationDetailsJSON(oversized); !errors.Is(err, ErrInvalidAuthorizationDetails) {
		t.Fatalf("expected >16 KiB RAR payload rejection, got %v", err)
	}

	// Excessive item count (> 32 items)
	var manyItems []string
	for i := 0; i < MaxAuthorizationDetailsItems+1; i++ {
		manyItems = append(manyItems, fmt.Sprintf(`{"type":"item_%d"}`, i))
	}
	tooManyJSON := "[" + strings.Join(manyItems, ",") + "]"
	if _, err := ParseAuthorizationDetailsJSON(tooManyJSON); !errors.Is(err, ErrInvalidAuthorizationDetails) {
		t.Fatalf("expected >32 RAR items rejection, got %v", err)
	}

	// Excessive nesting depth (> maxRARObjectDepth = 8)
	deepJSON := `[{"type":"payment_initiation","d1":{"d2":{"d3":{"d4":{"d5":{"d6":{"d7":{"d8":{"d9":"too_deep"}}}}}}}}}]`
	if _, err := ParseAuthorizationDetailsJSON(deepJSON); !errors.Is(err, ErrInvalidAuthorizationDetails) {
		t.Fatalf("expected excessive RAR object depth rejection, got %v", err)
	}

	// Excessive array elements inside a detail (> maxRARArrayItems = 128)
	tooManyActions := make([]string, 129)
	for i := range tooManyActions {
		tooManyActions[i] = fmt.Sprintf("act_%d", i)
	}
	if err := ValidateAuthorizationDetail(AuthorizationDetail{
		Type:    "payment_initiation",
		Actions: tooManyActions,
	}); !errors.Is(err, ErrInvalidAuthorizationDetails) {
		t.Fatalf("expected >128 actions rejection, got %v", err)
	}

	// NaN / Inf rejection in ValidateAuthorizationDetail
	for _, badFloat := range []float64{math.NaN(), math.Inf(1), math.Inf(-1)} {
		if err := ValidateAuthorizationDetail(AuthorizationDetail{
			Type:   "fx_spot_limit",
			Fields: map[string]any{"rate": badFloat},
		}); !errors.Is(err, ErrInvalidAuthorizationDetails) {
			t.Fatalf("expected NaN/Inf rejection in ValidateAuthorizationDetail, got %v", err)
		}
	}

	// 3. Disallowed server AuthorizationDetailsTypesSupported, client AuthorizationDetailsTypes, and custom validator
	srv, err := NewOAuth2Server(OAuth2ServerConfig{
		Issuer:                             "https://auth.rar-policy.example",
		AuthorizationDetailsTypesSupported: []string{"payment_initiation", "fx_spot_limit"},
		AuthorizationDetailValidator: func(d AuthorizationDetail) error {
			if d.Type == "fx_spot_limit" {
				if v, ok := d.Fields["maxSellAmountMinor"].(float64); !ok || v <= 0 {
					return errors.New("maxSellAmountMinor must be > 0")
				}
			}
			return nil
		},
		Clients: []OAuthClientConfig{
			{
				ClientID:                  "restricted-rar-client",
				ClientSecretHash:          HashClientSecretSHA256("rar-secret-123"),
				TokenEndpointAuthMethod:   "client_secret_basic",
				AllowedGrantTypes:         []string{GrantTypeClientCredentials},
				AllowedScopes:             []string{"payments:write"},
				AuthorizationDetailsTypes: []string{"payment_initiation"}, // Does NOT allow fx_spot_limit!
			},
			{
				ClientID:                  "fx-rar-client",
				ClientSecretHash:          HashClientSecretSHA256("fx-secret-123"),
				TokenEndpointAuthMethod:   "client_secret_basic",
				AllowedGrantTypes:         []string{GrantTypeClientCredentials},
				AllowedScopes:             []string{"fx:trade"},
				AuthorizationDetailsTypes: []string{"fx_spot_limit"},
			},
		},
	})
	if err != nil {
		t.Fatalf("NewOAuth2Server RAR policy: %v", err)
	}

	// Server-disallowed type ("unknown_domain_type") -> ErrInvalidAuthorizationDetails
	if _, err := srv.ExchangeToken(context.Background(), TokenExchangeRequest{
		GrantType:    GrantTypeClientCredentials,
		ClientID:     "restricted-rar-client",
		ClientSecret: "rar-secret-123",
		AuthorizationDetails: []AuthorizationDetail{
			{Type: "unknown_domain_type"},
		},
	}); !errors.Is(err, ErrInvalidAuthorizationDetails) {
		t.Fatalf("expected server-disallowed RAR type to fail with ErrInvalidAuthorizationDetails, got %v", err)
	}

	// Client-disallowed type ("fx_spot_limit" is supported by server, but disallowed for restricted-rar-client)
	if _, err := srv.ExchangeToken(context.Background(), TokenExchangeRequest{
		GrantType:    GrantTypeClientCredentials,
		ClientID:     "restricted-rar-client",
		ClientSecret: "rar-secret-123",
		AuthorizationDetails: []AuthorizationDetail{
			{Type: "fx_spot_limit", Fields: map[string]any{"maxSellAmountMinor": float64(1000)}},
		},
	}); !errors.Is(err, ErrInvalidAuthorizationDetails) {
		t.Fatalf("expected client-disallowed RAR type to fail with ErrInvalidAuthorizationDetails, got %v", err)
	}

	// Custom AuthorizationDetailValidator rejection (maxSellAmountMinor <= 0)
	if _, err := srv.ExchangeToken(context.Background(), TokenExchangeRequest{
		GrantType:    GrantTypeClientCredentials,
		ClientID:     "fx-rar-client",
		ClientSecret: "fx-secret-123",
		AuthorizationDetails: []AuthorizationDetail{
			{Type: "fx_spot_limit", Fields: map[string]any{"maxSellAmountMinor": float64(0)}},
		},
	}); !errors.Is(err, ErrInvalidAuthorizationDetails) {
		t.Fatalf("expected custom AuthorizationDetailValidator rejection, got %v", err)
	}
}

// ============================================================================
// 4. RFC 9396 Subset Narrowing Across Consent, authorization_code, refresh_token, and CIBA
// ============================================================================

func TestRARNarrowingAcrossConsentAndTokenGrants(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 11, 14, 17, 0, 0, 0, time.UTC)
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

	// 1. Direct unit tests of NarrowAuthorizationDetails
	consented := []AuthorizationDetail{
		{
			Type:       "payment_initiation",
			Locations:  []string{"https://api.bank.example/payments", "https://api.bank.example/wires"},
			Actions:    []string{"read", "initiate", "cancel"},
			DataTypes:  []string{"sepa", "swift"},
			Identifier: "acct-eur-001",
			Privileges: []string{"standard", "priority"},
			Fields: map[string]any{
				"instructedAmount": map[string]any{"currency": "EUR", "amount": "500.00"},
				"counterpartyBIC":  "DEUTDEFFXXX",
			},
		},
		{
			Type:      "fx_spot_limit",
			Locations: []string{"https://fx.bank.example/orders"},
			Actions:   []string{"quote", "book"},
			Fields: map[string]any{
				"sellCurrency":       "USD",
				"maxSellAmountMinor": int64(9007199254740992),
			},
		},
	}

	// Empty request -> deep copy of full consented slice
	fullCopy, err := NarrowAuthorizationDetails(nil, consented)
	if err != nil || !equalAuthorizationDetailsSlice(fullCopy, consented) {
		t.Fatalf("expected empty NarrowAuthorizationDetails to return consented copy, got %+v err=%v", fullCopy, err)
	}

	// Valid subset narrowing (fewer items, subset of actions/datatypes/privileges, omitted locations inherits consented locations!)
	validNarrowReq := []AuthorizationDetail{
		{
			Type:       "payment_initiation",
			Actions:    []string{"initiate"},
			DataTypes:  []string{"sepa"},
			Identifier: "acct-eur-001",
			Privileges: []string{"standard"},
			Fields: map[string]any{
				"instructedAmount": map[string]any{"currency": "EUR", "amount": "500.00"},
				"counterpartyBIC":  "DEUTDEFFXXX",
			},
		},
	}
	narrowed, err := NarrowAuthorizationDetails(validNarrowReq, consented)
	if err != nil || len(narrowed) != 1 {
		t.Fatalf("expected valid NarrowAuthorizationDetails to succeed, got %+v err=%v", narrowed, err)
	}
	if !slices.Equal(narrowed[0].Locations, consented[0].Locations) {
		t.Fatalf("expected omitted Locations to inherit consented location confinement %v, got %v", consented[0].Locations, narrowed[0].Locations)
	}

	// Escalation attempts MUST all fail with ErrInvalidAuthorizationDetails
	escalationCases := []struct {
		name string
		req  []AuthorizationDetail
	}{
		{
			name: "broader actions",
			req: []AuthorizationDetail{{
				Type:       "payment_initiation",
				Actions:    []string{"initiate", "approve_override"},
				Identifier: "acct-eur-001",
				Fields:     consented[0].Clone().Fields,
			}},
		},
		{
			name: "broader locations",
			req: []AuthorizationDetail{{
				Type:       "payment_initiation",
				Locations:  []string{"https://evil.example/payments"},
				Actions:    []string{"initiate"},
				Identifier: "acct-eur-001",
				Fields:     consented[0].Clone().Fields,
			}},
		},
		{
			name: "mismatched identifier",
			req: []AuthorizationDetail{{
				Type:       "payment_initiation",
				Actions:    []string{"initiate"},
				Identifier: "acct-eur-999",
				Fields:     consented[0].Clone().Fields,
			}},
		},
		{
			name: "modified instructedAmount in Fields",
			req: []AuthorizationDetail{{
				Type:       "payment_initiation",
				Actions:    []string{"initiate"},
				Identifier: "acct-eur-001",
				Fields: map[string]any{
					"instructedAmount": map[string]any{"currency": "EUR", "amount": "5000.00"},
					"counterpartyBIC":  "DEUTDEFFXXX",
				},
			}},
		},
		{
			name: "64-bit integer precision collision attempt (9007199254740993 vs 9007199254740992)",
			req: []AuthorizationDetail{{
				Type:    "fx_spot_limit",
				Actions: []string{"quote"},
				Fields: map[string]any{
					"sellCurrency":       "USD",
					"maxSellAmountMinor": int64(9007199254740993),
				},
			}},
		},
	}
	for _, tc := range escalationCases {
		if _, err := NarrowAuthorizationDetails(tc.req, consented); !errors.Is(err, ErrInvalidAuthorizationDetails) {
			t.Fatalf("SECURITY FAILURE (%s): expected ErrInvalidAuthorizationDetails, got %v", tc.name, err)
		}
	}
	if _, err := NarrowAuthorizationDetails(validNarrowReq, nil); !errors.Is(err, ErrInvalidAuthorizationDetails) {
		t.Fatalf("expected requesting RAR against empty consent to fail, got %v", err)
	}

	// 2. End-to-End HTTP Narrowing across PAR Consent, authorization_code, refresh_token, and CIBA
	authCfg := DefaultConfig()
	authCfg.Clock = clock
	authn, err := NewAuthenticator(authCfg)
	if err != nil {
		t.Fatalf("NewAuthenticator: %v", err)
	}
	regUser, err := authn.Register(ctx, RegisterInput{
		Email:       "rar.trader@bank.example",
		Username:    "rartrader",
		Password:    "RAR-Narrow-Pass-2026!",
		Permissions: []string{"fx:trade", "payments:write"},
		AutoVerify:  true,
	})
	if err != nil {
		t.Fatalf("Register: %v", err)
	}

	issuer := "https://auth.rar-narrow.example"
	srv, err := NewOAuth2Server(OAuth2ServerConfig{
		Issuer:                             issuer,
		DefaultAudience:                    "https://api.rar-narrow.example",
		Store:                              authn.Store(),
		Hasher:                             authn.Hasher(),
		AuthorizationDetailsTypesSupported: []string{"payment_initiation", "fx_spot_limit"},
		Clock:                              clock,
		Clients: []OAuthClientConfig{
			{
				ClientID:                "rar-confidential-client",
				ClientSecretHash:        HashClientSecretSHA256("rar-client-secret-xyz"),
				TokenEndpointAuthMethod: "client_secret_basic",
				RedirectURIs:            []string{"https://app.rar-narrow.example/cb"},
				BackchannelTokenDeliveryMode: CIBADeliveryPoll,
				AllowedGrantTypes: []string{
					GrantTypeAuthorizationCode,
					GrantTypeRefreshToken,
					GrantTypeCIBA,
				},
				AllowedScopes: []string{"openid", "offline_access", "fx:trade", "payments:write"},
			},
		},
	})
	if err != nil {
		t.Fatalf("NewOAuth2Server: %v", err)
	}
	mux := srv.Handler()

	initialRARJSON := `[
		{
			"type": "fx_spot_limit",
			"locations": ["https://api.rar-narrow.example/fx", "https://api.rar-narrow.example/quotes"],
			"actions": ["quote", "book", "cancel"],
			"sellCurrency": "USD",
			"maxSellAmountMinor": 500000,
			"counterpartyBIC": "CHASUS33XXX"
		}
	]`
	pkceVerifier := "rar_narrowing_pkce_verifier_0123456789_abcdefghijklmnopqrstuv"

	pushPAR := func() string {
		f := url.Values{
			"response_type":         {"code"},
			"redirect_uri":          {"https://app.rar-narrow.example/cb"},
			"scope":                 {"openid offline_access fx:trade"},
			"code_challenge":        {ComputePKCES256Challenge(pkceVerifier)},
			"code_challenge_method": {"S256"},
			"authorization_details": {initialRARJSON},
		}
		r := httptest.NewRequest(http.MethodPost, issuer+"/oauth/par", strings.NewReader(f.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.SetBasicAuth("rar-confidential-client", "rar-client-secret-xyz")
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		if w.Code != http.StatusCreated {
			t.Fatalf("PAR failed: %d %s", w.Code, w.Body.String())
		}
		var out PushedAuthorizationResponse
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return out.RequestURI
	}

	// 2a. Consent-time escalation over PAR ticket MUST fail!
	parEscalationURI := pushPAR()
	escalatedConsent, _ := ParseAuthorizationDetailsJSON(`[{
		"type": "fx_spot_limit",
		"locations": ["https://api.rar-narrow.example/fx"],
		"actions": ["quote", "settlement_override"],
		"sellCurrency": "USD",
		"maxSellAmountMinor": 500000,
		"counterpartyBIC": "CHASUS33XXX"
	}]`)
	if _, err := srv.Authorize(ctx, AuthorizeCodeRequest{
		ClientID:             "rar-confidential-client",
		AccountID:            regUser.Account.ID,
		RequestURI:           parEscalationURI,
		AuthorizationDetails: escalatedConsent,
	}); !errors.Is(err, ErrInvalidAuthorizationDetails) {
		t.Fatalf("expected consent escalation over PAR ticket to fail, got %v", err)
	}

	// 2b. Consent narrows actions from ["quote","book","cancel"] -> ["quote","book"], then token exchange tries escalation (rejected), then valid narrowing -> ["quote"]!
	consentedSubset, _ := ParseAuthorizationDetailsJSON(`[{
		"type": "fx_spot_limit",
		"locations": ["https://api.rar-narrow.example/fx", "https://api.rar-narrow.example/quotes"],
		"actions": ["quote", "book"],
		"sellCurrency": "USD",
		"maxSellAmountMinor": 500000,
		"counterpartyBIC": "CHASUS33XXX"
	}]`)

	parForBadTok := pushPAR()
	authzBadTok, err := srv.Authorize(ctx, AuthorizeCodeRequest{
		ClientID:             "rar-confidential-client",
		AccountID:            regUser.Account.ID,
		RequestURI:           parForBadTok,
		AuthorizationDetails: consentedSubset,
	})
	if err != nil {
		t.Fatalf("Authorize subset consent: %v", err)
	}

	// Escalating back to "cancel" (which was dropped at consent!) at /oauth/token MUST fail with 400 invalid_authorization_details!
	badTokForm := url.Values{
		"grant_type":            {GrantTypeAuthorizationCode},
		"code":                  {authzBadTok.Code},
		"redirect_uri":          {"https://app.rar-narrow.example/cb"},
		"code_verifier":         {pkceVerifier},
		"authorization_details": {initialRARJSON}, // includes "cancel", exceeding consentedSubset!
	}
	rBadTok := httptest.NewRequest(http.MethodPost, issuer+"/oauth/token", strings.NewReader(badTokForm.Encode()))
	rBadTok.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rBadTok.SetBasicAuth("rar-confidential-client", "rar-client-secret-xyz")
	wBadTok := httptest.NewRecorder()
	mux.ServeHTTP(wBadTok, rBadTok)
	if wBadTok.Code != http.StatusBadRequest || !strings.Contains(wBadTok.Body.String(), `"invalid_authorization_details"`) {
		t.Fatalf("expected 400 invalid_authorization_details on authorization_code escalation, got %d %s", wBadTok.Code, wBadTok.Body.String())
	}

	// Fresh PAR + subset consent -> valid narrowing at /oauth/token authorization_code to ["quote", "book"] & single location
	parForGoodTok := pushPAR()
	authzGoodTok, err := srv.Authorize(ctx, AuthorizeCodeRequest{
		ClientID:             "rar-confidential-client",
		AccountID:            regUser.Account.ID,
		RequestURI:           parForGoodTok,
		AuthorizationDetails: consentedSubset,
	})
	if err != nil {
		t.Fatalf("Authorize good subset: %v", err)
	}

	authCodeNarrowJSON := `[{
		"type": "fx_spot_limit",
		"locations": ["https://api.rar-narrow.example/fx"],
		"actions": ["quote", "book"],
		"sellCurrency": "USD",
		"maxSellAmountMinor": 500000,
		"counterpartyBIC": "CHASUS33XXX"
	}]`
	goodTokForm := url.Values{
		"grant_type":            {GrantTypeAuthorizationCode},
		"code":                  {authzGoodTok.Code},
		"redirect_uri":          {"https://app.rar-narrow.example/cb"},
		"code_verifier":         {pkceVerifier},
		"authorization_details": {authCodeNarrowJSON},
	}
	rGoodTok := httptest.NewRequest(http.MethodPost, issuer+"/oauth/token", strings.NewReader(goodTokForm.Encode()))
	rGoodTok.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rGoodTok.SetBasicAuth("rar-confidential-client", "rar-client-secret-xyz")
	wGoodTok := httptest.NewRecorder()
	mux.ServeHTTP(wGoodTok, rGoodTok)
	if wGoodTok.Code != http.StatusOK {
		t.Fatalf("expected 200 OK on valid authorization_code RAR narrowing, got %d %s", wGoodTok.Code, wGoodTok.Body.String())
	}
	var codeTok TokenResponse
	_ = json.Unmarshal(wGoodTok.Body.Bytes(), &codeTok)
	if len(codeTok.AuthorizationDetails) != 1 || !slices.Equal(codeTok.AuthorizationDetails[0].Locations, []string{"https://api.rar-narrow.example/fx"}) {
		t.Fatalf("unexpected narrowed authorization_code RAR: %+v", codeTok.AuthorizationDetails)
	}

	// 2c. /oauth/token refresh_token narrowing: reject escalation (modifying maxSellAmountMinor or adding second location back), succeed on subset ["quote"]!
	escalatedRefreshJSON := `[{
		"type": "fx_spot_limit",
		"locations": ["https://api.rar-narrow.example/fx"],
		"actions": ["quote"],
		"sellCurrency": "USD",
		"maxSellAmountMinor": 600000,
		"counterpartyBIC": "CHASUS33XXX"
	}]`
	rBadRef := httptest.NewRequest(http.MethodPost, issuer+"/oauth/token", strings.NewReader(url.Values{
		"grant_type":            {GrantTypeRefreshToken},
		"refresh_token":         {codeTok.RefreshToken},
		"authorization_details": {escalatedRefreshJSON},
	}.Encode()))
	rBadRef.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rBadRef.SetBasicAuth("rar-confidential-client", "rar-client-secret-xyz")
	wBadRef := httptest.NewRecorder()
	mux.ServeHTTP(wBadRef, rBadRef)
	if wBadRef.Code != http.StatusBadRequest || !strings.Contains(wBadRef.Body.String(), `"invalid_authorization_details"`) {
		t.Fatalf("expected 400 invalid_authorization_details on refresh_token Field escalation, got %d %s", wBadRef.Code, wBadRef.Body.String())
	}

	validRefreshJSON := `[{
		"type": "fx_spot_limit",
		"locations": ["https://api.rar-narrow.example/fx"],
		"actions": ["quote"],
		"sellCurrency": "USD",
		"maxSellAmountMinor": 500000,
		"counterpartyBIC": "CHASUS33XXX"
	}]`
	rGoodRef := httptest.NewRequest(http.MethodPost, issuer+"/oauth/token", strings.NewReader(url.Values{
		"grant_type":            {GrantTypeRefreshToken},
		"refresh_token":         {codeTok.RefreshToken},
		"authorization_details": {validRefreshJSON},
	}.Encode()))
	rGoodRef.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rGoodRef.SetBasicAuth("rar-confidential-client", "rar-client-secret-xyz")
	wGoodRef := httptest.NewRecorder()
	mux.ServeHTTP(wGoodRef, rGoodRef)
	if wGoodRef.Code != http.StatusOK {
		t.Fatalf("expected 200 OK on valid refresh_token RAR narrowing, got %d %s", wGoodRef.Code, wGoodRef.Body.String())
	}
	var refTok TokenResponse
	_ = json.Unmarshal(wGoodRef.Body.Bytes(), &refTok)
	if len(refTok.AuthorizationDetails) != 1 || !slices.Equal(refTok.AuthorizationDetails[0].Actions, []string{"quote"}) {
		t.Fatalf("expected refresh_token RAR narrowed to ['quote'], got %+v", refTok.AuthorizationDetails)
	}

	// 2d. /oauth/token CIBA grant narrowing (reject escalation, allow subset narrowing)
	rCIBAInit := httptest.NewRequest(http.MethodPost, issuer+"/oauth/bc-authorize", strings.NewReader(url.Values{
		"scope":                 {"openid fx:trade"},
		"login_hint":            {"rartrader"},
		"authorization_details": {initialRARJSON},
	}.Encode()))
	rCIBAInit.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rCIBAInit.SetBasicAuth("rar-confidential-client", "rar-client-secret-xyz")
	wCIBAInit := httptest.NewRecorder()
	mux.ServeHTTP(wCIBAInit, rCIBAInit)
	if wCIBAInit.Code != http.StatusOK {
		t.Fatalf("CIBA init failed: %d %s", wCIBAInit.Code, wCIBAInit.Body.String())
	}
	var cibaInit BackchannelAuthResponse
	_ = json.Unmarshal(wCIBAInit.Body.Bytes(), &cibaInit)
	if err := srv.ApproveBackchannelAuth(ctx, cibaInit.AuthReqID, nil); err != nil {
		t.Fatalf("ApproveBackchannelAuth: %v", err)
	}
	advance(6 * time.Second)

	// Escalation attempt on CIBA /oauth/token (before auth_req_id is consumed!) -> 400 invalid_authorization_details
	rCIBAEsc := httptest.NewRequest(http.MethodPost, issuer+"/oauth/token", strings.NewReader(url.Values{
		"grant_type":            {GrantTypeCIBA},
		"auth_req_id":           {cibaInit.AuthReqID},
		"authorization_details": {escalatedRefreshJSON},
	}.Encode()))
	rCIBAEsc.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rCIBAEsc.SetBasicAuth("rar-confidential-client", "rar-client-secret-xyz")
	wCIBAEsc := httptest.NewRecorder()
	mux.ServeHTTP(wCIBAEsc, rCIBAEsc)
	if wCIBAEsc.Code != http.StatusBadRequest || !strings.Contains(wCIBAEsc.Body.String(), `"invalid_authorization_details"`) {
		t.Fatalf("expected 400 invalid_authorization_details on CIBA RAR escalation, got %d %s", wCIBAEsc.Code, wCIBAEsc.Body.String())
	}

	// Valid subset narrowing on CIBA /oauth/token -> 200 OK
	advance(6 * time.Second)
	rCIBAGood := httptest.NewRequest(http.MethodPost, issuer+"/oauth/token", strings.NewReader(url.Values{
		"grant_type":            {GrantTypeCIBA},
		"auth_req_id":           {cibaInit.AuthReqID},
		"authorization_details": {validRefreshJSON},
	}.Encode()))
	rCIBAGood.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rCIBAGood.SetBasicAuth("rar-confidential-client", "rar-client-secret-xyz")
	wCIBAGood := httptest.NewRecorder()
	mux.ServeHTTP(wCIBAGood, rCIBAGood)
	if wCIBAGood.Code != http.StatusOK {
		t.Fatalf("expected 200 OK on CIBA RAR subset narrowing, got %d %s", wCIBAGood.Code, wCIBAGood.Body.String())
	}
	var cibaNarrowTok TokenResponse
	_ = json.Unmarshal(wCIBAGood.Body.Bytes(), &cibaNarrowTok)
	if len(cibaNarrowTok.AuthorizationDetails) != 1 || !slices.Equal(cibaNarrowTok.AuthorizationDetails[0].Actions, []string{"quote"}) {
		t.Fatalf("expected CIBA token RAR narrowed to ['quote'], got %+v", cibaNarrowTok.AuthorizationDetails)
	}
}

// ============================================================================
// 5. Resource Enforcement (at+jwt, /oauth/introspect, HasAuthorizationDetail,
//    RequireAuthorizationDetailMiddleware) & DPoP + mTLS Co-Binding
// ============================================================================

func TestRARResourceEnforcementIntrospectionAndDPoPMTLSCoBinding(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 11, 14, 18, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }

	pki := newTestPKIBundle(t, now)
	fapiClientLeaf := pki.issueClientCert(
		t,
		401,
		pkix.Name{CommonName: "cobound-fapi.bank.example"},
		[]string{"cobound-fapi.bank.example"},
		nil,
		nil,
		nil,
		now.Add(-time.Hour),
		now.Add(12*time.Hour),
	)
	wrongClientLeaf := pki.issueClientCert(
		t,
		402,
		pkix.Name{CommonName: "wrong-cert.bank.example"},
		[]string{"wrong-cert.bank.example"},
		nil,
		nil,
		nil,
		now.Add(-time.Hour),
		now.Add(12*time.Hour),
	)

	jarSignKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("ecdsa.GenerateKey JAR: %v", err)
	}
	dpopKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("ecdsa.GenerateKey DPoP: %v", err)
	}
	wrongDPoPKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("ecdsa.GenerateKey wrong DPoP: %v", err)
	}
	dpopJKT, err := ComputeJWKThumbprintSHA256(ecdsaPublicJWK(dpopKey.PublicKey))
	if err != nil {
		t.Fatalf("ComputeJWKThumbprintSHA256: %v", err)
	}

	authCfg := DefaultConfig()
	authCfg.Clock = clock
	authn, err := NewAuthenticator(authCfg)
	if err != nil {
		t.Fatalf("NewAuthenticator: %v", err)
	}
	regUser, err := authn.Register(ctx, RegisterInput{
		Email:       "fapi.cobound@bank.example",
		Username:    "fapicobound",
		Password:    "FAPI2-CoBound-Pass-2026!",
		Permissions: []string{"payments:write"},
		AutoVerify:  true,
	})
	if err != nil {
		t.Fatalf("Register: %v", err)
	}
	loginRes, err := authn.AuthenticatePassword(ctx, LoginInput{
		Identifier: "fapi.cobound@bank.example",
		Password:   "FAPI2-CoBound-Pass-2026!",
		ClientIP:   "127.0.0.1",
	})
	if err != nil {
		t.Fatalf("AuthenticatePassword: %v", err)
	}

	issuer := "https://auth.cobound.example"
	resourceBase := "https://api.cobound.example"
	srv, err := NewOAuth2Server(OAuth2ServerConfig{
		Issuer:                             issuer,
		DefaultAudience:                    resourceBase,
		Store:                              authn.Store(),
		Hasher:                             authn.Hasher(),
		TrustedClientCAs:                   pki.caPool,
		RequireSignedRequestObject:         true,
		AuthorizationDetailsTypesSupported: []string{"payment_initiation", "fx_settlement"},
		Clock:                              clock,
		Clients: []OAuthClientConfig{
			{
				ClientID:                              "fapi-cobound-client",
				TokenEndpointAuthMethod:               ClientAuthTLSClientAuth,
				TLSClientAuthSANDNS:                   "cobound-fapi.bank.example",
				TLSClientCertificateBoundAccessTokens: true,
				RequireDPoP:                           true,
				RequirePAR:                            true,
				RequireSignedRequestObject:            true,
				RequestObjectSigningAlg:               "ES256",
				RedirectURIs:                          []string{"https://app.cobound.example/cb"},
				AllowedGrantTypes:                     []string{GrantTypeAuthorizationCode, GrantTypeRefreshToken},
				AllowedScopes:                         []string{"openid", "offline_access", "payments:write"},
				JWKS:                                  []map[string]any{jarECPublicJWK(&jarSignKey.PublicKey, "jar-ec-1")},
			},
		},
	})
	if err != nil {
		t.Fatalf("NewOAuth2Server: %v", err)
	}
	mux := srv.Handler()

	// Issue a dual-bound (DPoP cnf.jkt + mTLS cnf["x5t#S256"]) access token carrying RAR authorization_details
	pkceVerifier := "cobound_jar_par_rar_dpop_mtls_verifier_0123456789_abcdefgh"
	parJAR := signJARRequestJWT(t, "ES256", "oauth-authz-req+jwt", "jar-ec-1", jarSignKey, map[string]any{
		"iss":                   "fapi-cobound-client",
		"aud":                   issuer,
		"client_id":             "fapi-cobound-client",
		"response_type":         "code",
		"redirect_uri":          "https://app.cobound.example/cb",
		"scope":                 "openid offline_access payments:write",
		"state":                 "st-cobound-1",
		"nonce":                 "nn-cobound-1",
		"code_challenge":        ComputePKCES256Challenge(pkceVerifier),
		"code_challenge_method": "S256",
		"dpop_jkt":              dpopJKT,
		"authorization_details": []map[string]any{
			{
				"type":               "payment_initiation",
				"locations":          []string{resourceBase + "/payments"},
				"actions":            []string{"read", "initiate"},
				"identifier":         "iban:DE89370400440532013000",
				"instructedAmount":   map[string]any{"currency": "EUR", "amount": "980.25"},
				"counterpartyBIC":    "COBADEFFXXX",
				"sellCurrency":       "USD",
				"maxSellAmountMinor": 125000,
			},
		},
		"jti": "jti-cobound-par-1",
		"iat": now.Unix(),
		"exp": now.Add(2 * time.Minute).Unix(),
	})

	parProof := signDPoPProofES256ForJARTest(t, dpopKey, http.MethodPost, issuer+"/oauth/par", now, "dpop-par-1", "", "")
	rPAR := httptest.NewRequest(http.MethodPost, issuer+"/oauth/par", strings.NewReader(url.Values{
		"client_id": {"fapi-cobound-client"},
		"request":   {parJAR},
	}.Encode()))
	rPAR.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rPAR.Header.Set("DPoP", parProof)
	rPAR.TLS = &tls.ConnectionState{PeerCertificates: []*x509.Certificate{fapiClientLeaf.cert}}
	wPAR := httptest.NewRecorder()
	mux.ServeHTTP(wPAR, rPAR)
	if wPAR.Code != http.StatusCreated {
		t.Fatalf("expected 201 Created from co-bound /oauth/par, got %d %s", wPAR.Code, wPAR.Body.String())
	}
	var parResp PushedAuthorizationResponse
	_ = json.Unmarshal(wPAR.Body.Bytes(), &parResp)

	rAuthz := httptest.NewRequest(http.MethodGet, issuer+"/oauth/authorize?client_id=fapi-cobound-client&request_uri="+url.QueryEscape(parResp.RequestURI), nil)
	rAuthz = rAuthz.WithContext(WithPrincipal(rAuthz.Context(), loginRes.Principal))
	wAuthz := httptest.NewRecorder()
	mux.ServeHTTP(wAuthz, rAuthz)
	if wAuthz.Code != http.StatusFound {
		t.Fatalf("expected 302 Found from /oauth/authorize, got %d %s", wAuthz.Code, wAuthz.Body.String())
	}
	redirLoc, _ := url.Parse(wAuthz.Header().Get("Location"))

	tokProof := signDPoPProofES256ForJARTest(t, dpopKey, http.MethodPost, issuer+"/oauth/token", now, "dpop-tok-1", "", "")
	rTok := httptest.NewRequest(http.MethodPost, issuer+"/oauth/token", strings.NewReader(url.Values{
		"grant_type":    {GrantTypeAuthorizationCode},
		"client_id":     {"fapi-cobound-client"},
		"code":          {redirLoc.Query().Get("code")},
		"redirect_uri":  {"https://app.cobound.example/cb"},
		"code_verifier": {pkceVerifier},
	}.Encode()))
	rTok.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rTok.Header.Set("DPoP", tokProof)
	rTok.TLS = &tls.ConnectionState{PeerCertificates: []*x509.Certificate{fapiClientLeaf.cert}}
	wTok := httptest.NewRecorder()
	mux.ServeHTTP(wTok, rTok)
	if wTok.Code != http.StatusOK {
		t.Fatalf("expected 200 OK from co-bound /oauth/token, got %d %s", wTok.Code, wTok.Body.String())
	}
	var tokOut TokenResponse
	_ = json.Unmarshal(wTok.Body.Bytes(), &tokOut)
	if tokOut.TokenType != "DPoP" || tokOut.AccessToken == "" || tokOut.RefreshToken == "" {
		t.Fatalf("unexpected co-bound token response: %+v", tokOut)
	}

	// 1. Verify at+jwt access token claims carry BOTH cnf.jkt, cnf["x5t#S256"], AND authorization_details!
	atClaims, err := srv.VerifyAccessToken(ctx, tokOut.AccessToken, issuer, resourceBase, []string{"payments:write"})
	if err != nil {
		t.Fatalf("VerifyAccessToken: %v", err)
	}
	if atClaims.Confirmation == nil || atClaims.Confirmation.JKT != dpopJKT || atClaims.Confirmation.X5TS256 != fapiClientLeaf.thumbprint {
		t.Fatalf("expected dual cnf (jkt + x5t#S256), got %+v", atClaims.Confirmation)
	}
	if len(atClaims.AuthorizationDetails) != 1 || atClaims.AuthorizationDetails[0].Fields["counterpartyBIC"] != "COBADEFFXXX" {
		t.Fatalf("expected authorization_details in at+jwt claims, got %+v", atClaims.AuthorizationDetails)
	}

	// 2. Unit checks on HasAuthorizationDetail
	if _, ok := HasAuthorizationDetail(nil, "payment_initiation", "initiate"); ok {
		t.Fatalf("expected false for nil claims")
	}
	if _, ok := HasAuthorizationDetail(atClaims, "", "initiate"); ok {
		t.Fatalf("expected false for empty detailType")
	}
	if _, ok := HasAuthorizationDetail(atClaims, "fx_settlement", "initiate"); ok {
		t.Fatalf("expected false for missing detailType")
	}
	if _, ok := HasAuthorizationDetail(atClaims, "payment_initiation", "cancel"); ok {
		t.Fatalf("expected false for ungranted action 'cancel'")
	}
	if matched, ok := HasAuthorizationDetail(atClaims, "payment_initiation", ""); !ok || matched.Identifier != "iban:DE89370400440532013000" {
		t.Fatalf("expected HasAuthorizationDetail with empty action to match type, got %+v ok=%v", matched, ok)
	}
	if matched, ok := HasAuthorizationDetail(atClaims, "payment_initiation", "initiate"); !ok || matched.Fields["sellCurrency"] != "USD" {
		t.Fatalf("expected HasAuthorizationDetail('payment_initiation','initiate') to match, got %+v ok=%v", matched, ok)
	}

	// 3. Verify /oauth/introspect returns authorization_details AND dual cnf for BOTH access_token and refresh_token!
	for _, tokVal := range []string{tokOut.AccessToken, tokOut.RefreshToken} {
		rIntro := httptest.NewRequest(http.MethodPost, issuer+"/oauth/introspect", strings.NewReader(url.Values{
			"client_id": {"fapi-cobound-client"},
			"token":     {tokVal},
		}.Encode()))
		rIntro.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rIntro.TLS = &tls.ConnectionState{PeerCertificates: []*x509.Certificate{fapiClientLeaf.cert}}
		wIntro := httptest.NewRecorder()
		mux.ServeHTTP(wIntro, rIntro)
		if wIntro.Code != http.StatusOK {
			t.Fatalf("POST /oauth/introspect failed: %d %s", wIntro.Code, wIntro.Body.String())
		}
		var intro IntrospectionResponse
		_ = json.Unmarshal(wIntro.Body.Bytes(), &intro)
		if !intro.Active || intro.Confirmation == nil || intro.Confirmation.JKT != dpopJKT || intro.Confirmation.X5TS256 != fapiClientLeaf.thumbprint {
			t.Fatalf("expected active dual-cnf introspection, got %+v", intro)
		}
		if len(intro.AuthorizationDetails) != 1 || intro.AuthorizationDetails[0].Type != "payment_initiation" {
			t.Fatalf("expected authorization_details in introspection response, got %+v", intro.AuthorizationDetails)
		}
	}

	// 4. RequireAuthorizationDetailMiddleware HTTP enforcement (401, 403 insufficient_scope, 200 OK + context extraction + DPoP/mTLS co-binding)
	resourceMux := http.NewServeMux()
	resourceMux.Handle("/payments/initiate", srv.RequireAuthorizationDetailMiddleware("payment_initiation", "initiate")(
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			detail, ok := AuthorizationDetailFromContext(r.Context())
			if !ok {
				t.Errorf("AuthorizationDetailFromContext missing on matched request")
			}
			p := MustPrincipalFromContext(r.Context())
			cert, hasCert := ClientCertificateFromContext(r.Context())
			proof, hasProof := DPoPProofFromContext(r.Context())
			if !hasCert || cert == nil || !hasProof || proof == nil {
				t.Errorf("expected both ClientCertificate and DPoPProof in context")
			}
			amtMap, _ := detail.Fields["instructedAmount"].(map[string]any)
			writeOAuthJSON(w, http.StatusOK, map[string]any{
				"account_id":       p.AccountID,
				"method":           string(p.Method),
				"identifier":       detail.Identifier,
				"amount":           amtMap["amount"],
				"counterparty_bic": detail.Fields["counterpartyBIC"],
				"max_sell_minor":   detail.Fields["maxSellAmountMinor"],
			})
		}),
	))
	// Endpoint requiring an action NOT in the token ("cancel")
	resourceMux.Handle("/payments/cancel", srv.RequireAuthorizationDetailMiddleware("payment_initiation", "cancel")(
		http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
		}),
	))
	// Endpoint requiring a type NOT in the token ("fx_settlement") — also test chaining after DPoPResourceMiddleware!
	resourceMux.Handle("/fx/settle",
		srv.DPoPResourceMiddleware(DPoPResourceOptions{RequiredAudience: resourceBase})(
			RequireAuthorizationDetailMiddleware(srv, "fx_settlement", "settle")(
				http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					w.WriteHeader(http.StatusOK)
				}),
			),
		),
	)

	// 4a. Nil-server middleware without upstream context -> 401 invalid_token
	nilSrvHandler := RequireAuthorizationDetailMiddleware(nil, "payment_initiation", "initiate")(
		http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }),
	)
	wNilSrv := httptest.NewRecorder()
	nilSrvHandler.ServeHTTP(wNilSrv, httptest.NewRequest(http.MethodPost, resourceBase+"/payments/initiate", nil))
	if wNilSrv.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 when srv is nil and no claims in context, got %d", wNilSrv.Code)
	}

	// 4b. Missing token & bad token -> 401 Unauthorized
	for _, authHdr := range []string{"", "Basic dXNlcjpwYXNz", "Bearer malformed.jwt.token"} {
		req := httptest.NewRequest(http.MethodPost, resourceBase+"/payments/initiate", nil)
		if authHdr != "" {
			req.Header.Set("Authorization", authHdr)
		}
		w := httptest.NewRecorder()
		resourceMux.ServeHTTP(w, req)
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("expected 401 for Authorization=%q, got %d", authHdr, w.Code)
		}
	}

	// 4c. Co-binding failures: Bearer downgrade, wrong DPoP key, missing client cert, wrong client cert -> ALL 401!
	reqBearerDowngrade := httptest.NewRequest(http.MethodPost, resourceBase+"/payments/initiate", nil)
	reqBearerDowngrade.Header.Set("Authorization", "Bearer "+tokOut.AccessToken)
	reqBearerDowngrade.TLS = &tls.ConnectionState{PeerCertificates: []*x509.Certificate{fapiClientLeaf.cert}}
	wBearerDowngrade := httptest.NewRecorder()
	resourceMux.ServeHTTP(wBearerDowngrade, reqBearerDowngrade)
	if wBearerDowngrade.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on Bearer downgrade of DPoP-bound token, got %d", wBearerDowngrade.Code)
	}

	reqWrongDPoP := httptest.NewRequest(http.MethodPost, resourceBase+"/payments/initiate", nil)
	reqWrongDPoP.Header.Set("Authorization", "DPoP "+tokOut.AccessToken)
	reqWrongDPoP.Header.Set("DPoP", signDPoPProofES256ForJARTest(t, wrongDPoPKey, http.MethodPost, resourceBase+"/payments/initiate", now, "dpop-res-badkey", tokOut.AccessToken, ""))
	reqWrongDPoP.TLS = &tls.ConnectionState{PeerCertificates: []*x509.Certificate{fapiClientLeaf.cert}}
	wWrongDPoP := httptest.NewRecorder()
	resourceMux.ServeHTTP(wWrongDPoP, reqWrongDPoP)
	if wWrongDPoP.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for wrong DPoP key, got %d", wWrongDPoP.Code)
	}

	reqNoCert := httptest.NewRequest(http.MethodPost, resourceBase+"/payments/initiate", nil)
	reqNoCert.Header.Set("Authorization", "DPoP "+tokOut.AccessToken)
	reqNoCert.Header.Set("DPoP", signDPoPProofES256ForJARTest(t, dpopKey, http.MethodPost, resourceBase+"/payments/initiate", now, "dpop-res-nocert", tokOut.AccessToken, ""))
	wNoCert := httptest.NewRecorder()
	resourceMux.ServeHTTP(wNoCert, reqNoCert)
	if wNoCert.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 when mTLS client cert is missing on co-bound token, got %d", wNoCert.Code)
	}

	reqWrongCert := httptest.NewRequest(http.MethodPost, resourceBase+"/payments/initiate", nil)
	reqWrongCert.Header.Set("Authorization", "DPoP "+tokOut.AccessToken)
	reqWrongCert.Header.Set("DPoP", signDPoPProofES256ForJARTest(t, dpopKey, http.MethodPost, resourceBase+"/payments/initiate", now, "dpop-res-wrongcert", tokOut.AccessToken, ""))
	reqWrongCert.TLS = &tls.ConnectionState{PeerCertificates: []*x509.Certificate{wrongClientLeaf.cert}}
	wWrongCert := httptest.NewRecorder()
	resourceMux.ServeHTTP(wWrongCert, reqWrongCert)
	if wWrongCert.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 when mTLS client cert mismatches x5t#S256, got %d", wWrongCert.Code)
	}

	// 4d. Missing action ("cancel") -> 403 Forbidden insufficient_scope!
	reqMissingAction := httptest.NewRequest(http.MethodPost, resourceBase+"/payments/cancel", nil)
	reqMissingAction.Header.Set("Authorization", "DPoP "+tokOut.AccessToken)
	reqMissingAction.Header.Set("DPoP", signDPoPProofES256ForJARTest(t, dpopKey, http.MethodPost, resourceBase+"/payments/cancel", now, "dpop-res-403-act", tokOut.AccessToken, ""))
	reqMissingAction.TLS = &tls.ConnectionState{PeerCertificates: []*x509.Certificate{fapiClientLeaf.cert}}
	wMissingAction := httptest.NewRecorder()
	resourceMux.ServeHTTP(wMissingAction, reqMissingAction)
	if wMissingAction.Code != http.StatusForbidden ||
		!strings.Contains(wMissingAction.Header().Get("WWW-Authenticate"), `DPoP error="insufficient_scope"`) ||
		!strings.Contains(wMissingAction.Body.String(), `"insufficient_scope"`) {
		t.Fatalf("expected 403 insufficient_scope for missing action, got %d hdr=%q body=%s",
			wMissingAction.Code, wMissingAction.Header().Get("WWW-Authenticate"), wMissingAction.Body.String())
	}

	// 4e. Missing type ("fx_settlement", chained after DPoPResourceMiddleware) -> 403 Forbidden insufficient_scope!
	reqMissingType := httptest.NewRequest(http.MethodPost, resourceBase+"/fx/settle", nil)
	reqMissingType.Header.Set("Authorization", "DPoP "+tokOut.AccessToken)
	reqMissingType.Header.Set("DPoP", signDPoPProofES256ForJARTest(t, dpopKey, http.MethodPost, resourceBase+"/fx/settle", now, "dpop-res-403-type", tokOut.AccessToken, ""))
	reqMissingType.TLS = &tls.ConnectionState{PeerCertificates: []*x509.Certificate{fapiClientLeaf.cert}}
	wMissingType := httptest.NewRecorder()
	resourceMux.ServeHTTP(wMissingType, reqMissingType)
	if wMissingType.Code != http.StatusForbidden || !strings.Contains(wMissingType.Body.String(), `"insufficient_scope"`) {
		t.Fatalf("expected 403 insufficient_scope for missing RAR type, got %d %s", wMissingType.Code, wMissingType.Body.String())
	}

	// 4f. Matching DPoP + mTLS + RAR type & action -> 200 OK with full domain Fields in AuthorizationDetailFromContext!
	reqOK := httptest.NewRequest(http.MethodPost, resourceBase+"/payments/initiate", nil)
	reqOK.Header.Set("Authorization", "DPoP "+tokOut.AccessToken)
	reqOK.Header.Set("DPoP", signDPoPProofES256ForJARTest(t, dpopKey, http.MethodPost, resourceBase+"/payments/initiate", now, "dpop-res-200-ok", tokOut.AccessToken, ""))
	reqOK.TLS = &tls.ConnectionState{PeerCertificates: []*x509.Certificate{fapiClientLeaf.cert}}
	wOK := httptest.NewRecorder()
	resourceMux.ServeHTTP(wOK, reqOK)
	if wOK.Code != http.StatusOK {
		t.Fatalf("expected 200 OK on valid co-bound RAR resource call, got %d %s", wOK.Code, wOK.Body.String())
	}
	var resBody map[string]any
	_ = json.Unmarshal(wOK.Body.Bytes(), &resBody)
	if resBody["account_id"] != regUser.Account.ID ||
		resBody["method"] != string(MethodDPoP) ||
		resBody["identifier"] != "iban:DE89370400440532013000" ||
		resBody["amount"] != "980.25" ||
		resBody["counterparty_bic"] != "COBADEFFXXX" ||
		resBody["max_sell_minor"] != float64(125000) {
		t.Fatalf("unexpected RAR resource payload: %+v", resBody)
	}
}

// ============================================================================
// 6. Benchmarks (-benchmem ready)
// ============================================================================

func BenchmarkVerifyJARRequestObject(b *testing.B) {
	now := time.Date(2026, 11, 14, 19, 0, 0, 0, time.UTC)
	ecKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		b.Fatalf("ecdsa.GenerateKey: %v", err)
	}
	issuer := "https://auth.bench-jar.example"
	srv, err := NewOAuth2Server(OAuth2ServerConfig{
		Issuer:                             issuer,
		AuthorizationDetailsTypesSupported: []string{"payment_initiation"},
		Clock:                              func() time.Time { return now },
		Clients: []OAuthClientConfig{
			{
				ClientID:                "bench-jar-client",
				Public:                  true,
				RequestObjectSigningAlg: "ES256",
				RedirectURIs:            []string{"https://app.bench-jar.example/cb"},
				AllowedGrantTypes:       []string{GrantTypeAuthorizationCode},
				AllowedScopes:           []string{"openid", "payments:write"},
				JWKS:                    []map[string]any{jarECPublicJWK(&ecKey.PublicKey, "bench-ec-1")},
			},
		},
	})
	if err != nil {
		b.Fatalf("NewOAuth2Server: %v", err)
	}

	pkce := ComputePKCES256Challenge("bench_jar_pkce_verifier_0123456789_abcdefghijklmnopqr")
	signedJAR := signJARRequestJWT(b, "ES256", "oauth-authz-req+jwt", "bench-ec-1", ecKey, map[string]any{
		"iss":                   "bench-jar-client",
		"aud":                   issuer,
		"client_id":             "bench-jar-client",
		"response_type":         "code",
		"redirect_uri":          "https://app.bench-jar.example/cb",
		"scope":                 "openid payments:write",
		"state":                 "bench-state",
		"nonce":                 "bench-nonce",
		"code_challenge":        pkce,
		"code_challenge_method": "S256",
		"iat":                   now.Unix(),
		"exp":                   now.Add(5 * time.Minute).Unix(),
		"authorization_details": []map[string]any{
			{
				"type":             "payment_initiation",
				"actions":          []string{"initiate"},
				"instructedAmount": map[string]any{"currency": "EUR", "amount": "250.00"},
				"counterpartyBIC":  "DEUTDEFFXXX",
			},
		},
	})

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		claims, err := srv.VerifyAuthorizationRequestObject(signedJAR, "bench-jar-client")
		if err != nil || claims == nil {
			b.Fatalf("VerifyAuthorizationRequestObject: %v", err)
		}
	}
}

func BenchmarkParseAndNarrowRAR(b *testing.B) {
	consentedRaw := `[
		{
			"type": "payment_initiation",
			"locations": ["https://api.bank.example/v2/payments", "https://api.bank.example/v2/wires"],
			"actions": ["read", "initiate", "cancel"],
			"datatypes": ["sepa_instant"],
			"identifier": "iban:DE89370400440532013000",
			"instructedAmount": {"currency": "EUR", "amount": "1500.00"},
			"counterpartyBIC": "DEUTDEFFXXX"
		},
		{
			"type": "fx_spot_limit",
			"locations": ["https://fx.bank.example/v1/orders"],
			"actions": ["quote", "execute"],
			"sellCurrency": "USD",
			"maxSellAmountMinor": 500000
		}
	]`
	narrowRaw := `[
		{
			"type": "payment_initiation",
			"locations": ["https://api.bank.example/v2/payments"],
			"actions": ["initiate"],
			"datatypes": ["sepa_instant"],
			"identifier": "iban:DE89370400440532013000",
			"instructedAmount": {"currency": "EUR", "amount": "1500.00"},
			"counterpartyBIC": "DEUTDEFFXXX"
		}
	]`
	consented, err := ParseAuthorizationDetailsJSON(consentedRaw)
	if err != nil {
		b.Fatalf("ParseAuthorizationDetailsJSON consented: %v", err)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		requested, err := ParseAuthorizationDetailsJSON(narrowRaw)
		if err != nil {
			b.Fatalf("ParseAuthorizationDetailsJSON: %v", err)
		}
		for idx := range requested {
			if err := ValidateAuthorizationDetail(requested[idx]); err != nil {
				b.Fatalf("ValidateAuthorizationDetail: %v", err)
			}
		}
		narrowed, err := NarrowAuthorizationDetails(requested, consented)
		if err != nil || len(narrowed) != 1 {
			b.Fatalf("NarrowAuthorizationDetails: %v", err)
		}
	}
}

func BenchmarkJARPARRARDPoPLifecycle(b *testing.B) {
	ctx := context.Background()
	now := time.Date(2026, 11, 14, 19, 30, 0, 0, time.UTC)

	jarKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		b.Fatalf("ecdsa.GenerateKey JAR: %v", err)
	}
	dpopKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		b.Fatalf("ecdsa.GenerateKey DPoP: %v", err)
	}
	dpopJKT, err := ComputeJWKThumbprintSHA256(ecdsaPublicJWK(dpopKey.PublicKey))
	if err != nil {
		b.Fatalf("ComputeJWKThumbprintSHA256: %v", err)
	}

	authCfg := DefaultConfig()
	authCfg.Clock = func() time.Time { return now }
	authn, err := NewAuthenticator(authCfg)
	if err != nil {
		b.Fatalf("NewAuthenticator: %v", err)
	}
	regUser, err := authn.Register(ctx, RegisterInput{
		Email:       "bench.fapi2@bank.example",
		Username:    "benchfapi2",
		Password:    "Bench-FAPI2-Strong-2026!",
		Permissions: []string{"payments:write"},
		AutoVerify:  true,
	})
	if err != nil {
		b.Fatalf("Register: %v", err)
	}

	issuer := "https://auth.bench-fapi2.example"
	resourceURL := "https://api.bench-fapi2.example/payments"
	srv, err := NewOAuth2Server(OAuth2ServerConfig{
		Issuer:                             issuer,
		DefaultAudience:                    "https://api.bench-fapi2.example",
		Store:                              authn.Store(),
		Hasher:                             authn.Hasher(),
		RequireSignedRequestObject:         true,
		AuthorizationDetailsTypesSupported: []string{"payment_initiation"},
		Clock:                              func() time.Time { return now },
		Clients: []OAuthClientConfig{
			{
				ClientID:                   "bench-fapi2-client",
				ClientSecretHash:           HashClientSecretSHA256("bench-fapi2-secret"),
				TokenEndpointAuthMethod:    "client_secret_basic",
				RequireDPoP:                true,
				RequirePAR:                 true,
				RequireSignedRequestObject: true,
				RequestObjectSigningAlg:    "ES256",
				RedirectURIs:               []string{"https://app.bench-fapi2.example/cb"},
				AllowedGrantTypes:          []string{GrantTypeAuthorizationCode},
				AllowedScopes:              []string{"openid", "payments:write"},
				JWKS:                       []map[string]any{jarECPublicJWK(&jarKey.PublicKey, "jar-1")},
			},
		},
	})
	if err != nil {
		b.Fatalf("NewOAuth2Server: %v", err)
	}
	mux := srv.Handler()
	protectedResource := srv.RequireAuthorizationDetailMiddleware("payment_initiation", "initiate")(
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if _, ok := AuthorizationDetailFromContext(r.Context()); !ok {
				b.Errorf("missing AuthorizationDetail in context")
			}
			w.WriteHeader(http.StatusOK)
		}),
	)

	pkceVerifier := "bench_fapi2_lifecycle_pkce_verifier_0123456789_abcdefghijk"
	pkceChallenge := ComputePKCES256Challenge(pkceVerifier)
	narrowedTokenRAR := `[{"type":"payment_initiation","locations":["https://api.bench-fapi2.example/payments"],"actions":["initiate"],"instructedAmount":{"currency":"EUR","amount":"100.00"}}]`

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		sfx := strconv.Itoa(i)

		// 1. Signed ES256 JAR -> POST /oauth/par
		jarJWT := signJARRequestJWT(b, "ES256", "oauth-authz-req+jwt", "jar-1", jarKey, map[string]any{
			"iss":                   "bench-fapi2-client",
			"aud":                   issuer,
			"client_id":             "bench-fapi2-client",
			"response_type":         "code",
			"redirect_uri":          "https://app.bench-fapi2.example/cb",
			"scope":                 "openid payments:write",
			"state":                 "st-" + sfx,
			"code_challenge":        pkceChallenge,
			"code_challenge_method": "S256",
			"dpop_jkt":              dpopJKT,
			"authorization_details": []map[string]any{
				{
					"type":             "payment_initiation",
					"locations":        []string{resourceURL},
					"actions":          []string{"read", "initiate"},
					"instructedAmount": map[string]any{"currency": "EUR", "amount": "100.00"},
				},
			},
			"jti": "jar-" + sfx,
			"iat": now.Unix(),
			"exp": now.Add(2 * time.Minute).Unix(),
		})
		rPAR := httptest.NewRequest(http.MethodPost, issuer+"/oauth/par", strings.NewReader(url.Values{
			"request": {jarJWT},
		}.Encode()))
		rPAR.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rPAR.SetBasicAuth("bench-fapi2-client", "bench-fapi2-secret")
		rPAR.Header.Set("DPoP", signDPoPProofES256ForJARTest(b, dpopKey, http.MethodPost, issuer+"/oauth/par", now, "dpop-par-"+sfx, "", ""))
		wPAR := httptest.NewRecorder()
		mux.ServeHTTP(wPAR, rPAR)
		if wPAR.Code != http.StatusCreated {
			b.Fatalf("PAR status=%d body=%s", wPAR.Code, wPAR.Body.String())
		}
		var parOut PushedAuthorizationResponse
		_ = json.Unmarshal(wPAR.Body.Bytes(), &parOut)

		// 2. Resource owner consent
		authzOut, err := srv.Authorize(ctx, AuthorizeCodeRequest{
			ClientID:   "bench-fapi2-client",
			AccountID:  regUser.Account.ID,
			RequestURI: parOut.RequestURI,
		})
		if err != nil {
			b.Fatalf("Authorize: %v", err)
		}

		// 3. POST /oauth/token (DPoP + narrowed RAR)
		rTok := httptest.NewRequest(http.MethodPost, issuer+"/oauth/token", strings.NewReader(url.Values{
			"grant_type":            {GrantTypeAuthorizationCode},
			"code":                  {authzOut.Code},
			"redirect_uri":          {"https://app.bench-fapi2.example/cb"},
			"code_verifier":         {pkceVerifier},
			"authorization_details": {narrowedTokenRAR},
		}.Encode()))
		rTok.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rTok.SetBasicAuth("bench-fapi2-client", "bench-fapi2-secret")
		rTok.Header.Set("DPoP", signDPoPProofES256ForJARTest(b, dpopKey, http.MethodPost, issuer+"/oauth/token", now, "dpop-tok-"+sfx, "", ""))
		wTok := httptest.NewRecorder()
		mux.ServeHTTP(wTok, rTok)
		if wTok.Code != http.StatusOK {
			b.Fatalf("Token status=%d body=%s", wTok.Code, wTok.Body.String())
		}
		var tokOut TokenResponse
		_ = json.Unmarshal(wTok.Body.Bytes(), &tokOut)

		// 4. Protected resource enforcement via RequireAuthorizationDetailMiddleware
		rRes := httptest.NewRequest(http.MethodPost, resourceURL, nil)
		rRes.Header.Set("Authorization", "DPoP "+tokOut.AccessToken)
		rRes.Header.Set("DPoP", signDPoPProofES256ForJARTest(b, dpopKey, http.MethodPost, resourceURL, now, "dpop-res-"+sfx, tokOut.AccessToken, ""))
		wRes := httptest.NewRecorder()
		protectedResource.ServeHTTP(wRes, rRes)
		if wRes.Code != http.StatusOK {
			b.Fatalf("Resource status=%d body=%s", wRes.Code, wRes.Body.String())
		}
	}
}
