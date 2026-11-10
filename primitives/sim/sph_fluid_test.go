package sim

import "testing"

func TestSimulateDamBreakSPH2D(t *testing.T) {
	rep, err := SimulateDamBreakSPH2D(4, 4, 0.05, 1.0, 1.0, 0.0005, 30)
	if err != nil {
		t.Fatalf("SimulateDamBreakSPH2D failed: %v", err)
	}
	if !rep.TotalMassConserved || !rep.KernelNormalizedVerified || !rep.PairwiseForceAntisymmetryVerified || !rep.ParticlesWithinDomainVerified {
		t.Fatalf("expected SPH dam-break invariants verified, got %+v", rep)
	}
	if rep.FinalCenterOfMassY >= rep.InitialCenterOfMassY {
		t.Fatalf("expected center of mass Y to drop under gravity: init=%f final=%f", rep.InitialCenterOfMassY, rep.FinalCenterOfMassY)
	}
}
