package main

import "testing"

func TestBuildSummary(t *testing.T) {
	s, err := BuildSummary()
	if err != nil {
		t.Fatalf("BuildSummary failed: %v", err)
	}
	if !s.SafeArbiter.Safe || s.SafeArbiter.PropertyAloneInductive || !s.SafeArbiter.InitiationVerified || !s.SafeArbiter.ConsecutionVerified || !s.SafeArbiter.SafetyEntailmentVerified {
		t.Fatalf("unexpected safe arbiter result: %+v", s.SafeArbiter)
	}
	if s.BuggyArbiter.Safe || !s.BuggyArbiter.CounterexampleVerified || len(s.BuggyArbiter.Counterexample) < 4 {
		t.Fatalf("unexpected buggy arbiter result: %+v", s.BuggyArbiter)
	}
}
