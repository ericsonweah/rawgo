package gittinsindex

import (
	"encoding/json"
	"testing"
)

func TestGittinsIndexAllRegimes(t *testing.T) {
	repCert, err := ComputeGittinsBanditSchedule(PresetGittinsIndexSpec("certified_gittins_whittle_canary_optimal", "test-git-cert"))
	if err != nil {
		t.Fatalf("certified ComputeGittinsBanditSchedule failed: %v", err)
	}
	if repCert.Verdict != "CERTIFIED_GITTINS_BAYES_OPTIMAL_INDEX" || !repCert.GateOptimal {
		t.Fatalf("expected CERTIFIED_GITTINS_BAYES_OPTIMAL_INDEX, got %s (%s)", repCert.Verdict, repCert.Diagnostic)
	}
	if !repCert.MonotoneRetirementVerified || !repCert.WhittleIndexableVerified || repCert.RewardGainPct <= 2.0 {
		t.Fatalf("expected VWB monotonicity, Whittle indexability, and reward gain over Myopic: %+v", repCert)
	}

	repWarn, err := ComputeGittinsBanditSchedule(PresetGittinsIndexSpec("tight_runner_contention_subsidy_warn", "test-git-warn"))
	if err != nil {
		t.Fatalf("warn ComputeGittinsBanditSchedule failed: %v", err)
	}
	if repWarn.Verdict != "WARN_WHITTLE_SUBSIDY_CONGESTION_NEAR_FLOOR" || !repWarn.GateOptimal {
		t.Fatalf("expected WARN_WHITTLE_SUBSIDY_CONGESTION_NEAR_FLOOR, got %s (%s)", repWarn.Verdict, repWarn.Diagnostic)
	}

	repBad, err := ComputeGittinsBanditSchedule(PresetGittinsIndexSpec("severe_restless_drift_starvation_breach", "test-git-bad"))
	if err != nil {
		t.Fatalf("breach ComputeGittinsBanditSchedule failed: %v", err)
	}
	if repBad.Verdict != "VIOLATED_RESTLESS_BANDIT_STARVATION_BREACH" || repBad.GateOptimal {
		t.Fatalf("expected VIOLATED_RESTLESS_BANDIT_STARVATION_BREACH & !GateOptimal, got %s (%s)", repBad.Verdict, repBad.Diagnostic)
	}

	for _, rep := range []*GittinsIndexReport{repCert, repWarn, repBad} {
		if _, jErr := json.Marshal(rep); jErr != nil {
			t.Fatalf("json.Marshal failed for %s: %v", rep.Preset, jErr)
		}
	}
}
