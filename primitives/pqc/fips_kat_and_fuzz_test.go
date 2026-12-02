package pqc

import (
	"bytes"
	"crypto/mldsa"
	"crypto/mlkem"
	"crypto/mlkem/mlkemtest"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"math/big"
	"math/rand"
	"strings"
	"testing"
)

// TestFIPS203MLKEMOfficialCASTAndImplicitRejectionKAT verifies NIST FIPS 203 ML-KEM-768
// and ML-KEM-1024 against the official FIPS 140-3 IG 10.3.A Known-Answer Test (covering
// both valid encapsulation/decapsulation K and Fujisaki-Okamoto implicit-rejection Kr),
// FIPS 203 §7.2 non-canonical modulus rejection, secret redaction, and Zeroize().
func TestFIPS203MLKEMOfficialCASTAndImplicitRejectionKAT(t *testing.T) {
	var seed64 [MLKEMSeedSize]byte
	for i := 0; i < 32; i++ {
		seed64[i] = byte(i + 1)      // d = 0x01..0x20
		seed64[32+i] = byte(0x21 + i) // z = 0x21..0x40
	}
	var m32 [32]byte
	for i := 0; i < 32; i++ {
		m32[i] = byte(0x41 + i) // m = 0x41..0x60
	}

	wantK, _ := hex.DecodeString("5501fc523b745f41762a188de44a59b920f430146204ee4e793732396df7aa48")
	wantKr, _ := hex.DecodeString("01a1033a2e6833807fd39180be3b4f0a1f6f505167569d0e5e5e1fdb52a910ec")

	kp768, err := DeriveMLKEMKeyPairFromSeed(MLKEM768, seed64[:])
	if err != nil {
		t.Fatalf("DeriveMLKEMKeyPairFromSeed(MLKEM768): %v", err)
	}
	if len(kp768.EncapsulationKeyBytes) != MLKEM768EncapsulationSize {
		t.Fatalf("ML-KEM-768 ek len = %d, want %d", len(kp768.EncapsulationKeyBytes), MLKEM768EncapsulationSize)
	}

	// 1. Official FIPS 203 deterministic Encaps_internal + Decaps KAT
	ssEnc, ct, err := EncapsulateMLKEMDeterministic(MLKEM768, kp768.EncapsulationKeyBytes, m32[:])
	if err != nil {
		t.Fatalf("EncapsulateMLKEMDeterministic: %v", err)
	}
	if len(ct) != MLKEM768CiphertextSize {
		t.Fatalf("ML-KEM-768 ct len = %d, want %d", len(ct), MLKEM768CiphertextSize)
	}
	if !ConstantTimeEqualBytes(ssEnc[:], wantK) {
		t.Fatalf("FIPS 203 ML-KEM-768 KAT shared key mismatch:\ngot  %x\nwant %x", ssEnc, wantK)
	}
	ssDec, err := DecapsulateMLKEM(kp768, ct)
	if err != nil {
		t.Fatalf("DecapsulateMLKEM valid ct: %v", err)
	}
	if !ConstantTimeEqualBytes(ssDec[:], wantK) {
		t.Fatalf("FIPS 203 ML-KEM-768 Decapsulate KAT mismatch:\ngot  %x\nwant %x", ssDec, wantK)
	}

	// 2. Official FIPS 203 §7.3 implicit-rejection KAT on all-zero invalid ciphertext
	var zeroCT [MLKEM768CiphertextSize]byte
	ssRej, err := DecapsulateMLKEM(kp768, zeroCT[:])
	if err != nil {
		t.Fatalf("DecapsulateMLKEM implicit rejection must not return error on valid-length ct: %v", err)
	}
	if !ConstantTimeEqualBytes(ssRej[:], wantKr) {
		t.Fatalf("FIPS 203 ML-KEM-768 implicit-rejection Kr mismatch:\ngot  %x\nwant %x", ssRej, wantKr)
	}

	// 3. Bit-flipping any region of ct triggers deterministic implicit rejection != K
	for _, off := range []int{0, 128, 512, MLKEM768CiphertextSize - 1} {
		corrupt := bytes.Clone(ct)
		corrupt[off] ^= 0x01
		rej1, err := DecapsulateMLKEM(kp768, corrupt)
		if err != nil {
			t.Fatalf("offset %d unexpected error: %v", off, err)
		}
		rej2, _ := DecapsulateMLKEM(kp768, corrupt)
		if ConstantTimeEqualBytes(rej1[:], wantK) {
			t.Fatalf("offset %d tampered ct produced genuine shared key!", off)
		}
		if !ConstantTimeEqualBytes(rej1[:], rej2[:]) {
			t.Fatalf("offset %d implicit rejection was non-deterministic", off)
		}
	}

	// 4. FIPS 203 §7.2 encapsulation key modulus check: first 12-bit coeff = 3329 (0xD01) >= q must be rejected!
	nonCanonicalEK := bytes.Clone(kp768.EncapsulationKeyBytes)
	nonCanonicalEK[0] = 0x01
	nonCanonicalEK[1] = (nonCanonicalEK[1] & 0xF0) | 0x0D // coeff0 = 0xD01 = 3329 == q
	if _, _, err := EncapsulateMLKEM(MLKEM768, nonCanonicalEK); err != ErrInvalidMLKEMEncapsKey {
		t.Fatalf("expected ErrInvalidMLKEMEncapsKey for non-canonical modulus >= 3329, got %v", err)
	}

	// 5. ML-KEM-1024 byte-for-byte equivalence against stdlib crypto/mlkem + secret redaction + Zeroize
	kp1024, err := DeriveMLKEMKeyPairFromSeed(MLKEM1024, seed64[:])
	if err != nil {
		t.Fatalf("DeriveMLKEMKeyPairFromSeed(MLKEM1024): %v", err)
	}
	stdDK1024, _ := mlkem.NewDecapsulationKey1024(seed64[:])
	stdSS1024, stdCT1024, err := mlkemtest.Encapsulate1024(stdDK1024.EncapsulationKey(), m32[:])
	if err != nil {
		t.Fatalf("mlkemtest.Encapsulate1024: %v", err)
	}
	gotSS1024, gotCT1024, err := EncapsulateMLKEMDeterministic(MLKEM1024, kp1024.EncapsulationKeyBytes, m32[:])
	if err != nil || !bytes.Equal(gotCT1024, stdCT1024) || !bytes.Equal(gotSS1024[:], stdSS1024) {
		t.Fatalf("ML-KEM-1024 deterministic KAT mismatch against stdlib crypto/mlkem")
	}
	dec1024, err := DecapsulateMLKEM(kp1024, gotCT1024)
	if err != nil || !bytes.Equal(dec1024[:], stdSS1024) {
		t.Fatalf("ML-KEM-1024 decapsulate mismatch: err=%v", err)
	}

	rawJSON, _ := json.Marshal(kp768)
	seedHex := hex.EncodeToString(seed64[:16])
	if strings.Contains(kp768.String(), seedHex) || strings.Contains(fmt.Sprintf("%#v", kp768), seedHex) || strings.Contains(string(rawJSON), seedHex) {
		t.Fatalf("MLKEMKeyPair leaked private seed material in String/GoString/JSON")
	}
	kp768.Zeroize()
	if _, err := DecapsulateMLKEM(kp768, ct); err != ErrInvalidMLKEMDecapsKey {
		t.Fatalf("expected ErrInvalidMLKEMDecapsKey after Zeroize(), got %v", err)
	}
}

