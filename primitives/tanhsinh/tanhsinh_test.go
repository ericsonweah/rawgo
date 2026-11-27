package tanhsinh

import "testing"

func TestTanhSinhDoubleExponentialEndpointSingularityAndPresets(t *testing.T) {
	opt, err := SolveTanhSinh(PresetTanhSinhSpec("certified_tanhsinh_double_exp_optimal", "test-tanhsinh"))
	if err != nil {
		t.Fatalf("optimal preset failed: %v", err)
	}
	if opt.Verdict != "CERTIFIED_TANHSINH_DOUBLE_EXP_OPTIMAL" || !opt.GateTanhSinhSafe || !opt.EndpointSingularityExactOK || !opt.AnalyticTariffExactOK || !opt.NestedLevelReuseOK {
		t.Fatalf("unexpected optimal report: %+v", opt)
	}

	warnRep, err := SolveTanhSinh(PresetTanhSinhSpec("steep_coldstart_singularity_near_cap_warn", "warn-tanhsinh"))
	if err != nil || warnRep.Verdict != "WARN_TANHSINH_SPEND_NEAR_CAP" || !warnRep.GateTanhSinhSafe {
		t.Fatalf("unexpected warn report: err=%v rep=%+v", err, warnRep)
	}

	breachRep, err := SolveTanhSinh(PresetTanhSinhSpec("sustained_endpoint_surge_budget_breach", "breach-tanhsinh"))
	if err != nil || breachRep.Verdict != "BREACH_TANHSINH_BUDGET_EXCEEDED" || breachRep.GateTanhSinhSafe {
		t.Fatalf("unexpected breach report: err=%v rep=%+v", err, breachRep)
	}
}
