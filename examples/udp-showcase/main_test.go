package main

import "testing"

func TestRunShowcase(t *testing.T) {
	rep, err := RunShowcase()
	if err != nil {
		t.Fatalf("RunShowcase: %v", err)
	}
	if rep.AckStage != "ACK_RECEIVED" {
		t.Fatalf("expected ACK_RECEIVED, got %s", rep.AckStage)
	}
	if rep.CookieVerifiedPayloadLen != 660 {
		t.Fatalf("expected 660 cookie-verified payload bytes, got %d", rep.CookieVerifiedPayloadLen)
	}
	if rep.FragmentedBytesReceived != 6160 {
		t.Fatalf("expected 6160 fragmented bytes, got %d", rep.FragmentedBytesReceived)
	}
	if rep.DiscoveryReplies != 2 {
		t.Fatalf("expected 2 discovery replies, got %d", rep.DiscoveryReplies)
	}
	if rep.CookieChallengesIssued == 0 || rep.CookieChallengesVerified == 0 {
		t.Fatalf("expected cookie challenge metrics > 0: %+v", rep)
	}
	if rep.FragmentsReassembled == 0 || rep.IdempotentHits == 0 {
		t.Fatalf("expected fragment and idempotent metrics > 0: %+v", rep)
	}
}
