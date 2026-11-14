package auth

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestRFC3394AES256KeyWrapOfficialVector(t *testing.T) {
	// RFC 3394 §4.6: 256-bit KEK wrapping 256-bit key data.
	kek, err := hex.DecodeString("000102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f")
	if err != nil {
		t.Fatal(err)
	}
	keyData, err := hex.DecodeString("00112233445566778899aabbccddeeff000102030405060708090a0b0c0d0e0f")
	if err != nil {
		t.Fatal(err)
	}
	wantCipherHex := "28c9f404c4b810f4cbccb35cfb87f8263f5786e2d80ed326cbc7f0e71a99f43bfb988b9b7a02dd21"

	wrapped, err := aesKeyWrapRFC3394(kek, keyData)
	if err != nil {
		t.Fatalf("aesKeyWrapRFC3394: %v", err)
	}
	if got := hex.EncodeToString(wrapped); got != wantCipherHex {
		t.Fatalf("RFC 3394 §4.6 ciphertext mismatch:\n got: %s\nwant: %s", got, wantCipherHex)
	}

	unwrapped, err := aesKeyUnwrapRFC3394(kek, wrapped)
	if err != nil {
		t.Fatalf("aesKeyUnwrapRFC3394: %v", err)
	}
	if !bytes.Equal(unwrapped, keyData) {
		t.Fatalf("unwrapped key mismatch")
	}

	// Tampering a single bit must fail constant-time RFC 3394 integrity check.
	tampered := bytes.Clone(wrapped)
	tampered[0] ^= 0x01
	if _, err := aesKeyUnwrapRFC3394(kek, tampered); !errors.Is(err, ErrInvalidJWE) {
		t.Fatalf("expected ErrInvalidJWE on tampered RFC 3394 ciphertext, got %v", err)
	}
}

