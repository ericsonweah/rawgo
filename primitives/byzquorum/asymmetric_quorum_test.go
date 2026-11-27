package byzquorum

import "testing"

func TestVerifyAsymmetricByzantineQuorumPresets(t *testing.T) {
	t.Run("CertifiedMultiRegionB3", func(t *testing.T) {
		rep, err := VerifyAsymmetricByzantineQuorum(PresetAsymmetricQuorumSpec("certified_multi_region_b3_quorum", "prod-b3"))
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rep.Verdict != VerdictCertifiedIntersection || !rep.GateAllowed || rep.MinHonestOverlap < 2 {
			t.Fatalf("expected CERTIFIED with overlap>=2, got %s (overlap=%d)", rep.Verdict, rep.MinHonestOverlap)
		}
	})

	t.Run("FragileSingleHonestBridge", func(t *testing.T) {
		rep, err := VerifyAsymmetricByzantineQuorum(PresetAsymmetricQuorumSpec("fragile_single_honest_bridge", "prod-fragile"))
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rep.Verdict != VerdictWarnFragileOverlap || !rep.GateAllowed || rep.MinHonestOverlap != 1 {
			t.Fatalf("expected WARN_FRAGILE_SINGLE_HONEST_OVERLAP with overlap==1, got %s (overlap=%d)", rep.Verdict, rep.MinHonestOverlap)
		}
	})

	t.Run("SplitBrainDisjointCliquesBlocked", func(t *testing.T) {
		rep, err := VerifyAsymmetricByzantineQuorum(PresetAsymmetricQuorumSpec("split_brain_disjoint_trust_cliques", "prod-split"))
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rep.Verdict != VerdictBlockedSplitBrain || rep.GateAllowed || rep.DisjointOrUnsafePairs == 0 {
			t.Fatalf("expected BLOCKED_SPLIT_BRAIN_DISJOINT_QUORUMS, got %s (unsafe=%d)", rep.Verdict, rep.DisjointOrUnsafePairs)
		}
	})
}
