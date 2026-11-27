package choreography_test

import (
	"testing"

	"github.com/ericsonweah/rawgo/primitives/choreography"
)

func TestMultipartyChoreographicProjectionAndAsyncFIFOVerifier(t *testing.T) {
	okRep, err := choreography.CompileAndVerifyChoreography(choreography.ChoreographySpec{
		ProtocolName: "prod-3party-cutover",
		Preset:       "realizable_three_party_canary_cutover",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if okRep.Verdict != "CERTIFIED_REALIZABLE_CHOREOGRAPHY" || !okRep.GatePassed || !okRep.KnowledgeOfChoiceValid || !okRep.DeadlockFree || !okRep.OrphanMessageFree {
		t.Fatalf("expected CERTIFIED_REALIZABLE_CHOREOGRAPHY, got %+v", okRep)
	}

	blindRep, err := choreography.CompileAndVerifyChoreography(choreography.ChoreographySpec{
		ProtocolName: "blind-choice-drill",
		Preset:       "blind_choice_uninformed_participant",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if blindRep.Verdict != "REJECTED_UNMERGEABLE_BLIND_CHOICE" || blindRep.KnowledgeOfChoiceValid || blindRep.GatePassed {
		t.Fatalf("expected REJECTED_UNMERGEABLE_BLIND_CHOICE, got %+v", blindRep)
	}

	orphanRep, err := choreography.CompileAndVerifyChoreography(choreography.ChoreographySpec{
		ProtocolName: "orphan-fifo-drill",
		Preset:       "causal_race_orphan_message_leak",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if orphanRep.Verdict != "BLOCKED_ASYNCHRONOUS_ORPHAN_MESSAGE" || orphanRep.OrphanMessageFree || orphanRep.GatePassed {
		t.Fatalf("expected BLOCKED_ASYNCHRONOUS_ORPHAN_MESSAGE, got %+v", orphanRep)
	}
}
