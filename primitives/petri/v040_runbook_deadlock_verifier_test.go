package petri

import "testing"

func TestVerifyMultiServiceRunbookTopologyPresets(t *testing.T) {
	safe, err := VerifyMultiServiceRunbookTopology(RunbookTopologySpec{
		RunbookName: "prod-ordered-cutover",
		Preset:      "ordered_db_cache_app_cutover",
	})
	if err != nil {
		t.Fatalf("VerifyMultiServiceRunbookTopology(safe): %v", err)
	}
	if !safe.GateAllowed || safe.Verdict != "CERTIFIED_DEADLOCK_FREE" || !safe.DeadlockFree || !safe.CommonerSiphonTrapHolds || !safe.IsBounded {
		t.Fatalf("expected CERTIFIED_DEADLOCK_FREE, got %+v", safe)
	}

	dead, err := VerifyMultiServiceRunbookTopology(RunbookTopologySpec{
		RunbookName: "buggy-circular-boot",
		Preset:      "circular_service_dependency_deadlock",
	})
	if err != nil {
		t.Fatalf("VerifyMultiServiceRunbookTopology(dead): %v", err)
	}
	if dead.GateAllowed || dead.Verdict != "BLOCKED_CIRCULAR_DEADLOCK" || dead.DeadlockFree || len(dead.DeadlockTrace) == 0 {
		t.Fatalf("expected BLOCKED_CIRCULAR_DEADLOCK with trace, got %+v", dead)
	}

	leak, err := VerifyMultiServiceRunbookTopology(RunbookTopologySpec{
		RunbookName: "unbounded-retry-loop",
		Preset:      "unbounded_retry_token_leak",
	})
	if err != nil {
		t.Fatalf("VerifyMultiServiceRunbookTopology(leak): %v", err)
	}
	if leak.GateAllowed || leak.Verdict != "BLOCKED_UNBOUNDED_LEAK" || leak.IsBounded || len(leak.UnboundedOmegaPlaces) == 0 {
		t.Fatalf("expected BLOCKED_UNBOUNDED_LEAK with omega places, got %+v", leak)
	}
}
