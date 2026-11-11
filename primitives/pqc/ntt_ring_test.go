package pqc

import "testing"

func TestMultiplyNegacyclicNTTCompanion(t *testing.T) {
	seed := []byte("rawgo-pqc-ntt-companion-seed-32b")
	a := SampleUniformPoly(seed, 0, 0)
	b := SampleUniformPoly(seed, 0, 1)
	rep := MultiplyNegacyclicNTT(a, b)
	if !rep.MatchesSchoolbook || !rep.RoundTripVerified || !rep.CertificateVerified {
		t.Fatalf("expected exact O(N log N) NTT match against PolyMul, got %+v", rep)
	}
}
