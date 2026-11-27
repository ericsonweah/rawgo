package ergodic

import (
	"math"
	"testing"
)

func TestMarkovErgodicityKemenyConstantAndProppWilsonCFTP(t *testing.T) {
	// Symmetric 3-state ergodic Markov chain:
	// [0.5, 0.25, 0.25]
	// [0.25, 0.5, 0.25]
	// [0.25, 0.25, 0.5]
	// Stationary distribution pi = [1/3, 1/3, 1/3]
	// Eigenvalues: 1, 0.25, 0.25 => Kemeny constant K = 1/(1-0.25) + 1/(1-0.25) = 8/3 = 2.666667
	p := [][]float64{
		{0.50, 0.25, 0.25},
		{0.25, 0.50, 0.25},
		{0.25, 0.25, 0.50},
	}

	rep, err := AnalyzeMarkovChainErgodicity(p, 1e-4)
	if err != nil {
		t.Fatalf("AnalyzeMarkovChainErgodicity failed: %v", err)
	}
	for i, prob := range rep.StationaryDistribution {
		if math.Abs(prob-1.0/3.0) > 1e-5 {
			t.Fatalf("expected uniform stationary prob 1/3 at state %d, got %.6f", i, prob)
		}
	}
	if math.Abs(rep.KemenyConstant-8.0/3.0) > 1e-4 || !rep.IsReversible {
		t.Fatalf("expected Kemeny constant 8/3 (2.6667) and reversible=true, got %+v", rep)
	}
	// Verify Kemeny invariance: sum_{j != i} pi_j * M_{ij} == KemenyConstant for every starting state i
	for i := 0; i < 3; i++ {
		var rowKemeny float64
		for j := 0; j < 3; j++ {
			if i != j {
				rowKemeny += rep.StationaryDistribution[j] * rep.MeanFirstPassageTime[i][j]
			}
		}
		if math.Abs(rowKemeny-rep.KemenyConstant) > 1e-4 {
			t.Fatalf("Kemeny invariance violated at row %d: got %.6f, want %.6f", i, rowKemeny, rep.KemenyConstant)
		}
	}

	cftp, err := SampleCouplingFromThePast(p, 600, 42)
	if err != nil {
		t.Fatalf("SampleCouplingFromThePast failed: %v", err)
	}
	if cftp.CoalescenceDepth <= 0 || cftp.TotalVariationErr > 0.08 {
		t.Fatalf("unexpected Propp-Wilson CFTP result: %+v", cftp)
	}
}
