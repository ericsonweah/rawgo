package jwt

import (
	"crypto"
	"crypto/ed25519"
	"crypto/rsa"
	"encoding/base64"
	"math/big"
	"testing"
	"time"
)

// TestRFC8037_Ed25519_Vector verifies exact byte-for-byte interoperability
// with the official RFC 8037 Appendix A.3 / A.4 / A.5 Ed25519 JWK, Thumbprint,
// and JWS Compact Serialization test vector.
func TestRFC8037_Ed25519_Vector(t *testing.T) {
	// RFC 8037 Appendix A.1 private seed "d" and public key "x".
	dB64 := "nWGxne_9WmC6hEr0kuwsxERJxWl7MmkZcDusAxyuf2A"
	xB64 := "11qYAYKxCrfVS_7TyWQHOg7hcvPapiMlrwIaaPcHURo"

	seed, err := base64.RawURLEncoding.DecodeString(dB64)
	if err != nil {
		t.Fatalf("decode d: %v", err)
	}
	pubExpected, err := base64.RawURLEncoding.DecodeString(xB64)
	if err != nil {
		t.Fatalf("decode x: %v", err)
	}

	priv := ed25519.NewKeyFromSeed(seed)
	pub := priv.Public().(ed25519.PublicKey)
	if string(pub) != string(pubExpected) {
		t.Fatalf("derived Ed25519 public key mismatch")
	}

	key, err := NewEdDSAKey("rfc8037-ed25519", priv, pub)
	if err != nil {
		t.Fatalf("NewEdDSAKey: %v", err)
	}

	// Verify RFC 8037 Appendix A.3 / RFC 7638 JWK Thumbprint.
	tp, err := key.Thumbprint()
	if err != nil {
		t.Fatalf("Thumbprint: %v", err)
	}
	const wantThumbprint = "kPrK_qmxVWaYVA9wwBF6Iuo3vVzz7TxHCTwXBygrS4k"
	if tp != wantThumbprint {
		t.Fatalf("RFC 8037 thumbprint = %q, want %q", tp, wantThumbprint)
	}

	// Verify RFC 8037 Appendix A.4 JWS signing input and signature.
	const rfcSigningInput = "eyJhbGciOiJFZERTQSJ9.RXhhbXBsZSBvZiBFZDI1NTE5IHNpZ25pbmc"
	const rfcExpectedSigB64 = "hgyY0il_MGCjP0JzlnLWG1PPOt7-09PGcvMg3AIbQR6dWbhijcNR4ki4iylGjg5BhVsPt9g7sVvpAr_MuM0KAg"

	sig, err := signInput(EdDSA, []byte(rfcSigningInput), key)
	if err != nil {
		t.Fatalf("signInput(EdDSA): %v", err)
	}
	gotSigB64 := base64.RawURLEncoding.EncodeToString(sig)
	if gotSigB64 != rfcExpectedSigB64 {
		t.Fatalf("RFC 8037 EdDSA signature = %q, want %q", gotSigB64, rfcExpectedSigB64)
	}

	if err := verifyInput(EdDSA, []byte(rfcSigningInput), sig, key, false); err != nil {
		t.Fatalf("verifyInput(EdDSA) failed on RFC 8037 vector: %v", err)
	}
}

// TestRFC7638_RSAThumbprint_Vector verifies the official RFC 7638 Section 3.1
// 2048-bit RSA JWK SHA-256 Thumbprint test vector.
func TestRFC7638_RSAThumbprint_Vector(t *testing.T) {
	jwk := JWK{
		Kty: "RSA",
		Alg: "RS256",
		KID: "2011-04-29",
		N: "0vx7agoebGcQSuuPiLJXZptN9nndrQmbXEps2aiAFbWhM78LhWx4cbbfAAt" +
			"VT86zwu1RK7aPFFxuhDR1L6tSoc_BJECPebWKRXjBZCiFV4n3oknjhMstn6" +
			"4tZ_2W-5JsGY4Hc5n9yBXArwl93lqt7_RN5w6Cf0h4QyQ5v-65YGjQR0_FD" +
			"W2QvzqY368QQMicAtaSqzs8KJZgnYb9c7d0zgdAZHzu6qMQvRL5hajrn1n9" +
			"1CbOpbISD08qNLyrdkt-bFTWhAI4vMQFh6WeZu0fM4lFd2NcRwr3XPksIN" +
			"HaQ-G_xBniIqbw0Ls1jF44-csFCur-kEgU8awapJzKnqDKgw",
		E: "AQAB",
	}

	tp, err := jwk.Thumbprint()
	if err != nil {
		t.Fatalf("jwk.Thumbprint: %v", err)
	}
	const want = "NzbLsXh8uDCcd-6MNwXF4W_7noWXFZAfHkxZsRGC9Xs"
	if tp != want {
		t.Fatalf("RFC 7638 RSA thumbprint = %q, want %q", tp, want)
	}

	key, err := jwk.ToKey()
	if err != nil {
		t.Fatalf("jwk.ToKey: %v", err)
	}
	keyTP, err := key.Thumbprint()
	if err != nil {
		t.Fatalf("key.Thumbprint: %v", err)
	}
	if keyTP != want {
		t.Fatalf("key.Thumbprint = %q, want %q", keyTP, want)
	}
}

