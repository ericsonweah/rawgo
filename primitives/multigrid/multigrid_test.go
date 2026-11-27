package multigrid

import "testing"

func TestSolveEllipticMultigrid2DVCycleConvergence(t *testing.T) {
	res, err := SolveEllipticMultigrid2D(MultigridRequest{
		Levels:     5, // 33x33 finest grid
		CycleType:  "V",
		MaxCycles:  10,
		PreSmooth:  2,
		PostSmooth: 2,
		ModeX:      1,
		ModeY:      1,
		Tolerance:  1e-10,
	})
	if err != nil {
		t.Fatalf("SolveEllipticMultigrid2D failed: %v", err)
	}
	// Geometric multigrid V(2,2) should achieve < 0.15 per-cycle residual reduction factor
	if res.AverageConvergenceFactor >= 0.18 || res.ResidualReductionRatio > 1e-7 {
		t.Fatalf("expected rapid V-cycle convergence (<0.18 factor), got %+v", res)
	}
	if res.ManufacturedL2Error > 0.002 || res.CenterValue < 0.99 {
		t.Fatalf("expected accurate 33x33 PDE solution, got L2Err=%v Center=%v", res.ManufacturedL2Error, res.CenterValue)
	}
}
