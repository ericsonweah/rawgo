package bft

import "testing"

func TestFormalQuorumIntersectionAndHotStuffMultiViewSafety(t *testing.T) {
	// 1. Quorum Intersection Theorem: n=4, f=1, q=3 => |Q1 cap Q2| >= 2 >= f+1 (SAFE!)
	certSafe, err := ProveQuorumIntersectionTheorem(4, 1, 3)
	if err != nil {
		t.Fatalf("ProveQuorumIntersectionTheorem(4,1,3) failed: %v", err)
	}
	if !certSafe.HonestIntersectionGuaranteed || certSafe.MinPairwiseOverlap != 2 || certSafe.MinHonestOverlap != 1 || certSafe.CheckedQuorumPairs != 16 {
		t.Fatalf("unexpected (4,1,3) quorum certificate: %+v", certSafe)
	}

	//Sharpness: n=4, f=2, q=3 => |Q1 cap Q2| >= 2 <= f (0 guaranteed honest overlap -> split-brain witness!)
	certUnsafe, err := ProveQuorumIntersectionTheorem(4, 2, 3)
	if err != nil {
		t.Fatalf("ProveQuorumIntersectionTheorem(4,2,3) failed: %v", err)
	}
	if certUnsafe.HonestIntersectionGuaranteed || len(certUnsafe.SplitBrainWitnessQuorumA) != 3 {
		t.Fatalf("expected HonestIntersectionGuaranteed=false with witness on (4,2,3), got %+v", certUnsafe)
	}

	// 2. Exhaustive Multi-View HotStuff LockedQC Asynchronous Model Checking:
	//    Case A: n=4, actualFaults=1 <= f=1 across 3 views => Agreement & LockedQC monotonicity hold across 100% of reachable states!
	mcSafe, err := VerifyHotStuffLockedQCSafety(4, 1, 3)
	if err != nil {
		t.Fatalf("VerifyHotStuffLockedQCSafety(4,1,3) failed: %v", err)
	}
	if !mcSafe.CrossViewAgreementVerified || !mcSafe.LockedQCMonotonicityVerified || mcSafe.FinalizedSingleBranchStates == 0 {
		t.Fatalf("expected 100%% cross-view agreement when actualFaults=1 <= f=1, got %+v", mcSafe)
	}

	//    Case B: n=4, actualFaults=2 > f=1 across 2 views => Model checker finds concrete multi-view split-brain trace!
	mcSplit, err := VerifyHotStuffLockedQCSafety(4, 2, 2)
	if err != nil {
		t.Fatalf("VerifyHotStuffLockedQCSafety(4,2,2) failed: %v", err)
	}
	if mcSplit.CrossViewAgreementVerified || len(mcSplit.SplitBrainTrace) < 2 {
		t.Fatalf("expected multi-step split-brain trace when actualFaults=2 > f=1, got %+v", mcSplit)
	}
}

func TestAccountableSafetyForkForensicsExtractsFPlusOneCulprits(t *testing.T) {
	validators := []string{"val-0", "val-1", "val-2", "val-3"}
	engA, err := NewEngine(validators, "shared-forensic-secret")
	if err != nil {
		t.Fatalf("NewEngine A: %v", err)
	}
	engB, err := NewEngine(validators, "shared-forensic-secret")
	if err != nil {
		t.Fatalf("NewEngine B: %v", err)
	}

	// Suppose f_actual = 2 validators (val-2 and val-3) collude across two partitioned quorums:
	// Partition A = {val-0, val-2, val-3} signs "block-alpha"
	// Partition B = {val-1, val-2, val-3} signs "block-beta"
	var qcA, qcB *QuorumCertificate
	for _, vID := range []string{"val-0", "val-2", "val-3"} {
		qc, _, err := engA.CastVote(vID, PhasePrepare, 0, 1, "block-alpha")
		if err != nil {
			t.Fatalf("engA vote %s: %v", vID, err)
		}
		if qc != nil {
			qcA = qc
		}
	}
	for _, vID := range []string{"val-1", "val-2", "val-3"} {
		qc, _, err := engB.CastVote(vID, PhasePrepare, 0, 1, "block-beta")
		if err != nil {
			t.Fatalf("engB vote %s: %v", vID, err)
		}
		if qc != nil {
			qcB = qc
		}
	}

	ev, err := engA.ExtractAccountableForkEvidence(qcA, qcB)
	if err != nil {
		t.Fatalf("ExtractAccountableForkEvidence failed: %v", err)
	}
	if !ev.CryptographicallyValid || !ev.ExceedsByzantineBudgetF || len(ev.CulpritValidators) != 2 {
		t.Fatalf("expected >= f+1 = 2 cryptographically proven culprits (val-2, val-3), got %+v", ev)
	}
	if ev.CulpritValidators[0] != "val-2" || ev.CulpritValidators[1] != "val-3" {
		t.Fatalf("unexpected culprit set: %v", ev.CulpritValidators)
	}
}

func BenchmarkVerifyHotStuffLockedQCSafety(b *testing.B) {
	for i := 0; i < b.N; i++ {
		if _, err := VerifyHotStuffLockedQCSafety(4, 1, 3); err != nil {
			b.Fatal(err)
		}
	}
}