// TestRFC7515_AppendixA1_HS256_Vector verifies the official RFC 7515 Appendix A.1
// HMAC-SHA256 JWS signature computation and verification.
func TestRFC7515_AppendixA1_HS256_Vector(t *testing.T) {
	const kB64 = "AyM1SysPpbyDfgZld3umj1qzKObwVMkoqQ-EstJQLr_T-1qS0gZH75aKtMN3Yj0iPS4hcgUuTwjAzZr1Z9CAow"
	secret, err := base64.RawURLEncoding.DecodeString(kB64)
	if err != nil {
		t.Fatalf("decode k: %v", err)
	}
	key, err := NewHMACKey("rfc7515-a1", HS256, secret)
	if err != nil {
		t.Fatalf("NewHMACKey: %v", err)
	}

	const signingInput = "eyJ0eXAiOiJKV1QiLA0KICJhbGciOiJIUzI1NiJ9.eyJpc3MiOiJqb2UiLA0KICJleHAiOjEzMDA4MTkzODAsDQogImh0dHA6Ly9leGFtcGxlLmNvbS9pc19yb290Ijp0cnVlfQ"
	const expectedSigB64 = "dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk"

	sig, err := signInput(HS256, []byte(signingInput), key)
	if err != nil {
		t.Fatalf("signInput(HS256): %v", err)
	}
	gotSigB64 := base64.RawURLEncoding.EncodeToString(sig)
	if gotSigB64 != expectedSigB64 {
		t.Fatalf("RFC 7515 A.1 HS256 sig = %q, want %q", gotSigB64, expectedSigB64)
	}

	compact := signingInput + "." + expectedSigB64
	vt, err := VerifyWithKey[map[string]any](compact, key, ValidationPolicy{
		AllowedAlgorithms: []Algorithm{HS256},
		Issuer:            "joe",
		Now:               func() time.Time { return time.Unix(1300819300, 0).UTC() },
	})
	if err != nil {
		t.Fatalf("VerifyWithKey on RFC 7515 A.1 compact token failed: %v", err)
	}
	if vt.Registered.Issuer != "joe" {
		t.Fatalf("Issuer = %q, want 'joe'", vt.Registered.Issuer)
	}
}

