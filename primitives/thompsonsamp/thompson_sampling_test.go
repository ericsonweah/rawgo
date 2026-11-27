package thompsonsamp

import (
	"encoding/json"
	"testing"
)

func TestThompsonSamplingAllRegimes(t *testing.T) {
	repCert, err := AllocateThompsonSpotBandit(PresetThompsonSampSpec("certified_thompson_conjugate_spot_optimal", "test-ths-cert"))
	if err != nil {
		t.Fatalf("certified AllocateThompsonSpotBandit failed: %v", err)
	}
	if repCert.Verdict != "CERTIFIED_THOMPSON_POSTERIOR_OPTIMAL" || !repCert.GateSolvent {
		t.Fatalf("expected CERTIFIED_THOMPSON_POSTERIOR_OPTIMAL, got %s (%s)", repCert.Verdict, repCert.Diagnostic)
	}
	if !repCert.SimplexNormalizedVerified || !repCert.InfoRatioBoundedVerified || repCert.SavingsVsOnDemandPct <= 15.0 {
		t.Fatalf("expected simplex normalization, Russo-Van Roy bound, and spot savings: %+v", repCert)
	}

	repWarn, err := AllocateThompsonSpotBandit(PresetThompsonSampSpec("volatile_spot_exploration_near_cap_warn", "test-ths-warn"))
	if err != nil {
		t.Fatalf("warn AllocateThompsonSpotBandit failed: %v", err)
	}
	if repWarn.Verdict != "WARN_THOMPSON_EXPLORATION_BURN_NEAR_CAP" || !repWarn.GateSolvent {
		t.Fatalf("expected WARN_THOMPSON_EXPLORATION_BURN_NEAR_CAP, got %s (%s)", repWarn.Verdict, repWarn.Diagnostic)
	}

	repBad, err := AllocateThompsonSpotBandit(PresetThompsonSampSpec("mass_spot_revocation_budget_breach", "test-ths-bad"))
	if err != nil {
		t.Fatalf("breach AllocateThompsonSpotBandit failed: %v", err)
	}
	if repBad.Verdict != "VIOLATED_THOMPSON_FLEET_BUDGET_OR_PREEMPTION" || repBad.GateSolvent {
		t.Fatalf("expected VIOLATED_THOMPSON_FLEET_BUDGET_OR_PREEMPTION & !GateSolvent, got %s (%s)", repBad.Verdict, repBad.Diagnostic)
	}

	for _, rep := range []*ThompsonSampReport{repCert, repWarn, repBad} {
		if _, jErr := json.Marshal(rep); jErr != nil {
			t.Fatalf("json.Marshal failed for %s: %v", rep.Preset, jErr)
		}
	}
}
