package jwt

import (
	"bytes"
	"encoding/hex"
	"errors"
	"math"
	"testing"
	"time"
)

func TestRFC8949DeterministicCBORVectorsAndValidation(t *testing.T) {
	// 1. RFC 8949 Appendix A shortest-length integer, float, tag, array, string vectors.
	vectors := []struct {
		name string
		val  any
		hex  string
	}{
		{"uint_0", uint64(0), "00"},
		{"uint_23", uint64(23), "17"},
		{"uint_24", uint64(24), "1818"},
		{"uint_255", uint64(255), "18ff"},
		{"uint_256", uint64(256), "190100"},
		{"uint_1000000", uint64(1000000), "1a000f4240"},
		{"uint_max", uint64(math.MaxUint64), "1bffffffffffffffff"},
		{"neg_1", int64(-1), "20"},
		{"neg_10", int64(-10), "29"},
		{"neg_100", int64(-100), "3863"},
		{"neg_1000", int64(-1000), "3903e7"},
		{"bstr", []byte{0x01, 0x02, 0x03, 0x04}, "4401020304"},
		{"tstr", "IETF", "6449455446"},
		{"bool_false", false, "f4"},
		{"bool_true", true, "f5"},
		{"null", nil, "f6"},
		{"undefined", CBORUndefined, "f7"},
		{"float_0", 0.0, "f90000"},
		{"float_neg0", math.Copysign(0.0, -1.0), "f98000"},
		{"float_1_5", 1.5, "f93e00"},
		{"float_subnormal16", math.Ldexp(1.0, -24), "f90001"},
		{"float_100000", 100000.0, "fa47c35000"},
		{"float_1_1", 1.1, "fb3ff199999999999a"},
		{"float_inf", math.Inf(1), "f97c00"},
		{"float_neginf", math.Inf(-1), "f9fc00"},
		{"float_nan", math.NaN(), "f97e00"},
		{"tag_epoch", CBORTag{Number: 1, Content: int64(1363896240)}, "c11a514b67b0"},
	}

	for _, tc := range vectors {
		got, err := MarshalDeterministicCBOR(tc.val)
		if err != nil {
			t.Fatalf("%s: MarshalDeterministicCBOR failed: %v", tc.name, err)
		}
		if gotHex := hex.EncodeToString(got); gotHex != tc.hex {
			t.Fatalf("%s: got %s, want %s", tc.name, gotHex, tc.hex)
		}
		if err := ValidateDeterministicCBOR(got); err != nil {
			t.Fatalf("%s: ValidateDeterministicCBOR rejected canonical output: %v", tc.name, err)
		}
	}

	// 2. RFC 8949 Section 4.2.1 Canonical Map Key Sorting Vector:
	// Unsorted mixed-type map keys MUST be emitted in exact bytewise lexicographic order of encoded keys:
	// 10 (0x0a) < 100 (0x1864) < -1 (0x20) < "z" (0x617a) < "aa" (0x626161) < [100] (0x811864) < [-1] (0x8120) < false (0xf4)
	unsorted := CBORMap{
		{Key: false, Value: 8},
		{Key: []int{-1}, Value: 7},
		{Key: "aa", Value: 5},
		{Key: int64(-1), Value: 3},
		{Key: []int{100}, Value: 6},
		{Key: "z", Value: 4},
		{Key: 100, Value: 2},
		{Key: 10, Value: 1},
	}
	encodedMap, err := MarshalDeterministicCBOR(unsorted)
	if err != nil {
		t.Fatalf("MarshalDeterministicCBOR mixed map failed: %v", err)
	}
	if err := ValidateDeterministicCBOR(encodedMap); err != nil {
		t.Fatalf("ValidateDeterministicCBOR mixed map failed: %v", err)
	}
	var decodedMap CBORMap
	if err := UnmarshalCBOR(encodedMap, &decodedMap); err != nil {
		t.Fatalf("UnmarshalCBOR mixed map failed: %v", err)
	}
	for idx, expectedVal := range []int64{1, 2, 3, 4, 5, 6, 7, 8} {
		if decodedMap[idx].Value != expectedVal {
			t.Fatalf("canonical key order mismatch at index %d: got value=%v, want %d", idx, decodedMap[idx].Value, expectedVal)
		}
	}

	// 3. Rejection of indefinite-length, non-shortest integer, non-canonical float, duplicate & unsorted map keys.
	badInputs := []struct {
		name    string
		rawHex  string
		wantErr error
	}{
		{"indefinite_array", "9f0102ff", ErrIndefiniteLengthCBOR},
		{"indefinite_map", "bf616101ff", ErrIndefiniteLengthCBOR},
		{"indefinite_bstr", "5f420102ff", ErrIndefiniteLengthCBOR},
		{"non_shortest_uint", "1817", ErrNonDeterministicCBOR},          // 23 encoded in 2 bytes
		{"non_shortest_float64_zero", "fb0000000000000000", ErrNonDeterministicCBOR}, // 0.0 as float64 instead of float16
		{"unsorted_map_keys", "a2616201616102", ErrNonDeterministicCBOR}, // {"b":1, "a":2}
		{"duplicate_map_keys", "a2616101616102", ErrDuplicateCBORMapKey}, // {"a":1, "a":2}
	}
	for _, bi := range badInputs {
		raw, _ := hex.DecodeString(bi.rawHex)
		err := ValidateDeterministicCBOR(raw)
		if !errors.Is(err, bi.wantErr) {
			t.Fatalf("%s: expected error %v, got %v", bi.name, bi.wantErr, err)
		}
	}
}