// TestRFC7515_AppendixA2_RS256_Vector verifies the official RFC 7515 Appendix A.2
// RSASSA-PKCS1-v1_5 SHA-256 JWS signature computation and verification.
func TestRFC7515_AppendixA2_RS256_Vector(t *testing.T) {
	mustDecodeBig := func(s string) *big.Int {
		b, err := base64.RawURLEncoding.DecodeString(s)
		if err != nil {
			t.Fatalf("decode %q: %v", s, err)
		}
		return new(big.Int).SetBytes(b)
	}
	n := mustDecodeBig("ofgWCuLjybRlzo0tZWJjNiuSfb4p4fAkd_wWJcyQoTbji9k0l8W26mPddxHmfHQp-Vaw-4qPCJrcS2mJPMEzP1Pt0Bm4d4QlL-yRT-SFd2lZS-pCgNMsD1W_YpRPEwOWvG6b32690r2jZ47soMZo9wGzjb_7OMg0LOL-bSf63kpaSHSXndS5z5rexMdbBYUsLA9e-KXBdQOS-UTo7WTBEMa2R2CapHg665xsmtdVMTBQY4uDZlxvb3qCo5ZwKh9kG4LT6_I5IhlJH7aGhyxXFvUK-DWNmoudF8NAco9_h9iaGNj8q2ethFkMLs91kzk2PAcDTW9gb54h4FRWyuXpoQ")
	d := mustDecodeBig("Eq5xpGnNCivDflJsRQBXHx1hdR1k6Ulwe2JZD50LpXyWPEAeP88vLNO97IjlA7_GQ5sLKMgvfTeXZx9SE-7YwVol2NXOoAJe46sui395IW_GO-pWJ1O0BkTGoVEn2bKVRUCgu-GjBVaYLU6f3l9kJfFNS3E0QbVdxzubSu3Mkqzjkn439X0M_V51gfpRLI9JYanrC4D4qAdGcopV_0ZHHzQlBjudU2QvXt4ehNYTCBr6XCLQUShb1juUO1ZdiYoFaFQT5Tw8bGUl_x_jTj3ccPDVZFD9pIuhLhBOneufuBiB4cS98l2SR_RQyGWSeWjnczT0QU91p1DhOVRuOopznQ")
	p, q := recoverRSAPrimesFromNED(t, n, big.NewInt(65537), d)

	priv := &rsa.PrivateKey{
		PublicKey: rsa.PublicKey{N: n, E: 65537},
		D:         d,
		Primes:    []*big.Int{p, q},
	}
	priv.Precompute()

	key, err := NewRSAKey("rfc7515-a2", RS256, priv, &priv.PublicKey)
	if err != nil {
		t.Fatalf("NewRSAKey: %v", err)
	}

	const signingInput = "eyJhbGciOiJSUzI1NiJ9.eyJpc3MiOiJqb2UiLA0KICJleHAiOjEzMDA4MTkzODAsDQogImh0dHA6Ly9leGFtcGxlLmNvbS9pc19yb290Ijp0cnVlfQ"
	const expectedSigB64 = "cC4hiUPoj9Eetdgtv3hF80EGrhuB__dzERat0XF9g2VtQgr9PJbu3XOiZj5RZmh7AAuHIm4Bh-0Qc_lF5YKt_O8W2Fp5jujGbds9uJdbF9CUAr7t1dnZcAcQjbKBYNX4BAynRFdiuB--f_nZLgrnbyTyWzO75vRK5h6xBArLIARNPvkSjtQBMHlb1L07Qe7K0GarZRmB_eSN9383LcOLn6_dO--xi12jzDwusC-eOkHWEsqtFZESc6BfI7noOPqvhJ1phCnvWh6IeYI2w9QOYEUipUTI8np6LbgGY9Fs98rqVt5AXLIhWkWywlVmtVrBp0igcN_IoypGlUPQGe77Rw"

	sig, err := signInput(RS256, []byte(signingInput), key)
	if err != nil {
		t.Fatalf("signInput(RS256): %v", err)
	}
	gotSigB64 := base64.RawURLEncoding.EncodeToString(sig)
	if gotSigB64 != expectedSigB64 {
		t.Fatalf("RFC 7515 A.2 RS256 sig = %q, want %q", gotSigB64, expectedSigB64)
	}

	compact := signingInput + "." + expectedSigB64
	if _, err := VerifyWithKey[map[string]any](compact, key, ValidationPolicy{
		AllowedAlgorithms: []Algorithm{RS256},
		Issuer:            "joe",
		Now:               func() time.Time { return time.Unix(1300819300, 0).UTC() },
	}); err != nil {
		t.Fatalf("VerifyWithKey on RFC 7515 A.2 RS256 failed: %v", err)
	}
}

func recoverRSAPrimesFromNED(t *testing.T, n, e, d *big.Int) (*big.Int, *big.Int) {
	t.Helper()
	one := big.NewInt(1)
	two := big.NewInt(2)
	nMinusOne := new(big.Int).Sub(n, one)
	k := new(big.Int).Mul(d, e)
	k.Sub(k, one)
	s := k.TrailingZeroBits()
	r := new(big.Int).Rsh(k, s)

	for gInt := int64(2); gInt < 100; gInt++ {
		g := big.NewInt(gInt)
		x := new(big.Int).Exp(g, r, n)
		if x.Cmp(one) == 0 || x.Cmp(nMinusOne) == 0 {
			continue
		}
		for i := uint(1); i < s; i++ {
			y := new(big.Int).Exp(x, two, n)
			if y.Cmp(one) == 0 && x.Cmp(one) != 0 && x.Cmp(nMinusOne) != 0 {
				p := new(big.Int).GCD(nil, nil, new(big.Int).Sub(x, one), n)
				q := new(big.Int).Div(n, p)
				return p, q
			}
			x = y
			if x.Cmp(nMinusOne) == 0 {
				break
			}
		}
	}
	t.Fatalf("failed to recover RSA primes from (n, e, d)")
	return nil, nil
}