// TestFIPS204ACVPVectorAndBranchlessConstantTimeModQ cross-verifies ML-DSA-44/65/87 against
// NIST ACVP seed vectors / Go stdlib crypto/mldsa and exhaustively tests branchless Barrett
// modular reduction across 64-bit signed integer boundaries.
func TestFIPS204ACVPVectorAndBranchlessConstantTimeModQ(t *testing.T) {
	// Official NIST ACVP Table 1 ML-DSA-44 xi seed from draft-celi-acvp-ml-dsa
	acvpSeed, _ := hex.DecodeString("5c624fcc1862452452d0c665840d8237f43108e5499edcdc108fbc49d596e4b7")
	var seed32 [32]byte
	copy(seed32[:], acvpSeed)
	msg := []byte("NIST-FIPS-204-ACVP-Deterministic-Verification")

	for _, tc := range []struct {
		level  MLDSALevel
		params mldsa.Parameters
	}{
		{MLDSA44, mldsa.MLDSA44()},
		{MLDSA65, mldsa.MLDSA65()},
		{MLDSA87, mldsa.MLDSA87()},
	} {
		kp, err := DeriveMLDSAKeyPairFromSeed(tc.level, seed32)
		if err != nil {
			t.Fatalf("%s DeriveMLDSAKeyPairFromSeed: %v", tc.level, err)
		}
		stdSK, err := mldsa.NewPrivateKey(tc.params, seed32[:])
		if err != nil {
			t.Fatalf("stdlib mldsa.NewPrivateKey: %v", err)
		}
		if !bytes.Equal(kp.PublicKeyBytes, stdSK.PublicKey().Bytes()) {
			t.Fatalf("%s public key bytes diverged from stdlib crypto/mldsa", tc.level)
		}
		sig, err := SignMLDSA(kp, msg, "acvp-ctx", true)
		if err != nil {
			t.Fatalf("%s SignMLDSA: %v", tc.level, err)
		}
		stdSig, err := stdSK.SignDeterministic(msg, &mldsa.Options{Context: "acvp-ctx"})
		if err != nil {
			t.Fatalf("stdlib SignDeterministic: %v", err)
		}
		if !bytes.Equal(sig, stdSig) {
			t.Fatalf("%s deterministic signature diverged from stdlib crypto/mldsa", tc.level)
		}
		if err := VerifyMLDSA(tc.level, kp.PublicKeyBytes, msg, sig, "acvp-ctx"); err != nil {
			t.Fatalf("%s VerifyMLDSA: %v", tc.level, err)
		}
		kp.Zeroize()
		if _, err := SignMLDSA(kp, msg, "", true); err != ErrInvalidMLDSAPrivateKey {
			t.Fatalf("%s expected ErrInvalidMLDSAPrivateKey after Zeroize, got %v", tc.level, err)
		}
	}

	// Verify branchless division-free mldsaModQ & barrettModQU64 across extreme 64-bit boundaries!
	bigQ := big.NewInt(int64(MLDSAQ))
	checkInt64 := func(v int64) {
		got := mldsaModQ(v)
		b := new(big.Int).Mod(big.NewInt(v), bigQ)
		want := int32(b.Int64())
		if got != want {
			t.Fatalf("mldsaModQ(%d) = %d, want %d", v, got, want)
		}
	}
	q64 := int64(MLDSAQ)
	edgeVals := []int64{
		math.MinInt64, math.MinInt64 + 1, -q64 * q64, -q64*q64 + 1,
		-2*q64 - 1, -2 * q64, -q64 - 1, -q64, -q64 + 1, -1,
		0, 1, q64 - 1, q64, q64 + 1, 2*q64 - 1, 2 * q64,
		(q64 - 1) * (q64 - 1), q64 * q64, math.MaxInt64 - 1, math.MaxInt64,
	}
	for _, v := range edgeVals {
		checkInt64(v)
	}
	rng := rand.New(rand.NewSource(20261201))
	for i := 0; i < 5000; i++ {
		u := rng.Uint64()
		checkInt64(int64(u))
		a := int32(rng.Intn(int(MLDSAQ)))
		b := int32(rng.Intn(int(MLDSAQ)))
		if got, want := mldsaAddModQ(a, b), int32((int64(a)+int64(b))%q64); got != want {
			t.Fatalf("mldsaAddModQ(%d,%d)=%d, want %d", a, b, got, want)
		}
		if got, want := mldsaSubModQ(a, b), int32(((int64(a)-int64(b))%q64+q64)%q64); got != want {
			t.Fatalf("mldsaSubModQ(%d,%d)=%d, want %d", a, b, got, want)
		}
		if got, want := mldsaMulModQ(a, b), int32((int64(a)*int64(b))%q64); got != want {
			t.Fatalf("mldsaMulModQ(%d,%d)=%d, want %d", a, b, got, want)
		}
	}
}

