package auth

import (
	"bytes"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/hpke"
	"crypto/mldsa"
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

func TestCompositePQKeyPairJWKAndThumbprintCeremony(t *testing.T) {
	if Version != "v0.13.0" {
		t.Fatalf("Version = %q, want v0.13.0", Version)
	}

	var seed64 [CompositePQSeedSize]byte
	for i := range seed64 {
		seed64[i] = byte(i + 1)
	}

	kp1, err := DeriveCompositePQKeyPair(seed64[:])
	if err != nil {
		t.Fatalf("DeriveCompositePQKeyPair failed: %v", err)
	}
	kp2, err := DeriveCompositePQKeyPair(seed64[:])
	if err != nil {
		t.Fatalf("DeriveCompositePQKeyPair second call failed: %v", err)
	}

	raw1, err := kp1.PublicKey().Bytes()
	if err != nil || len(raw1) != CompositePQPublicKeySize {
		t.Fatalf("PublicKey().Bytes() len=%d err=%v, want %d", len(raw1), err, CompositePQPublicKeySize)
	}
	raw2, err := kp2.PublicKey().Bytes()
	if err != nil || !bytes.Equal(raw1, raw2) {
		t.Fatalf("DeriveCompositePQKeyPair must be 100%% deterministic")
	}

	// Ensure redaction never leaks seed bytes.
	seedHex := fmt.Sprintf("%x", seed64[:16])
	if strings.Contains(kp1.String(), seedHex) || strings.Contains(kp1.GoString(), seedHex) {
		t.Fatalf("CompositePQKeyPair formatting leaked secret seed")
	}
	jsonRedacted, err := json.Marshal(kp1)
	if err != nil || !strings.Contains(string(jsonRedacted), "[REDACTED]") {
		t.Fatalf("MarshalJSON must redact private material: %s (%v)", string(jsonRedacted), err)
	}

	// Wrong seed length must fail.
	if _, err := DeriveCompositePQKeyPair(seed64[:31]); !errors.Is(err, ErrInvalidCompositePQKey) {
		t.Fatalf("expected ErrInvalidCompositePQKey on short seed, got %v", err)
	}

	// Export / Parse JWK & RFC 7638 canonical thumbprint stability.
	jwk, err := ExportCompositePQJWK(kp1)
	if err != nil {
		t.Fatalf("ExportCompositePQJWK failed: %v", err)
	}
	if jwk["kty"] != "AKP" || jwk["alg"] != AlgMLDSA65Ed25519 {
		t.Fatalf("unexpected JWK kty/alg: %#v", jwk)
	}
	jkt1, err := ComputeCompositePQJWKThumbprint(jwk)
	if err != nil || len(jkt1) != 43 {
		t.Fatalf("ComputeCompositePQJWKThumbprint = %q, err=%v", jkt1, err)
	}

	// Extra non-canonical metadata must NOT alter RFC 7638 thumbprint.
	jwkExtra := map[string]any{
		"x_mldsa65": jwk["x_mldsa65"],
		"kty":       "AKP",
		"x_ed25519": jwk["x_ed25519"],
		"alg":       AlgMLDSA65Ed25519,
		"kid":       "custom-kid-99",
		"key_ops":   []string{"verify"},
	}
	jkt2, err := ComputeCompositePQJWKThumbprint(jwkExtra)
	if err != nil || jkt2 != jkt1 {
		t.Fatalf("RFC 7638 thumbprint mismatch across member reorder/metadata: %q vs %q (err=%v)", jkt2, jkt1, err)
	}

	parsedPub, err := ParseCompositePQJWK(jwkExtra)
	if err != nil {
		t.Fatalf("ParseCompositePQJWK failed: %v", err)
	}
	parsedBytes, _ := parsedPub.Bytes()
	if !bytes.Equal(parsedBytes, raw1) {
		t.Fatalf("ParseCompositePQJWK public key bytes mismatch")
	}

	// Private key field injection into public JWK must be rejected.
	for _, privMember := range []string{"d", "seed", "d_mldsa65", "d_ed25519", "k"} {
		bad := map[string]any{
			"kty":       "AKP",
			"alg":       AlgMLDSA65Ed25519,
			"x_mldsa65": jwk["x_mldsa65"],
			"x_ed25519": jwk["x_ed25519"],
			privMember:  "secret",
		}
		if _, err := ParseCompositePQJWK(bad); !errors.Is(err, ErrInvalidCompositePQKey) {
			t.Fatalf("expected ErrInvalidCompositePQKey when private field %q is present, got %v", privMember, err)
		}
	}
}

func TestCompositePQJWTSignVerifyAndHybridTamperRejection(t *testing.T) {
	kp, err := GenerateCompositePQKeyPair()
	if err != nil {
		t.Fatalf("GenerateCompositePQKeyPair failed: %v", err)
	}
	now := time.Date(2026, 11, 15, 20, 0, 0, 0, time.UTC)
	claims := map[string]any{
		"iss":   "https://auth.rawgo.dev",
		"sub":   "usr_quantum_01",
		"aud":   []string{"https://api.rawgo.dev", "https://vault.rawgo.dev"},
		"jti":   "jwt_comp_001",
		"iat":   now.Unix(),
		"exp":   now.Add(15 * time.Minute).Unix(),
		"roles": []string{"security_admin"},
	}

	token, err := SignCompositePQJWT(kp, claims, &CompositePQSignOptions{
		Deterministic: true,
	})
	if err != nil {
		t.Fatalf("SignCompositePQJWT failed: %v", err)
	}

	verified, err := VerifyCompositePQJWT(token, kp.PublicKey(), CompositePQVerifyOptions{
		ExpectedIssuer:   "https://auth.rawgo.dev",
		ExpectedAudience: "https://api.rawgo.dev",
		Now:              func() time.Time { return now.Add(2 * time.Minute) },
	})
	if err != nil {
		t.Fatalf("VerifyCompositePQJWT failed: %v", err)
	}
	if verified.Subject != "usr_quantum_01" || verified.Alg != AlgMLDSA65Ed25519 {
		t.Fatalf("unexpected verified JWT: %+v", verified)
	}

	parts := strings.Split(token, ".")
	sigRaw, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil || len(sigRaw) != CompositePQSignatureSize {
		t.Fatalf("decoded signature len=%d err=%v, want %d", len(sigRaw), err, CompositePQSignatureSize)
	}

	// Negative 1: Flip 1 bit in ONLY the classical Ed25519 half (ML-DSA-65 remains 100% valid!).
	badEd := bytes.Clone(sigRaw)
	badEd[CompositePQMLDSA65SignatureSize+10] ^= 0x01
	tokBadEd := parts[0] + "." + parts[1] + "." + base64.RawURLEncoding.EncodeToString(badEd)
	if _, err := VerifyCompositePQJWT(tokBadEd, kp.PublicKey(), CompositePQVerifyOptions{SkipTimeValidation: true}); !errors.Is(err, ErrInvalidCompositePQSignature) {
		t.Fatalf("MUST fail when classical Ed25519 half is corrupted, got %v", err)
	}

	// Negative 2: Flip 1 bit in ONLY the post-quantum ML-DSA-65 half (Ed25519 remains 100% valid!).
	badPQ := bytes.Clone(sigRaw)
	badPQ[128] ^= 0x01
	tokBadPQ := parts[0] + "." + parts[1] + "." + base64.RawURLEncoding.EncodeToString(badPQ)
	if _, err := VerifyCompositePQJWT(tokBadPQ, kp.PublicKey(), CompositePQVerifyOptions{SkipTimeValidation: true}); !errors.Is(err, ErrInvalidCompositePQSignature) {
		t.Fatalf("MUST fail when post-quantum ML-DSA-65 half is corrupted, got %v", err)
	}

	// Negative 3: Strip ML-DSA-65 signature (leave only 64-byte Ed25519 signature).
	tokStrippedToEd := parts[0] + "." + parts[1] + "." + base64.RawURLEncoding.EncodeToString(sigRaw[CompositePQMLDSA65SignatureSize:])
	if _, err := VerifyCompositePQJWT(tokStrippedToEd, kp.PublicKey(), CompositePQVerifyOptions{SkipTimeValidation: true}); !errors.Is(err, ErrInvalidCompositePQSignature) {
		t.Fatalf("MUST fail when ML-DSA-65 signature is stripped, got %v", err)
	}

	// Negative 4: Strip Ed25519 signature (leave only 3309-byte ML-DSA-65 signature).
	tokStrippedToPQ := parts[0] + "." + parts[1] + "." + base64.RawURLEncoding.EncodeToString(sigRaw[:CompositePQMLDSA65SignatureSize])
	if _, err := VerifyCompositePQJWT(tokStrippedToPQ, kp.PublicKey(), CompositePQVerifyOptions{SkipTimeValidation: true}); !errors.Is(err, ErrInvalidCompositePQSignature) {
		t.Fatalf("MUST fail when Ed25519 signature is stripped, got %v", err)
	}

	// Negative 5: Domain-separation bypass — sign raw `header.payload` without composite prefix under BOTH keys.
	signingInput := []byte(parts[0] + "." + parts[1])
	unprefixedML, err := kp.mldsaPriv.SignDeterministic(signingInput, nil)
	if err != nil {
		t.Fatalf("raw ML-DSA sign failed: %v", err)
	}
	unprefixedEd := ed25519.Sign(kp.ed25519Priv, signingInput)
	unprefixedCombined := append(append([]byte{}, unprefixedML...), unprefixedEd...)
	tokUnprefixed := parts[0] + "." + parts[1] + "." + base64.RawURLEncoding.EncodeToString(unprefixedCombined)
	if _, err := VerifyCompositePQJWT(tokUnprefixed, kp.PublicKey(), CompositePQVerifyOptions{SkipTimeValidation: true}); !errors.Is(err, ErrInvalidCompositePQSignature) {
		t.Fatalf("MUST reject signatures lacking draft-ietf-jose-pq-composite-sigs domain prefix, got %v", err)
	}

	// Negative 6: Expired token rejection.
	if _, err := VerifyCompositePQJWT(token, kp.PublicKey(), CompositePQVerifyOptions{
		Now: func() time.Time { return now.Add(2 * time.Hour) },
	}); !errors.Is(err, ErrTokenExpired) {
		t.Fatalf("expected ErrTokenExpired, got %v", err)
	}
}

func TestPQDPoPProofSenderConstrainedCeremonyAndReplay(t *testing.T) {
	holderKP, err := GenerateCompositePQKeyPair()
	if err != nil {
		t.Fatalf("GenerateCompositePQKeyPair failed: %v", err)
	}
	attackerKP, err := GenerateCompositePQKeyPair()
	if err != nil {
		t.Fatalf("GenerateCompositePQKeyPair attacker failed: %v", err)
	}

	now := time.Date(2026, 11, 15, 20, 15, 0, 0, time.UTC)
	issuerKP, err := GenerateCompositePQKeyPair()
	if err != nil {
		t.Fatalf("GenerateCompositePQKeyPair issuer failed: %v", err)
	}

	atClaims := map[string]any{
		"iss": "https://auth.rawgo.dev",
		"sub": "usr_pq_dpop",
		"aud": "https://api.rawgo.dev",
		"iat": now.Unix(),
		"exp": now.Add(10 * time.Minute).Unix(),
	}
	holderJKT, err := BindCompositePQConfirmationJKT(atClaims, holderKP)
	if err != nil {
		t.Fatalf("BindCompositePQConfirmationJKT failed: %v", err)
	}
	accessToken, err := SignCompositePQJWT(issuerKP, atClaims, &CompositePQSignOptions{Typ: "at+jwt"})
	if err != nil {
		t.Fatalf("SignCompositePQJWT access token failed: %v", err)
	}

	nonceSecret := []byte("0123456789abcdef0123456789abcdef")
	srvNonce, err := IssueDPoPNonce(nonceSecret, now)
	if err != nil {
		t.Fatalf("IssueDPoPNonce failed: %v", err)
	}

	proof, err := CreatePQDPoPProof(holderKP, PQDPoPProofOptions{
		Method:      "POST",
		TargetURI:   "https://api.rawgo.dev:443/v1/ledger/transfer?dry_run=false#frag",
		AccessToken: accessToken,
		Nonce:       srvNonce,
		JWTID:       "pq_dpop_jti_001",
		IssuedAt:    now,
	})
	if err != nil {
		t.Fatalf("CreatePQDPoPProof failed: %v", err)
	}

	replayCache := NewDPoPReplayCache(256)
	req := httptest.NewRequest(http.MethodPost, "https://api.rawgo.dev/v1/ledger/transfer?dry_run=false", nil)
	req.Header.Set("Authorization", "DPoP "+accessToken)
	req.Header.Set("DPoP", proof)

	dpopClaims, err := VerifyPQDPoPProof(req, PQDPoPVerifyOptions{
		ExpectedAccessToken: accessToken,
		ExpectedJKT:         holderJKT,
		ExpectedTokenClaims: atClaims,
		RequireNonce:        true,
		NonceSecret:         nonceSecret,
		ReplayCache:         replayCache,
		Now:                 func() time.Time { return now.Add(5 * time.Second) },
	})
	if err != nil {
		t.Fatalf("VerifyPQDPoPProof failed: %v", err)
	}
	if dpopClaims.JKT != holderJKT || dpopClaims.Alg != AlgMLDSA65Ed25519 || dpopClaims.HTTPTargetURI != "https://api.rawgo.dev/v1/ledger/transfer" {
		t.Fatalf("unexpected DPoP claims: %+v", dpopClaims)
	}

	// Replay with identical jti MUST be rejected!
	if _, err := VerifyPQDPoPProof(req, PQDPoPVerifyOptions{
		ExpectedAccessToken: accessToken,
		ExpectedJKT:         holderJKT,
		RequireNonce:        true,
		NonceSecret:         nonceSecret,
		ReplayCache:         replayCache,
		Now:                 func() time.Time { return now.Add(6 * time.Second) },
	}); !errors.Is(err, ErrInvalidDPoPProof) {
		t.Fatalf("expected ErrInvalidDPoPProof on replayed jti, got %v", err)
	}

	// Proof signed by attacker key for holder's cnf.jkt-bound access token MUST be rejected!
	attackerProof, err := CreatePQDPoPProof(attackerKP, PQDPoPProofOptions{
		Method:      "POST",
		TargetURI:   "https://api.rawgo.dev/v1/ledger/transfer",
		AccessToken: accessToken,
		Nonce:       srvNonce,
		IssuedAt:    now,
	})
	if err != nil {
		t.Fatalf("CreatePQDPoPProof attacker failed: %v", err)
	}
	reqAttacker := httptest.NewRequest(http.MethodPost, "https://api.rawgo.dev/v1/ledger/transfer", nil)
	reqAttacker.Header.Set("DPoP", attackerProof)
	if _, err := VerifyPQDPoPProof(reqAttacker, PQDPoPVerifyOptions{
		ExpectedAccessToken: accessToken,
		ExpectedTokenClaims: atClaims,
		ReplayCache:         replayCache,
		Now:                 func() time.Time { return now.Add(5 * time.Second) },
	}); !errors.Is(err, ErrInvalidDPoPProof) {
		t.Fatalf("expected ErrInvalidDPoPProof on mismatched cnf.jkt key, got %v", err)
	}

	// Mismatched access token (ath) MUST be rejected!
	freshProof, _ := CreatePQDPoPProof(holderKP, PQDPoPProofOptions{
		Method:      "POST",
		TargetURI:   "https://api.rawgo.dev/v1/ledger/transfer",
		AccessToken: accessToken,
		IssuedAt:    now,
	})
	reqWrongToken := httptest.NewRequest(http.MethodPost, "https://api.rawgo.dev/v1/ledger/transfer", nil)
	reqWrongToken.Header.Set("DPoP", freshProof)
	if _, err := VerifyPQDPoPProof(reqWrongToken, PQDPoPVerifyOptions{
		ExpectedAccessToken: accessToken + "tampered",
		ExpectedJKT:         holderJKT,
		ReplayCache:         replayCache,
		Now:                 func() time.Time { return now.Add(5 * time.Second) },
	}); !errors.Is(err, ErrInvalidDPoPProof) {
		t.Fatalf("expected ErrInvalidDPoPProof on mismatched ath, got %v", err)
	}
}

func TestRFC9180HPKETokenEnvelopeSuitesAndAADBinding(t *testing.T) {
	suites := []struct {
		name string
		kem  hpke.KEM
		kdf  hpke.KDF
		aead hpke.AEAD
	}{
		{"MLKEM768X25519-HKDFSHA256-AES256GCM", hpke.MLKEM768X25519(), hpke.HKDFSHA256(), hpke.AES256GCM()},
		{"MLKEM768-HKDFSHA384-ChaCha20Poly1305", hpke.MLKEM768(), hpke.HKDFSHA384(), hpke.ChaCha20Poly1305()},
		{"DHKEM-P256-HKDFSHA256-AES128GCM", hpke.DHKEM(ecdh.P256()), hpke.HKDFSHA256(), hpke.AES128GCM()},
	}

	secretAssertion := []byte(`{"sub":"usr_hpke_99","clearance":"TS/SCI","session":"sess_secret_001"}`)
	validCtx := HPKETokenContext{
		Issuer:   "https://idp.rawgo.dev",
		Audience: "https://vault.rawgo.dev",
		Purpose:  "confidential-identity-assertion",
	}

	for _, tc := range suites {
		t.Run(tc.name, func(t *testing.T) {
			pub, priv, err := GenerateHPKERecipientKeyPair(tc.kem)
			if err != nil {
				t.Fatalf("GenerateHPKERecipientKeyPair failed: %v", err)
			}

			env, err := SealHPKETokenEnvelope(pub, secretAssertion, validCtx, &HPKESealOptions{
				KID:  "hpke-key-" + tc.name,
				KDF:  tc.kdf,
				AEAD: tc.aead,
			})
			if err != nil {
				t.Fatalf("SealHPKETokenEnvelope failed: %v", err)
			}

			compact, err := env.EncodeCompact()
			if err != nil {
				t.Fatalf("EncodeCompact failed: %v", err)
			}
			decodedEnv, err := DecodeHPKETokenEnvelopeCompact(compact)
			if err != nil {
				t.Fatalf("DecodeHPKETokenEnvelopeCompact failed: %v", err)
			}

			opened, err := OpenHPKETokenEnvelope(priv, decodedEnv, validCtx)
			if err != nil {
				t.Fatalf("OpenHPKETokenEnvelope failed: %v", err)
			}
			if !bytes.Equal(opened, secretAssertion) {
				t.Fatalf("decrypted assertion mismatch: got %q", string(opened))
			}

			// Tampered ciphertext byte MUST fail!
			tamperedCT := decodedEnv.Clone()
			tamperedCT.Ciphertext[len(tamperedCT.Ciphertext)/2] ^= 0x80
			if _, err := OpenHPKETokenEnvelope(priv, tamperedCT, validCtx); !errors.Is(err, ErrInvalidHPKEEnvelope) {
				t.Fatalf("expected ErrInvalidHPKEEnvelope on tampered ciphertext, got %v", err)
			}

			// Tampered encapsulated key MUST fail!
			tamperedEnc := decodedEnv.Clone()
			tamperedEnc.EncapsulatedKey[0] ^= 0x01
			if _, err := OpenHPKETokenEnvelope(priv, tamperedEnc, validCtx); !errors.Is(err, ErrInvalidHPKEEnvelope) {
				t.Fatalf("expected ErrInvalidHPKEEnvelope on tampered enc, got %v", err)
			}

			// Mismatched AAD (`issuer`, `audience`, or `purpose`) MUST fail!
			for _, badCtx := range []HPKETokenContext{
				{Issuer: "https://evil.example", Audience: validCtx.Audience, Purpose: validCtx.Purpose},
				{Issuer: validCtx.Issuer, Audience: "https://wrong-aud.rawgo.dev", Purpose: validCtx.Purpose},
				{Issuer: validCtx.Issuer, Audience: validCtx.Audience, Purpose: "access-token-swap"},
			} {
				if _, err := OpenHPKETokenEnvelope(priv, decodedEnv, badCtx); !errors.Is(err, ErrInvalidHPKEEnvelope) {
					t.Fatalf("expected ErrInvalidHPKEEnvelope on mismatched AAD %+v, got %v", badCtx, err)
				}
			}

			// Wrong recipient private key MUST fail!
			_, wrongPriv, _ := GenerateHPKERecipientKeyPair(tc.kem)
			if _, err := OpenHPKETokenEnvelope(wrongPriv, decodedEnv, validCtx); !errors.Is(err, ErrInvalidHPKEEnvelope) {
				t.Fatalf("expected ErrInvalidHPKEEnvelope with wrong recipient key, got %v", err)
			}
		})
	}

	// Verify delimiter-collision resistance in BuildHPKETokenAAD (`"a|b" + "c"` != `"a" + "b|c"`).
	aad1, err1 := BuildHPKETokenAAD(HPKETokenContext{Issuer: "iss|extra", Audience: "aud", Purpose: "purp"})
	aad2, err2 := BuildHPKETokenAAD(HPKETokenContext{Issuer: "iss", Audience: "extra|aud", Purpose: "purp"})
	if err1 != nil || err2 != nil || bytes.Equal(aad1, aad2) {
		t.Fatalf("BuildHPKETokenAAD must prevent pipe delimiter collisions")
	}

	// Verify deterministic DeriveHPKERecipientKeyPair parity.
	ikm := bytes.Repeat([]byte{0x42}, 64)
	dPub1, _, err := DeriveHPKERecipientKeyPair(nil, ikm)
	if err != nil {
		t.Fatalf("DeriveHPKERecipientKeyPair failed: %v", err)
	}
	dPub2, _, err := DeriveHPKERecipientKeyPair(hpke.MLKEM768X25519(), ikm)
	if err != nil || !bytes.Equal(dPub1.Bytes(), dPub2.Bytes()) {
		t.Fatalf("DeriveHPKERecipientKeyPair must be deterministic")
	}

	// Ensure unused mldsa import check stays clean and exercises MLDSA65 parameter inspection.
	if mldsa.MLDSA65().PublicKeySize() != CompositePQMLDSA65PublicKeySize {
		t.Fatalf("MLDSA65 PublicKeySize mismatch")
	}
}
