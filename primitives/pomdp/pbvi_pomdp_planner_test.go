package pomdp

import (
	"encoding/json"
	"testing"
)

func TestSolvePOMDPBeliefPlanPresets(t *testing.T) {
	prom, err := SolvePOMDPBeliefPlan(PresetPOMDPSpec("certified_high_confidence_canary_promote", "pomdp-prom"))
	if err != nil {
		t.Fatalf("promote preset failed: %v", err)
	}
	if prom.Verdict != VerdictCertifiedPOMDPPromote || !prom.GateAllowed || prom.OptimalAction != "PromoteTraffic" || !prom.PWLCConvexityVerified {
		t.Fatalf("expected %s with PromoteTraffic, got %s act=%s (diag=%s)",
			VerdictCertifiedPOMDPPromote, prom.Verdict, prom.OptimalAction, prom.Diagnostic)
	}
	if _, jErr := json.Marshal(prom); jErr != nil {
		t.Fatalf("json.Marshal(prom): %v", jErr)
	}

	hold, err := SolvePOMDPBeliefPlan(PresetPOMDPSpec("ambiguous_jitter_epistemic_hold_probe", "pomdp-hold"))
	if err != nil {
		t.Fatalf("hold preset failed: %v", err)
	}
	if hold.Verdict != VerdictWarnEpistemicHoldProbe || !hold.GateAllowed || hold.OptimalAction != "HoldAndProbe" {
		t.Fatalf("expected %s with HoldAndProbe, got %s act=%s (diag=%s)",
			VerdictWarnEpistemicHoldProbe, hold.Verdict, hold.OptimalAction, hold.Diagnostic)
	}
	if _, jErr := json.Marshal(hold); jErr != nil {
		t.Fatalf("json.Marshal(hold): %v", jErr)
	}

	rbk, err := SolvePOMDPBeliefPlan(PresetPOMDPSpec("posterior_fault_evidence_rollback_gate", "pomdp-rbk"))
	if err != nil {
		t.Fatalf("rollback preset failed: %v", err)
	}
	if rbk.Verdict != VerdictBlockedPosteriorRollbk || rbk.GateAllowed || rbk.OptimalAction != "ImmediateRollback" {
		t.Fatalf("expected %s blocked with ImmediateRollback, got %s act=%s (diag=%s)",
			VerdictBlockedPosteriorRollbk, rbk.Verdict, rbk.OptimalAction, rbk.Diagnostic)
	}
	if _, jErr := json.Marshal(rbk); jErr != nil {
		t.Fatalf("json.Marshal(rbk): %v", jErr)
	}
}
