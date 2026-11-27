package rpca

import (
	"math"
	"testing"
)

func frobDiff(A, B [][]float64) (diff, normB float64) {
	for i := range A {
		for j := range A[i] {
			d := A[i][j] - B[i][j]
			diff += d * d
			normB += B[i][j] * B[i][j]
		}
	}
	return math.Sqrt(diff), math.Sqrt(normB)
}

func TestSolvePCPExactLowRankAndSparseRecovery(t *testing.T) {
	M, L0, S0 := BuildCorruptedRank1Benchmark(12, 10)

	res, err := SolvePCP(PCPRequest{
		Matrix:    M,
		Tolerance: 1e-8,
	})
	if err != nil {
		t.Fatalf("SolvePCP failed: %v", err)
	}
	if !res.PrimalFeasibilityVerified || !res.SVTProximalOptimalityVerified || !res.KKTSubdifferentialVerified || !res.StrongDualityCertificateVerified {
		t.Fatalf("expected all PCP optimality certificates true, got %+v", res)
	}
	if res.RecoveredRank != 1 {
		t.Fatalf("expected recovered rank 1, got %d (singulars=%v)", res.RecoveredRank, res.SingularValuesL)
	}
	if res.SparseSupportSize != 4 {
		t.Fatalf("expected 4 sparse outliers recovered, got %d", res.SparseSupportSize)
	}

	errL, normL := frobDiff(res.LowRank, L0)
	if errL/normL > 1e-4 {
		t.Fatalf("expected exact low-rank recovery (relErr <= 1e-4), got %.3e", errL/normL)
	}
	errS, normS := frobDiff(res.Sparse, S0)
	if errS/normS > 1e-4 {
		t.Fatalf("expected exact sparse outlier recovery (relErr <= 1e-4), got %.3e", errS/normS)
	}
}

func TestSolvePCPWideMatrixZeroAndValidationErrors(t *testing.T) {
	// Wide matrix m < n (8 x 12)
	M, L0, _ := BuildCorruptedRank1Benchmark(8, 12)
	res, err := SolvePCP(PCPRequest{Matrix: M})
	if err != nil {
		t.Fatalf("wide SolvePCP failed: %v", err)
	}
	errL, normL := frobDiff(res.LowRank, L0)
	if !res.PrimalFeasibilityVerified || errL/normL > 1e-3 {
		t.Fatalf("unexpected wide matrix PCP recovery: relErr=%.3e res=%+v", errL/normL, res)
	}

	// Zero matrix edge case
	zeroRes, err := SolvePCP(PCPRequest{Matrix: [][]float64{{0, 0}, {0, 0}}})
	if err != nil || !zeroRes.PrimalFeasibilityVerified || zeroRes.RecoveredRank != 0 {
		t.Fatalf("zero matrix failed: %+v, err=%v", zeroRes, err)
	}

	if _, err := SolvePCP(PCPRequest{Matrix: [][]float64{{1}}}); err == nil {
		t.Fatal("expected error for 1x1 matrix")
	}
	if _, err := SolvePCP(PCPRequest{Matrix: [][]float64{{1, 2}, {3}}}); err == nil {
		t.Fatal("expected error for ragged matrix")
	}
	if _, err := SolvePCP(PCPRequest{Matrix: [][]float64{{1, math.NaN()}, {2, 3}}}); err == nil {
		t.Fatal("expected error for NaN entry")
	}
}