func TestCOSESign1Encrypt0AndRFC9679Thumbprint(t *testing.T) {
	payload := []byte("rawgo-cose-telemetry-payload")
	aad := []byte("context:cluster-alpha:epoch-9")

	for _, alg := range []COSEAlgorithm{COSEAlgEdDSA, COSEAlgES256, COSEAlgHMAC256} {
		key, err := GenerateCOSEKey([]byte("kid-cose-1"), alg)
		if err != nil {
			t.Fatalf("GenerateCOSEKey(%d) failed: %v", alg, err)
		}

		// Round-trip COSEKey CBOR serialization and RFC 9679 thumbprint invariance.
		rawKey, err := key.MarshalCBOR()
		if err != nil {
			t.Fatalf("COSEKey.MarshalCBOR(%d) failed: %v", alg, err)
		}
		if err := ValidateDeterministicCBOR(rawKey); err != nil {
			t.Fatalf("COSEKey deterministic CBOR invalid: %v", err)
		}
		parsedKey, err := UnmarshalCOSEKey(rawKey)
		if err != nil {
			t.Fatalf("UnmarshalCOSEKey(%d) failed: %v", alg, err)
		}
		tpPriv, err := COSEKeyThumbprint(key)
		if err != nil || len(tpPriv) != 32 {
			t.Fatalf("COSEKeyThumbprint(%d) failed: %v", alg, err)
		}

		verifyKey := parsedKey
		if alg != COSEAlgHMAC256 {
			pubKey, err := parsedKey.Public()
			if err != nil {
				t.Fatalf("COSEKey.Public(%d) failed: %v", alg, err)
			}
			// Strip optional metadata to verify RFC 9679 thumbprint invariance.
			stripped := *pubKey
			stripped.KID = nil
			stripped.KeyOps = nil
			tpPub, err := COSEKeyThumbprint(&stripped)
			if err != nil || !bytes.Equal(tpPriv, tpPub) {
				t.Fatalf("RFC 9679 thumbprint mismatch between private and stripped public COSEKey for alg %d", alg)
			}
			verifyKey = pubKey
		}

		signed, err := SignCOSESign1(payload, key, aad)
		if err != nil {
			t.Fatalf("SignCOSESign1(%d) failed: %v", alg, err)
		}
		if err := ValidateDeterministicCBOR(signed); err != nil {
			t.Fatalf("COSE_Sign1 output is not deterministic CBOR: %v", err)
		}

		verified, err := VerifyCOSESign1(signed, verifyKey, aad)
		if err != nil {
			t.Fatalf("VerifyCOSESign1(%d) failed: %v", alg, err)
		}
		if !bytes.Equal(verified.Payload, payload) {
			t.Fatalf("verified payload mismatch: got %q", verified.Payload)
		}
		if alg == COSEAlgES256 && len(verified.Signature) != 64 {
			t.Fatalf("expected 64-byte IEEE P1363 r||s signature for ES256, got %d bytes", len(verified.Signature))
		}

		// Tampered external AAD must fail signature verification.
		if _, err := VerifyCOSESign1(signed, verifyKey, []byte("wrong-aad")); !errors.Is(err, ErrInvalidSignature) {
			t.Fatalf("expected ErrInvalidSignature on AAD tamper for alg %d, got %v", alg, err)
		}
	}

	// Test COSE_Encrypt0 with A256GCM (alg = 3)
	encKey, err := GenerateCOSEKey([]byte("enc-kid-256"), COSEAlgA256GCM)
	if err != nil {
		t.Fatalf("GenerateCOSEKey(A256GCM) failed: %v", err)
	}
	encrypted, err := EncryptCOSEEncrypt0(payload, encKey, aad)
	if err != nil {
		t.Fatalf("EncryptCOSEEncrypt0 failed: %v", err)
	}
	if err := ValidateDeterministicCBOR(encrypted); err != nil {
		t.Fatalf("COSE_Encrypt0 output is not deterministic CBOR: %v", err)
	}
	decrypted, err := DecryptCOSEEncrypt0(encrypted, encKey, aad)
	if err != nil || !bytes.Equal(decrypted, payload) {
		t.Fatalf("DecryptCOSEEncrypt0 failed: plain=%q err=%v", decrypted, err)
	}
	if _, err := DecryptCOSEEncrypt0(encrypted, encKey, []byte("tampered-aad")); !errors.Is(err, ErrCOSEDecryptionFailed) {
		t.Fatalf("expected ErrCOSEDecryptionFailed on tampered AAD, got %v", err)
	}
}

