package jwt

import (
	"context"
	"crypto/x509"
	"errors"
	"testing"
	"time"
)

func TestRFC7638ThumbprintVectorZeroDowntimeRotationAndPoPBinding(t *testing.T) {
	// 1. RFC 7638 Section 3.1 exact RSA JWK test vector
	rfcJWK := JWK{
		Kty: "RSA",
		N: "0vx7agoebGcQSuuPiLJXZptN9nndrQmbXEps2aiAFbWhM78LhWx4cbbfAAt" +
			"VT86zwu1RK7aPFFxuhDR1L6tSoc_BJECPebWKRXjBZCiFV4n3oknjhMstn6" +
			"4tZ_2W-5JsGY4Hc5n9yBXArwl93lqt7_RN5w6Cf0h4QyQ5v-65YGjQR0_FD" +
			"W2QvzqY368QQMicAtaSqzs8KJZgnYb9c7d0zgdAZHzu6qMQvRL5hajrn1n9" +
			"1CbOpbISD08qNLyrdkt-bFTWhAI4vMQFh6WeZu0fM4lFd2NcRwr3XPksINH" +
			"aQ-G_xBniIqbw0Ls1jF44-csFCur-kEgU8awapJzKnqDKgw",
		E:   "AQAB",
		Alg: "RS256",
		KID: "2011-04-29",
	}
	tp, err := ComputeRFC7638Thumbprint(rfcJWK)
	if err != nil {
		t.Fatalf("ComputeRFC7638Thumbprint: %v", err)
	}
	const wantRFC7638 = "NzbLsXh8uDCcd-6MNwXF4W_7noWXFZAfHkxZsRGC9Xs"
	if tp != wantRFC7638 {
		t.Fatalf("RFC 7638 thumbprint mismatch: got %q, want %q", tp, wantRFC7638)
	}

	// 2. 4-State RotatingKeySet: Staged -> Active -> VerifyGrace -> Expired / Revoked
	now := time.Date(2026, 11, 16, 12, 0, 0, 0, time.UTC)
	k1, err := GenerateKey("", Ed25519)
	if err != nil {
		// GenerateKey requires non-empty kid; test auto-thumbprint via GenerateKey with kid or empty after clone
		k1, err = GenerateKey("k-gen-1", Ed25519)
		if err != nil {
			t.Fatalf("GenerateKey k1: %v", err)
		}
		k1.KID = "" // Let NewRotatingKeySet assign RFC 7638 thumbprint KID!
	}
	rks, err := NewRotatingKeySet(k1)
	if err != nil {
		t.Fatalf("NewRotatingKeySet: %v", err)
	}
	rks.SetClock(func() time.Time { return now })

	active1, _ := rks.ActiveSigningKey()
	kid1 := active1.KID
	if kid1 == "" {
		t.Fatalf("expected non-empty RFC 7638 thumbprint KID on active key")
	}

	tokBeforeRotate, err := rks.Sign(Claims{
		RegisteredClaims: RegisteredClaims{
			Issuer:    "https://auth.rawgo.example",
			Subject:   "user-42",
			ExpiresAt: NewNumericDate(now.Add(15 * time.Minute)),
			IssuedAt:  NewNumericDate(now),
		},
	})
	if err != nil {
		t.Fatalf("Sign with k1: %v", err)
	}

	// Stage k2 -> PublicJWKS immediately publishes BOTH k1 (Active) and k2 (Staged)
	k2, _ := GenerateKey("k-gen-2", Ed25519)
	k2.KID = ""
	kid2, err := rks.StageKey(k2)
	if err != nil {
		t.Fatalf("StageKey k2: %v", err)
	}
	jwksPreCutover, err := rks.PublicJWKS(now)
	if err != nil || len(jwksPreCutover.Keys) != 2 {
		t.Fatalf("expected 2 keys in PublicJWKS during Staged overlap, got %d (err=%v)", len(jwksPreCutover.Keys), err)
	}

	// Promote k2 with 5-minute grace window -> k1 moves to VerifyGrace, tokens signed by k1 STILL verify!
	if err := rks.PromoteStaged(kid2, 5*time.Minute, now); err != nil {
		t.Fatalf("PromoteStaged: %v", err)
	}
	policy := ValidationPolicy{
		Issuer: "https://auth.rawgo.example",
		Now:    func() time.Time { return now },
	}
	if _, err := Verify[Claims](tokBeforeRotate, rks, policy); err != nil {
		t.Fatalf("expected k1 token to verify during VerifyGrace window, got %v", err)
	}

	// Advance clock past grace window -> k1 rejected with ErrKeyExpiredOrRetired, k2 still active!
	now = now.Add(6 * time.Minute)
	if _, err := Verify[Claims](tokBeforeRotate, rks, policy); !errors.Is(err, ErrKeyExpiredOrRetired) {
		t.Fatalf("expected ErrKeyExpiredOrRetired after VerifyGrace window, got %v", err)
	}

	// 3. Sender-Constrained Proof-of-Possession (cnf.jkt + cnf.x5t#S256 + PoPReplayGuard)
	holderKey, _ := GenerateKey("holder-dpop-1", ES256)
	holderPubJWK, _ := holderKey.PublicJWK()
	fakeCert := &x509.Certificate{Raw: []byte("raw-der-client-cert-bytes-for-mtls-binding")}

	popAccessToken, err := IssuePoPBoundToken(rks, Claims{
		RegisteredClaims: RegisteredClaims{
			Issuer:    "https://auth.rawgo.example",
			Subject:   "svc-payments",
			Audience:  ClaimStrings{"https://api.rawgo.example"},
			ExpiresAt: NewNumericDate(now.Add(10 * time.Minute)),
			IssuedAt:  NewNumericDate(now),
			ID:        "at-jti-1",
		},
	}, &holderPubJWK, fakeCert, SignOptions{Typ: "at+jwt"})
	if err != nil {
		t.Fatalf("IssuePoPBoundToken: %v", err)
	}

	dpopProof, err := CreatePoPProof(holderKey, "POST", "https://api.rawgo.example/v1/transfers", popAccessToken, now)
	if err != nil {
		t.Fatalf("CreatePoPProof: %v", err)
	}

	replayGuard := NewPoPReplayGuard(1024)
	vt, err := VerifyPoPBoundToken(context.Background(), rks, ValidationPolicy{
		Issuer:      "https://auth.rawgo.example",
		Audience:    "https://api.rawgo.example",
		ExpectedTyp: "at+jwt",
		Now:         func() time.Time { return now },
	}, PoPVerificationRequest{
		AccessToken: popAccessToken,
		ProofJWT:    dpopProof,
		HTTPMethod:  "POST",
		HTTPURI:     "https://api.rawgo.example/v1/transfers",
		ClientCert:  fakeCert,
		ReplayGuard: replayGuard,
	})
	if err != nil || vt.Claims.Subject != "svc-payments" {
		t.Fatalf("VerifyPoPBoundToken valid: vt=%+v err=%v", vt, err)
	}

	// Replaying the exact same DPoP proof JWT MUST be rejected with ErrPoPReplayDetected!
	_, err = VerifyPoPBoundToken(context.Background(), rks, ValidationPolicy{
		Issuer:      "https://auth.rawgo.example",
		Audience:    "https://api.rawgo.example",
		ExpectedTyp: "at+jwt",
		Now:         func() time.Time { return now },
	}, PoPVerificationRequest{
		AccessToken: popAccessToken,
		ProofJWT:    dpopProof,
		HTTPMethod:  "POST",
		HTTPURI:     "https://api.rawgo.example/v1/transfers",
		ClientCert:  fakeCert,
		ReplayGuard: replayGuard,
	})
	if !errors.Is(err, ErrPoPReplayDetected) {
		t.Fatalf("expected ErrPoPReplayDetected on proof replay, got %v", err)
	}

	// Attacker presenting a valid proof signed by a DIFFERENT key -> ErrPoPVerificationFailed!
	attackerKey, _ := GenerateKey("attacker-1", ES256)
	attackerProof, _ := CreatePoPProof(attackerKey, "POST", "https://api.rawgo.example/v1/transfers", popAccessToken, now)
	_, err = VerifyPoPBoundToken(context.Background(), rks, ValidationPolicy{
		Issuer:      "https://auth.rawgo.example",
		Audience:    "https://api.rawgo.example",
		ExpectedTyp: "at+jwt",
		Now:         func() time.Time { return now },
	}, PoPVerificationRequest{
		AccessToken: popAccessToken,
		ProofJWT:    attackerProof,
		HTTPMethod:  "POST",
		HTTPURI:     "https://api.rawgo.example/v1/transfers",
		ClientCert:  fakeCert,
		ReplayGuard: replayGuard,
	})
	if !errors.Is(err, ErrPoPVerificationFailed) {
		t.Fatalf("expected ErrPoPVerificationFailed on attacker key mismatch, got %v", err)
	}

	// Emergency RevokeKey(kid2) -> immediately rejects even valid unexpired tokens!
	if err := rks.RevokeKey(kid2); err != nil {
		t.Fatalf("RevokeKey: %v", err)
	}
	freshProof, _ := CreatePoPProof(holderKey, "POST", "https://api.rawgo.example/v1/transfers", popAccessToken, now)
	_, err = VerifyPoPBoundToken(context.Background(), rks, ValidationPolicy{
		Issuer:      "https://auth.rawgo.example",
		Audience:    "https://api.rawgo.example",
		ExpectedTyp: "at+jwt",
		Now:         func() time.Time { return now },
	}, PoPVerificationRequest{
		AccessToken: popAccessToken,
		ProofJWT:    freshProof,
		HTTPMethod:  "POST",
		HTTPURI:     "https://api.rawgo.example/v1/transfers",
		ClientCert:  fakeCert,
		ReplayGuard: replayGuard,
	})
	if !errors.Is(err, ErrRotationKeyRevoked) {
		t.Fatalf("expected ErrRotationKeyRevoked after RevokeKey, got %v", err)
	}
}

func BenchmarkComputeRFC7638ThumbprintEC(b *testing.B) {
	k, _ := GenerateKey("bench-ec", ES256)
	jwk, _ := k.PublicJWK()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := ComputeRFC7638Thumbprint(jwk); err != nil {
			b.Fatal(err)
		}
	}
}
