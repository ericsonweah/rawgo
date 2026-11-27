package beliefprop

import (
	"encoding/json"
	"testing"
)

func TestRunLoopyBeliefPropagationPresets(t *testing.T) {
	iso, err := RunLoopyBeliefPropagation(PresetFactorGraphSpec("single_root_cause_isolated_bethe", "bp-iso"))
	if err != nil {
		t.Fatalf("isolated preset failed: %v", err)
	}
	if iso.Verdict != VerdictCertifiedBetheIsolated || !iso.GateHealthy || iso.TopSuspectService != "token-cache" {
		t.Fatalf("expected %s with token-cache suspect, got %s top=%s (diag=%s)",
			VerdictCertifiedBetheIsolated, iso.Verdict, iso.TopSuspectService, iso.Diagnostic)
	}
	if _, jErr := json.Marshal(iso); jErr != nil {
		t.Fatalf("json.Marshal(iso): %v", jErr)
	}

	frust, err := RunLoopyBeliefPropagation(PresetFactorGraphSpec("loopy_frustrated_cycle_ambiguous_marginals", "bp-frust"))
	if err != nil {
		t.Fatalf("frustrated preset failed: %v", err)
	}
	if frust.Verdict != VerdictWarnLoopyCycleFrustration || !frust.GateHealthy {
		t.Fatalf("expected %s warn-healthy, got %s (top=%.4f gap=%.4f diag=%s)",
			VerdictWarnLoopyCycleFrustration, frust.Verdict, frust.TopSuspectProb, frust.BetheApproximationGap, frust.Diagnostic)
	}
	if _, jErr := json.Marshal(frust); jErr != nil {
		t.Fatalf("json.Marshal(frust): %v", jErr)
	}

	casc, err := RunLoopyBeliefPropagation(PresetFactorGraphSpec("correlated_multi_node_cascade_outage", "bp-casc"))
	if err != nil {
		t.Fatalf("cascade preset failed: %v", err)
	}
	if casc.Verdict != VerdictCriticalMultiFaultCascade || casc.GateHealthy || casc.HighProbFaultCount < 3 {
		t.Fatalf("expected %s rejected with >=3 faulty services, got %s cnt=%d (diag=%s)",
			VerdictCriticalMultiFaultCascade, casc.Verdict, casc.HighProbFaultCount, casc.Diagnostic)
	}
	if _, jErr := json.Marshal(casc); jErr != nil {
		t.Fatalf("json.Marshal(casc): %v", jErr)
	}
}
