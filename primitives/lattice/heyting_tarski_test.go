package lattice

import (
	"errors"
	"testing"
)

func TestCompleteHeytingAlgebraIntuitionisticNonLEMAndGlivenko(t *testing.T) {
	// 3-world Kripke fork w0 -> w1, w0 -> w2:
	// Upward-closed opens: {}, {w1}, {w2}, {w1,w2}, {w0,w1,w2}.
	cha, err := NewKripkeOpenSetHeytingAlgebra(3, [][2]int{{0, 1}, {0, 2}})
	if err != nil {
		t.Fatalf("NewKripkeOpenSetHeytingAlgebra failed: %v", err)
	}
	if cha.Lattice.Size != 5 || !cha.Lattice.Distributive || cha.Lattice.BooleanAlg {
		t.Fatalf("expected 5-element distributive NON-Boolean open-set lattice, got size=%d dist=%v bool=%v",
			cha.Lattice.Size, cha.Lattice.Distributive, cha.Lattice.BooleanAlg)
	}
	if !cha.AdjunctionVerified {
		t.Fatalf("expected Heyting residuation adjunction (c ^ a <= b <=> c <= a => b) to hold everywhere")
	}
	if cha.ExcludedMiddleHoldsEverywhere || len(cha.NonLEMWitnesses) == 0 || len(cha.DoubleNegNonElimWitnesses) == 0 {
		t.Fatalf("expected intuitionistic failures of LEM and DNE on Kripke opens, got %+v", cha)
	}
	if !cha.GlivenkoDoubleNegLEMVerified || !cha.BrouwerTripleNegationVerified {
		t.Fatalf("expected Glivenko ~~(a v ~a) == Top and Brouwer ~~~a == ~a to hold identically, got %+v", cha)
	}

	// Verify non-distributive Pentagon lattice N5 is rejected as a Heyting algebra!
	// N5: 0 < a < b < 1 and 0 < c < 1 incomparable with a, b.
	n5Labels := []string{"0", "a", "b", "c", "1"}
	n5Leq := [][]bool{
		{true, true, true, true, true},
		{false, true, true, false, true},
		{false, false, true, false, true},
		{false, false, false, true, true},
		{false, false, false, false, true},
	}
	n5, err := NewFiniteLattice(n5Labels, n5Leq)
	if err != nil {
		t.Fatalf("NewFiniteLattice(N5) failed: %v", err)
	}
	if n5.Distributive {
		t.Fatalf("expected Pentagon lattice N5 to be classified non-distributive")
	}
	if _, err := NewCompleteHeytingAlgebra(n5); !errors.Is(err, ErrNonDistributiveHeyting) {
		t.Fatalf("expected ErrNonDistributiveHeyting on N5, got %v", err)
	}
}

func TestKnasterTarskiFixedPointsAndGaloisAbstractInterpretation(t *testing.T) {
	gal, err := BuildSignGaloisAbstractInterpretationBenchmark()
	if err != nil {
		t.Fatalf("BuildSignGaloisAbstractInterpretationBenchmark failed: %v", err)
	}
	if !gal.AlphaMonotoneVerified || !gal.GammaMonotoneVerified ||
		!gal.AdjunctionEquivalenceVerified || !gal.ClosureExtensiveVerified ||
		!gal.KernelReductiveVerified || !gal.TransferSoundnessVerified ||
		!gal.FixedPointOverApproxVerified {
		t.Fatalf("expected full Cousot-Cousot Galois & Knaster-Tarski soundness certificates, got %+v", gal)
	}
	if gal.ConcreteLFPLabel != "{0,+1}" || gal.AbstractLFPLabel != "NonNeg" {
		t.Fatalf("expected concrete LFP={0,+1} and abstract LFP=NonNeg, got %q and %q",
			gal.ConcreteLFPLabel, gal.AbstractLFPLabel)
	}

	// Also test distinct LFP != GFP on a 4-element chain 0 < 1 < 2 < 3 with monotone idempotent F = [1, 1, 2, 2]:
	// LFP = 1, GFP = 2, Fix(F) = {1, 2}.
	chainLabels := []string{"0", "1", "2", "3"}
	chainLeq := [][]bool{
		{true, true, true, true},
		{false, true, true, true},
		{false, false, true, true},
		{false, false, false, true},
	}
	chain, err := NewFiniteLattice(chainLabels, chainLeq)
	if err != nil {
		t.Fatalf("NewFiniteLattice(chain) failed: %v", err)
	}
	mapVals := []int{1, 1, 2, 2}
	kt, err := SolveKnasterTarskiFixedPoints(chain, func(x int) int { return mapVals[x] })
	if err != nil {
		t.Fatalf("SolveKnasterTarskiFixedPoints failed: %v", err)
	}
	if kt.LeastFixedPoint != 1 || kt.GreatestFixedPoint != 2 ||
		!kt.TarskiPreFixedMeetVerified || !kt.TarskiPostFixedJoinVerified ||
		!kt.FixedPointsFormCompleteLattice {
		t.Fatalf("unexpected Knaster-Tarski report: %+v", kt)
	}
}

func BenchmarkHeytingAndGaloisVerification(b *testing.B) {
	for i := 0; i < b.N; i++ {
		if _, err := NewKripkeOpenSetHeytingAlgebra(4, [][2]int{{0, 1}, {0, 2}, {1, 3}, {2, 3}}); err != nil {
			b.Fatal(err)
		}
		if _, err := BuildSignGaloisAbstractInterpretationBenchmark(); err != nil {
			b.Fatal(err)
		}
	}
}
