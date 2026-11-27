package jwt

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"testing"
	"time"
)

func FuzzVerifyJWT(f *testing.F) {
	hmKey, err := NewHMACKey("fuzz-k1", HS256, []byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		f.Fatalf("NewHMACKey: %v", err)
	}
	now := time.Date(2026, 11, 3, 17, 0, 0, 0, time.UTC)
	validTok, err := Sign(RegisteredClaims{
		Issuer:    "fuzz-issuer",
		Subject:   "fuzz-sub",
		Audience:  ClaimStrings{"fuzz-aud"},
		ExpiresAt: NewNumericDate(now.Add(time.Hour)),
		IssuedAt:  NewNumericDate(now),
	}, hmKey)
	if err != nil {
		f.Fatalf("Sign: %v", err)
	}

	f.Add(validTok)
	f.Add("")
	f.Add("..")
	f.Add("a.b.c.d.e")
	f.Add("eyJhbGciOiJub25lIn0.eyJzdWIiOiJhZG1pbiJ9.aa")
	f.Add("eyJhbGciOiJIUzI1NiIsImFsZyI6IkhTMjU2In0.eyJzdWIiOiJ1MSJ9.aa")
	f.Add("eyJhbGciOiJIUzI1NiIsImNyaXQiOlsidXJuOnRlc3QiXX0.eyJzdWIiOiJ1MSJ9.aa")

	policy := ValidationPolicy{
		AllowedAlgorithms: []Algorithm{HS256},
		Now:               func() time.Time { return now },
	}

	f.Fuzz(func(t *testing.T, token string) {
		_, _ = VerifyWithKey[Claims](token, hmKey, policy)
	})
}

func FuzzInspectUnverified(f *testing.F) {
	f.Add("eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9.eyJzdWIiOiJ1c2VyLTEiLCJleHAiOjE3MDAwMDAwMDB9.c2lnbmF0dXJl")
	f.Add("{}.{}.{}")
	f.Add("eyJhbGciOiJIUzI1NiJ9.eyJhdWQiOlsiYTEiLCJhMiJdfQ.AA")

	f.Fuzz(func(t *testing.T, token string) {
		_, _ = InspectUnverified[Claims](token)
	})
}

func FuzzImportJWKS(f *testing.F) {
	f.Add([]byte(`{"keys":[{"kty":"OKP","crv":"Ed25519","alg":"Ed25519","kid":"k1","x":"11qYAYKxCrfVS_7TyWQHOg7hcvPapiMlrwIaaPcHURo"}]}`))
	f.Add([]byte(`{"keys":[]}`))
	f.Add([]byte(`{"keys":[{"kty":"oct","k":"AA"}]}`))

	f.Fuzz(func(t *testing.T, data []byte) {
		kr := &KeyRing{byKID: make(map[string]*Key)}
		_, _ = kr.ImportJWKS(data)
	})
}

func FuzzParsePEM(f *testing.F) {
	edKey, _ := GenerateKey("pem-k1", Ed25519)
	pubPEM, _ := MarshalPublicKeyPEM(edKey)
	privPEM, _ := MarshalPrivateKeyPKCS8PEM(edKey)
	f.Add(pubPEM)
	f.Add(privPEM)
	f.Add([]byte("-----BEGIN PUBLIC KEY-----\ninvalid\n-----END PUBLIC KEY-----"))

	f.Fuzz(func(t *testing.T, pemBytes []byte) {
		_, _ = ParsePublicKeyPEM("fuzz-kid", Ed25519, pemBytes)
		_, _ = ParsePrivateKeyPEM("fuzz-kid", Ed25519, pemBytes)
	})
}

// BenchmarkBaseline_ManualStdlibHS256 measures the raw Go standard library
// baseline (encoding/json + encoding/base64 + crypto/hmac) for comparison
// against rawgo-jwt's hardened Sign and VerifyWithKey pipeline.
func BenchmarkBaseline_ManualStdlibHS256(b *testing.B) {
	secret := []byte("0123456789abcdef0123456789abcdef")
	now := time.Date(2026, 11, 3, 17, 0, 0, 0, time.UTC)
	claims := RegisteredClaims{
		Issuer:    "https://auth.rawgo.local",
		Subject:   "user-12345",
		Audience:  ClaimStrings{"https://api.rawgo.local"},
		ExpiresAt: NewNumericDate(now.Add(15 * time.Minute)),
		IssuedAt:  NewNumericDate(now),
		ID:        "jti-baseline-1",
	}

	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		hdrBytes, _ := json.Marshal(Header{Alg: HS256, Typ: "JWT", KID: "k1"})
		payBytes, _ := json.Marshal(claims)
		hEnc := base64.RawURLEncoding.EncodeToString(hdrBytes)
		pEnc := base64.RawURLEncoding.EncodeToString(payBytes)
		signingInput := hEnc + "." + pEnc
		mac := hmac.New(sha256.New, secret)
		_, _ = mac.Write([]byte(signingInput))
		sig := mac.Sum(nil)
		tok := signingInput + "." + base64.RawURLEncoding.EncodeToString(sig)
		if len(tok) == 0 {
			b.Fatal("empty token")
		}
	}
}

