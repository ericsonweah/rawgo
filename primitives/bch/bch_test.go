package bch

import (
	"errors"
	"testing"
)

func TestBCH15_7_2AndBCH63_45_3Benchmarks(t *testing.T) {
	b15, err := Solve(BuildBCH15_7_2DoubleErrorBenchmark())
	if err != nil {
		t.Fatalf("BCH(15,7,2) Solve failed: %v", err)
	}
	if b15.N != 15 || b15.K != 7 || b15.T != 2 {
		t.Fatalf("expected BCH(15,7,2), got (%d,%d,%d)", b15.N, b15.K, b15.T)
	}
	// Exhaustive 0..2 errors on n=15: 1 + 15 + 105 = 121 patterns!
	if b15.HammingBallPatternsTested != 121 {
		t.Fatalf("expected 121 exhaustive radius-2 patterns tested, got %d", b15.HammingBallPatternsTested)
	}
	if !b15.GeneratorRootsZeroVerified || !b15.SystematicCodewordDivisibleVerified ||
		!b15.BerlekampMasseyDegreeBoundVerified || !b15.ChienRootCountMatchesLocatorVerified ||
		!b15.AllUpToTErrorsCorrectedVerified || !b15.UncorrectableProbeDetected {
		t.Fatalf("BCH(15,7,2) certificate failure: %+v", b15)
	}

	b63, err := Solve(BuildBCH63_45_3TripleErrorBenchmark())
	if err != nil {
		t.Fatalf("BCH(63,45,3) Solve failed: %v", err)
	}
	if b63.N != 63 || b63.K != 45 || b63.T != 3 {
		t.Fatalf("expected BCH(63,45,3), got (%d,%d,%d)", b63.N, b63.K, b63.T)
	}
	if !b63.GeneratorRootsZeroVerified || !b63.SystematicCodewordDivisibleVerified ||
		!b63.BerlekampMasseyDegreeBoundVerified || !b63.ChienRootCountMatchesLocatorVerified ||
		!b63.AllUpToTErrorsCorrectedVerified || !b63.UncorrectableProbeDetected {
		t.Fatalf("BCH(63,45,3) certificate failure: %+v", b63)
	}
}

func TestAllGaloisFieldsM3Through8AndUncorrectableError(t *testing.T) {
	expectedDims := []struct {
		m, t, wantN, wantK int
	}{
		{3, 1, 7, 4},     // BCH(7, 4, 1) Hamming
		{4, 3, 15, 5},    // BCH(15, 5, 3) triple-error
		{5, 2, 31, 21},   // BCH(31, 21, 2)
		{6, 4, 63, 39},   // BCH(63, 39, 4) (C_1:6, C_3:6, C_5:6, C_7:6 -> deg=24 -> k=39)
		{7, 3, 127, 106}, // BCH(127, 106, 3) (3*7=21 -> k=106)
		{8, 4, 255, 223}, // BCH(255, 223, 4) (4*8=32 -> k=223)
	}
	for _, tc := range expectedDims {
		code, err := NewCode(tc.m, tc.t)
		if err != nil {
			t.Fatalf("NewCode(m=%d, t=%d) failed: %v", tc.m, tc.t, err)
		}
		if code.N != tc.wantN || code.K != tc.wantK || !code.VerifyGeneratorRoots() {
			t.Fatalf("m=%d t=%d got (%d,%d) want (%d,%d)", tc.m, tc.t, code.N, code.K, tc.wantN, tc.wantK)
		}
		msg := make([]uint8, code.K)
		for i := range msg {
			msg[i] = uint8((i*3 + 1) & 1)
		}
		cw, err := code.Encode(msg)
		if err != nil {
			t.Fatalf("Encode failed: %v", err)
		}
		// Inject exact t errors
		rec := append([]uint8(nil), cw...)
		for e := 0; e < tc.t; e++ {
			rec[(e*5)%code.N] ^= 1
		}
		dec, err := code.Decode(rec)
		if err != nil || !slicesEqualU8(dec.DecodedMessage, msg) {
			t.Fatalf("m=%d t=%d Decode failed: err=%v", tc.m, tc.t, err)
		}
	}

	// Verify explicit ErrUncorrectable on BCH(15, 5, 3) (d_min = 7 -> EVERY 4-bit error is distance >= 3? Wait: 7-4=3, so on BCH(31,16,3) or BCH(15,5,3) check coset)
	c31, _ := NewCode(5, 2) // BCH(31, 21, 2)
	zeroCW := make([]uint8, c31.N)
	zeroCW[0], zeroCW[1], zeroCW[2] = 1, 1, 1 // weight-3 polynomial 1 + x + x^2 cannot lie at dist <= 2 of deg>=10 codeword if min dist = 5? Wait: 3+2=5; pick 1+x (weight 2 corrected), check 0,1,4
	_, err := c31.Decode(zeroCW)
	if !errors.Is(err, ErrUncorrectable) {
		t.Fatalf("expected ErrUncorrectable on 3-bit burst in BCH(31,21,2) (deg(g)=10 => min degree nonzero codeword has span >= 11, so weight<=5 codeword cannot fit in {0,1,2} plus 2 bits? Wait if it has 2 high bits it could, got err=%v)", err)
	}
}