// TestRFC7515_AppendixA3_A4_ECDSA_Vectors verifies the official RFC 7515
// Appendix A.3 (ES256 P-256) and Appendix A.4 (ES512 P-521) JWS signature vectors.
func TestRFC7515_AppendixA3_A4_ECDSA_Vectors(t *testing.T) {
	// Appendix A.3: ES256
	es256JWK := JWK{
		Kty: "EC",
		Crv: "P-256",
		Alg: "ES256",
		KID: "rfc7515-a3",
		X:   "f83OJ3D2xF1Bg8vub9tLe1gHMzV76e8Tus9uPHvRVEU",
		Y:   "x_FEzRu9m36HLN_tue659LNpXW6pCyStikYjKIWI5a0",
	}
	es256Key, err := es256JWK.ToKey()
	if err != nil {
		t.Fatalf("es256JWK.ToKey: %v", err)
	}
	const es256Compact = "eyJhbGciOiJFUzI1NiJ9.eyJpc3MiOiJqb2UiLA0KICJleHAiOjEzMDA4MTkzODAsDQogImh0dHA6Ly9leGFtcGxlLmNvbS9pc19yb290Ijp0cnVlfQ.DtEhU3ljbEg8L38VWAfUAqOyKAM6-Xx-F4GawxaepmXFCgfTjDxw5djxLa8ISlSApmWQxfKTUJqPP3-Kg6NU1Q"
	if _, err := VerifyWithKey[map[string]any](es256Compact, es256Key, ValidationPolicy{
		AllowedAlgorithms: []Algorithm{ES256},
		Issuer:            "joe",
		Now:               func() time.Time { return time.Unix(1300819300, 0).UTC() },
	}); err != nil {
		t.Fatalf("VerifyWithKey RFC 7515 A.3 ES256 failed: %v", err)
	}

	// Appendix A.4: ES512 (P-521, 132-byte raw R || S signature)
	es512JWK := JWK{
		Kty: "EC",
		Crv: "P-521",
		Alg: "ES512",
		KID: "rfc7515-a4",
		X:   "AekpBQ8ST8a8VcfVOTNl353vSrDCLLJXmPk06wTjxrrjcBpXp5EOnYG_NjFZ6OvLFV1jSfS9tsz4qUxcWceqwQGk",
		Y:   "ADSmRA43Z1DSNx_RvcLI87cdL07l6jQyyBXMoxVg_l2Th-x3S1WDhjDly79ajL4Kkd0AZMaZmh9ubmf63e3kyMj2",
	}
	es512Key, err := es512JWK.ToKey()
	if err != nil {
		t.Fatalf("es512JWK.ToKey: %v", err)
	}
	const es512Compact = "eyJhbGciOiJFUzUxMiJ9.UGF5bG9hZA.AdwMgeerwtHoh-l192l60hp9wAHZFVJbLfD_UxMi70cwnZOYaRI1bKPWROc-mZZqwqT2SI-KGDKB34XO0aw_7XdtAG8GaSwFKdCAPZgoXD2YBJZCPEX3xKpRwcdOO8KpEHwJjyqOgzDO7iKvU8vcnwNrmxYbSW9ERBXukOXolLzeO_Jn"
	sigB64 := "AdwMgeerwtHoh-l192l60hp9wAHZFVJbLfD_UxMi70cwnZOYaRI1bKPWROc-mZZqwqT2SI-KGDKB34XO0aw_7XdtAG8GaSwFKdCAPZgoXD2YBJZCPEX3xKpRwcdOO8KpEHwJjyqOgzDO7iKvU8vcnwNrmxYbSW9ERBXukOXolLzeO_Jn"
	sigBytes, err := decodeStrictBase64URL(sigB64, 256)
	if err != nil {
		t.Fatalf("decode ES512 sig: %v", err)
	}
	if len(sigBytes) != 132 {
		t.Fatalf("ES512 signature byte length = %d, want 132", len(sigBytes))
	}
	if err := verifyInput(ES512, []byte("eyJhbGciOiJFUzUxMiJ9.UGF5bG9hZA"), sigBytes, es512Key, false); err != nil {
		t.Fatalf("verifyInput RFC 7515 A.4 ES512 failed: %v", err)
	}
}