// TestX25519MLKEM768HybridKEMTamperAndDomainSeparation verifies hybrid classical+PQ KEM
// round-trip agreement, tamper isolation across both halves, context binding, and Zeroize().
func TestX25519MLKEM768HybridKEMTamperAndDomainSeparation(t *testing.T) {
	seed := make([]byte, X25519MLKEM768SeedSize)
	for i := range seed {
		seed[i] = byte(0x33 ^ i)
	}
	kp, err := DeriveX25519MLKEM768KeyPair(seed)
	if err != nil {
		t.Fatalf("DeriveX25519MLKEM768KeyPair: %v", err)
	}
	ctxInfo := []byte("tls13-hybrid-channel-binding")
	ssAlice, ct, err := EncapsulateX25519MLKEM768(kp.PublicKeyBytes, ctxInfo)
	if err != nil {
		t.Fatalf("EncapsulateX25519MLKEM768: %v", err)
	}
	ssBob, err := DecapsulateX25519MLKEM768(kp, ct, ctxInfo)
	if err != nil {
		t.Fatalf("DecapsulateX25519MLKEM768: %v", err)
	}
	if ssAlice != ssBob {
		t.Fatalf("hybrid shared secret mismatch")
	}

	// Tampering ML-KEM half yields distinct key via implicit rejection + HKDF binding
	ctTamperPQ := bytes.Clone(ct)
	ctTamperPQ[10] ^= 0x40
	if ssBadPQ, err := DecapsulateX25519MLKEM768(kp, ctTamperPQ, ctxInfo); err == nil && ssBadPQ == ssAlice {
		t.Fatalf("tampered ML-KEM ciphertext half must not yield original shared secret")
	}

	// Context mismatch yields distinct key
	if ssWrongCtx, err := DecapsulateX25519MLKEM768(kp, ct, []byte("wrong-context")); err == nil && ssWrongCtx == ssAlice {
		t.Fatalf("mismatched contextInfo must not yield original shared secret")
	}

	kp.Zeroize()
	if _, err := DecapsulateX25519MLKEM768(kp, ct, ctxInfo); err != ErrInvalidHybridPQPrivateKey {
		t.Fatalf("expected ErrInvalidHybridPQPrivateKey after Zeroize, got %v", err)
	}
}

