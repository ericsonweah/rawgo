package gausslobatto

import "testing"

func TestGaussLobattoDegree9ExactnessSharedEndpointsAndPresets(t *testing.T) {
	opt, err := SolveGaussLobatto(PresetGaussLobattoSpec("certified_gauss_lobatto_endpoint_optimal", "test-lobatto"))
	if err != nil {
		t.Fatalf("optimal preset failed: %v", err)
	}
	if opt.Verdict != "CERTIFIED_GAUSS_LOBATTO_ENDPOINT_OPTIMAL" || !opt.GateGaussLobattoSafe || !opt.Degree5And9ExactOK || !opt.SharedBoundaryReuseOK || !opt.AnalyticExactAgreementOK {
		t.Fatalf("unexpected optimal report: %+v", opt)
	}

	warnRep, err := SolveGaussLobatto(PresetGaussLobattoSpec("boundary_ramp_surge_near_cap_warn", "warn-lobatto"))
	if err != nil || warnRep.Verdict != "WARN_GAUSS_LOBATTO_SPEND_NEAR_CAP" || !warnRep.GateGaussLobattoSafe {
		t.Fatalf("unexpected warn report: err=%v rep=%+v", err, warnRep)
	}

	breachRep, err := SolveGaussLobatto(PresetGaussLobattoSpec("sustained_boundary_budget_cap_breach", "breach-lobatto"))
	if err != nil || breachRep.Verdict != "BREACH_GAUSS_LOBATTO_BUDGET_EXCEEDED" || breachRep.GateGaussLobattoSafe {
		t.Fatalf("unexpected breach report: err=%v rep=%+v", err, breachRep)
	}
}