// TestAllAlgorithms_RoundTripAndCryptoSigner tests signing, verification, JWK
// export/import, PEM export/import, and crypto.Signer wrapping across all 14
// supported JWS algorithms.
func TestAllAlgorithms_RoundTripAndCryptoSigner(t *testing.T) {
	now := time.Date(2026, 11, 3, 17, 0, 0, 0, time.UTC)

	for _, alg := range AllAlgorithms() {
		alg := alg
		t.Run(string(alg), func(t *testing.T) {
			kid := "kid-" + string(alg)
			key, err := GenerateKey(kid, alg)
			if err != nil {
				t.Fatalf("GenerateKey(%s): %v", alg, err)
			}

			claims := Claims{
				RegisteredClaims: RegisteredClaims{
					Issuer:    "https://issuer.rawgo.local",
					Subject:   "user-42",
					Audience:  ClaimStrings{"api.rawgo.local"},
					IssuedAt:  NewNumericDate(now),
					NotBefore: NewNumericDate(now),
					ExpiresAt: NewNumericDate(now.Add(10 * time.Minute)),
					ID:        "jti-" + string(alg),
					Purpose:   PurposeAccess,
				},
				Roles:  []string{"admin"},
				Scopes: []string{"read:items", "write:items"},
			}

			token, err := Sign(claims, key)
			if err != nil {
				t.Fatalf("Sign(%s): %v", alg, err)
			}

			policy := NewAccessTokenPolicy("https://issuer.rawgo.local", "api.rawgo.local", alg)
			policy.Now = func() time.Time { return now.Add(1 * time.Minute) }

			verified, err := VerifyWithKey[Claims](token, key, policy)
			if err != nil {
				t.Fatalf("VerifyWithKey(%s): %v", alg, err)
			}
			if verified.Claims.Subject != "user-42" || verified.KeyID != kid {
				t.Fatalf("unexpected verified token claims: %+v", verified)
			}

			if alg.IsAsymmetric() {
				// Test JWK export -> ToKey -> Verify.
				jwk, err := key.PublicJWK()
				if err != nil {
					t.Fatalf("PublicJWK(%s): %v", alg, err)
				}
				fromJWK, err := jwk.ToKey()
				if err != nil {
					t.Fatalf("jwk.ToKey(%s): %v", alg, err)
				}
				if _, err := VerifyWithKey[Claims](token, fromJWK, policy); err != nil {
					t.Fatalf("VerifyWithKey from JWK (%s): %v", alg, err)
				}

				// Test PEM public/private round-trip.
				pubPEM, err := MarshalPublicKeyPEM(key)
				if err != nil {
					t.Fatalf("MarshalPublicKeyPEM(%s): %v", alg, err)
				}
				fromPubPEM, err := ParsePublicKeyPEM(kid, alg, pubPEM)
				if err != nil {
					t.Fatalf("ParsePublicKeyPEM(%s): %v", alg, err)
				}
				if _, err := VerifyWithKey[Claims](token, fromPubPEM, policy); err != nil {
					t.Fatalf("VerifyWithKey from PublicPEM (%s): %v", alg, err)
				}

				privPEM, err := MarshalPrivateKeyPKCS8PEM(key)
				if err != nil {
					t.Fatalf("MarshalPrivateKeyPKCS8PEM(%s): %v", alg, err)
				}
				fromPrivPEM, err := ParsePrivateKeyPEM(kid, alg, privPEM)
				if err != nil {
					t.Fatalf("ParsePrivateKeyPEM(%s): %v", alg, err)
				}

				// Test crypto.Signer wrapping (extracting underlying standard crypto.Signer).
				var stdSigner crypto.Signer
				switch {
				case fromPrivPEM.rsaPriv != nil:
					stdSigner = fromPrivPEM.rsaPriv
				case fromPrivPEM.ecdsaPriv != nil:
					stdSigner = fromPrivPEM.ecdsaPriv
				case len(fromPrivPEM.edPriv) > 0:
					stdSigner = fromPrivPEM.edPriv
				}
				signerKey, err := NewSignerKey(kid, alg, stdSigner)
				if err != nil {
					t.Fatalf("NewSignerKey(%s): %v", alg, err)
				}
				signerToken, err := Sign(claims, signerKey)
				if err != nil {
					t.Fatalf("Sign via crypto.Signer (%s): %v", alg, err)
				}
				if _, err := VerifyWithKey[Claims](signerToken, fromPubPEM, policy); err != nil {
					t.Fatalf("Verify token signed by crypto.Signer (%s): %v", alg, err)
				}
			}
		})
	}
}
