package timedauto

import "testing"

func TestVerifyLeaseAndFencingTimers(t *testing.T) {
	safeRep, err := VerifyLeaseAndFencingTimers(LeaseFencingProtocolSpec{
		Preset: "fenced_grace_disjoint_lease",
	})
	if err != nil {
		t.Fatalf("fenced_grace_disjoint_lease: %v", err)
	}
	if !safeRep.GateAllowed || !safeRep.SplitBrainFree || safeRep.Verdict != "CERTIFIED_SPLIT_BRAIN_FREE" {
		t.Fatalf("expected CERTIFIED_SPLIT_BRAIN_FREE, got %+v", safeRep)
	}

	skewRep, err := VerifyLeaseAndFencingTimers(LeaseFencingProtocolSpec{
		Preset: "premature_failover_clock_skew_overlap",
	})
	if err != nil {
		t.Fatalf("premature_failover_clock_skew_overlap: %v", err)
	}
	if skewRep.GateAllowed || skewRep.SplitBrainFree || !skewRep.TraceReplayVerified || skewRep.Verdict != "UNSAFE_SPLIT_BRAIN_WITNESS" {
		t.Fatalf("expected replay-verified UNSAFE_SPLIT_BRAIN_WITNESS, got %+v", skewRep)
	}

	slaRep, err := VerifyLeaseAndFencingTimers(LeaseFencingProtocolSpec{
		Preset: "grace_drain_sla_breach",
	})
	if err != nil {
		t.Fatalf("grace_drain_sla_breach: %v", err)
	}
	if slaRep.GateAllowed || !slaRep.TraceReplayVerified || slaRep.Verdict != "UNSAFE_SLA_DEADLINE_BREACH" {
		t.Fatalf("expected replay-verified UNSAFE_SLA_DEADLINE_BREACH, got %+v", slaRep)
	}
}
