package policy

import (
	"testing"
	"time"
)

func TestEvaluateGuardrailGateFreezeBreakGlassAndPeerQuorum(t *testing.T) {
	fridayEvening := time.Date(2026, 11, 20, 19, 30, 0, 0, time.UTC) // Friday 19:30 UTC

	pol := EnvironmentGuardrailPolicy{
		PolicyID:         "pol_prod_guard",
		Enabled:          true,
		ProtectedActions: []string{"deploy.*", "secret.rotate"},
		FreezeWindows: []FreezeScheduleWindow{
			{
				Name:         "Friday Evening Freeze",
				DaysOfWeek:   []time.Weekday{time.Friday},
				StartHourUTC: 17,
				EndHourUTC:   24,
			},
		},
		AllowBreakGlass:         true,
		MinBreakGlassReasonChar: 12,
		RequirePeerApproval:     true,
		RequiredApprovals:       1,
		ApprovalTTLMinutes:      60,
	}

	// 1. Blocked by Friday Evening Freeze without break-glass
	v1 := EvaluateGuardrailGate(pol, GuardrailGateContext{
		Action:      "deploy.trigger",
		InitiatorID: "usr_alice",
		Now:         fridayEvening,
	})
	if v1.Allowed || v1.Status != "blocked_change_freeze" {
		t.Fatalf("expected blocked_change_freeze, got %+v", v1)
	}

	// 2. Break-glass overrides freeze AND emergency quorum when justification meets length requirement
	v2 := EvaluateGuardrailGate(pol, GuardrailGateContext{
		Action:           "deploy.trigger",
		InitiatorID:      "usr_alice",
		Now:              fridayEvening,
		BreakGlass:       true,
		BreakGlassReason: "SEV-1 checkout regression hotfix #402",
	})
	if !v2.Allowed || v2.Status != "allowed_break_glass" || !v2.BreakGlassUsed {
		t.Fatalf("expected allowed_break_glass, got %+v", v2)
	}

	// 3. Outside freeze window: self-approval MUST NOT satisfy 4-eyes peer approval!
	tuesdayNoon := time.Date(2026, 11, 24, 12, 0, 0, 0, time.UTC)
	vSelf := EvaluateGuardrailGate(pol, GuardrailGateContext{
		Action:      "secret.rotate",
		InitiatorID: "usr_alice",
		Now:         tuesdayNoon,
		Approvals: []PeerApprovalVote{
			{VoterID: "usr_alice", Decision: "approve", VotedAt: tuesdayNoon.Add(-5 * time.Minute)},
		},
	})
	if vSelf.Allowed || vSelf.Status != "pending_peer_approval" {
		t.Fatalf("expected self-approval rejection (pending_peer_approval), got %+v", vSelf)
	}

	// 4. Distinct peer approval satisfies 4-eyes quorum
	vPeer := EvaluateGuardrailGate(pol, GuardrailGateContext{
		Action:      "secret.rotate",
		InitiatorID: "usr_alice",
		Now:         tuesdayNoon,
		Approvals: []PeerApprovalVote{
			{VoterID: "usr_bob", Decision: "approve", VotedAt: tuesdayNoon.Add(-5 * time.Minute)},
		},
	})
	if !vPeer.Allowed || vPeer.Status != "allowed_quorum_met" || vPeer.DistinctApprovers != 1 {
		t.Fatalf("expected allowed_quorum_met, got %+v", vPeer)
	}

	// 5. Explicit peer rejection overrides any approvals (forbid-overrides-permit)
	vReject := EvaluateGuardrailGate(pol, GuardrailGateContext{
		Action:      "secret.rotate",
		InitiatorID: "usr_alice",
		Now:         tuesdayNoon,
		Approvals: []PeerApprovalVote{
			{VoterID: "usr_bob", Decision: "approve", VotedAt: tuesdayNoon.Add(-5 * time.Minute)},
			{VoterID: "usr_carol", Decision: "reject", Reason: "schema lock active", VotedAt: tuesdayNoon.Add(-1 * time.Minute)},
		},
	})
	if vReject.Allowed || vReject.Status != "rejected_by_peer" {
		t.Fatalf("expected rejected_by_peer, got %+v", vReject)
	}
}
