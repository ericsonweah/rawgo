package fmm

import "testing"

func TestClusteredDipolePlumeFMMBenchmark(t *testing.T) {
	res, err := Solve(BuildClusteredDipolePlumeFMMBenchmark())
	if err != nil {
		t.Fatalf("FMM Solve failed: %v", err)
	}
	if !res.WellSeparatedCriterionVerified || !res.SpectralExponentialTruncationDecayVerified ||
		!res.DirectNBodyRelativeErrorVerified || !res.ZeroNetForceNewtonThirdLawVerified {
		t.Fatalf("FMM certificate failure: potErr=%.3e fldErr=%.3e netF=%.3e maxRatio=%.4f %+v",
			res.PotentialRelL2Error, res.FieldRelL2Error, res.NormalizedNetForceMagnitude, res.MaxConvergenceRatioObserved, res)
	}
	if res.FarFieldCompressionRatio < 0.70 {
		t.Fatalf("expected >= 70%% far-field M2L compression on clustered plume, got %.3f", res.FarFieldCompressionRatio)
	}
	if res.PotentialRelL2Error > 1e-7 || res.FieldRelL2Error > 1e-6 {
		t.Fatalf("expected high-precision p=14 FMM accuracy, got potErr=%.3e fldErr=%.3e",
			res.PotentialRelL2Error, res.FieldRelL2Error)
	}
}

func TestOrderPConvergenceFMMBenchmark(t *testing.T) {
	rep, err := BuildOrderPConvergenceFMMBenchmark()
	if err != nil {
		t.Fatalf("BuildOrderPConvergenceFMMBenchmark failed: %v", err)
	}
	if len(rep.Entries) != 3 || rep.Orders[0] != 4 || rep.Orders[1] != 8 || rep.Orders[2] != 14 {
		t.Fatalf("unexpected orders in convergence report: %+v", rep)
	}
	if !rep.WellSeparatedCriterionVerified || !rep.SpectralExponentialTruncationDecayVerified ||
		!rep.DirectNBodyRelativeErrorVerified || !rep.ZeroNetForceNewtonThirdLawVerified {
		t.Fatalf("order-p convergence certificate failure: base=%.4f entries=%+v", rep.EmpiricalGeometricDecayBase, rep.Entries)
	}
}
