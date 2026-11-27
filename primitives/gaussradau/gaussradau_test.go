package gaussradau

import "testing"

func TestGaussRadauDegree8ExactnessLeftPinningAndPresets(t *testing.T) {
	repOK, err := SolveGaussRadau(PresetGaussRadauSpec("certified_gauss_radau_left_pinned_optimal", "clean-grd"))
	if err != nil || !repOK.GateGaussRadauSafe || repOK.Verdict != "CERTIFIED_GAUSS_RADAU_LEFT_PINNED_OPTIMAL" {
		t.Fatalf("unexpected clean report: err=%v rep=%+v", err, repOK)
	}
	if !repOK.Degree4And8ExactOK || !repOK.LeftEndpointPinnedReuseOK || !repOK.AnalyticExactAgreementOK {
		t.Fatalf("expected all Gauss-Radau invariants true, got %+v", repOK)
	}

	repWarn, err := SolveGaussRadau(PresetGaussRadauSpec("coldstart_left_pin_surge_near_cap_warn", "warn-grd"))
	if err != nil || !repWarn.GateGaussRadauSafe || repWarn.Verdict != "WARN_GAUSS_RADAU_SPEND_NEAR_CAP" {
		t.Fatalf("unexpected warn report: err=%v rep=%+v", err, repWarn)
	}

	repBreach, err := SolveGaussRadau(PresetGaussRadauSpec("sustained_radau_budget_cap_breach", "breach-grd"))
	if err != nil || repBreach.GateGaussRadauSafe || repBreach.Verdict != "BREACH_GAUSS_RADAU_BUDGET_EXCEEDED" {
		t.Fatalf("unexpected breach report: err=%v rep=%+v", err, repBreach)
	}
}
