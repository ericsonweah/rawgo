package pdr

import "testing"

func TestIC3PDRNonInductiveSafePipelinedArbiterInvariant(t *testing.T) {
	spec := BuildPipelinedArbiterSafeBenchmark()
	res, err := Prove(spec)
	if err != nil {
		t.Fatalf("Prove failed: %v", err)
	}
	if !res.Safe {
		t.Fatalf("expected PipelinedArbiterSafeBenchmark to be proven SAFE, got CEX=%+v", res.Counterexample)
	}
	if res.PropertyAloneInductive {
		t.Fatalf("expected !err_sticky NOT to be 1-step inductive alone so IC3 strengthening is genuinely exercised")
	}
	if len(res.InductiveInvariantClauses) < 3 {
		t.Fatalf("expected strengthened multi-clause inductive invariant (>= 3 clauses), got %v", res.InvariantReadable)
	}
	if !res.InitiationVerified || !res.ConsecutionVerified || !res.SafetyEntailmentVerified {
		t.Fatalf("expected all 3 inductive invariant SAT certificates (Initiation, Consecution, Safety) to hold: %+v", res)
	}
}

func TestIC3PDRMultiCycleCounterexampleDiscovery(t *testing.T) {
	spec := BuildBuggyPipelinedArbiterUnsafeBenchmark()
	res, err := Prove(spec)
	if err != nil {
		t.Fatalf("Prove failed: %v", err)
	}
	if res.Safe {
		t.Fatalf("expected buggy arbiter to be falsified, got Safe=true with inv=%v", res.InvariantReadable)
	}
	// Cycle 0: all 0 --(sel_a=1)--> Cycle 1: gnt_a=1 --(sel_a=1)--> Cycle 2: gnt_a=1,gnt_b=1 -> Cycle 3: s2_a=1,s2_b=1 -> Cycle 4: err_sticky=1!
	if len(res.Counterexample) < 4 || !res.CounterexampleVerified {
		t.Fatalf("expected verified >=4-step multi-cycle counterexample trace, got len=%d verified=%v cex=%+v",
			len(res.Counterexample), res.CounterexampleVerified, res.Counterexample)
	}
}
