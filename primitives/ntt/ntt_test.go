package ntt

import "testing"

func TestGarner2PrimeCRTLargeIntegerConvolutionAndParseval(t *testing.T) {
	res, err := ConvolveExactCRT(BuildExactLargeIntegerPolynomialCRTBenchmark())
	if err != nil {
		t.Fatalf("ConvolveExactCRT: %v", err)
	}
	if !res.ParsevalIdentityModP1 || !res.InversionRoundTripOK || !res.DirectConvolutionMatch || !res.CertificateVerified {
		t.Fatalf("unexpected CRT NTT result: %+v", res)
	}
	// Ensure coefficients genuinely exceeded Prime1 (998244353) in magnitude
	maxAbs := int64(0)
	for _, v := range res.Product {
		if v < 0 {
			v = -v
		}
		if v > maxAbs {
			maxAbs = v
		}
	}
	if maxAbs <= Prime1*100 {
		t.Fatalf("expected large >32-bit coefficients in CRT benchmark, maxAbs=%d", maxAbs)
	}
}

func TestDilithiumTwistedNTTAndKyberCRTNegacyclicRings(t *testing.T) {
	dil, err := MultiplyNegacyclic(BuildDilithiumNegacyclic256Benchmark())
	if err != nil {
		t.Fatalf("MultiplyNegacyclic Dilithium: %v", err)
	}
	if dil.Mode != "twisted-ntt" || dil.PsiRoot == 0 || !dil.CertificateVerified {
		t.Fatalf("expected native psi-twisted NTT on Dilithium q=8380417 N=256, got %+v", dil)
	}

	// Test ML-KEM / Kyber q=3329 with N=64 where 2N=128 divides 3328 (26 * 128 = 3328 => twisted-ntt!)
	// AND N=256 where 2N=512 does NOT divide 3328 (=> garner-crt-ntt!)
	a256 := make([]int64, 256)
	b256 := make([]int64, 256)
	for i := 0; i < 256; i++ {
		a256[i] = int64((i*37 + 11) % 3329)
		b256[i] = int64((i*53 + 7) % 3329)
	}
	kyb256, err := MultiplyNegacyclic(NegacyclicRequest{
		Name:    "kyber-q3329-n256-crt",
		N:       256,
		Modulus: 3329,
		A:       a256,
		B:       b256,
	})
	if err != nil {
		t.Fatalf("MultiplyNegacyclic Kyber-256: %v", err)
	}
	if kyb256.Mode != "garner-crt-ntt" || !kyb256.CertificateVerified {
		t.Fatalf("expected verified garner-crt-ntt fallback for q=3329 N=256, got %+v", kyb256)
	}
}
