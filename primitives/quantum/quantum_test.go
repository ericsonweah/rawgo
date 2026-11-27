package quantum

import (
	"math"
	"math/cmplx"
	"testing"
)

func TestGroverSearchQFTUnitarityAndCHSHBellInequality(t *testing.T) {
	// 1. Grover's search on 5 qubits (32 states) for target state |23>
	groverRes, err := RunGroverSearch(5, 23)
	if err != nil {
		t.Fatalf("RunGroverSearch failed: %v", err)
	}
	if groverRes.MostLikelyState != 23 || groverRes.TargetProbability < 0.99 {
		t.Fatalf("expected Grover search to amplify |23> to >99%% probability, got %.4f (mostLikely=%d)", groverRes.TargetProbability, groverRes.MostLikelyState)
	}

	// 2. Quantum Fourier Transform (QFT) and Inverse QFT round-trip unitarity
	reg, err := NewRegister(4)
	if err != nil {
		t.Fatalf("NewRegister failed: %v", err)
	}
	_ = reg.X(0)
	_ = reg.H(2)
	_ = reg.CNOT(2, 3)
	orig := make([]complex128, len(reg.Amplitudes))
	copy(orig, reg.Amplitudes)

	reg.ApplyQFT()
	reg.ApplyInverseQFT()
	for i := range orig {
		if cmplx.Abs(reg.Amplitudes[i]-orig[i]) > 1e-12 {
			t.Fatalf("QFT/IQFT round-trip mismatch at state %d: got %v, want %v", i, reg.Amplitudes[i], orig[i])
		}
	}

	// 3. Bell state entanglement entropy (1.0 ebit) and CHSH Tsirelson bound (2*sqrt(2) ≈ 2.828427)
	chsh := VerifyCHSHInequality()
	if math.Abs(chsh.BellEntanglementEbits-1.0) > 1e-12 {
		t.Fatalf("expected Bell state entanglement entropy = 1.0 ebit, got %.6f", chsh.BellEntanglementEbits)
	}
	if !chsh.ViolatesLocalRealism || math.Abs(chsh.CorrelatorS-2.0*math.Sqrt2) > 1e-9 {
		t.Fatalf("expected CHSH S = 2*sqrt(2) ≈ 2.828427, got %+v", chsh)
	}
}
