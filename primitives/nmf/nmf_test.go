package nmf

import "testing"

func TestFactorizeNMFFrobeniusAndKLDivergence(t *testing.T) {
	// Construct exact rank-2 non-negative matrix V = WTrue * HTrue
	wTrue := [][]float64{
		{2.0, 0.2},
		{1.5, 0.5},
		{0.3, 1.8},
		{0.1, 2.2},
		{1.2, 1.1},
	}
	hTrue := [][]float64{
		{1.5, 0.4, 2.0, 0.2, 1.1},
		{0.2, 1.9, 0.3, 2.1, 1.3},
	}
	V := make([][]float64, len(wTrue))
	for i := range wTrue {
		V[i] = make([]float64, len(hTrue[0]))
		for j := range hTrue[0] {
			V[i][j] = wTrue[i][0]*hTrue[0][j] + wTrue[i][1]*hTrue[1][j]
		}
	}

	frobRes, err := FactorizeNMF(FactorizeRequest{
		V:             V,
		Rank:          2,
		Objective:     "frobenius",
		MaxIterations: 500,
		Tolerance:     1e-10,
	})
	if err != nil {
		t.Fatalf("FactorizeNMF (frobenius) failed: %v", err)
	}
	if !frobRes.NonNegativityVerified || !frobRes.MonotonicDescentVerified || !frobRes.KKTComplementarySlacknessVerified {
		t.Fatalf("expected Frobenius NMF invariants verified, got %+v", frobRes)
	}
	if frobRes.RelativeFrobeniusError > 0.02 {
		t.Fatalf("expected low relative Frobenius reconstruction error <= 0.02, got %f", frobRes.RelativeFrobeniusError)
	}

	klRes, err := FactorizeNMF(FactorizeRequest{
		V:             V,
		Rank:          2,
		Objective:     "kl",
		MaxIterations: 500,
		Tolerance:     1e-10,
	})
	if err != nil {
		t.Fatalf("FactorizeNMF (kl) failed: %v", err)
	}
	if !klRes.NonNegativityVerified || !klRes.MonotonicDescentVerified || !klRes.KKTComplementarySlacknessVerified {
		t.Fatalf("expected KL NMF invariants verified, got %+v", klRes)
	}
	if klRes.KLDivergence > 0.01 {
		t.Fatalf("expected low KL divergence <= 0.01, got %f", klRes.KLDivergence)
	}
}