func TestRFC8392CWTIssuancePoPAndTemporalValidation(t *testing.T) {
	issuerKey, err := GenerateCOSEKey([]byte("issuer-ed25519"), COSEAlgEdDSA)
	if err != nil {
		t.Fatalf("GenerateCOSEKey issuer failed: %v", err)
	}
	issuerPub, _ := issuerKey.Public()

	popKey, err := GenerateCOSEKey([]byte("device-p256"), COSEAlgES256)
	if err != nil {
		t.Fatalf("GenerateCOSEKey PoP failed: %v", err)
	}
	popThumbprint, err := COSEKeyThumbprint(popKey)
	if err != nil {
		t.Fatalf("COSEKeyThumbprint PoP failed: %v", err)
	}

	baseNow := time.Date(2026, 11, 16, 10, 0, 0, 0, time.UTC)
	exp := baseNow.Add(10 * time.Minute)
	nbf := baseNow.Add(-1 * time.Minute)
	cti := []byte{0xde, 0xad, 0xbe, 0xef, 0x01, 0x02}

	claims := CWTClaims{
		Issuer:    "coaps://auth.iot.example",
		Subject:   "sensor-node-77",
		Audience:  []string{"coaps://gateway.iot.example", "coaps://audit.iot.example"},
		ExpiresAt: &exp,
		NotBefore: &nbf,
		IssuedAt:  &baseNow,
		CTI:       cti,
		Confirmation: &CWTConfirmation{
			COSEKey: popKey,
		},
		CustomInt: map[int64]any{
			260: "firmware-v4.2",
		},
		CustomString: map[string]any{
			"zone": "us-west-2a",
		},
	}

	cwtBytes, err := IssueCWT(claims, issuerKey)
	if err != nil {
		t.Fatalf("IssueCWT failed: %v", err)
	}
	if err := ValidateDeterministicCBOR(cwtBytes); err != nil {
		t.Fatalf("CWT output is not deterministic CBOR: %v", err)
	}

	policy := CWTValidationPolicy{
		AllowedAlgorithms:     []COSEAlgorithm{COSEAlgEdDSA},
		Issuer:                "coaps://auth.iot.example",
		Audience:              "coaps://gateway.iot.example",
		Subject:               "sensor-node-77",
		ExpectedCTI:           cti,
		RequireExpiresAt:      true,
		RequireNotBefore:      true,
		RequireIssuedAt:       true,
		ExpectedPoPThumbprint: popThumbprint,
		ClockSkew:             30 * time.Second,
		Now:                   func() time.Time { return baseNow },
	}

	verified, err := VerifyAndValidateCWT(cwtBytes, issuerPub, policy)
	if err != nil {
		t.Fatalf("VerifyAndValidateCWT failed: %v", err)
	}
	if verified.Claims.CustomInt[260] != "firmware-v4.2" || verified.Claims.CustomString["zone"] != "us-west-2a" {
		t.Fatalf("custom CWT claims lost: %+v", verified.Claims)
	}

	// Clock-skew awareness: 20s after exp passes under 30s skew, 45s after exp fails with ErrTokenExpired.
	policy.Now = func() time.Time { return exp.Add(20 * time.Second) }
	if _, err := VerifyAndValidateCWT(cwtBytes, issuerPub, policy); err != nil {
		t.Fatalf("expected CWT within clock skew to pass, got %v", err)
	}
	policy.Now = func() time.Time { return exp.Add(45 * time.Second) }
	if _, err := VerifyAndValidateCWT(cwtBytes, issuerPub, policy); !errors.Is(err, ErrTokenExpired) {
		t.Fatalf("expected ErrTokenExpired beyond clock skew, got %v", err)
	}

	// NBF before activation window beyond skew fails with ErrTokenNotValidYet.
	policy.Now = func() time.Time { return nbf.Add(-45 * time.Second) }
	if _, err := VerifyAndValidateCWT(cwtBytes, issuerPub, policy); !errors.Is(err, ErrTokenNotValidYet) {
		t.Fatalf("expected ErrTokenNotValidYet before nbf, got %v", err)
	}

	// Wrong PoP thumbprint fails with ErrInvalidThumbprint.
	policy.Now = func() time.Time { return baseNow }
	wrongTP := make([]byte, 32)
	policy.ExpectedPoPThumbprint = wrongTP
	if _, err := VerifyAndValidateCWT(cwtBytes, issuerPub, policy); !errors.Is(err, ErrInvalidThumbprint) {
		t.Fatalf("expected ErrInvalidThumbprint on wrong PoP key, got %v", err)
	}
}

