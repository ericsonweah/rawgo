package gaussjacobi

import "testing"

func TestGaussJacobiGolubWelschMomentsAndPresets(t *testing.T) {
	mOK, iOK := verifyJacobiMomentsOrder8()
	if !mOK || !iOK {
		t.Fatalf("expected degree-15 Jacobi Beta moments and interior positive weights, got mOK=%v iOK=%v", mOK, iOK)
	}

	clean, err := SolveGaussJacobi(PresetGaussJacobiSpec("certified_gauss_jacobi_beta_optimal", "gj-487-clean"))
	if err != nil {
		t.Fatalf("SolveGaussJacobi clean: %v", err)
	}
	if clean.Verdict != "CERTIFIED_GAUSS_JACOBI_BETA_OPTIMAL" || !clean.GateGaussJacobiSafe || !clean.MomentExact2NMinus1OK || !clean.InteriorNodesBetaMu0SumOK || !clean.BeatsUniformMidpointRuleOK {
		t.Fatalf("unexpected clean GaussJacobi report: %+v", clean)
	}

	warnRep, err := SolveGaussJacobi(PresetGaussJacobiSpec("endpoint_singularity_skew_near_cap_warn", "gj-487-warn"))
	if err != nil {
		t.Fatalf("SolveGaussJacobi warn: %v", err)
	}
	if warnRep.Verdict != "WARN_GAUSS_JACOBI_SINGULARITY_NEAR_CAP" || !warnRep.GateGaussJacobiSafe {
		t.Fatalf("unexpected warn GaussJacobi report: %+v", warnRep)
	}

	brkRep, err := SolveGaussJacobi(PresetGaussJacobiSpec("critical_beta_singularity_cap_breach", "gj-487-breach"))
	if err != nil {
		t.Fatalf("SolveGaussJacobi breach: %v", err)
	}
	if brkRep.Verdict != "BREACH_GAUSS_JACOBI_BUDGET_EXCEEDED" || brkRep.GateGaussJacobiSafe {
		t.Fatalf("unexpected breach GaussJacobi report: %+v", brkRep)
	}
}
