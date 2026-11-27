package pdr

import "testing"

func TestGuardedProtocolPDRSynthesizesBFTQuorumInvariantAndSplitBrainCEX(t *testing.T) {
	// 1. Safe BFT protocol (n=4, f=1, q=3): !(decided_0 & decided_1) is NOT 1-inductive alone,
	//    and IC3/PDR synthesizes + minimizes an irreducible inductive invariant!
	safeProto := BuildBFTQuorumLockSafeProtocol()
	resSafe, err := ProveProtocolPDR(safeProto)
	if err != nil {
		t.Fatalf("ProveProtocolPDR(safe) failed: %v", err)
	}
	if !resSafe.Safe || resSafe.PropertyAloneInductive {
		t.Fatalf("expected Safe=true with non-1-inductive strengthening, got %+v", resSafe)
	}
	if !resSafe.InitiationVerified || !resSafe.ConsecutionVerified || !resSafe.SafetyEntailmentVerified {
		t.Fatalf("expected SAT-verified inductive invariant certificates, got %+v", resSafe)
	}
	if len(resSafe.MinimalCoreClauses) == 0 || !resSafe.MinimalCoreIrreducible {
		t.Fatalf("expected non-empty irreducible minimal inductive core, got len=%d irred=%v core=%v",
			len(resSafe.MinimalCoreClauses), resSafe.MinimalCoreIrreducible, resSafe.MinimalCoreReadable)
	}

	// 2. Corrupted f=2 >= n/3 BFT protocol (n=4, f=2, q=3): IC3/PDR discovers concrete split-brain trace!
	unsafeProto := BuildBFTSplitBrainUnsafeProtocol()
	resUnsafe, err := ProveProtocolPDR(unsafeProto)
	if err != nil {
		t.Fatalf("ProveProtocolPDR(unsafe) failed: %v", err)
	}
	if resUnsafe.Safe || !resUnsafe.CounterexampleVerified || len(resUnsafe.ActionCounterexample) < 5 {
		t.Fatalf("expected verified multi-step split-brain counterexample when f=2 >= n/3, got %+v", resUnsafe)
	}
	finalStep := resUnsafe.ActionCounterexample[len(resUnsafe.ActionCounterexample)-1]
	if !finalStep.States["decided_0"] || !finalStep.States["decided_1"] {
		t.Fatalf("expected final trace state to violate !(decided_0 & decided_1), got %+v", finalStep)
	}
}

func TestSheeranSinghStalmarckTemporalKInduction(t *testing.T) {
	// Pipelined arbiter requires k >= 3 simple-path temporal induction depth!
	safeSys := BuildPipelinedArbiterSafeBenchmark()
	kRes, err := ProveKInduction(safeSys, 8)
	if err != nil {
		t.Fatalf("ProveKInduction(safe) failed: %v", err)
	}
	if !kRes.Safe || kRes.InductionDepthK < 2 || !kRes.BaseCaseVerified || !kRes.SimplePathStepVerified {
		t.Fatalf("expected k-induction Safe=true at depth k >= 2, got %+v", kRes)
	}

	// Buggy pipelined arbiter is caught in Base Case at k = 4 (5 states: Cycle 0 -> 1 -> 2 -> 3 -> 4)!
	buggySys := BuildBuggyPipelinedArbiterUnsafeBenchmark()
	kBug, err := ProveKInduction(buggySys, 8)
	if err != nil {
		t.Fatalf("ProveKInduction(buggy) failed: %v", err)
	}
	if kBug.Safe || kBug.InductionDepthK != 4 || len(kBug.Counterexample) != 5 {
		t.Fatalf("expected shortest 5-state (k=4) base-case counterexample, got %+v", kBug)
	}
}

func BenchmarkProveBFTQuorumLockProtocolPDR(b *testing.B) {
	proto := BuildBFTQuorumLockSafeProtocol()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := ProveProtocolPDR(proto); err != nil {
			b.Fatal(err)
		}
	}
}
