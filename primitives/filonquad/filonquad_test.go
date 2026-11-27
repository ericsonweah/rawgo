package filonquad

import "testing"

func TestFilonQuadHighFrequencyExactnessAndPresets(t *testing.T) {
	repOK, err := SolveFilonQuad(PresetFilonQuadSpec("certified_filon_oscillatory_optimal", "clean-flq"))
	if err != nil || !repOK.GateFilonQuadSafe || repOK.Verdict != "CERTIFIED_FILON_OSCILLATORY_OPTIMAL" {
		t.Fatalf("unexpected clean report: err=%v rep=%+v", err, repOK)
	}
	if !repOK.HighFreqQuadraticExactOK || !repOK.ZeroThetaSimpsonLimitOK || !repOK.BeatsNaiveSimpsonGridOK {
		t.Fatalf("expected all Filon oscillatory invariants true, got %+v", repOK)
	}

	repWarn, err := SolveFilonQuad(PresetFilonQuadSpec("high_freq_harmonic_burst_near_cap_warn", "warn-flq"))
	if err != nil || !repWarn.GateFilonQuadSafe || repWarn.Verdict != "WARN_FILON_SPEND_NEAR_CAP" {
		t.Fatalf("unexpected warn report: err=%v rep=%+v", err, repWarn)
	}

	repBreach, err := SolveFilonQuad(PresetFilonQuadSpec("sustained_oscillatory_budget_cap_breach", "breach-flq"))
	if err != nil || repBreach.GateFilonQuadSafe || repBreach.Verdict != "BREACH_FILON_BUDGET_EXCEEDED" {
		t.Fatalf("unexpected breach report: err=%v rep=%+v", err, repBreach)
	}
}
