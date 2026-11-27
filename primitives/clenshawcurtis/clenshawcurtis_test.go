package clenshawcurtis_test

import (
	"testing"

	"github.com/ericsonweah/rawgo/primitives/clenshawcurtis"
)

func TestClenshawCurtisSpectralExactnessAndPresets(t *testing.T) {
	clean, err := clenshawcurtis.SolveClenshawCurtis(clenshawcurtis.PresetClenshawCurtisSpec("certified_clenshaw_curtis_spectral_optimal", "test-cc-clean"))
	if err != nil {
		t.Fatalf("SolveClenshawCurtis(clean): %v", err)
	}
	if !clean.GateClenshawCurtisSafe || clean.Verdict != "CERTIFIED_CLENSHAW_CURTIS_SPECTRAL_OPTIMAL" || !clean.ChebyshevDegreeExactOK || !clean.AnalyticExactAgreementOK || !clean.NestedNodeReuseOK {
		t.Fatalf("unexpected clean report: %+v", clean)
	}
	if clean.MaxAnalyticAbsError > 1e-10 {
		t.Fatalf("expected machine-precision spectral accuracy (<1e-10), got %.3e", clean.MaxAnalyticAbsError)
	}

	warnRep, err := clenshawcurtis.SolveClenshawCurtis(clenshawcurtis.PresetClenshawCurtisSpec("oscillatory_tariff_harmonic_near_cap_warn", "test-cc-warn"))
	if err != nil {
		t.Fatalf("SolveClenshawCurtis(warn): %v", err)
	}
	if !warnRep.GateClenshawCurtisSafe || warnRep.Verdict != "WARN_CLENSHAW_CURTIS_SPEND_NEAR_CAP" {
		t.Fatalf("unexpected warn report: %+v", warnRep)
	}

	breach, err := clenshawcurtis.SolveClenshawCurtis(clenshawcurtis.PresetClenshawCurtisSpec("sustained_burn_budget_cap_breach", "test-cc-breach"))
	if err != nil {
		t.Fatalf("SolveClenshawCurtis(breach): %v", err)
	}
	if breach.GateClenshawCurtisSafe || breach.Verdict != "BREACH_CLENSHAW_CURTIS_BUDGET_EXCEEDED" {
		t.Fatalf("unexpected breach report: %+v", breach)
	}
}