func BenchmarkCBORCOSEAndCWT(b *testing.B) {
	edKey, _ := GenerateCOSEKey([]byte("bench-kid"), COSEAlgEdDSA)
	edPub, _ := edKey.Public()
	now := time.Now().UTC()
	exp := now.Add(time.Hour)
	claims := CWTClaims{
		Issuer:    "https://issuer.rawgo.dev",
		Subject:   "device-001",
		Audience:  []string{"https://api.rawgo.dev"},
		ExpiresAt: &exp,
		IssuedAt:  &now,
		CTI:       []byte("cti-bench-0001"),
	}
	cwtToken, _ := IssueCWT(claims, edKey)
	policy := CWTValidationPolicy{
		AllowedAlgorithms: []COSEAlgorithm{COSEAlgEdDSA},
		Issuer:            "https://issuer.rawgo.dev",
		Audience:          "https://api.rawgo.dev",
		RequireExpiresAt:  true,
		Now:               func() time.Time { return now },
	}

	b.Run("IssueCWT_EdDSA", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			if _, err := IssueCWT(claims, edKey); err != nil {
				b.Fatal(err)
			}
		}
	})

	b.Run("VerifyAndValidateCWT_EdDSA", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			if _, err := VerifyAndValidateCWT(cwtToken, edPub, policy); err != nil {
				b.Fatal(err)
			}
		}
	})
}