func TestEncryptAndDecryptJARRequestObjectAllAlgorithmsAndHardening(t *testing.T) {
	now := time.Date(2026, 11, 14, 15, 0, 0, 0, time.UTC)
	clientSignKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	innerJWS := signJARRequestJWT(t, "ES256", "oauth-authz-req+jwt", "client-sig-1", clientSignKey, map[string]any{
		"iss":                   "client-jwe",
		"aud":                   "https://auth.rawgo.example",
		"client_id":             "client-jwe",
		"response_type":         "code",
		"redirect_uri":          "https://app.example/cb",
		"scope":                 "openid profile",
		"code_challenge":        ComputePKCES256Challenge("verifier-0123456789abcdefghijklmnopqrstuvwxyzABCDEFG"),
		"code_challenge_method": "S256",
		"jti":                   "jar-jti-1",
		"iat":                   now.Unix(),
		"exp":                   now.Add(2 * time.Minute).Unix(),
	})

	rsaEncKey := getSharedJARRSAKey(t)
	p256EncKey, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	x25519EncKey, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}

	serverKeys := []JWEKeyMaterial{
		{KID: "srv-rsa-enc", Alg: JWEAlgRSAOAEP256, Use: "enc", RSAPrivateKey: rsaEncKey},
		{KID: "srv-p256-enc", Use: "enc", ECDHPrivateKey: p256EncKey},
		{KID: "srv-x25519-enc", Use: "enc", ECDHPrivateKey: x25519EncKey},
	}

	// Ensure String() and GoString() redact private material.
	for _, k := range serverKeys {
		if !strings.Contains(k.String(), "[REDACTED]") || !strings.Contains(k.GoString(), "[REDACTED]") {
			t.Fatalf("expected JWEKeyMaterial redaction, got %s", k.String())
		}
	}

	cases := []struct {
		name string
		pub  JWEKeyMaterial
		alg  string
	}{
		{
			name: "RSA-OAEP-256+A256GCM",
			pub:  JWEKeyMaterial{KID: "srv-rsa-enc", RSAPublicKey: &rsaEncKey.PublicKey},
			alg:  JWEAlgRSAOAEP256,
		},
		{
			name: "ECDH-ES(P-256)+A256GCM",
			pub:  JWEKeyMaterial{KID: "srv-p256-enc", ECDHPublicKey: p256EncKey.PublicKey()},
			alg:  JWEAlgECDHES,
		},
		{
			name: "ECDH-ES(X25519)+A256GCM",
			pub:  JWEKeyMaterial{KID: "srv-x25519-enc", ECDHPublicKey: x25519EncKey.PublicKey()},
			alg:  JWEAlgECDHES,
		},
		{
			name: "ECDH-ES+A256KW(P-256)+A256GCM",
			pub:  JWEKeyMaterial{KID: "srv-p256-enc", ECDHPublicKey: p256EncKey.PublicKey()},
			alg:  JWEAlgECDHESA256KW,
		},
		{
			name: "ECDH-ES+A256KW(X25519)+A256GCM",
			pub:  JWEKeyMaterial{KID: "srv-x25519-enc", ECDHPublicKey: x25519EncKey.PublicKey()},
			alg:  JWEAlgECDHESA256KW,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			pubJWK, err := tc.pub.PublicJWK()
			if err != nil {
				t.Fatalf("PublicJWK: %v", err)
			}
			parsedPub, err := ParseJWEPublicKeyFromJWK(pubJWK)
			if err != nil {
				t.Fatalf("ParseJWEPublicKeyFromJWK: %v", err)
			}

			compact, err := EncryptJARRequestObject(innerJWS, parsedPub, tc.alg, JWEEncA256GCM)
			if err != nil {
				t.Fatalf("EncryptJARRequestObject: %v", err)
			}
			if strings.Count(compact, ".") != 4 {
				t.Fatalf("expected 5-part compact JWE, got %d dots", strings.Count(compact, "."))
			}

			gotInner, hdr, err := DecryptJARRequestObject(compact, serverKeys)
			if err != nil {
				t.Fatalf("DecryptJARRequestObject: %v", err)
			}
			if gotInner != innerJWS {
				t.Fatalf("decrypted inner JWS mismatch")
			}
			if hdr.Alg != tc.alg || hdr.Enc != JWEEncA256GCM {
				t.Fatalf("unexpected header alg=%q enc=%q", hdr.Alg, hdr.Enc)
			}

			// Tamper AAD (protected header) -> GCM authentication failure.
			parts := strings.Split(compact, ".")
			tamperedHdrJSON, _ := json.Marshal(map[string]any{
				"alg": hdr.Alg,
				"enc": hdr.Enc,
				"kid": hdr.Kid,
				"cty": "JWT",
				"epk": hdr.EPK,
			})
			tamperedAAD := strings.Join([]string{
				base64.RawURLEncoding.EncodeToString(tamperedHdrJSON),
				parts[1], parts[2], parts[3], parts[4],
			}, ".")
			if _, _, err := DecryptJARRequestObject(tamperedAAD, serverKeys); !errors.Is(err, ErrInvalidJWE) {
				t.Fatalf("expected ErrInvalidJWE on tampered protected header AAD, got %v", err)
			}

			// Tamper auth tag -> GCM authentication failure.
			tagBytes, _ := base64.RawURLEncoding.DecodeString(parts[4])
			tagBytes[0] ^= 0xff
			tamperedTag := strings.Join([]string{
				parts[0], parts[1], parts[2], parts[3], base64.RawURLEncoding.EncodeToString(tagBytes),
			}, ".")
			if _, _, err := DecryptJARRequestObject(tamperedTag, serverKeys); !errors.Is(err, ErrInvalidJWE) {
				t.Fatalf("expected ErrInvalidJWE on tampered GCM tag, got %v", err)
			}
		})
	}

	// Reject "alg":"none" and unconfigured "alg":"dir".
	noneHdr := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"none","enc":"A256GCM","cty":"JWT"}`))
	fakeIV := base64.RawURLEncoding.EncodeToString(make([]byte, 12))
	fakeTag := base64.RawURLEncoding.EncodeToString(make([]byte, 16))
	if _, _, err := DecryptJARRequestObject(noneHdr+".."+fakeIV+".YWJj."+fakeTag, serverKeys); !errors.Is(err, ErrInvalidJWE) || !errors.Is(err, ErrInvalidRequestObject) {
		t.Fatalf("expected ErrInvalidJWE & ErrInvalidRequestObject for alg=none, got %v", err)
	}
	dirHdr := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"dir","enc":"A256GCM","cty":"JWT"}`))
	if _, _, err := DecryptJARRequestObject(dirHdr+".."+fakeIV+".YWJj."+fakeTag, serverKeys); !errors.Is(err, ErrInvalidJWE) {
		t.Fatalf("expected ErrInvalidJWE for unconfigured alg=dir, got %v", err)
	}

	// Reject > 64 KiB compact JWE.
	oversized := dirHdr + ".." + fakeIV + "." + strings.Repeat("A", MaxCompactJWEBytes+10) + "." + fakeTag
	if _, _, err := DecryptJARRequestObject(oversized, serverKeys); !errors.Is(err, ErrInvalidJWE) {
		t.Fatalf("expected ErrInvalidJWE for >64 KiB JWE, got %v", err)
	}

	// Reject off-curve P-256 epk.
	badEPKHdr, _ := json.Marshal(map[string]any{
		"alg": JWEAlgECDHES,
		"enc": JWEEncA256GCM,
		"cty": "JWT",
		"epk": map[string]any{
			"kty": "EC",
			"crv": "P-256",
			"x":   base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{0x11}, 32)),
			"y":   base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{0x22}, 32)),
		},
	})
	if _, _, err := DecryptJARRequestObject(base64.RawURLEncoding.EncodeToString(badEPKHdr)+".."+fakeIV+".YWJj."+fakeTag, serverKeys); !errors.Is(err, ErrInvalidJWE) {
		t.Fatalf("expected ErrInvalidJWE for off-curve P-256 epk, got %v", err)
	}

	// Security hardening: an attacker who encrypts an UNSIGNED JSON claims payload (or missing cty)
	// directly to the AS public key MUST be rejected so client JWS signature authentication cannot be bypassed!
	ephem, _ := ecdh.P256().GenerateKey(rand.Reader)
	sharedZ, _ := ephem.ECDH(p256EncKey.PublicKey())
	cek, _ := concatKDFSHA256(sharedZ, JWEEncA256GCM, nil, nil, 256)
	epkJWK, _ := ecdhPublicKeyToJWK(ephem.PublicKey())

	for _, badCase := range []struct {
		name      string
		cty       string
		plaintext string
	}{
		{name: "missing_cty", cty: "", plaintext: innerJWS},
		{name: "json_cty_bypass", cty: "json", plaintext: `{"iss":"client-jwe","aud":"https://auth.rawgo.example","client_id":"client-jwe"}`},
		{name: "jwt_cty_with_unsigned_json_body", cty: "JWT", plaintext: `{"iss":"client-jwe","aud":"https://auth.rawgo.example","client_id":"client-jwe"}`},
		{name: "jwt_cty_with_alg_none_jws", cty: "JWT", plaintext: base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"none"}`)) + ".e30.c2ln"},
	} {
		t.Run(badCase.name, func(t *testing.T) {
			hdrMap := map[string]any{
				"alg": JWEAlgECDHES,
				"enc": JWEEncA256GCM,
				"kid": "srv-p256-enc",
				"epk": epkJWK,
			}
			if badCase.cty != "" {
				hdrMap["cty"] = badCase.cty
			}
			rawHdr, _ := json.Marshal(hdrMap)
			prot := base64.RawURLEncoding.EncodeToString(rawHdr)
			iv := make([]byte, 12)
			block, _ := newAESCipherForTest(cek)
			sealed := block.Seal(nil, iv, []byte(badCase.plaintext), []byte(prot))
			ct := sealed[:len(sealed)-16]
			tg := sealed[len(sealed)-16:]
			forged := strings.Join([]string{
				prot, "",
				base64.RawURLEncoding.EncodeToString(iv),
				base64.RawURLEncoding.EncodeToString(ct),
				base64.RawURLEncoding.EncodeToString(tg),
			}, ".")
			if _, _, err := DecryptJARRequestObject(forged, serverKeys); !errors.Is(err, ErrInvalidJWE) {
				t.Fatalf("expected ErrInvalidJWE for %s, got %v", badCase.name, err)
			}
		})
	}
}

func newAESCipherForTest(cek []byte) (cipher.AEAD, error) {
	b, err := aes.NewCipher(cek)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(b)
}

func TestOAuth2ServerEncryptedJAREndToEndAuthorizePARAndCIBA(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 11, 14, 15, 30, 0, 0, time.UTC)

	store := NewMemoryStore()
	if err := store.CreateAccount(ctx, &Account{
		ID:            "acct-jar-jwe",
		TenantID:      "default",
		Email:         "alice@rawgo.example",
		Username:      "alice",
		DisplayName:   "Alice Doe",
		SecurityEpoch: 1,
		Status:        StatusActive,
		EmailVerified: true,
		CreatedAt:     now,
		UpdatedAt:     now,
	}); err != nil {
		t.Fatal(err)
	}

	clientSignPriv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	clientCert, clientCertPEM := generateSelfSignedClientCertForJWETest(t, "spiffe://example.org/ciba-jwe-client")

	srvP256Enc, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	srvRSAEnc := getSharedJARRSAKey(t)

	srv, err := NewOAuth2Server(OAuth2ServerConfig{
		Issuer:                        "https://auth.rawgo.example",
		Store:                         store,
		RequireEncryptedRequestObject: true,
		RequestObjectEncryptionKeys: []JWEKeyMaterial{
			{KID: "as-enc-p256", ECDHPrivateKey: srvP256Enc},
			{KID: "as-enc-rsa", Alg: JWEAlgRSAOAEP256, RSAPrivateKey: srvRSAEnc},
		},
		AuthorizationDetailsTypesSupported: []string{"payment_initiation", "openid_credential"},
		Clients: []OAuthClientConfig{
			{
				ClientID:                "par-jwe-client",
				ClientSecretHash:        HashClientSecretSHA256("super-secret-par-jwe"),
				RedirectURIs:            []string{"https://app.example/callback"},
				AllowedGrantTypes:       []string{GrantTypeAuthorizationCode, GrantTypeRefreshToken},
				AllowedScopes:           []string{"openid", "profile", "email"},
				RequestObjectSigningAlg: "ES256",
				JWKS:                    []map[string]any{jarECPublicJWK(&clientSignPriv.PublicKey, "cl-es256")},
			},
			{
				ClientID:                     "ciba-mtls-jwe-client",
				TokenEndpointAuthMethod:      ClientAuthSelfSignedTLS,
				ClientCertPEM:                clientCertPEM,
				AllowedGrantTypes:            []string{GrantTypeCIBA},
				AllowedScopes:                []string{"openid", "profile"},
				BackchannelTokenDeliveryMode: CIBADeliveryPoll,
				RequestObjectSigningAlg:      "ES256",
				JWKS:                         []map[string]any{jarECPublicJWK(&clientSignPriv.PublicKey, "cl-es256")},
			},
		},
		Clock: func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewOAuth2Server: %v", err)
	}

	httpHandler := srv.Handler()

	// 1. Check OIDC Discovery advertises encryption algorithms and jwks_uri.
	discReq := httptest.NewRequest(http.MethodGet, "/.well-known/openid-configuration", nil)
	discRec := httptest.NewRecorder()
	httpHandler.ServeHTTP(discRec, discReq)
	if discRec.Code != http.StatusOK {
		t.Fatalf("discovery status=%d", discRec.Code)
	}
	var disc OIDCDiscoveryDocument
	if err := json.Unmarshal(discRec.Body.Bytes(), &disc); err != nil {
		t.Fatal(err)
	}
	if disc.JWKSURI != "https://auth.rawgo.example/.well-known/jwks.json" {
		t.Fatalf("unexpected jwks_uri: %q", disc.JWKSURI)
	}
	if !disc.RequireEncryptedRequestObject {
		t.Fatalf("expected require_encrypted_request_object=true")
	}
	wantEncAlgs := []string{JWEAlgRSAOAEP256, JWEAlgECDHES, JWEAlgECDHESA256KW}
	if !slices.Equal(disc.RequestObjectEncryptionAlgValuesSupported, wantEncAlgs) {
		t.Fatalf("unexpected request_object_encryption_alg_values_supported: %v", disc.RequestObjectEncryptionAlgValuesSupported)
	}
	if !slices.Equal(disc.RequestObjectEncryptionEncValuesSupported, []string{JWEEncA256GCM}) {
		t.Fatalf("unexpected request_object_encryption_enc_values_supported: %v", disc.RequestObjectEncryptionEncValuesSupported)
	}

	// 2. Fetch /.well-known/jwks.json and parse the AS encryption keys as an external client would!
	jwksReq := httptest.NewRequest(http.MethodGet, "/.well-known/jwks.json", nil)
	jwksRec := httptest.NewRecorder()
	httpHandler.ServeHTTP(jwksRec, jwksReq)
	if jwksRec.Code != http.StatusOK {
		t.Fatalf("jwks status=%d", jwksRec.Code)
	}
	var jwksDoc JWKSet
	if err := json.Unmarshal(jwksRec.Body.Bytes(), &jwksDoc); err != nil {
		t.Fatal(err)
	}
	var asEncPub JWEKeyMaterial
	foundEnc := false
	for _, k := range jwksDoc.Keys {
		for _, forbidden := range []string{"d", "p", "q", "dp", "dq", "qi", "k"} {
			if _, leaked := k[forbidden]; leaked {
				t.Fatalf("JWKS leaked private field %q!", forbidden)
			}
		}
		if k["kid"] == "as-enc-p256" && k["use"] == "enc" {
			asEncPub, err = ParseJWEPublicKeyFromJWK(k)
			if err != nil {
				t.Fatalf("ParseJWEPublicKeyFromJWK from jwks.json: %v", err)
			}
			foundEnc = true
		}
	}
	if !foundEnc {
		t.Fatalf("expected as-enc-p256 key in /.well-known/jwks.json")
	}

	verifier := "pkce-verifier-encrypted-jar-0123456789abcdefghijklm"
	challenge := ComputePKCES256Challenge(verifier)

	// 3. RequireEncryptedRequestObject MUST reject unencrypted 3-part signed JWS and plain requests!
	unencryptedJWS := signJARRequestJWT(t, "ES256", "oauth-authz-req+jwt", "cl-es256", clientSignPriv, map[string]any{
		"iss":                   "par-jwe-client",
		"aud":                   "https://auth.rawgo.example",
		"client_id":             "par-jwe-client",
		"response_type":         "code",
		"redirect_uri":          "https://app.example/callback",
		"scope":                 "openid profile",
		"code_challenge":        challenge,
		"code_challenge_method": "S256",
		"jti":                   "unenc-jti-1",
		"iat":                   now.Unix(),
		"exp":                   now.Add(2 * time.Minute).Unix(),
	})
	if _, err := srv.Authorize(ctx, AuthorizeCodeRequest{
		ClientID:      "par-jwe-client",
		AccountID:     "acct-jar-jwe",
		RequestObject: unencryptedJWS,
	}); !errors.Is(err, ErrInvalidRequestObject) {
		t.Fatalf("expected RequireEncryptedRequestObject to reject 3-part unencrypted JWS on Authorize, got %v", err)
	}
	if _, err := srv.PushAuthorizationRequest(ctx, PushedAuthorizationRequest{
		ClientID:      "par-jwe-client",
		ClientSecret:  "super-secret-par-jwe",
		RequestObject: unencryptedJWS,
	}); !errors.Is(err, ErrInvalidRequestObject) {
		t.Fatalf("expected RequireEncryptedRequestObject to reject 3-part unencrypted JWS on PAR, got %v", err)
	}
	if _, err := srv.Authorize(ctx, AuthorizeCodeRequest{
		ClientID:            "par-jwe-client",
		AccountID:           "acct-jar-jwe",
		RedirectURI:         "https://app.example/callback",
		ResponseType:        "code",
		Scopes:              []string{"openid"},
		CodeChallenge:       challenge,
		CodeChallengeMethod: "S256",
	}); !errors.Is(err, ErrInvalidRequestObject) {
		t.Fatalf("expected RequireEncryptedRequestObject to reject plain unsigned Authorize request, got %v", err)
	}

	// 4. Push 5-part ECDH-ES+A256KW JWE via POST /oauth/par -> /oauth/authorize -> /oauth/token!
	signedPARJWS := signJARRequestJWT(t, "ES256", "oauth-authz-req+jwt", "cl-es256", clientSignPriv, map[string]any{
		"iss":                   "par-jwe-client",
		"aud":                   "https://auth.rawgo.example",
		"client_id":             "par-jwe-client",
		"response_type":         "code",
		"redirect_uri":          "https://app.example/callback",
		"scope":                 "openid profile email",
		"state":                 "st-jwe-123",
		"nonce":                 "n-jwe-456",
		"code_challenge":        challenge,
		"code_challenge_method": "S256",
		"jti":                   "enc-par-jti-1",
		"iat":                   now.Unix(),
		"exp":                   now.Add(2 * time.Minute).Unix(),
	})
	encryptedPARJWE, err := EncryptJARRequestObject(signedPARJWS, asEncPub, JWEAlgECDHESA256KW, JWEEncA256GCM)
	if err != nil {
		t.Fatalf("EncryptJARRequestObject PAR: %v", err)
	}

	parForm := url.Values{
		"client_id":     {"par-jwe-client"},
		"client_secret": {"super-secret-par-jwe"},
		"request":       {encryptedPARJWE},
	}
	parReq := httptest.NewRequest(http.MethodPost, "/oauth/par", strings.NewReader(parForm.Encode()))
	parReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	parRec := httptest.NewRecorder()
	httpHandler.ServeHTTP(parRec, parReq)
	if parRec.Code != http.StatusCreated {
		t.Fatalf("PAR status=%d body=%s", parRec.Code, parRec.Body.String())
	}
	var parResp PushedAuthorizationResponse
	if err := json.Unmarshal(parRec.Body.Bytes(), &parResp); err != nil {
		t.Fatal(err)
	}

	authzURL := "/oauth/authorize?client_id=par-jwe-client&request_uri=" + url.QueryEscape(parResp.RequestURI)
	authzReq := httptest.NewRequest(http.MethodGet, authzURL, nil)
	authzReq = authzReq.WithContext(WithPrincipal(ctx, &Principal{AccountID: "acct-jar-jwe", TenantID: "default"}))
	authzRec := httptest.NewRecorder()
	httpHandler.ServeHTTP(authzRec, authzReq)
	if authzRec.Code != http.StatusFound {
		t.Fatalf("authorize status=%d body=%s", authzRec.Code, authzRec.Body.String())
	}
	loc, err := url.Parse(authzRec.Header().Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	if loc.Query().Get("state") != "st-jwe-123" {
		t.Fatalf("unexpected state: %q", loc.Query().Get("state"))
	}
	code := loc.Query().Get("code")

	tokResp, err := srv.ExchangeToken(ctx, TokenExchangeRequest{
		GrantType:    GrantTypeAuthorizationCode,
		ClientID:     "par-jwe-client",
		ClientSecret: "super-secret-par-jwe",
		Code:         code,
		RedirectURI:  "https://app.example/callback",
		CodeVerifier: verifier,
	})
	if err != nil {
		t.Fatalf("ExchangeToken after encrypted PAR: %v", err)
	}
	if tokResp.AccessToken == "" || tokResp.IDToken == "" {
		t.Fatalf("expected access_token and id_token")
	}

	// 5. Encrypted JAR on CIBA (/oauth/bc-authorize) with mTLS client auth (ClientID omitted in form, peeked from decrypted JWE!).
	cibaJWS := signJARRequestJWT(t, "ES256", "oauth-authz-req+jwt", "cl-es256", clientSignPriv, map[string]any{
		"iss":             "ciba-mtls-jwe-client",
		"aud":             "https://auth.rawgo.example",
		"scope":           "openid profile",
		"login_hint":      "alice@rawgo.example",
		"binding_message": "Approve Vault Sign-In",
		"jti":             "enc-ciba-jti-1",
		"iat":             now.Unix(),
		"exp":             now.Add(2 * time.Minute).Unix(),
	})
	encryptedCIBAJWE, err := EncryptJARRequestObject(cibaJWS, JWEKeyMaterial{KID: "as-enc-rsa", RSAPublicKey: &srvRSAEnc.PublicKey}, JWEAlgRSAOAEP256, JWEEncA256GCM)
	if err != nil {
		t.Fatalf("EncryptJARRequestObject CIBA RSA-OAEP-256: %v", err)
	}
	cibaResp, err := srv.StartBackchannelAuth(ctx, BackchannelAuthRequest{
		ClientCertificate: clientCert,
		RequestObject:     encryptedCIBAJWE,
	})
	if err != nil {
		t.Fatalf("StartBackchannelAuth with encrypted JWE JAR: %v", err)
	}
	if !strings.HasPrefix(cibaResp.AuthReqID, "rgo_ciba_") {
		t.Fatalf("unexpected CIBA auth_req_id: %q", cibaResp.AuthReqID)
	}
}

func TestRFC9901SDJWTSelectiveDisclosureKeyBindingAndTamperRejection(t *testing.T) {
	now := time.Date(2026, 11, 14, 16, 0, 0, 0, time.UTC)

	ecIssuer, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	rsaIssuer := getSharedJARRSAKey(t)
	edIssuerPub, edIssuerPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}

	holderPriv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	holderPubJWK, _, err := publicJWKFromSignerOrVerifier(&holderPriv.PublicKey, "holder-k1")
	if err != nil {
		t.Fatal(err)
	}

	issuerSigners := []struct {
		name     string
		signer   any
		verifier any
		typ      string
	}{
		{name: "ES256-dc+sd-jwt", signer: ecIssuer, verifier: &ecIssuer.PublicKey, typ: SDJWTTypDC},
		{name: "RS256-vc+sd-jwt", signer: rsaIssuer, verifier: &rsaIssuer.PublicKey, typ: SDJWTTypVC},
		{name: "EdDSA-dc+sd-jwt", signer: edIssuerPriv, verifier: edIssuerPub, typ: SDJWTTypDC},
	}

	for _, tc := range issuerSigners {
		t.Run(tc.name, func(t *testing.T) {
			issued, err := IssueSDJWT(tc.signer, SDJWTIssueOptions{
				Issuer:                   "https://issuer.rawgo.example",
				Subject:                  "user-42",
				VerifiableCredentialType: "urn:rawgo:credential:employee:1",
				IssuedAt:                 now,
				ExpiresAt:                now.Add(time.Hour),
				KID:                      "iss-key-1",
				Typ:                      tc.typ,
				AlwaysDisclosedClaims: map[string]any{
					"organization": "RawGo Labs",
				},
				SelectiveClaims: map[string]any{
					"given_name":   "Ada",
					"family_name":  "Lovelace",
					"email":        "ada@rawgo.example",
					"age_over_21":  true,
					"nationalities": []SDJWTArrayElement{{Value: "GB"}, {Value: "US"}},
				},
				DecoyCount:      3,
				HolderPublicJWK: holderPubJWK,
			})
			if err != nil {
				t.Fatalf("IssueSDJWT(%s): %v", tc.name, err)
			}
			if !strings.HasSuffix(issued, "~") {
				t.Fatalf("expected issued SD-JWT to end with trailing '~', got %q", issued)
			}

			// Verify _sd array in issuer payload has 5 selective claims + 3 decoys = 8 sorted SHA-256 digests!
			issJWT := strings.Split(issued, "~")[0]
			payBytes, _ := decodeStrictBase64URL(strings.Split(issJWT, ".")[1])
			var rawPay map[string]any
			_ = json.Unmarshal(payBytes, &rawPay)
			sdSlice, ok := rawPay["_sd"].([]any)
			if !ok || len(sdSlice) != 8 {
				t.Fatalf("expected 8 digests in _sd (5 claims + 3 decoys), got %v", rawPay["_sd"])
			}
			sdStrs := make([]string, len(sdSlice))
			for i, v := range sdSlice {
				sdStrs[i] = v.(string)
			}
			if !slices.IsSorted(sdStrs) {
				t.Fatalf("expected _sd digests to be deterministically sorted: %v", sdStrs)
			}

			// Selectively disclose ONLY given_name, age_over_21, and nationalities (hiding family_name & email!).
			selected, err := SelectSDJWTDisclosures(issued, []string{"given_name", "age_over_21", "nationalities"})
			if err != nil {
				t.Fatalf("SelectSDJWTDisclosures: %v", err)
			}
			presentation, err := CreateSDJWTPresentation(
				selected,
				holderPriv,
				"ES256",
				"https://verifier.rawgo.example",
				"v-nonce-987654",
				now.Add(10*time.Second),
			)
			if err != nil {
				t.Fatalf("CreateSDJWTPresentation: %v", err)
			}

			verified, err := VerifySDJWTPresentation(presentation, tc.verifier, SDJWTVerifyOptions{
				ExpectedIssuer:    "https://issuer.rawgo.example",
				ExpectedVCT:       "urn:rawgo:credential:employee:1",
				RequireKeyBinding: true,
				ExpectedAudience:  "https://verifier.rawgo.example",
				ExpectedNonce:     "v-nonce-987654",
				Now:               func() time.Time { return now.Add(15 * time.Second) },
			})
			if err != nil {
				t.Fatalf("VerifySDJWTPresentation: %v", err)
			}
			if !verified.KeyBindingVerified || verified.Subject != "user-42" {
				t.Fatalf("unexpected verification metadata: %+v", verified)
			}
			if verified.Claims["organization"] != "RawGo Labs" ||
				verified.Claims["given_name"] != "Ada" ||
				verified.Claims["age_over_21"] != true {
				t.Fatalf("missing disclosed claims: %#v", verified.Claims)
			}
			nats, ok := verified.Claims["nationalities"].([]any)
			if !ok || len(nats) != 2 || nats[0] != "GB" || nats[1] != "US" {
				t.Fatalf("unexpected reconstructed nationalities array: %#v", verified.Claims["nationalities"])
			}
			if _, leaked := verified.Claims["family_name"]; leaked {
				t.Fatalf("undisclosed claim family_name leaked!")
			}
			if _, leaked := verified.Claims["email"]; leaked {
				t.Fatalf("undisclosed claim email leaked!")
			}
			if _, hasSD := verified.Claims["_sd"]; hasSD {
				t.Fatalf("_sd must be stripped from reconstructed claims!")
			}
			if _, hasSDAlg := verified.Claims["_sd_alg"]; hasSDAlg {
				t.Fatalf("_sd_alg must be stripped from reconstructed claims!")
			}

			// Negative 1: Presenting without kb+jwt when cnf.jwk is bound MUST fail.
			if _, err := VerifySDJWTPresentation(selected, tc.verifier, SDJWTVerifyOptions{
				Now: func() time.Time { return now },
			}); !errors.Is(err, ErrInvalidKeyBinding) || !errors.Is(err, ErrInvalidSDJWT) {
				t.Fatalf("expected ErrInvalidKeyBinding on missing kb+jwt, got %v", err)
			}

			// Negative 2: Appending an extra disclosure AFTER signing kb+jwt breaks sd_hash!
			allParts := strings.Split(issued, "~")
			presParts := strings.Split(presentation, "~")
			kbOnly := presParts[len(presParts)-1]
			tamperedPres := allParts[0] + "~" + allParts[1] + "~" + kbOnly
			if _, err := VerifySDJWTPresentation(tamperedPres, tc.verifier, SDJWTVerifyOptions{
				RequireKeyBinding: true,
				ExpectedAudience:  "https://verifier.rawgo.example",
				ExpectedNonce:     "v-nonce-987654",
				Now:               func() time.Time { return now.Add(15 * time.Second) },
			}); !errors.Is(err, ErrInvalidSDJWT) {
				t.Fatalf("expected ErrInvalidSDJWT on sd_hash mismatch, got %v", err)
			}

			// Negative 3: Duplicate disclosure MUST be rejected even if holder signs kb+jwt over the duplicate!
			dupSDJWT := allParts[0] + "~" + allParts[1] + "~" + allParts[1] + "~"
			dupPres, err := CreateSDJWTPresentation(dupSDJWT, holderPriv, "ES256", "https://verifier.rawgo.example", "v-nonce-987654", now)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := VerifySDJWTPresentation(dupPres, tc.verifier, SDJWTVerifyOptions{
				RequireKeyBinding: true,
				ExpectedAudience:  "https://verifier.rawgo.example",
				ExpectedNonce:     "v-nonce-987654",
				Now:               func() time.Time { return now },
			}); !errors.Is(err, ErrInvalidSDJWT) {
				t.Fatalf("expected ErrInvalidSDJWT on duplicate disclosure, got %v", err)
			}

			// Negative 4: Unreferenced forged disclosure MUST be rejected!
			forgedDisc, _, _ := encodeObjectPropertyDisclosure("forged-salt-1234", "admin", true)
			unreferencedSDJWT := allParts[0] + "~" + forgedDisc + "~"
			unreferencedPres, err := CreateSDJWTPresentation(unreferencedSDJWT, holderPriv, "ES256", "https://verifier.rawgo.example", "v-nonce-987654", now)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := VerifySDJWTPresentation(unreferencedPres, tc.verifier, SDJWTVerifyOptions{
				RequireKeyBinding: true,
				ExpectedAudience:  "https://verifier.rawgo.example",
				ExpectedNonce:     "v-nonce-987654",
				Now:               func() time.Time { return now },
			}); !errors.Is(err, ErrInvalidSDJWT) {
				t.Fatalf("expected ErrInvalidSDJWT on unreferenced disclosure, got %v", err)
			}

			// Negative 5: Stale kb+jwt iat MUST be rejected!
			if _, err := VerifySDJWTPresentation(presentation, tc.verifier, SDJWTVerifyOptions{
				RequireKeyBinding: true,
				ExpectedAudience:  "https://verifier.rawgo.example",
				ExpectedNonce:     "v-nonce-987654",
				MaxKeyBindingAge:  2 * time.Minute,
				Now:               func() time.Time { return now.Add(10 * time.Minute) },
			}); !errors.Is(err, ErrInvalidKeyBinding) {
				t.Fatalf("expected ErrInvalidKeyBinding on stale kb+jwt, got %v", err)
			}
		})
	}
}

func TestOpenID4VCICredentialIssuanceWithDPoPRARAndHolderPresentation(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 11, 14, 17, 0, 0, 0, time.UTC)

	store := NewMemoryStore()
	if err := store.CreateAccount(ctx, &Account{
		ID:            "acct-vci-1",
		TenantID:      "acme",
		Email:         "grace@acme.example",
		Username:      "grace",
		DisplayName:   "Grace Hopper",
		Roles:         []string{"rear_admiral", "engineer"},
		SecurityEpoch: 1,
		Status:        StatusActive,
		EmailVerified: true,
		CreatedAt:     now,
		UpdatedAt:     now,
	}); err != nil {
		t.Fatal(err)
	}

	credIssuerKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}

	srv, err := NewOAuth2Server(OAuth2ServerConfig{
		Issuer:                             "https://issuer.rawgo.example",
		Store:                              store,
		CredentialSigningKey:               credIssuerKey,
		CredentialSigningKID:               "vci-issuer-es256",
		AuthorizationDetailsTypesSupported: []string{"openid_credential"},
		Clients: []OAuthClientConfig{
			{
				ClientID:                  "wallet-app",
				Public:                    true,
				RequireDPoP:               true,
				RedirectURIs:              []string{"https://wallet.example/cb"},
				AllowedGrantTypes:         []string{GrantTypeAuthorizationCode},
				AllowedScopes:             []string{"openid", "profile", "email"},
				AuthorizationDetailsTypes: []string{"openid_credential"},
			},
		},
		Clock: func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewOAuth2Server: %v", err)
	}
	handler := srv.Handler()

	// 1. Discover OpenID4VCI Credential Issuer Metadata (`GET /.well-known/openid-credential-issuer`).
	metaReq := httptest.NewRequest(http.MethodGet, "/.well-known/openid-credential-issuer", nil)
	metaRec := httptest.NewRecorder()
	handler.ServeHTTP(metaRec, metaReq)
	if metaRec.Code != http.StatusOK {
		t.Fatalf("metadata status=%d", metaRec.Code)
	}
	var vciMeta OpenID4VCIIssuerMetadata
	if err := json.Unmarshal(metaRec.Body.Bytes(), &vciMeta); err != nil {
		t.Fatal(err)
	}
	if vciMeta.CredentialEndpoint != "https://issuer.rawgo.example/oauth/credential" ||
		vciMeta.NonceEndpoint != "https://issuer.rawgo.example/oauth/nonce" {
		t.Fatalf("unexpected OpenID4VCI endpoints: %+v", vciMeta)
	}
	idCfg, ok := vciMeta.CredentialConfigurationsSupported["IdentityCredential"]
	if !ok || idCfg.Format != SDJWTTypDC {
		t.Fatalf("missing IdentityCredential dc+sd-jwt configuration: %+v", vciMeta.CredentialConfigurationsSupported)
	}

	// 2. Obtain DPoP-bound access token with `openid_credential` RAR authorization_details.
	dpopKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	dpopPubJWK, _, _ := publicJWKFromSignerOrVerifier(&dpopKey.PublicKey, "")
	delete(dpopPubJWK, "use")
	delete(dpopPubJWK, "alg")
	delete(dpopPubJWK, "kid")
	dpopJKT, err := ComputeJWKThumbprintSHA256(dpopPubJWK)
	if err != nil {
		t.Fatal(err)
	}

	verifier := "wallet-pkce-verifier-0123456789abcdefghijklmnopqrstuvwxyz"
	rarDetails := []AuthorizationDetail{
		{
			Type: "openid_credential",
			Fields: map[string]any{
				"format":                      SDJWTTypDC,
				"credential_configuration_id": "IdentityCredential",
			},
		},
	}
	authzResp, err := srv.Authorize(ctx, AuthorizeCodeRequest{
		ClientID:             "wallet-app",
		AccountID:            "acct-vci-1",
		TenantID:             "acme",
		RedirectURI:          "https://wallet.example/cb",
		ResponseType:         "code",
		Scopes:               []string{"openid", "profile", "email"},
		CodeChallenge:        ComputePKCES256Challenge(verifier),
		CodeChallengeMethod:  "S256",
		AuthorizationDetails: rarDetails,
		DPoPJKT:              dpopJKT,
	})
	if err != nil {
		t.Fatalf("Authorize wallet: %v", err)
	}
	tokResp, err := srv.ExchangeToken(ctx, TokenExchangeRequest{
		GrantType:    GrantTypeAuthorizationCode,
		ClientID:     "wallet-app",
		Code:         authzResp.Code,
		RedirectURI:  "https://wallet.example/cb",
		CodeVerifier: verifier,
		DPoPJKT:      dpopJKT,
	})
	if err != nil {
		t.Fatalf("ExchangeToken wallet: %v", err)
	}

	// 3. Request single-use `c_nonce` from `POST /oauth/nonce`.
	nonceReq := httptest.NewRequest(http.MethodPost, "https://issuer.rawgo.example/oauth/nonce", nil)
	nonceRec := httptest.NewRecorder()
	handler.ServeHTTP(nonceRec, nonceReq)
	if nonceRec.Code != http.StatusOK || nonceRec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("nonce endpoint status=%d cache-control=%q", nonceRec.Code, nonceRec.Header().Get("Cache-Control"))
	}
	var nonceBody struct {
		CNonce string `json:"c_nonce"`
	}
	if err := json.Unmarshal(nonceRec.Body.Bytes(), &nonceBody); err != nil || nonceBody.CNonce == "" {
		t.Fatalf("invalid nonce body: %s", nonceRec.Body.String())
	}

	// 4. Sign OpenID4VCI proof JWT (`typ: "openid4vci-proof+jwt"`) with wallet holder key.
	holderKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	holderJWK, _, _ := publicJWKFromSignerOrVerifier(&holderKey.PublicKey, "")
	delete(holderJWK, "use")
	delete(holderJWK, "alg")
	delete(holderJWK, "kid")

	proofJWT, err := signCompactAsymmetricJWS(
		map[string]any{
			"typ": OpenID4VCIProofTyp,
			"alg": "ES256",
			"jwk": holderJWK,
		},
		map[string]any{
			"iss":   "wallet-app",
			"aud":   "https://issuer.rawgo.example",
			"iat":   now.Unix(),
			"nonce": nonceBody.CNonce,
		},
		"ES256",
		holderKey,
	)
	if err != nil {
		t.Fatal(err)
	}

	credURL := "https://issuer.rawgo.example/oauth/credential"
	athSum := sha256.Sum256([]byte(tokResp.AccessToken))
	dpopProof, err := signCompactAsymmetricJWS(
		map[string]any{
			"typ": "dpop+jwt",
			"alg": "ES256",
			"jwk": dpopPubJWK,
		},
		map[string]any{
			"jti": "dpop-vci-req-1",
			"htm": "POST",
			"htu": credURL,
			"iat": now.Unix(),
			"ath": base64.RawURLEncoding.EncodeToString(athSum[:]),
		},
		"ES256",
		dpopKey,
	)
	if err != nil {
		t.Fatal(err)
	}

	credReqJSON, _ := json.Marshal(CredentialRequest{
		CredentialConfigurationID: "IdentityCredential",
		Format:                    SDJWTTypDC,
		Proof: &CredentialProof{
			ProofType: "jwt",
			JWT:       proofJWT,
		},
	})
	credReq := httptest.NewRequest(http.MethodPost, credURL, bytes.NewReader(credReqJSON))
	credReq.Header.Set("Authorization", "DPoP "+tokResp.AccessToken)
	credReq.Header.Set("DPoP", dpopProof)
	credReq.Header.Set("Content-Type", "application/json")
	credRec := httptest.NewRecorder()
	handler.ServeHTTP(credRec, credReq)
	if credRec.Code != http.StatusOK {
		t.Fatalf("POST /oauth/credential failed status=%d body=%s", credRec.Code, credRec.Body.String())
	}

	var credResp CredentialResponse
	if err := json.Unmarshal(credRec.Body.Bytes(), &credResp); err != nil {
		t.Fatal(err)
	}
	if credResp.Format != SDJWTTypDC || credResp.Credential == "" || credResp.CNonce == "" {
		t.Fatalf("unexpected CredentialResponse: %+v", credResp)
	}
	if !strings.Contains(credResp.String(), "[REDACTED]") {
		t.Fatalf("expected CredentialResponse.String() to redact credential")
	}

	// 5. Replaying the same proof / c_nonce MUST fail with 400 invalid_nonce and return a fresh c_nonce!
	dpopProof2, _ := signCompactAsymmetricJWS(
		map[string]any{"typ": "dpop+jwt", "alg": "ES256", "jwk": dpopPubJWK},
		map[string]any{
			"jti": "dpop-vci-req-2",
			"htm": "POST",
			"htu": credURL,
			"iat": now.Unix(),
			"ath": base64.RawURLEncoding.EncodeToString(athSum[:]),
		},
		"ES256",
		dpopKey,
	)
	replayReq := httptest.NewRequest(http.MethodPost, credURL, bytes.NewReader(credReqJSON))
	replayReq.Header.Set("Authorization", "DPoP "+tokResp.AccessToken)
	replayReq.Header.Set("DPoP", dpopProof2)
	replayRec := httptest.NewRecorder()
	handler.ServeHTTP(replayRec, replayReq)
	if replayRec.Code != http.StatusBadRequest || !strings.Contains(replayRec.Body.String(), "invalid_nonce") {
		t.Fatalf("expected 400 invalid_nonce on c_nonce replay, got %d %s", replayRec.Code, replayRec.Body.String())
	}

	// 6. Holder selectively presents only `email` and `roles`, verified against `GET /.well-known/jwks.json`!
	filtered, err := SelectSDJWTDisclosures(credResp.Credential, []string{"email", "roles"})
	if err != nil {
		t.Fatal(err)
	}
	pres, err := CreateSDJWTPresentation(filtered, holderKey, "ES256", "https://rp.rawgo.example", "rp-nonce-777", now)
	if err != nil {
		t.Fatal(err)
	}
	verified, err := VerifySDJWTPresentation(pres, srv.JWKS(), SDJWTVerifyOptions{
		ExpectedIssuer:    "https://issuer.rawgo.example",
		RequireKeyBinding: true,
		ExpectedAudience:  "https://rp.rawgo.example",
		ExpectedNonce:     "rp-nonce-777",
		Now:               func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("VerifySDJWTPresentation against server JWKS: %v", err)
	}
	if verified.Claims["email"] != "grace@acme.example" || verified.Claims["tenant_id"] != "acme" {
		t.Fatalf("unexpected verified claims: %#v", verified.Claims)
	}
	if _, hidden := verified.Claims["name"]; hidden {
		t.Fatalf("expected undisclosed 'name' to remain hidden!")
	}
}

func TestWebAuthnLevel3PRFAndConditionalUI(t *testing.T) {
	// 1. Verify ComputeWebAuthnPRFSalt against SHA-256("WebAuthn PRF\x00" || domainInput).
	domainInput := []byte("rawgo.vault.master-key.v1")
	gotSalt := ComputeWebAuthnPRFSalt(domainInput)
	wantSalt := sha256.Sum256(append([]byte("WebAuthn PRF\x00"), domainInput...))
	if gotSalt != wantSalt {
		t.Fatalf("ComputeWebAuthnPRFSalt mismatch:\n got: %x\nwant: %x", gotSalt, wantSalt)
	}

	// 2. Verify DeriveWebAuthnPRFKey against RFC 5869 HKDF-SHA-256 (empty salt -> 32 zero bytes).
	ikm := bytes.Repeat([]byte{0x0b}, 32)
	derived1, err := DeriveWebAuthnPRFKey(ikm, "rawgo-e2ee-aes256gcm", 32)
	if err != nil || len(derived1) != 32 {
		t.Fatalf("DeriveWebAuthnPRFKey: len=%d err=%v", len(derived1), err)
	}
	derived2, err := DeriveWebAuthnPRFKey(ikm, "rawgo-e2ee-hmac", 32)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(derived1, derived2) {
		t.Fatalf("distinct HKDF info strings must derive distinct keys")
	}
	if _, err := DeriveWebAuthnPRFKey([]byte("too-short"), "ctx", 32); !errors.Is(err, ErrWebAuthnPRFInvalid) {
		t.Fatalf("expected ErrWebAuthnPRFInvalid on short prfOutput, got %v", err)
	}
	if _, err := DeriveWebAuthnPRFKey(ikm, "ctx", 0); !errors.Is(err, ErrWebAuthnPRFInvalid) {
		t.Fatalf("expected ErrWebAuthnPRFInvalid on zero length, got %v", err)
	}

	// 3. End-to-end Passkey Registration + Conditional UI Login with WebAuthn PRF outputs!
	ctx := context.Background()
	now := time.Date(2026, 11, 14, 18, 0, 0, 0, time.UTC)
	cfg := DefaultConfig()
	cfg.WebAuthn = WebAuthnConfig{
		RPID:           "localhost",
		RPDisplayName:  "RawGo Vault",
		AllowedOrigins: []string{"http://localhost:3000"},
	}
	cfg.Clock = func() time.Time { return now }

	authn, err := NewAuthenticator(cfg)
	if err != nil {
		t.Fatal(err)
	}
	regAcct, err := authn.Register(ctx, RegisterInput{
		Email:      "prf@rawgo.example",
		Password:   "CorrectHorseBatteryStaple!99",
		AutoVerify: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	salt1 := ComputeWebAuthnPRFSalt([]byte("vault-key-v1"))
	salt2 := ComputeWebAuthnPRFSalt([]byte("vault-key-v2"))

	// Reject PRFEvalSecond without PRFEvalFirst.
	if _, err := authn.BeginPasskeyRegistration(ctx, regAcct.Account.ID, PasskeyRegistrationOptions{
		EnablePRF:     true,
		PRFEvalSecond: salt2[:],
	}); !errors.Is(err, ErrWebAuthnPRFInvalid) {
		t.Fatalf("expected ErrWebAuthnPRFInvalid when PRFEvalSecond set without PRFEvalFirst, got %v", err)
	}

	createOpts, err := authn.BeginPasskeyRegistration(ctx, regAcct.Account.ID, PasskeyRegistrationOptions{
		EnablePRF:     true,
		PRFEvalFirst:  salt1[:],
		PRFEvalSecond: salt2[:],
	})
	if err != nil {
		t.Fatalf("BeginPasskeyRegistration with PRF: %v", err)
	}
	if createOpts.Extensions == nil || createOpts.Extensions.PRF == nil || createOpts.Extensions.PRF.Eval == nil {
		t.Fatalf("expected extensions.prf.eval in creation options")
	}
	if createOpts.Extensions.PRF.Eval.First != base64.RawURLEncoding.EncodeToString(salt1[:]) {
		t.Fatalf("unexpected extensions.prf.eval.first")
	}

	// Construct valid COSE P-256 attestation with clientExtensionResults.prf.
	pkPriv, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	credIDBytes := []byte("prf-passkey-cred-001")
	credIDB64 := base64.RawURLEncoding.EncodeToString(credIDBytes)
	coseKeyBytes := buildTestECDSACOSEKey(t, &pkPriv.PublicKey)
	authDataBytes := buildTestAuthData("localhost", AuthDataFlagUP|AuthDataFlagUV|AuthDataFlagAT|AuthDataFlagBE|AuthDataFlagBS, 1, credIDBytes, coseKeyBytes)
	attObjBytes, err := EncodeCBOR(map[string]any{
		"fmt":      "none",
		"attStmt":  map[string]any{},
		"authData": authDataBytes,
	})
	if err != nil {
		t.Fatal(err)
	}
	clientDataCreate, _ := json.Marshal(map[string]any{
		"type":      "webauthn.create",
		"challenge": createOpts.Challenge,
		"origin":    "http://localhost:3000",
	})

	prfOutFirst := bytes.Repeat([]byte{0x42}, 32)
	prfOutSecond := bytes.Repeat([]byte{0x99}, 32)

	regCredPayload, _ := json.Marshal(map[string]any{
		"id":                      credIDB64,
		"rawId":                   credIDB64,
		"type":                    "public-key",
		"authenticatorAttachment": "platform",
		"response": map[string]any{
			"clientDataJSON":    base64.RawURLEncoding.EncodeToString(clientDataCreate),
			"attestationObject": base64.RawURLEncoding.EncodeToString(attObjBytes),
			"transports":        []string{"internal", "hybrid"},
		},
		"clientExtensionResults": map[string]any{
			"prf": map[string]any{
				"enabled": true,
				"results": map[string]any{
					"first":  base64.RawURLEncoding.EncodeToString(prfOutFirst),
					"second": base64.RawURLEncoding.EncodeToString(prfOutSecond),
				},
			},
		},
	})

	regRes, err := authn.FinishPasskeyRegistrationWithExtensions(ctx, regAcct.Account.ID, regCredPayload, "MacBook Touch ID")
	if err != nil {
		t.Fatalf("FinishPasskeyRegistrationWithExtensions: %v", err)
	}
	if !regRes.Passkey.PRFEnabled || regRes.PRF == nil || !regRes.PRF.Enabled {
		t.Fatalf("expected PRFEnabled=true on registration result")
	}
	if !bytes.Equal(regRes.PRF.First, prfOutFirst) || !bytes.Equal(regRes.PRF.Second, prfOutSecond) {
		t.Fatalf("unexpected PRF output bytes on registration")
	}
	if !strings.Contains(regRes.PRF.String(), "[REDACTED]") {
		t.Fatalf("expected WebAuthnPRFResult.String() to redact PRF secret bytes")
	}

	// 4. Conditional UI helper MUST omit allowCredentials even if AccountID was passed and set Mediation: "conditional"!
	condOpts, err := authn.BeginConditionalPasskeyLogin(ctx, PasskeyLoginOptions{
		AccountID:    regAcct.Account.ID,
		EnablePRF:    true,
		PRFEvalFirst: salt1[:],
	})
	if err != nil {
		t.Fatalf("BeginConditionalPasskeyLogin: %v", err)
	}
	if condOpts.Mediation != "conditional" || condOpts.PublicKey.Mediation != "conditional" {
		t.Fatalf("expected mediation=conditional, got wrapper=%q inner=%q", condOpts.Mediation, condOpts.PublicKey.Mediation)
	}
	if len(condOpts.PublicKey.AllowCredentials) != 0 {
		t.Fatalf("Conditional UI MUST omit allowCredentials, got %d", len(condOpts.PublicKey.AllowCredentials))
	}

	// Sign assertion for Conditional UI login with PRF result.
	clientDataGet, _ := json.Marshal(map[string]any{
		"type":      "webauthn.get",
		"challenge": condOpts.PublicKey.Challenge,
		"origin":    "http://localhost:3000",
	})
	clientDataGetHash := sha256.Sum256(clientDataGet)
	loginAuthData := buildTestAuthData("localhost", AuthDataFlagUP|AuthDataFlagUV|AuthDataFlagBE|AuthDataFlagBS, 2, nil, nil)
	signedAssertion := append(bytes.Clone(loginAuthData), clientDataGetHash[:]...)
	sigDigest := sha256.Sum256(signedAssertion)
	derSig, err := ecdsa.SignASN1(rand.Reader, pkPriv, sigDigest[:])
	if err != nil {
		t.Fatal(err)
	}

	// Also verify malformed 16-byte PRF output is rejected BEFORE challenge consumption!
	badPRFCred, _ := json.Marshal(map[string]any{
		"id":    credIDB64,
		"rawId": credIDB64,
		"type":  "public-key",
		"response": map[string]any{
			"clientDataJSON":    base64.RawURLEncoding.EncodeToString(clientDataGet),
			"authenticatorData": base64.RawURLEncoding.EncodeToString(loginAuthData),
			"signature":         base64.RawURLEncoding.EncodeToString(derSig),
		},
		"clientExtensionResults": map[string]any{
			"prf": map[string]any{
				"results": map[string]any{
					"first": base64.RawURLEncoding.EncodeToString([]byte("only-16-bytes!!!")),
				},
			},
		},
	})
	if _, err := authn.FinishPasskeyLoginWithExtensions(ctx, badPRFCred, "127.0.0.1", "TestAgent", false); !errors.Is(err, ErrWebAuthnPRFInvalid) {
		t.Fatalf("expected ErrWebAuthnPRFInvalid on 16-byte PRF output, got %v", err)
	}

	goodLoginCred, _ := json.Marshal(map[string]any{
		"id":    credIDB64,
		"rawId": credIDB64,
		"type":  "public-key",
		"response": map[string]any{
			"clientDataJSON":    base64.RawURLEncoding.EncodeToString(clientDataGet),
			"authenticatorData": base64.RawURLEncoding.EncodeToString(loginAuthData),
			"signature":         base64.RawURLEncoding.EncodeToString(derSig),
			"userHandle":        base64.RawURLEncoding.EncodeToString([]byte(regAcct.Account.ID)),
		},
		"clientExtensionResults": map[string]any{
			"prf": map[string]any{
				"results": map[string]any{
					"first": base64.RawURLEncoding.EncodeToString(prfOutFirst),
				},
			},
		},
	})

	loginExtRes, err := authn.FinishPasskeyLoginWithExtensions(ctx, goodLoginCred, "127.0.0.1", "TestAgent", false)
	if err != nil {
		t.Fatalf("FinishPasskeyLoginWithExtensions: %v", err)
	}
	if loginExtRes.Login.Principal.AccountID != regAcct.Account.ID {
		t.Fatalf("unexpected principal AccountID: %q", loginExtRes.Login.Principal.AccountID)
	}
	if loginExtRes.PRF == nil || !bytes.Equal(loginExtRes.PRF.First, prfOutFirst) {
		t.Fatalf("expected 32-byte PRF output surfaced on PasskeyLoginResult")
	}

	// Verify turnkey HTTP route `/auth/passkeys/login/options?conditional=true&enable_prf=true`.
	mux := http.NewServeMux()
	authn.MountPasskeyAndOAuthRoutes(mux, "/auth", HTTPAuthHandlerOptions{})
	optBody, _ := json.Marshal(map[string]any{
		"prf_eval_first": base64.RawURLEncoding.EncodeToString(salt1[:]),
	})
	httpReq := httptest.NewRequest(http.MethodPost, "/auth/passkeys/login/options?conditional=true&enable_prf=true", bytes.NewReader(optBody))
	httpRec := httptest.NewRecorder()
	mux.ServeHTTP(httpRec, httpReq)
	if httpRec.Code != http.StatusOK {
		body, _ := io.ReadAll(httpRec.Body)
		t.Fatalf("HTTP /auth/passkeys/login/options status=%d body=%s", httpRec.Code, string(body))
	}
	var httpOpts PublicKeyCredentialRequestOptionsJSON
	if err := json.Unmarshal(httpRec.Body.Bytes(), &httpOpts); err != nil {
		t.Fatal(err)
	}
	if httpOpts.Mediation != "conditional" || httpOpts.Extensions == nil || httpOpts.Extensions.PRF == nil {
		t.Fatalf("unexpected HTTP conditional+PRF options: %+v", httpOpts)
	}
}

func TestWebCryptoFrontendCrossRuntimeVectors(t *testing.T) {
	// Static wire vectors produced by @rawgo/frontend/auth/jwe_sdjwt_passkey.js (WebCrypto)
	// to prove byte-exact Go <-> Browser/Node interoperability with zero cross-module dependencies.

	// 1. Decrypt WebCrypto ECDH-ES & ECDH-ES+A256KW (P-256) JWE JARs in Go.
	srvPrivScalar, err := base64.RawURLEncoding.DecodeString("WycsLE5VE9MYV9Wi0Q437UYjbdh_LDLOj2LDO69i-CU")
	if err != nil {
		t.Fatal(err)
	}
	srvECDHPriv, err := ecdh.P256().NewPrivateKey(srvPrivScalar)
	if err != nil {
		t.Fatal(err)
	}
	srvKeys := []JWEKeyMaterial{{KID: "webcrypto-srv-p256", ECDHPrivateKey: srvECDHPriv}}

	const expectedInnerJWS = "eyJ0eXAiOiJvYXV0aC1hdXRoei1yZXErand0IiwiYWxnIjoiRVMyNTYiLCJraWQiOiJ5TThtcEVEYl9UQTVIdXBaZHVIN2lhcVlreS1rNVFPRnlaa3pfMDFUMnY4In0.eyJyZXNwb25zZV90eXBlIjoiY29kZSIsInJlZGlyZWN0X3VyaSI6Imh0dHBzOi8vYXBwLmV4YW1wbGUvY2IiLCJzY29wZSI6Im9wZW5pZCIsImlzcyI6IndlYmNyeXB0by1jbGllbnQiLCJhdWQiOiJodHRwczovL2FzLnJhd2dvLmV4YW1wbGUiLCJjbGllbnRfaWQiOiJ3ZWJjcnlwdG8tY2xpZW50IiwiaWF0IjoxNzk0NjczNDIyLCJuYmYiOjE3OTQ2NzM0MjIsImV4cCI6MTc5NDY3MzcyMiwianRpIjoibFc1TGlyeUZRdGk3NFVOYkNnRVgxUSJ9._EiOE_WyVIxHVBtyQUxUXcFojde4cMMbcGYqmp69SmlREunEF_jSh6plrJXQgY9dVqp-UH5iv3vvtP1uop-N9w"
	const webCryptoJWEDirect = "eyJhbGciOiJFQ0RILUVTIiwiZW5jIjoiQTI1NkdDTSIsImtpZCI6IndlYmNyeXB0by1zcnYtcDI1NiIsInR5cCI6Im9hdXRoLWF1dGh6LXJlcStqd3QiLCJjdHkiOiJvYXV0aC1hdXRoei1yZXErand0IiwiZXBrIjp7Imt0eSI6IkVDIiwiY3J2IjoiUC0yNTYiLCJ4IjoiLWQ1UTRNMzl4dUs4aUJFVUZscm9TWUc1amprcVdQelpQcjN6VmFvTG5kbyIsInkiOiJ2OGppa0VCT2hrWkRBMFVMbEZZUTBTZlJVQXhQLUdUMVVaR1p6NUJVRlowIn19..WjZAsfkhB51E1fwg.5FDs4BqH8kaVCfTeBEqls294jDQqOjs9K3UVe7LCc4vIShaPP-8VGWTD496Drqn2ag5XJ4Zl4ODOXkCO6KyG44D9laGtl63L3r3HHtACXucqTI8883zFFKzGgNeBwmhZQq0eo5n3OcRSQBDcLTeO9IAkIblEvrVp1BP6eHiV2EfQwiaH21LPSSjFbH5hzFJWTYU7I-w7jtWrCsM2XDnwulEHmx2OT5wP9yq569-gaPdoBqDMglvUDv3IBoIzBCAUrRyf4Etk8kjToh1UsWIvbdCIxM6x9Gumha8Rss8_whdtTtKhxPAEMFh3fTwNiA5CYu8H_lP2C-73TAfS_U1ey-elfDxtF2O7wowAm7WxmlqP-k_XFZBpnDjshdOQKkni-ULq2rwXo_DM0xzggXNf-64zhgHSE44WOvr42CBI6bxvMbO_f4u9OiCAwH79RtWuJJ9a8LpsC72-06RaHEC3YZfesHNx6pkAIzMcx_Nx9ROfu--1xHbiWIxzw1QQgD4b1G65eBT9VAumtHnhqzqlhcV0sGeTOeK-lI5inGzNx89PJwGQdFXTgTyXWFobz0EnitIUsGPfbRwEknjN9hSBBl50CDMlvVXLiv00xJv1xlJEvldNfSZLbx9XcyyB9eX8AbKmU7FjeC2KRShu74iAte9mma1RiSQULyMPCEhMM-nzs_yh2BfaOJNXlGMUz42ilrWPzvokWUpPtCU7yaxmWRlBNX0yuR4.axjYIyMQqf0NsXrHiyyDhQ"
	const webCryptoJWEKW = "eyJhbGciOiJFQ0RILUVTK0EyNTZLVyIsImVuYyI6IkEyNTZHQ00iLCJraWQiOiJ3ZWJjcnlwdG8tc3J2LXAyNTYiLCJ0eXAiOiJvYXV0aC1hdXRoei1yZXErand0IiwiY3R5Ijoib2F1dGgtYXV0aHotcmVxK2p3dCIsImVwayI6eyJrdHkiOiJFQyIsImNydiI6IlAtMjU2IiwieCI6IjlWckNOWlFRVThoakJjWUw2VGxjQ0ZLbi1qWXc1SHJDbnJKN2pKZlJUS0EiLCJ5IjoiMEJxLVZrb0MwRFJ6cDU5WHhhX2tNQnd2NzR2OHphVGs3cmVoMFJLTHhfSSJ9fQ.5yHH39UP_nY_JbKkYMPf6AopB7WTKLq7TbqYCXkgHLvMUyzMaZFzWw.4jCiUDXuGWU-M_mC.VCEjsYbWgDYlIPAllp0RkfSSYxa751RE2hz2dOKhQg8lUAOoaYuhf_S77eQhN2DqMC9WLtxgw7A2bsXEtwoUOiSHRfqNDLJ4-6LqLvDO4x5wo2R5rdgzQGqlhgEjqa7W57L0D5U28ZBzMngKxMjgs28VaOooEEQehI6HQNQsagWouTX3ZvcTKavLMp4YuSPA5tIL2M-jRe_ArWlYwvQaHHeuowu97sn4OAEjDGFoaHFGXJipJqQV74y74Bw0_YEmLgFFctIToCp7uSu93gmI0kpz8qbglZqq59V4RGfqTQ2c1GbZAkUB_kPk1dvn42xoGXWEgqo69xkc2cqE0BORwauf4xBYCEgjF9gVP2R1LQCbqPaagn8rOPOijbyYeqQ5hWDAE6mCW62pN7pA_tHiENWrlJVOJZwzK6xzdVP2RVhfBSWIWcnWn66h8RTg8vW8AU-EiQZSpY7KpR2VHohz7mFJ4iEjubM9bx6l3P-3ayNI8v7ZOzS07bWOyOh-MHowi_TdVHfCfY-qXDEzJEmopnLhIzYmcGHDKgshBDZMjPFBnH6-nlXYr46VrI6MvSmqbV6lVncdXBCqiDKnN0R2SFv5Go7PwpgHOz5v53VhreULZFNimv-j9QjLGEaBA2grbKLIAXvGurkO-KdGyYO7KdRL9u9CGozxW4wJmq0eyIseuIoez5fWd2nAspiZDqiFuHU2PD6VHBTlTFYvjBKk8TIC5Tby4jY.gyuIAlh4cSiSjZdz8yTfXg"

	decDirect, hdrDirect, err := DecryptJARRequestObject(webCryptoJWEDirect, srvKeys)
	if err != nil || decDirect != expectedInnerJWS || hdrDirect.Alg != JWEAlgECDHES {
		t.Fatalf("DecryptJARRequestObject(WebCrypto ECDH-ES) err=%v alg=%q match=%v", err, hdrDirect.Alg, decDirect == expectedInnerJWS)
	}
	decKW, hdrKW, err := DecryptJARRequestObject(webCryptoJWEKW, srvKeys)
	if err != nil || decKW != expectedInnerJWS || hdrKW.Alg != JWEAlgECDHESA256KW {
		t.Fatalf("DecryptJARRequestObject(WebCrypto ECDH-ES+A256KW) err=%v alg=%q match=%v", err, hdrKW.Alg, decKW == expectedInnerJWS)
	}

	// 2. Verify WebCrypto SD-JWT + kb+jwt presentation in Go.
	issuerPubJWK := map[string]any{
		"kty": "EC",
		"crv": "P-256",
		"x":   "cQ7K_VQIWj-jyvrdEe0WOm9MFkkagpGkbG6P-5PMp7s",
		"y":   "1kqKSbHQVPsxC-0sMWFn3_y7iwPeY5YCaWpCVqKdPEw",
	}
	const webCryptoPresentation = "eyJhbGciOiJFUzI1NiIsInR5cCI6ImRjK3NkLWp3dCJ9.eyJpc3MiOiJodHRwczovL2FzLnJhd2dvLmV4YW1wbGUiLCJzdWIiOiJ1c2VyLWFkYSIsInZjdCI6InVybjpyYXdnbzppZDoxIiwiaWF0IjoxNzAwMDAwMDAwLCJleHAiOjE3MDAwODY0MDAsIl9zZF9hbGciOiJzaGEtMjU2IiwiX3NkIjpbIkV0ZTlsS2FvSnlURXlmWHhDeF9UVjRkUVo0Q2pnejZ2dzJwR2dFRlAyY0UiLCJvb0ZTcUE2TThXNHB0S29mLV9JNTFBMWY2Y1FzUzVlQVY3TVhvVFVfOGFjIl0sImNuZiI6eyJqd2siOnsia3R5IjoiRUMiLCJjcnYiOiJQLTI1NiIsIngiOiJxS1g4SzdYNWlPM0JFc0xlY3ZSRi1qaDA1NGlmUWVMS1EzWnlLOF9hMHJjIiwieSI6IlVzd24wRDdrbWZxeVVfeUQ4SEVlU1VPUkpsUkZlMmhJTW1Xcnl5d2hPT0kifX19.WUvy4xrIa2t7lKZ_IZ8MXkAViz3nJCBOcRZlIkmMfdbFDxkVXTC_fRPQWSM6pXvYBekVh25zWOcQvDZ7y74f6A~WyJzYWx0XzAxMjM0NTY3ODlhYmNkZWYiLCJlbWFpbCIsImFkYUByYXdnby5leGFtcGxlIl0~eyJhbGciOiJFUzI1NiIsInR5cCI6ImtiK2p3dCJ9.eyJpYXQiOjE3MDAwMDAwMzAsImF1ZCI6Imh0dHBzOi8vdmVyaWZpZXIucmF3Z28uZXhhbXBsZSIsIm5vbmNlIjoiY3Jvc3MtcnVudGltZS12bm9uY2UtOTkiLCJzZF9oYXNoIjoiSEc3OGlMRU1YU0c0VnZGNV9VNzhpVk5aU2g0NUhqMkpyN0h4SnhmRGVMOCJ9.XsA4cV2HkfXFdvssVBXYbfnR5sX_Y6g2vWROHN0PQdOghblw69xboDkIiVGgyUztWbgPQVeaF20HMVcWLH5I4w"

	sdRes, err := VerifySDJWTPresentation(webCryptoPresentation, issuerPubJWK, SDJWTVerifyOptions{
		ExpectedIssuer:    "https://as.rawgo.example",
		ExpectedVCT:       "urn:rawgo:id:1",
		RequireKeyBinding: true,
		ExpectedAudience:  "https://verifier.rawgo.example",
		ExpectedNonce:     "cross-runtime-vnonce-99",
		Now:               func() time.Time { return time.Unix(1700000035, 0).UTC() },
	})
	if err != nil {
		t.Fatalf("VerifySDJWTPresentation(WebCrypto presentation): %v", err)
	}
	if !sdRes.KeyBindingVerified || sdRes.Claims["email"] != "ada@rawgo.example" {
		t.Fatalf("unexpected WebCrypto SD-JWT claims: %#v", sdRes)
	}
	if _, leaked := sdRes.Claims["role"]; leaked {
		t.Fatalf("undisclosed WebCrypto claim 'role' must not be present")
	}

	// 3. Verify WebCrypto OpenID4VCI Proof JWT in Go.
	proofNow := time.Unix(1700000005, 0).UTC()
	vciSrv, err := NewOAuth2Server(OAuth2ServerConfig{
		Issuer: "https://as.rawgo.example",
		Store:  NewMemoryStore(),
		Clock:  func() time.Time { return proofNow },
	})
	if err != nil {
		t.Fatal(err)
	}
	vciSrv.cNonces[sha256Hex("openid4vci-cnonce:cross-runtime-cnonce-1")] = proofNow.Add(5 * time.Minute)

	const webCryptoVCIProof = "eyJ0eXAiOiJvcGVuaWQ0dmNpLXByb29mK2p3dCIsImFsZyI6IkVTMjU2IiwiandrIjp7Imt0eSI6IkVDIiwiY3J2IjoiUC0yNTYiLCJ4IjoiMXJaNUp5Z2J5dk80UEl5Z2xtdGRQRlF1a1p4Z0dRYW52bXRZRDRkeHVLayIsInkiOiJzUlpNcFpIUnhvRklfSFdHTXA3RC1Fb3hSMGUzTnJSYVluX0VFSml2UU4wIn19.eyJhdWQiOiJodHRwczovL2FzLnJhd2dvLmV4YW1wbGUiLCJpYXQiOjE3MDAwMDAwMDAsIm5vbmNlIjoiY3Jvc3MtcnVudGltZS1jbm9uY2UtMSIsImlzcyI6IndlYmNyeXB0by1jbGllbnQifQ.vi49hlbkAW5Psf70r1KRYnTg9gVUiiLQnGNtoIoCLlIrDM-cvxMmgsGUrN6ng9aGyp6W3AgeIrRfqjhU-bv-TA"
	holderJWK, err := vciSrv.VerifyOpenID4VCIProofJWT(webCryptoVCIProof, "webcrypto-client")
	if err != nil || holderJWK["crv"] != "P-256" {
		t.Fatalf("VerifyOpenID4VCIProofJWT(WebCrypto proof) err=%v jwk=%#v", err, holderJWK)
	}

	// 4. Verify WebAuthn L3 PRF salt + RFC 5869 HKDF-SHA-256 byte-exact match with WebCrypto.
	goSalt := ComputeWebAuthnPRFSalt([]byte("rawgo.cross-runtime.v1"))
	if got := base64.RawURLEncoding.EncodeToString(goSalt[:]); got != "R3duo9zb6NvASVnm8dumNqeUS6RsJ5z6227Vdfl1V4M" {
		t.Fatalf("PRF salt mismatch vs WebCrypto: got %q", got)
	}
	goHKDF, err := DeriveWebAuthnPRFKey(goSalt[:], "rawgo/hkdf-cross-check", 32)
	if err != nil {
		t.Fatal(err)
	}
	if got := base64.RawURLEncoding.EncodeToString(goHKDF); got != "SN3eA5pQcWlqSxdKXBr-WHZsCTHhSH3-bso98a6TuPE" {
		t.Fatalf("PRF HKDF mismatch vs WebCrypto: got %q", got)
	}
}

// ============================================================================
// Required v0.7.0 Benchmarks
// ============================================================================

func BenchmarkEncryptDecryptJAREcdhESA256GCM(b *testing.B) {
	now := time.Date(2026, 11, 14, 19, 0, 0, 0, time.UTC)
	clientSignKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		b.Fatal(err)
	}
	innerJWS := signJARRequestJWT(b, "ES256", "oauth-authz-req+jwt", "cl-1", clientSignKey, map[string]any{
		"iss":                   "bench-client",
		"aud":                   "https://auth.rawgo.example",
		"client_id":             "bench-client",
		"response_type":         "code",
		"redirect_uri":          "https://app.example/cb",
		"scope":                 "openid profile",
		"code_challenge":        "E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM",
		"code_challenge_method": "S256",
		"jti":                   "bench-jti",
		"iat":                   now.Unix(),
		"exp":                   now.Add(5 * time.Minute).Unix(),
	})

	srvECDH, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		b.Fatal(err)
	}
	pubMat := JWEKeyMaterial{KID: "srv-p256", ECDHPublicKey: srvECDH.PublicKey()}
	privKeys := []JWEKeyMaterial{{KID: "srv-p256", ECDHPrivateKey: srvECDH}}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		jwe, err := EncryptJARRequestObject(innerJWS, pubMat, JWEAlgECDHES, JWEEncA256GCM)
		if err != nil {
			b.Fatal(err)
		}
		if _, _, err := DecryptJARRequestObject(jwe, privKeys); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkIssueAndVerifySDJWTWithKeyBinding(b *testing.B) {
	now := time.Date(2026, 11, 14, 19, 0, 0, 0, time.UTC)
	issuerKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		b.Fatal(err)
	}
	holderKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		b.Fatal(err)
	}
	holderJWK, _, err := publicJWKFromSignerOrVerifier(&holderKey.PublicKey, "holder-1")
	if err != nil {
		b.Fatal(err)
	}
	issueOpts := SDJWTIssueOptions{
		Issuer:                   "https://issuer.rawgo.example",
		Subject:                  "user-bench",
		VerifiableCredentialType: defaultCredentialVCT,
		IssuedAt:                 now,
		ExpiresAt:                now.Add(time.Hour),
		KID:                      "iss-1",
		SelectiveClaims: map[string]any{
			"given_name":  "Ada",
			"family_name": "Lovelace",
			"email":       "ada@rawgo.example",
		},
		DecoyCount:      1,
		HolderPublicJWK: holderJWK,
	}
	verifyOpts := SDJWTVerifyOptions{
		ExpectedIssuer:    "https://issuer.rawgo.example",
		RequireKeyBinding: true,
		ExpectedAudience:  "https://verifier.rawgo.example",
		ExpectedNonce:     "bench-nonce-123",
		Now:               func() time.Time { return now },
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		sdjwt, err := IssueSDJWT(issuerKey, issueOpts)
		if err != nil {
			b.Fatal(err)
		}
		filtered, err := SelectSDJWTDisclosures(sdjwt, []string{"given_name", "email"})
		if err != nil {
			b.Fatal(err)
		}
		pres, err := CreateSDJWTPresentation(filtered, holderKey, "ES256", "https://verifier.rawgo.example", "bench-nonce-123", now)
		if err != nil {
			b.Fatal(err)
		}
		if _, err := VerifySDJWTPresentation(pres, &issuerKey.PublicKey, verifyOpts); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkWebAuthnPRFSaltAndHKDF(b *testing.B) {
	domain := []byte("rawgo.vault.encryption.v1")
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		salt := ComputeWebAuthnPRFSalt(domain)
		if _, err := DeriveWebAuthnPRFKey(salt[:], "aes-256-gcm-content-key", 32); err != nil {
			b.Fatal(err)
		}
	}
}

// ============================================================================
// Local test helpers
// ============================================================================

func generateSelfSignedClientCertForJWETest(tb testing.TB, sanURI string) (*x509.Certificate, string) {
	tb.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		tb.Fatal(err)
	}
	u, err := url.Parse(sanURI)
	if err != nil {
		tb.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(7001),
		Subject:      pkix.Name{CommonName: "ciba-jwe-client"},
		NotBefore:    time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC),
		NotAfter:     time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
		URIs:         []*url.URL{u},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	if err != nil {
		tb.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		tb.Fatal(err)
	}
	pemBlock := "-----BEGIN CERTIFICATE-----\n" + base64.StdEncoding.EncodeToString(der) + "\n-----END CERTIFICATE-----\n"
	return cert, pemBlock
}

func buildTestECDSACOSEKey(tb testing.TB, pub *ecdsa.PublicKey) []byte {
	tb.Helper()
	var xBytes, yBytes [32]byte
	pub.X.FillBytes(xBytes[:])
	pub.Y.FillBytes(yBytes[:])
	raw, err := EncodeCBOR(map[int64]any{
		1:  int64(2),
		3:  COSEAlgES256,
		-1: int64(1),
		-2: xBytes[:],
		-3: yBytes[:],
	})
	if err != nil {
		tb.Fatal(err)
	}
	return raw
}

func buildTestAuthData(rpID string, flags byte, signCount uint32, credID, coseKey []byte) []byte {
	var buf bytes.Buffer
	rpHash := sha256.Sum256([]byte(rpID))
	buf.Write(rpHash[:])
	buf.WriteByte(flags)
	var sc [4]byte
	binary.BigEndian.PutUint32(sc[:], signCount)
	buf.Write(sc[:])
	if (flags & AuthDataFlagAT) != 0 {
		buf.Write(make([]byte, 16))
		var cl [2]byte
		binary.BigEndian.PutUint16(cl[:], uint16(len(credID)))
		buf.Write(cl[:])
		buf.Write(credID)
		buf.Write(coseKey)
	}
	return buf.Bytes()
}
