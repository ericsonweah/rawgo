package gausslaguerre

import "testing"

func TestGaussLaguerreGolubWelschMomentsAndPresets(t *testing.T) {
	repOK, err := SolveGaussLaguerre(PresetGaussLaguerreSpec("certified_gauss_laguerre_tail_optimal", "clean-glg"))
	if err != nil || !repOK.GateGaussLaguerreSafe || repOK.Verdict != "CERTIFIED_GAUSS_LAGUERRE_TAIL_OPTIMAL" {
		t.Fatalf("unexpected clean report: err=%v rep=%+v", err, repOK)
	}
	if !repOK.MomentExact2NMinus1OK || !repOK.PositiveNodesWeightsSumOK || !repOK.BeatsTruncatedTrapezoidOK {
		t.Fatalf("expected all Gauss-Laguerre invariants true: %+v", repOK)
	}

	repWarn, err := SolveGaussLaguerre(PresetGaussLaguerreSpec("long_tail_drain_surge_near_cap_warn", "warn-glg"))
	if err != nil || !repWarn.GateGaussLaguerreSafe || repWarn.Verdict != "WARN_GAUSS_LAGUERRE_SPEND_NEAR_CAP" {
		t.Fatalf("unexpected warn report: err=%v rep=%+v", err, repWarn)
	}

	repBrk, err := SolveGaussLaguerre(PresetGaussLaguerreSpec("sustained_exponential_tail_cap_breach", "brk-glg"))
	if err != nil || repBrk.GateGaussLaguerreSafe || repBrk.Verdict != "BREACH_GAUSS_LAGUERRE_BUDGET_EXCEEDED" {
		t.Fatalf("unexpected breach report: err=%v rep=%+v", err, repBrk)
	}
}
