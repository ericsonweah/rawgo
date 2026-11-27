package merkle

import (
	"errors"
	"fmt"
	"testing"
)

func TestTransparencyGossipConsistencyAndSplitViewDetection(t *testing.T) {
	eng, err := NewTransparencyGossipEngine("rawgocore.release.transparency/v1")
	if err != nil {
		t.Fatalf("NewTransparencyGossipEngine: %v", err)
	}

	for i := 0; i < 7; i++ {
		_, sth, cosigs, err := eng.AppendRecord("release.cutover", fmt.Sprintf("dep_%d", i+1), []byte(fmt.Sprintf("manifest-v%d", i+1)))
		if err != nil {
			t.Fatalf("AppendRecord(%d): %v", i, err)
		}
		if err := VerifySTHSignature(sth); err != nil {
			t.Fatalf("VerifySTHSignature(%d): %v", i, err)
		}
		if len(cosigs) != 3 {
			t.Fatalf("expected 3 witness cosignatures, got %d", len(cosigs))
		}
	}

	// Exhaustively verify RFC 9162 inclusion and consistency proofs across all sizes 1..7.
	for sz := 1; sz <= 7; sz++ {
		for idx := 0; idx < sz; idx++ {
			inc, err := eng.ProveInclusion(idx, sz)
			if err != nil {
				t.Fatalf("ProveInclusion(%d, %d): %v", idx, sz, err)
			}
			if !VerifyInclusion(inc) {
				t.Fatalf("VerifyInclusion failed for idx=%d sz=%d", idx, sz)
			}
		}
		for prev := 0; prev <= sz; prev++ {
			cp, err := eng.ProveConsistency(prev, sz)
			if err != nil {
				t.Fatalf("ProveConsistency(%d, %d): %v", prev, sz, err)
			}
			if !VerifyConsistency(cp) {
				t.Fatalf("VerifyConsistency failed for prev=%d sz=%d", prev, sz)
			}
		}
	}

	// Healthy multi-region witness gossip (including a lagging size=6 checkpoint vs size=7).
	healthyViews, err := eng.BuildRegionalGossipViews(false, nil)
	if err != nil {
		t.Fatalf("BuildRegionalGossipViews(false): %v", err)
	}
	report, err := eng.AuditWitnessGossip(healthyViews, 2)
	if err != nil {
		t.Fatalf("AuditWitnessGossip(healthy) unexpected error: %v", err)
	}
	if report.Verdict != "CONSISTENT_QUORUM" || !report.QuorumSatisfied || report.Equivocation != nil {
		t.Fatalf("unexpected healthy report: %+v", report)
	}
	if report.VerifiedWitnesses != 3 || report.VerifiedConsistencyProofs != 3 {
		t.Fatalf("expected 3 witnesses and 3 pairwise consistency proofs, got %+v", report)
	}

	// Byzantine split-view equivocation drill: compromised operator signs conflicting root at size 7.
	forkedViews, err := eng.BuildRegionalGossipViews(true, nil)
	if err != nil {
		t.Fatalf("BuildRegionalGossipViews(true): %v", err)
	}
	badReport, err := eng.AuditWitnessGossip(forkedViews, 2)
	if !errors.Is(err, ErrSplitViewEquivocation) {
		t.Fatalf("expected ErrSplitViewEquivocation, got %v", err)
	}
	if badReport.Verdict != "SPLIT_VIEW_EQUIVOCATION" || badReport.Equivocation == nil {
		t.Fatalf("expected SPLIT_VIEW_EQUIVOCATION with non-repudiable proof, got %+v", badReport)
	}
	if badReport.Equivocation.ConflictReason != "EQUAL_SIZE_DIVERGENT_ROOT" || badReport.Equivocation.ProofDigestSHA256 == "" {
		t.Fatalf("unexpected equivocation proof details: %+v", badReport.Equivocation)
	}
}
