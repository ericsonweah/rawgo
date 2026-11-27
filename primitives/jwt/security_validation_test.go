package jwt

import (
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestSecurity_AlgorithmConfusionAndNoneRejection(t *testing.T) {
	now := time.Date(2026, 11, 3, 17, 0, 0, 0, time.UTC)
	rsaKey, err := GenerateKey("rsa-1", RS256)
	if err != nil {
		t.Fatalf("GenerateKey(RS256): %v", err)
	}
	pubPEM, err := MarshalPublicKeyPEM(rsaKey)
	if err != nil {
		t.Fatalf("MarshalPublicKeyPEM: %v", err)
	}

	// 1. Classic algorithm confusion attack: attacker takes the server's public RSA
	// PEM bytes and signs an HS256 token using those bytes as the HMAC secret.
	attackerHMACKey, err := NewHMACKey("rsa-1", HS256, pubPEM)
	if err != nil {
		t.Fatalf("NewHMACKey: %v", err)
	}
	forgedToken, err := Sign(RegisteredClaims{
		Issuer:    "https://auth.example.com",
		Subject:   "admin",
		ExpiresAt: NewNumericDate(now.Add(time.Hour)),
	}, attackerHMACKey)
	if err != nil {
		t.Fatalf("Sign forged HS256 token: %v", err)
	}

	// Verifying against rsaKey MUST fail with ErrAlgorithmMismatch or ErrUnsupportedAlgorithm.
	_, err = VerifyWithKey[RegisteredClaims](forgedToken, rsaKey, ValidationPolicy{
		Now: func() time.Time { return now },
	})
	if !errors.Is(err, ErrAlgorithmMismatch) {
		t.Fatalf("expected ErrAlgorithmMismatch on RSA/HMAC confusion, got %v", err)
	}

	// 2. Unsecured "alg":"none" (and case variants "None", "NONE") MUST be rejected.
	for _, noneAlg := range []string{"none", "None", "NONE"} {
		hdrB64 := base64.RawURLEncoding.EncodeToString([]byte(fmt.Sprintf(`{"alg":%q,"typ":"JWT"}`, noneAlg)))
		payB64 := base64.RawURLEncoding.EncodeToString([]byte(`{"sub":"admin"}`))
		sigB64 := base64.RawURLEncoding.EncodeToString([]byte("sig"))
		tok := hdrB64 + "." + payB64 + "." + sigB64

		_, err := VerifyWithKey[RegisteredClaims](tok, rsaKey, ValidationPolicy{
			Now: func() time.Time { return now },
		})
		if !errors.Is(err, ErrNoneAlgorithmDisallowed) {
			t.Fatalf("alg=%q: expected ErrNoneAlgorithmDisallowed, got %v", noneAlg, err)
		}
	}

	// 3. Signing with "none" key is also impossible.
	badKey := &Key{KID: "k1", Alg: Algorithm("none")}
	if _, err := Sign(RegisteredClaims{Subject: "x"}, badKey); !errors.Is(err, ErrNoneAlgorithmDisallowed) {
		t.Fatalf("expected ErrNoneAlgorithmDisallowed when signing with 'none', got %v", err)
	}
}

func TestSecurity_DuplicateJSONMembersAndUnicodeEscapes(t *testing.T) {
	now := time.Date(2026, 11, 3, 17, 0, 0, 0, time.UTC)
	hmKey, err := GenerateKey("hm-1", HS256)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}

	signRawSegments := func(hdrJSON, payloadJSON string) string {
		hB64 := base64.RawURLEncoding.EncodeToString([]byte(hdrJSON))
		pB64 := base64.RawURLEncoding.EncodeToString([]byte(payloadJSON))
		input := hB64 + "." + pB64
		sig, err := signInput(HS256, []byte(input), hmKey)
		if err != nil {
			t.Fatalf("signInput: %v", err)
		}
		return input + "." + base64.RawURLEncoding.EncodeToString(sig)
	}

	// Duplicate "exp" claim where one is expired and one is in the future.
	dupExpToken := signRawSegments(
		`{"alg":"HS256","typ":"JWT","kid":"hm-1"}`,
		`{"sub":"u1","exp":1,"exp":9999999999}`,
	)
	_, err = VerifyWithKey[RegisteredClaims](dupExpToken, hmKey, ValidationPolicy{
		Now: func() time.Time { return now },
	})
	if !errors.Is(err, ErrDuplicateJSONMember) {
		t.Fatalf("expected ErrDuplicateJSONMember for duplicate exp, got %v", err)
	}

	// Duplicate "sub" using Unicode escape \u0073ub ("sub").
	unicodeDupToken := signRawSegments(
		`{"alg":"HS256","typ":"JWT","kid":"hm-1"}`,
		`{"sub":"user","\u0073ub":"admin"}`,
	)
	_, err = VerifyWithKey[RegisteredClaims](unicodeDupToken, hmKey, ValidationPolicy{
		Now: func() time.Time { return now },
	})
	if !errors.Is(err, ErrDuplicateJSONMember) {
		t.Fatalf("expected ErrDuplicateJSONMember for Unicode-escaped duplicate key, got %v", err)
	}

	// Duplicate "alg" in JOSE header.
	dupHdrToken := signRawSegments(
		`{"alg":"HS256","alg":"HS256","kid":"hm-1"}`,
		`{"sub":"u1"}`,
	)
	_, err = VerifyWithKey[RegisteredClaims](dupHdrToken, hmKey, ValidationPolicy{
		Now: func() time.Time { return now },
	})
	if !errors.Is(err, ErrDuplicateJSONMember) {
		t.Fatalf("expected ErrDuplicateJSONMember for duplicate header alg, got %v", err)
	}
}