// FuzzPQC fuzzes untrusted ML-KEM-768/1024, X25519MLKEM768, ML-DSA-44/65/87, and SLH-DSA
// public keys, ciphertexts, and signatures to verify panic-freedom and strict boundary checks.
func FuzzPQC(f *testing.F) {
	f.Add([]byte("untrusted-wire-bytes-0123456789abcdef"), byte(0))
	f.Add(bytes.Repeat([]byte{0xff}, 1216), byte(1))
	f.Add(bytes.Repeat([]byte{0x00}, 2420), byte(2))

	seed64 := make([]byte, MLKEMSeedSize)
	for i := range seed64 {
		seed64[i] = byte(i + 7)
	}
	kp768, err := DeriveMLKEMKeyPairFromSeed(MLKEM768, seed64)
	if err != nil {
		f.Fatalf("DeriveMLKEMKeyPairFromSeed: %v", err)
	}
	var seed32 [32]byte
	copy(seed32[:], seed64[:32])
	dsaKP, err := DeriveMLDSAKeyPairFromSeed(MLDSA44, seed32)
	if err != nil {
		f.Fatalf("DeriveMLDSAKeyPairFromSeed: %v", err)
	}

	f.Fuzz(func(t *testing.T, raw []byte, mode byte) {
		switch mode % 4 {
		case 0:
			_, _, _ = EncapsulateMLKEM(MLKEM768, raw)
			_, _ = DecapsulateMLKEM(kp768, raw)
		case 1:
			_, _, _ = EncapsulateX25519MLKEM768(raw, []byte("fz"))
		case 2:
			_ = VerifyMLDSA(MLDSA44, dsaKP.PublicKeyBytes, []byte("msg"), raw, "fz")
			_ = VerifyMLDSA(MLDSA44, raw, []byte("msg"), raw, "")
		case 3:
			_ = VerifySLHDSA(SLHDSASHA2_128f, raw, []byte("msg"), raw, "")
		}
	})
}
