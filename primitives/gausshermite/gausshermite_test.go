package gausshermite

import "testing"

func TestGaussHermiteGolubWelschMomentsAndPresets(t *testing.T) {
	mOK, sOK := verifyHermiteMomentsOrder8()
	if !mOK || !sOK {
		t.Fatalf("expected degree-15 Gaussian moments and symmetric nodes/weights, got mOK=%v sOK=%v", mOK, sOK)
	}

	clean, err := SolveGaussHermite(PresetGaussHermiteSpec("certified_gauss_hermite_shock_optimal", "gh-483-clean"))
	if err != nil {
		t.Fatalf("SolveGaussHermite clean: %v", err)
	}
	if clean.Verdict != "CERTIFIED_GAUSS_HERMITE_SHOCK_OPTIMAL" || !clean.GateGaussHermiteSafe || !clean.MomentExact2NMinus1OK || !clean.SymmetricNodesWeightsSqrtPiOK || !clean.BeatsTruncatedGaussianTrapOK {
		t.Fatalf("unexpected clean GaussHermite report: %+v", clean)
	}

	warnRep, err := SolveGaussHermite(PresetGaussHermiteSpec("two_sided_volatility_near_cap_warn", "gh-483-warn"))
	if err != nil {
		t.Fatalf("SolveGaussHermite warn: %v", err)
	}
	if warnRep.Verdict != "WARN_GAUSS_HERMITE_VOLATILITY_NEAR_CAP" || !warnRep.GateGaussHermiteSafe {
		t.Fatalf("unexpected warn GaussHermite report: %+v", warnRep)
	}

	brkRep, err := SolveGaussHermite(PresetGaussHermiteSpec("extreme_gaussian_shock_cap_breach", "gh-483-breach"))
	if err != nil {
		t.Fatalf("SolveGaussHermite breach: %v", err)
	}
	if brkRep.Verdict != "BREACH_GAUSS_HERMITE_BUDGET_EXCEEDED" || brkRep.GateGaussHermiteSafe {
		t.Fatalf("unexpected breach GaussHermite report: %+v", brkRep)
	}
}
