package pqc

import (
	"bytes"
	"strings"
	"testing"
)

func schoolbookDilithiumMul(a, b MLDSAPoly) MLDSAPoly {
	var acc [MLDSAN]int64
	for i := 0; i < MLDSAN; i++ {
		ai := int64(mldsaModQ(int64(a[i])))
		for j := 0; j < MLDSAN; j++ {
			prod := (ai * int64(mldsaModQ(int64(b[j])))) % int64(MLDSAQ)
			if i+j < MLDSAN {
				acc[i+j] = (acc[i+j] + prod) % int64(MLDSAQ)
			} else {
				acc[i+j-MLDSAN] = (acc[i+j-MLDSAN] - prod) % int64(MLDSAQ)
			}
		}
	}
	var out MLDSAPoly
	for i := 0; i < MLDSAN; i++ {
		out[i] = mldsaModQ(acc[i])
	}
	return out
}

func TestVersionV020(t *testing.T) {
	if Version != "v0.2.0" {
		t.Fatalf("expected Version v0.2.0, got %q", Version)
	}
}

func TestFIPS204MLDSAKeyGenSignVerifyAllLevels(t *testing.T) {
	cases := []struct {
		level  MLDSALevel
		pkLen  int
		sigLen int
	}{
		{MLDSA44, 1312, 2420},
		{MLDSA65, 1952, 3309},
		{MLDSA87, 2592, 4627},
	}

	var seed [32]byte
	for i := range seed {
		seed[i] = byte(0xA5 ^ (i * 7))
	}
	msg := []byte("rawgo-grand-unification-iii-fips204-mldsa-payload")
	ctx := "rawgo/pqc/v0.2.0/tx-domain"

	for _, tc := range cases {
		kp1, err := DeriveMLDSAKeyPairFromSeed(tc.level, seed)
		if err != nil {
			t.Fatalf("%s DeriveMLDSAKeyPairFromSeed: %v", tc.level, err)
		}
		kp2, err := DeriveMLDSAKeyPairFromSeed(tc.level, seed)
		if err != nil {
			t.Fatalf("%s DeriveMLDSAKeyPairFromSeed repeat: %v", tc.level, err)
		}
		if !bytes.Equal(kp1.PublicKeyBytes, kp2.PublicKeyBytes) {
			t.Fatalf("%s deterministic seed produced distinct public keys", tc.level)
		}
		if len(kp1.PublicKeyBytes) != tc.pkLen {
			t.Fatalf("%s public key len=%d, want %d", tc.level, len(kp1.PublicKeyBytes), tc.pkLen)
		}

		// Deterministic signing
		sigDet1, err := SignMLDSA(kp1, msg, ctx, true)
		if err != nil {
			t.Fatalf("%s SignMLDSA deterministic: %v", tc.level, err)
		}
		sigDet2, err := SignMLDSA(kp2, msg, ctx, true)
		if err != nil {
			t.Fatalf("%s SignMLDSA deterministic repeat: %v", tc.level, err)
		}
		if !bytes.Equal(sigDet1, sigDet2) || len(sigDet1) != tc.sigLen {
			t.Fatalf("%s deterministic signature mismatch or unexpected length %d", tc.level, len(sigDet1))
		}
		if err := VerifyMLDSA(tc.level, kp1.PublicKeyBytes, msg, sigDet1, ctx); err != nil {
			t.Fatalf("%s VerifyMLDSA deterministic failed: %v", tc.level, err)
		}

		// Hedged signing with fresh random keypair & max 255-byte context
		kpRand, err := GenerateMLDSAKeyPair(tc.level)
		if err != nil {
			t.Fatalf("%s GenerateMLDSAKeyPair: %v", tc.level, err)
		}
		ctx255 := strings.Repeat("c", 255)
		sigHedged, err := SignMLDSA(kpRand, msg, ctx255, false)
		if err != nil {
			t.Fatalf("%s SignMLDSA hedged: %v", tc.level, err)
		}
		if err := VerifyMLDSA(tc.level, kpRand.PublicKeyBytes, msg, sigHedged, ctx255); err != nil {
			t.Fatalf("%s VerifyMLDSA hedged failed: %v", tc.level, err)
		}

		// Context > 255 bytes rejected
		ctx256 := strings.Repeat("x", 256)
		if _, err := SignMLDSA(kpRand, msg, ctx256, true); err != ErrMLDSAContextTooLong {
			t.Fatalf("%s expected ErrMLDSAContextTooLong on SignMLDSA, got %v", tc.level, err)
		}
		if err := VerifyMLDSA(tc.level, kpRand.PublicKeyBytes, msg, sigHedged, ctx256); err != ErrMLDSAContextTooLong {
			t.Fatalf("%s expected ErrMLDSAContextTooLong on VerifyMLDSA, got %v", tc.level, err)
		}

		// Domain-separation context mismatch, message tamper, signature bit-flip, wrong PK
		if err := VerifyMLDSA(tc.level, kp1.PublicKeyBytes, msg, sigDet1, "wrong-context"); err != ErrInvalidMLDSASignature {
			t.Fatalf("%s expected context mismatch rejection, got %v", tc.level, err)
		}
		if err := VerifyMLDSA(tc.level, kp1.PublicKeyBytes, []byte("tampered"), sigDet1, ctx); err != ErrInvalidMLDSASignature {
			t.Fatalf("%s expected message tamper rejection, got %v", tc.level, err)
		}
		corruptSig := append([]byte(nil), sigDet1...)
		corruptSig[len(corruptSig)/2] ^= 0x01
		if err := VerifyMLDSA(tc.level, kp1.PublicKeyBytes, msg, corruptSig, ctx); err != ErrInvalidMLDSASignature {
			t.Fatalf("%s expected bit-flip rejection, got %v", tc.level, err)
		}
		if err := VerifyMLDSA(tc.level, kpRand.PublicKeyBytes, msg, sigDet1, ctx); err != ErrInvalidMLDSASignature {
			t.Fatalf("%s expected wrong-PK rejection, got %v", tc.level, err)
		}
	}
}