func TestSecurity_NonCanonicalBase64URLAndEmbeddedKeyHeaders(t *testing.T) {
	hmKey, err := GenerateKey("hm-1", HS256)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	validToken, err := Sign(RegisteredClaims{Subject: "u1"}, hmKey)
	if err != nil {
		t.Fatalf("Sign: %v", err)
	}

	// 1. Adding '=' padding to a segment must fail with ErrNonCanonicalBase64URL.
	padded := validToken + "="
	if _, err := VerifyWithKey[RegisteredClaims](padded, hmKey, ValidationPolicy{}); !errors.Is(err, ErrInvalidSignature) && !errors.Is(err, ErrNonCanonicalBase64URL) {
		t.Fatalf("expected signature/canonical error on padded token, got %v", err)
	}

	// 2. Non-zero trailing bits in a 2-character Base64URL quantum:
	// "AA" decodes to 0x00 (bottom 4 bits 0), while "AB" has non-zero trailing bits (000000 000001).
	if _, err := decodeStrictBase64URL("AB", 16); !errors.Is(err, ErrNonCanonicalBase64URL) {
		t.Fatalf("expected ErrNonCanonicalBase64URL for 'AB', got %v", err)
	}

	// 3. Embedded jwk / jku / x5u / x5c headers must be rejected with ErrEmbeddedKeyDisallowed.
	for _, dangerousHdr := range []string{
		`{"alg":"HS256","jku":"https://evil.example/jwks.json"}`,
		`{"alg":"HS256","jwk":{"kty":"oct","k":"AA"}}`,
		`{"alg":"HS256","x5u":"https://evil.example/cert.pem"}`,
		`{"alg":"HS256","x5c":["MIIB"]}`,
	} {
		hB64 := base64.RawURLEncoding.EncodeToString([]byte(dangerousHdr))
		pB64 := base64.RawURLEncoding.EncodeToString([]byte(`{"sub":"u1"}`))
		sB64 := base64.RawURLEncoding.EncodeToString(make([]byte, 32))
		tok := hB64 + "." + pB64 + "." + sB64
		_, err := VerifyWithKey[RegisteredClaims](tok, hmKey, ValidationPolicy{})
		if !errors.Is(err, ErrEmbeddedKeyDisallowed) {
			t.Fatalf("header %s: expected ErrEmbeddedKeyDisallowed, got %v", dangerousHdr, err)
		}
	}

	// 4. Nested JWT (cty="JWT") and 5-segment JWE compact tokens must return ErrNestedTokenUnsupported.
	nestedHdr := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"HS256","cty":"JWT"}`))
	pB64 := base64.RawURLEncoding.EncodeToString([]byte(`{"sub":"u1"}`))
	sB64 := base64.RawURLEncoding.EncodeToString(make([]byte, 32))
	if _, err := VerifyWithKey[RegisteredClaims](nestedHdr+"."+pB64+"."+sB64, hmKey, ValidationPolicy{}); !errors.Is(err, ErrNestedTokenUnsupported) {
		t.Fatalf("expected ErrNestedTokenUnsupported for cty=JWT, got %v", err)
	}
	if _, err := VerifyWithKey[RegisteredClaims]("a.b.c.d.e", hmKey, ValidationPolicy{}); !errors.Is(err, ErrNestedTokenUnsupported) {
		t.Fatalf("expected ErrNestedTokenUnsupported for 5-segment JWE, got %v", err)
	}
}

func TestSecurity_CriticalHeaderValidation(t *testing.T) {
	hmKey, err := GenerateKey("hm-1", HS256)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}

	// Issue a token with a custom critical header "urn:rawgo:tenant".
	tok, err := SignWithOptions(RegisteredClaims{Subject: "u1"}, hmKey, SignOptions{
		Crit:         []string{"urn:rawgo:tenant"},
		ExtraHeaders: map[string]any{"urn:rawgo:tenant": "acme"},
	})
	if err != nil {
		t.Fatalf("SignWithOptions with crit: %v", err)
	}

	// Without SupportedCriticalHeaders, verification MUST fail with ErrUnsupportedCriticalHeader.
	if _, err := VerifyWithKey[RegisteredClaims](tok, hmKey, ValidationPolicy{}); !errors.Is(err, ErrUnsupportedCriticalHeader) {
		t.Fatalf("expected ErrUnsupportedCriticalHeader when not listed in policy, got %v", err)
	}

	// With SupportedCriticalHeaders: []string{"urn:rawgo:tenant"}, verification succeeds.
	vt, err := VerifyWithKey[RegisteredClaims](tok, hmKey, ValidationPolicy{
		SupportedCriticalHeaders: []string{"urn:rawgo:tenant"},
	})
	if err != nil {
		t.Fatalf("VerifyWithKey with SupportedCriticalHeaders failed: %v", err)
	}
	if vt.Header.Extra["urn:rawgo:tenant"] != "acme" {
		t.Fatalf("expected Extra['urn:rawgo:tenant']='acme', got %v", vt.Header.Extra)
	}
}

func TestSecurity_ClaimValidationAndPurposeIsolation(t *testing.T) {
	now := time.Date(2026, 11, 3, 17, 0, 0, 0, time.UTC)
	edKey, err := GenerateKey("ed-1", Ed25519)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}

	baseClaims := Claims{
		RegisteredClaims: RegisteredClaims{
			Issuer:       "https://auth.rawgo.local",
			Subject:      "user-99",
			Audience:     ClaimStrings{"https://api.rawgo.local", "https://billing.rawgo.local"},
			IssuedAt:     NewNumericDate(now),
			NotBefore:    NewNumericDate(now.Add(10 * time.Second)),
			ExpiresAt:    NewNumericDate(now.Add(5 * time.Minute)),
			ID:           "jti-99",
			Purpose:      PurposeRefresh,
			Confirmation: &Confirmation{JKT: "thumbprint-abc"},
		},
	}
	tok, err := SignWithOptions(baseClaims, edKey, SignOptions{Typ: "application/at+jwt"})
	if err != nil {
		t.Fatalf("SignWithOptions: %v", err)
	}

	// 1. Before NotBefore (without skew) -> ErrTokenNotValidYet.
	_, err = VerifyWithKey[Claims](tok, edKey, ValidationPolicy{
		Now: func() time.Time { return now },
	})
	if !errors.Is(err, ErrTokenNotValidYet) {
		t.Fatalf("expected ErrTokenNotValidYet, got %v", err)
	}

	// 2. With 15s ClockSkew at now -> passes nbf check; test Purpose mismatch (Refresh vs Access).
	_, err = VerifyWithKey[Claims](tok, edKey, ValidationPolicy{
		ClockSkew:       15 * time.Second,
		ExpectedPurpose: PurposeAccess,
		Now:             func() time.Time { return now },
	})
	if !errors.Is(err, ErrInvalidTokenType) {
		t.Fatalf("expected ErrInvalidTokenType on refresh-as-access misuse, got %v", err)
	}

	// 3. Test Expired token -> ErrTokenExpired.
	_, err = VerifyWithKey[Claims](tok, edKey, ValidationPolicy{
		Now: func() time.Time { return now.Add(6 * time.Minute) },
	})
	if !errors.Is(err, ErrTokenExpired) {
		t.Fatalf("expected ErrTokenExpired, got %v", err)
	}

	// 4. Test Future iat -> ErrTokenIssuedInFuture.
	futureIatTok, err := Sign(RegisteredClaims{
		Subject:  "user-99",
		IssuedAt: NewNumericDate(now.Add(5 * time.Minute)),
	}, edKey)
	if err != nil {
		t.Fatalf("Sign futureIatTok: %v", err)
	}
	_, err = VerifyWithKey[RegisteredClaims](futureIatTok, edKey, ValidationPolicy{
		DisallowFutureIssuedAt: true,
		Now:                    func() time.Time { return now },
	})
	if !errors.Is(err, ErrTokenIssuedInFuture) {
		t.Fatalf("expected ErrTokenIssuedInFuture, got %v", err)
	}

	// 5. Test MaxTokenAge -> ErrTokenTooOld.
	_, err = VerifyWithKey[Claims](tok, edKey, ValidationPolicy{
		MaxTokenAge: 1 * time.Minute,
		Now:         func() time.Time { return now.Add(2 * time.Minute) },
	})
	if !errors.Is(err, ErrTokenTooOld) {
		t.Fatalf("expected ErrTokenTooOld, got %v", err)
	}

	// 6. Test Issuer, Audience, Subject, Typ media-type normalization, and Thumbprint success.
	_, err = VerifyWithKey[Claims](tok, edKey, ValidationPolicy{
		AllowedAlgorithms:  []Algorithm{Ed25519},
		Issuer:             "https://auth.rawgo.local",
		Audience:           "https://billing.rawgo.local",
		Subject:            "user-99",
		ExpectedTyp:        "at+jwt", // Matches "application/at+jwt" per RFC 7515 §4.1.9
		ExpectedPurpose:    PurposeRefresh,
		ExpectedThumbprint: "thumbprint-abc",
		RequiredClaims:     []string{"jti", "sub", "aud"},
		Now:                func() time.Time { return now.Add(30 * time.Second) },
	})
	if err != nil {
		t.Fatalf("expected full policy validation to succeed, got %v", err)
	}
}

func TestSecurity_KeyStrengthRotationAndSecretRedaction(t *testing.T) {
	// 1. Weak HMAC keys must be rejected per RFC 7518 Section 3.2.
	if _, err := NewHMACKey("k1", HS256, make([]byte, 31)); !errors.Is(err, ErrWeakKey) {
		t.Fatalf("expected ErrWeakKey for 31-byte HS256 key, got %v", err)
	}
	if _, err := NewHMACKey("k1", HS384, make([]byte, 47)); !errors.Is(err, ErrWeakKey) {
		t.Fatalf("expected ErrWeakKey for 47-byte HS384 key, got %v", err)
	}
	if _, err := NewHMACKey("k1", HS512, make([]byte, 63)); !errors.Is(err, ErrWeakKey) {
		t.Fatalf("expected ErrWeakKey for 63-byte HS512 key, got %v", err)
	}

	// 2. Key formatting must never leak secret bytes.
	secretBytes := []byte("SUPER_SECRET_KEY_MATERIAL_32BYTE")
	hmKey, err := NewHMACKey("secret-kid", HS256, secretBytes)
	if err != nil {
		t.Fatalf("NewHMACKey: %v", err)
	}
	formatted := fmt.Sprintf("%v | %s | %#v", hmKey, hmKey.String(), hmKey)
	if strings.Contains(formatted, "SUPER_SECRET") {
		t.Fatalf("Key string formatting leaked secret material: %s", formatted)
	}
	if !strings.Contains(formatted, "[REDACTED]") {
		t.Fatalf("expected [REDACTED] in Key formatting, got %s", formatted)
	}

	// 3. Key rotation and retirement.
	now := time.Date(2026, 11, 3, 17, 0, 0, 0, time.UTC)
	k1, _ := GenerateKey("k-2026-10", Ed25519)
	k2, _ := GenerateKey("k-2026-11", Ed25519)
	ring, err := NewKeyRing(k1)
	if err != nil {
		t.Fatalf("NewKeyRing: %v", err)
	}

	tok1, err := Sign(RegisteredClaims{Subject: "u1"}, ring.Primary())
	if err != nil {
		t.Fatalf("Sign with k1: %v", err)
	}

	if err := ring.RotatePrimary(k2); err != nil {
		t.Fatalf("RotatePrimary: %v", err)
	}
	tok2, err := Sign(RegisteredClaims{Subject: "u2"}, ring.Primary())
	if err != nil {
		t.Fatalf("Sign with k2: %v", err)
	}

	// Both tok1 (signed by previous key k1) and tok2 (signed by new primary k2) verify!
	if _, err := Verify[RegisteredClaims](tok1, ring, ValidationPolicy{Now: func() time.Time { return now }}); err != nil {
		t.Fatalf("Verify tok1 after rotation failed: %v", err)
	}
	if _, err := Verify[RegisteredClaims](tok2, ring, ValidationPolicy{Now: func() time.Time { return now }}); err != nil {
		t.Fatalf("Verify tok2 after rotation failed: %v", err)
	}

	// Retire k1 as of now + 5m: still verifies at now + 1m, rejected at now + 6m.
	if err := ring.RetireKey("k-2026-10", now.Add(5*time.Minute)); err != nil {
		t.Fatalf("RetireKey: %v", err)
	}
	if _, err := Verify[RegisteredClaims](tok1, ring, ValidationPolicy{Now: func() time.Time { return now.Add(1 * time.Minute) }}); err != nil {
		t.Fatalf("Verify tok1 before retirement deadline failed: %v", err)
	}
	if _, err := Verify[RegisteredClaims](tok1, ring, ValidationPolicy{Now: func() time.Time { return now.Add(6 * time.Minute) }}); !errors.Is(err, ErrKeyExpiredOrRetired) {
		t.Fatalf("expected ErrKeyExpiredOrRetired after retirement deadline, got %v", err)
	}
}