func BenchmarkSign_AllAlgorithms(b *testing.B) {
	now := time.Date(2026, 11, 3, 17, 0, 0, 0, time.UTC)
	claims := Claims{
		RegisteredClaims: RegisteredClaims{
			Issuer:    "https://auth.rawgo.local",
			Subject:   "user-12345",
			Audience:  ClaimStrings{"https://api.rawgo.local"},
			ExpiresAt: NewNumericDate(now.Add(15 * time.Minute)),
			IssuedAt:  NewNumericDate(now),
			ID:        "jti-bench-1",
			Purpose:   PurposeAccess,
		},
		Roles:  []string{"admin", "operator"},
		Scopes: []string{"read:all", "write:all"},
	}

	for _, alg := range []Algorithm{HS256, HS384, HS512, Ed25519, ES256, ES384, ES512, RS256, PS256} {
		alg := alg
		key, err := GenerateKey("bench-"+string(alg), alg)
		if err != nil {
			b.Fatalf("GenerateKey(%s): %v", alg, err)
		}
		b.Run(string(alg), func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				if _, err := Sign(claims, key); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func BenchmarkVerify_AllAlgorithms(b *testing.B) {
	now := time.Date(2026, 11, 3, 17, 0, 0, 0, time.UTC)
	claims := Claims{
		RegisteredClaims: RegisteredClaims{
			Issuer:    "https://auth.rawgo.local",
			Subject:   "user-12345",
			Audience:  ClaimStrings{"https://api.rawgo.local"},
			ExpiresAt: NewNumericDate(now.Add(15 * time.Minute)),
			IssuedAt:  NewNumericDate(now),
			ID:        "jti-bench-1",
			Purpose:   PurposeAccess,
		},
		Roles:  []string{"admin", "operator"},
		Scopes: []string{"read:all", "write:all"},
	}

	for _, alg := range []Algorithm{HS256, HS384, HS512, Ed25519, ES256, ES384, ES512, RS256, PS256} {
		alg := alg
		key, err := GenerateKey("bench-"+string(alg), alg)
		if err != nil {
			b.Fatalf("GenerateKey(%s): %v", alg, err)
		}
		tok, err := Sign(claims, key)
		if err != nil {
			b.Fatalf("Sign(%s): %v", alg, err)
		}
		policy := NewAccessTokenPolicy("https://auth.rawgo.local", "https://api.rawgo.local", alg)
		policy.Now = func() time.Time { return now.Add(1 * time.Minute) }

		b.Run(string(alg), func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				if _, err := VerifyWithKey[Claims](tok, key, policy); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func BenchmarkVerify_PayloadSizesAndRejection(b *testing.B) {
	now := time.Date(2026, 11, 3, 17, 0, 0, 0, time.UTC)
	key, _ := GenerateKey("bench-hs256", HS256)
	policy := NewAccessTokenPolicy("https://auth.rawgo.local", "https://api.rawgo.local", HS256)
	policy.Now = func() time.Time { return now.Add(1 * time.Minute) }

	smallClaims := RegisteredClaims{
		Issuer:    "https://auth.rawgo.local",
		Subject:   "u1",
		Audience:  ClaimStrings{"https://api.rawgo.local"},
		ExpiresAt: NewNumericDate(now.Add(15 * time.Minute)),
		IssuedAt:  NewNumericDate(now),
	}
	smallTok, _ := Sign(smallClaims, key)

	meta := make(map[string]string, 32)
	for i := 0; i < 32; i++ {
		meta[fmt.Sprintf("claim_key_%02d", i)] = fmt.Sprintf("claim_value_payload_item_%02d", i)
	}
	largeClaims := Claims{
		RegisteredClaims: smallClaims,
		Roles:            []string{"admin", "auditor", "operator", "billing"},
		Scopes:           []string{"read:users", "write:users", "read:ledger", "write:ledger"},
		Metadata:         meta,
	}
	largeTok, _ := Sign(largeClaims, key)

	b.Run("SmallClaims_HS256", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			if _, err := VerifyWithKey[RegisteredClaims](smallTok, key, policy); err != nil {
				b.Fatal(err)
			}
		}
	})

	b.Run("LargeClaims_32Meta_HS256", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			if _, err := VerifyWithKey[Claims](largeTok, key, policy); err != nil {
				b.Fatal(err)
			}
		}
	})

	b.Run("MalformedToken_FastReject", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			_, _ = VerifyWithKey[RegisteredClaims]("eyJhbGciOiJub25lIn0.eyJzdWIiOiJhZG1pbiJ9.sig", key, policy)
		}
	})
}

func BenchmarkVerify_ConcurrentKeyRing_Ed25519(b *testing.B) {
	now := time.Date(2026, 11, 3, 17, 0, 0, 0, time.UTC)
	k1, _ := GenerateKey("ed-primary", Ed25519)
	k2, _ := GenerateKey("ed-prev", Ed25519)
	ring, _ := NewKeyRing(k1, k2)

	tok, _ := Sign(RegisteredClaims{
		Issuer:    "https://auth.rawgo.local",
		Subject:   "user-concurrent",
		Audience:  ClaimStrings{"https://api.rawgo.local"},
		ExpiresAt: NewNumericDate(now.Add(15 * time.Minute)),
		IssuedAt:  NewNumericDate(now),
	}, k1)
	policy := NewAccessTokenPolicy("https://auth.rawgo.local", "https://api.rawgo.local", Ed25519)
	policy.Now = func() time.Time { return now.Add(1 * time.Minute) }

	b.ReportAllocs()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			if _, err := Verify[RegisteredClaims](tok, ring, policy); err != nil {
				b.Fatal(err)
			}
		}
	})
}