func TestFIPS204DilithiumRingNTTAndRoundingHints(t *testing.T) {
	// 1. MLDSANTT256 / MLDSAInvNTT256 round-trip & schoolbook negacyclic homomorphism over Z_8380417[X]/(X^256+1)
	var a, b MLDSAPoly
	state := uint64(0xCAFEBABE12345678)
	nextU64 := func() uint64 {
		state += 0x9e3779b97f4a7c15
		z := state
		z = (z ^ (z >> 30)) * 0xbf58476d1ce4e5b9
		z = (z ^ (z >> 27)) * 0x94d049bb133111eb
		return z ^ (z >> 31)
	}
	for i := 0; i < MLDSAN; i++ {
		a[i] = int32(nextU64() % uint64(MLDSAQ))
		b[i] = int32(nextU64() % uint64(MLDSAQ))
	}
	// Inject boundary field elements
	a[0], a[1], a[255] = 0, 1, MLDSAQ-1
	b[0], b[1], b[255] = MLDSAQ-1, MLDSAQ-2, 1

	if got := MLDSAInvNTT256(MLDSANTT256(a)); got != a {
		t.Fatalf("MLDSAInvNTT256(MLDSANTT256(a)) failed round-trip")
	}
	nttProd := MLDSAPolyMulNTT(a, b)
	refProd := schoolbookDilithiumMul(a, b)
	if nttProd != refProd {
		t.Fatalf("MLDSAPolyMulNTT mismatch against schoolbook negacyclic product in Z_8380417[X]/(X^256+1)")
	}

	// 2. MLDSAPower2Round(r, d=13): r == r1*2^d + r0 and r0 in (-2^(d-1), 2^(d-1)]
	halfD := int32(1) << (MLDSAD - 1)
	p2Boundaries := []int32{0, 1, halfD - 1, halfD, halfD + 1, (1 << MLDSAD) - 1, 1 << MLDSAD, MLDSAQ - 2, MLDSAQ - 1}
	for iter := 0; iter < 5000; iter++ {
		var r int32
		if iter < len(p2Boundaries) {
			r = p2Boundaries[iter]
		} else {
			r = int32(nextU64() % uint64(MLDSAQ))
		}
		r1, r0 := MLDSAPower2Round(r, MLDSAD)
		if r0 <= -halfD || r0 > halfD {
			t.Fatalf("Power2Round r0=%d out of (-%d, %d] for r=%d", r0, halfD, halfD, r)
		}
		if r1*(1<<MLDSAD)+r0 != r {
			t.Fatalf("Power2Round reconstruction failed for r=%d: r1=%d r0=%d", r, r1, r0)
		}
	}

	// 3. MLDSADecompose, MLDSAMakeHint, MLDSAUseHint across both FIPS 204 gamma2 values
	for _, gamma2 := range []int32{MLDSAGamma2_44, MLDSAGamma2_65_87} {
		boundaries := []int32{
			0, 1, gamma2 - 1, gamma2, gamma2 + 1,
			2*gamma2 - 1, 2 * gamma2, 2*gamma2 + 1,
			MLDSAQ - gamma2 - 1, MLDSAQ - gamma2, MLDSAQ - gamma2 + 1,
			MLDSAQ - 2, MLDSAQ - 1,
		}
		zBoundaries := []int32{-gamma2, -gamma2 + 1, -1, 0, 1, gamma2 - 1, gamma2}

		// Exhaustive boundary cross-product
		for _, r := range boundaries {
			r1, r0 := MLDSADecompose(r, gamma2)
			if r0 < -gamma2 || r0 > gamma2 {
				t.Fatalf("Decompose r0=%d out of [-%d, %d] for r=%d", r0, gamma2, gamma2, r)
			}
			if mldsaModQ(int64(r1)*int64(2*gamma2)+int64(r0)) != r {
				t.Fatalf("Decompose mod-q reconstruction failed for r=%d (gamma2=%d)", r, gamma2)
			}
			for _, z := range zBoundaries {
				rz := mldsaModQ(int64(r) + int64(z))
				h := MLDSAMakeHint(z, r, gamma2)
				// FIPS 204 Lemma 1: UseHint(MakeHint(z, r), r) == HighBits(r + z)
				if got, want := MLDSAUseHint(h, r, gamma2), MLDSAHighBits(rz, gamma2); got != want {
					t.Fatalf("Lemma 1 failed at r=%d z=%d gamma2=%d: got %d want %d", r, z, gamma2, got, want)
				}
				// Symmetric Dual: UseHint(MakeHint(-z, r+z), r+z) == UseHint(MakeHint(z, r), r+z) == HighBits(r)
				if got, want := MLDSAUseHint(h, rz, gamma2), MLDSAHighBits(r, gamma2); got != want {
					t.Fatalf("Dual hint recovery failed at r=%d z=%d gamma2=%d: got %d want %d", r, z, gamma2, got, want)
				}
			}
		}

		// Randomized sweep over Z_q x [-gamma2, gamma2]
		for iter := 0; iter < 5000; iter++ {
			r := int32(nextU64() % uint64(MLDSAQ))
			z := int32(nextU64()%uint64(2*gamma2+1)) - gamma2
			rz := mldsaModQ(int64(r) + int64(z))

			r1, r0 := MLDSADecompose(r, gamma2)
			if mldsaModQ(int64(r1)*int64(2*gamma2)+int64(r0)) != r {
				t.Fatalf("random Decompose failed at r=%d", r)
			}
			h := MLDSAMakeHint(z, r, gamma2)
			if MLDSAUseHint(h, r, gamma2) != MLDSAHighBits(rz, gamma2) {
				t.Fatalf("random Lemma 1 failed at r=%d z=%d gamma2=%d", r, z, gamma2)
			}
			// Also verify with zNeg = -z so UseHint(MakeHint(zNeg, r+z), r+z) == HighBits(r)
			hDual := MLDSAMakeHint(mldsaModQ(int64(-z)), rz, gamma2)
			if MLDSAUseHint(hDual, rz, gamma2) != MLDSAHighBits(r, gamma2) {
				t.Fatalf("random dual hint failed at r=%d z=%d gamma2=%d", r, z, gamma2)
			}
		}
	}
}

