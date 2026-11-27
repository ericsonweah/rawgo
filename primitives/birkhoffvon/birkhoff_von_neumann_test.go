package birkhoffvon

import (
	"encoding/json"
	"testing"
)

func TestBirkhoffVonNeumannAllRegimes(t *testing.T) {
	repCert, err := DecomposeBirkhoffSwitch(PresetBirkhoffSwitchSpec("certified_birkhoff_clos_schedule_exact", "test-bvn-cert"))
	if err != nil {
		t.Fatalf("certified DecomposeBirkhoffSwitch failed: %v", err)
	}
	if repCert.Verdict != "CERTIFIED_BIRKHOFF_CONFLICT_FREE_EXACT" || !repCert.GateConflictFree {
		t.Fatalf("expected CERTIFIED_BIRKHOFF_CONFLICT_FREE_EXACT, got %s (%s)", repCert.Verdict, repCert.Diagnostic)
	}
	if !repCert.DoublyStochasticVerified || !repCert.MarcusReeBoundVerified || !repCert.ConflictFreeExactVerified {
		t.Fatalf("expected doubly-stochastic, Marcus-Ree bound, and exact decomposition: %+v", repCert)
	}

	repWarn, err := DecomposeBirkhoffSwitch(PresetBirkhoffSwitchSpec("dense_fragmented_reconfig_guard_warn", "test-bvn-warn"))
	if err != nil {
		t.Fatalf("warn DecomposeBirkhoffSwitch failed: %v", err)
	}
	if repWarn.Verdict != "WARN_RECONFIG_GUARD_OVERHEAD_NEAR_CAP" || !repWarn.GateConflictFree {
		t.Fatalf("expected WARN_RECONFIG_GUARD_OVERHEAD_NEAR_CAP, got %s (%s)", repWarn.Verdict, repWarn.Diagnostic)
	}

	repBad, err := DecomposeBirkhoffSwitch(PresetBirkhoffSwitchSpec("oversubscribed_incast_port_breach", "test-bvn-bad"))
	if err != nil {
		t.Fatalf("breach DecomposeBirkhoffSwitch failed: %v", err)
	}
	if repBad.Verdict != "VIOLATED_PORT_OVERSUBSCRIPTION_CAPACITY_BREACH" || repBad.GateConflictFree {
		t.Fatalf("expected VIOLATED_PORT_OVERSUBSCRIPTION_CAPACITY_BREACH & !GateConflictFree, got %s (%s)", repBad.Verdict, repBad.Diagnostic)
	}

	for _, rep := range []*BirkhoffSwitchReport{repCert, repWarn, repBad} {
		if _, jErr := json.Marshal(rep); jErr != nil {
			t.Fatalf("json.Marshal failed for %s: %v", rep.Preset, jErr)
		}
	}
}
