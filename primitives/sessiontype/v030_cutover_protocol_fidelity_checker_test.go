package sessiontype

import "testing"

func TestVerifyCutoverProtocolFidelity(t *testing.T) {
	okRep, err := VerifyCutoverProtocolFidelity(CutoverProtocolSpec{
		Preset: "well_typed_three_party_cutover",
	})
	if err != nil {
		t.Fatalf("well_typed_three_party_cutover: %v", err)
	}
	if !okRep.GatePassed || !okRep.Projectable || !okRep.DeadlockFree || !okRep.BinaryDualVerified ||
		!okRep.LinearSingleUseVerified || !okRep.LinearCloneRejected || okRep.Verdict != "CERTIFIED_PROTOCOL_FIDELITY" {
		t.Fatalf("expected CERTIFIED_PROTOCOL_FIDELITY, got %+v", okRep)
	}

	desyncRep, err := VerifyCutoverProtocolFidelity(CutoverProtocolSpec{
		Preset: "unhandled_rollback_branch_desync",
	})
	if err != nil {
		t.Fatalf("unhandled_rollback_branch_desync: %v", err)
	}
	if desyncRep.GatePassed || desyncRep.DeadlockFree || desyncRep.BinaryDualVerified || desyncRep.Verdict != "BLOCKED_BRANCH_MISMATCH_DEADLOCK" {
		t.Fatalf("expected BLOCKED_BRANCH_MISMATCH_DEADLOCK, got %+v", desyncRep)
	}

	projRep, err := VerifyCutoverProtocolFidelity(CutoverProtocolSpec{
		Preset: "unmergeable_observer_projection",
	})
	if err != nil {
		t.Fatalf("unmergeable_observer_projection: %v", err)
	}
	if projRep.GatePassed || projRep.Projectable || projRep.Verdict != "BLOCKED_PROJECTION_AND_LINEARITY_VIOLATION" {
		t.Fatalf("expected BLOCKED_PROJECTION_AND_LINEARITY_VIOLATION, got %+v", projRep)
	}
}