func TestFIPS205SLHDSASHA2_128sAnd128fSignVerifyAndTamperRejection(t *testing.T) {
	seed48 := make([]byte, 48)
	for i := range seed48 {
		seed48[i] = byte(0x3C ^ (i * 11))
	}
	msg := []byte("nist-fips-205-stateless-hash-based-signature-test-vector")
	ctx := "rawgo/slh-dsa/v0.2.0"

	for _, tc := range []struct {
		ps         SLHDSAParamSet
		sigLen     int
		forsOffset int
		wotsOffset int
		authOffset int
	}{
		// SLH-DSA-SHA2-128s: R(16) | FORS(14*13*16=2912) | HT(7*(35+9)*16=4928) = 7856
		{SLHDSASHA2_128s, 7856, 20, 16 + 2912 + 32, 16 + 2912 + 35*16 + 8},
		// SLH-DSA-SHA2-128f: R(16) | FORS(33*7*16=3696) | HT(22*(35+3)*16=13376) = 17088
		{SLHDSASHA2_128f, 17088, 20, 16 + 3696 + 32, 16 + 3696 + 35*16 + 8},
	} {
		kp1, err := GenerateSLHDSAKeyPairFromSeed(tc.ps, seed48)
		if err != nil {
			t.Fatalf("%s GenerateSLHDSAKeyPairFromSeed: %v", tc.ps, err)
		}
		kp2, err := GenerateSLHDSAKeyPairFromSeed(tc.ps, seed48)
		if err != nil {
			t.Fatalf("%s GenerateSLHDSAKeyPairFromSeed repeat: %v", tc.ps, err)
		}
		if !bytes.Equal(kp1.PublicKeyBytes, kp2.PublicKeyBytes) || len(kp1.PublicKeyBytes) != 32 || len(kp1.PrivateKeyBytes) != 64 {
			t.Fatalf("%s unexpected key sizes or non-deterministic keygen", tc.ps)
		}

		sig, err := SignSLHDSA(kp1, msg, ctx, true)
		if err != nil {
			t.Fatalf("%s SignSLHDSA deterministic: %v", tc.ps, err)
		}
		if len(sig) != tc.sigLen {
			t.Fatalf("%s sig len=%d, want %d", tc.ps, len(sig), tc.sigLen)
		}
		if err := VerifySLHDSA(tc.ps, kp1.PublicKeyBytes, msg, sig, ctx); err != nil {
			t.Fatalf("%s VerifySLHDSA valid signature failed: %v", tc.ps, err)
		}

		// Tamper 1: FORS secret/auth-path bit flip
		badFORS := append([]byte(nil), sig...)
		badFORS[tc.forsOffset] ^= 0x80
		if err := VerifySLHDSA(tc.ps, kp1.PublicKeyBytes, msg, badFORS, ctx); err != ErrInvalidSLHDSASignature {
			t.Fatalf("%s expected FORS bit-flip rejection, got %v", tc.ps, err)
		}

		// Tamper 2: WOTS+ chain element bit flip
		badWOTS := append([]byte(nil), sig...)
		badWOTS[tc.wotsOffset] ^= 0x04
		if err := VerifySLHDSA(tc.ps, kp1.PublicKeyBytes, msg, badWOTS, ctx); err != ErrInvalidSLHDSASignature {
			t.Fatalf("%s expected WOTS+ bit-flip rejection, got %v", tc.ps, err)
		}

		// Tamper 3: XMSS Merkle authentication path bit flip
		badAuth := append([]byte(nil), sig...)
		badAuth[tc.authOffset] ^= 0x20
		if err := VerifySLHDSA(tc.ps, kp1.PublicKeyBytes, msg, badAuth, ctx); err != ErrInvalidSLHDSASignature {
			t.Fatalf("%s expected XMSS auth-path bit-flip rejection, got %v", tc.ps, err)
		}

		// Tamper 4: Root PK bit flip
		badPK := append([]byte(nil), kp1.PublicKeyBytes...)
		badPK[31] ^= 0x01
		if err := VerifySLHDSA(tc.ps, badPK, msg, sig, ctx); err != ErrInvalidSLHDSASignature {
			t.Fatalf("%s expected root PK bit-flip rejection, got %v", tc.ps, err)
		}

		// Tamper 5: Message modification
		if err := VerifySLHDSA(tc.ps, kp1.PublicKeyBytes, []byte("altered-msg"), sig, ctx); err != ErrInvalidSLHDSASignature {
			t.Fatalf("%s expected message tamper rejection, got %v", tc.ps, err)
		}

		// Tamper 6: Context domain-separation mismatch & >255 byte rejection
		if err := VerifySLHDSA(tc.ps, kp1.PublicKeyBytes, msg, sig, "other-context"); err != ErrInvalidSLHDSASignature {
			t.Fatalf("%s expected context mismatch rejection, got %v", tc.ps, err)
		}
		if _, err := SignSLHDSA(kp1, msg, strings.Repeat("z", 256), true); err != ErrSLHDSAContextTooLong {
			t.Fatalf("%s expected ErrSLHDSAContextTooLong, got %v", tc.ps, err)
		}
	}

	// Hedged SLH-DSA-SHA2-128f with 32-byte seed expansion
	seed32 := make([]byte, 32)
	for i := range seed32 {
		seed32[i] = byte(i + 1)
	}
	kpFast, err := GenerateSLHDSAKeyPairFromSeed(SLHDSASHA2_128f, seed32)
	if err != nil {
		t.Fatalf("GenerateSLHDSAKeyPairFromSeed 32B: %v", err)
	}
	sigHedged, err := SignSLHDSA(kpFast, msg, ctx, false)
	if err != nil {
		t.Fatalf("SignSLHDSA hedged: %v", err)
	}
	if err := VerifySLHDSA(SLHDSASHA2_128f, kpFast.PublicKeyBytes, msg, sigHedged, ctx); err != nil {
		t.Fatalf("VerifySLHDSA hedged failed: %v", err)
	}
}

