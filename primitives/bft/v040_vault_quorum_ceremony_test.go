package bft

import (
	"slices"
	"testing"
)

func TestBFTCeremonyLedgerEquivocationSlashingAnd2fPlus1Finalize(t *testing.T) {
	ledger := NewBFTCeremonyLedger("test-bft-ceremony-secret")
	validators := []string{"bft-iad-1", "bft-fra-2", "bft-nrt-3", "bft-sfo-4"}

	seal, slash, err := ledger.FinalizeCeremonyTranscript(
		"org_acme",
		"cer_01",
		validators,
		validators,
		"bft-sfo-4", // simulate Byzantine double-sign equivocation on validator 4!
		map[string]any{"derived_fp": "abc123", "threshold": "3-of-4"},
	)
	if err != nil {
		t.Fatalf("FinalizeCeremonyTranscript failed: %v", err)
	}
	if slash == nil || slash.ValidatorID != "bft-sfo-4" {
		t.Fatalf("expected equivocation slash proof for bft-sfo-4, got %+v", slash)
	}
	if !seal.Finalized || seal.PrepareQC == nil || seal.CommitQC == nil || len(seal.CommitQC.Signers) < 3 {
		t.Fatalf("expected 3-of-4 PrepareQC + CommitQC finalization despite 1 Byzantine node: %+v", seal)
	}
	if !slices.Contains(seal.SlashedNodes, "bft-sfo-4") {
		t.Fatalf("expected bft-sfo-4 listed in SlashedNodes: %v", seal.SlashedNodes)
	}
}
