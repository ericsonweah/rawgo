package timedauto

import "testing"

func TestTimedAutomatonDBMReachabilityAndUnreachableDeadline(t *testing.T) {
	// Timed protocol with 2 clocks: x (request timer) and y (total session timer)
	ta := &TimedAutomaton{
		Clocks: []string{"x", "y"},
		Locations: []Location{
			{Name: "idle"},
			{Name: "waiting", Invariants: []ClockConstraint{{Clock: "x", Op: "<=", Bound: 5}}},
			{Name: "committed"},
			{Name: "timeout_violation"},
		},
		InitialLocation: "idle",
		Edges: []Edge{
			{
				Source: "idle",
				Target: "waiting",
				Action: "send_req",
				Resets: []string{"x", "y"},
			},
			{
				Source: "waiting",
				Target: "committed",
				Action: "recv_ack",
				Guards: []ClockConstraint{
					{Clock: "x", Op: ">=", Bound: 2},
					{Clock: "y", Op: "<=", Bound: 5},
				},
			},
			{
				// Guard x >= 8 conflicts with location "waiting" invariant x <= 5!
				Source: "waiting",
				Target: "timeout_violation",
				Action: "late_ack",
				Guards: []ClockConstraint{
					{Clock: "x", Op: ">=", Bound: 8},
				},
			},
		},
	}

	okRes, err := VerifyTimedReachability(ta, "committed")
	if err != nil {
		t.Fatalf("VerifyTimedReachability(committed) failed: %v", err)
	}
	if !okRes.TargetReachable || len(okRes.WitnessActions) != 2 {
		t.Fatalf("expected 'committed' to be reachable in 2 transitions, got %+v", okRes)
	}

	badRes, err := VerifyTimedReachability(ta, "timeout_violation")
	if err != nil {
		t.Fatalf("VerifyTimedReachability(timeout_violation) failed: %v", err)
	}
	if badRes.TargetReachable {
		t.Fatalf("expected 'timeout_violation' to be unreachable due to invariant x <= 5, got %+v", badRes)
	}
}