func BenchmarkMLDSA65SignVerify(b *testing.B) {
	var seed [32]byte
	kp, err := DeriveMLDSAKeyPairFromSeed(MLDSA65, seed)
	if err != nil {
		b.Fatal(err)
	}
	msg := []byte("benchmark-mldsa65-fips204")
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		sig, err := SignMLDSA(kp, msg, "bench", true)
		if err != nil {
			b.Fatal(err)
		}
		if err := VerifyMLDSA(MLDSA65, kp.PublicKeyBytes, msg, sig, "bench"); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkMLDSANTT256RoundTrip(b *testing.B) {
	var p MLDSAPoly
	for i := range p {
		p[i] = int32((i * 1753) % int(MLDSAQ))
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		p = MLDSAInvNTT256(MLDSANTT256(p))
	}
}

func BenchmarkSLHDSASHA2_128sVerify(b *testing.B) {
	seed := make([]byte, 48)
	kp, err := GenerateSLHDSAKeyPairFromSeed(SLHDSASHA2_128s, seed)
	if err != nil {
		b.Fatal(err)
	}
	msg := []byte("benchmark-slhdsa-128s-verify")
	sig, err := SignSLHDSA(kp, msg, "bench", true)
	if err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := VerifySLHDSA(SLHDSASHA2_128s, kp.PublicKeyBytes, msg, sig, "bench"); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkSLHDSASHA2_128fSignVerify(b *testing.B) {
	seed := make([]byte, 48)
	kp, err := GenerateSLHDSAKeyPairFromSeed(SLHDSASHA2_128f, seed)
	if err != nil {
		b.Fatal(err)
	}
	msg := []byte("benchmark-slhdsa-128f-sign-verify")
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		sig, err := SignSLHDSA(kp, msg, "bench", true)
		if err != nil {
			b.Fatal(err)
		}
		if err := VerifySLHDSA(SLHDSASHA2_128f, kp.PublicKeyBytes, msg, sig, "bench"); err != nil {
			b.Fatal(err)
		}
	}
}
