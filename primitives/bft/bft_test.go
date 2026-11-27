package bft

import (
	"errors"
	"testing"
)

func TestBFTThreePhaseQuorumEquivocationSlashingAndViewChange(t *testing.T) {
	validators := []string{"val-0", "val-1", "val-2", "val-3"}
	eng, err := NewEngine(validators, "cluster-hmac-secret-2026")
	if err != nil {
		t.Fatalf("NewEngine failed: %v", err)
	}
	if eng.FaultTolerance() != 1 || eng.QuorumSize() != 3 {
		t.Fatalf("expected f=1, quorum=3, got f=%d, quorum=%d", eng.FaultTolerance(), eng.QuorumSize())
	}
	if eng.CurrentLeader() != "val-0" {
		t.Fatalf("expected initial leader val-0, got %s", eng.CurrentLeader())
	}

	// Non-leader proposal must fail
	if _, err := eng.ProposeBlock("val-1", []byte("illegal-proposal")); !errors.Is(err, ErrNotViewLeader) {
		t.Fatalf("expected ErrNotViewLeader, got %v", err)
	}

	// Primary leader val-0 proposes block at view 0, height 1
	prop, err := eng.ProposeBlock("val-0", []byte("tx-batch-001"))
	if err != nil {
		t.Fatalf("ProposeBlock failed: %v", err)
	}

	// Commit before PrepareQC must fail
	if _, _, err := eng.CastVote("val-0", PhaseCommit, 0, 1, prop.BlockHash); !errors.Is(err, ErrPrepareQCRequired) {
		t.Fatalf("expected ErrPrepareQCRequired, got %v", err)
	}

	// val-3 casts a valid PREPARE vote, then double-signs a conflicting block hash -> slashed!
	if _, _, err := eng.CastVote("val-3", PhasePrepare, 0, 1, prop.BlockHash); err != nil {
		t.Fatalf("val-3 first vote failed: %v", err)
	}
	_, slashProof, err := eng.CastVote("val-3", PhasePrepare, 0, 1, "forged-conflicting-block-hash")
	if !errors.Is(err, ErrEquivocationDetected) || slashProof == nil || slashProof.ValidatorID != "val-3" {
		t.Fatalf("expected ErrEquivocationDetected and slashProof for val-3, got err=%v proof=%+v", err, slashProof)
	}

	// Slashed validator val-3 can no longer vote
	if _, _, err := eng.CastVote("val-3", PhasePrepare, 0, 1, prop.BlockHash); !errors.Is(err, ErrValidatorSlashed) {
		t.Fatalf("expected ErrValidatorSlashed, got %v", err)
	}

	// Honest validators val-0, val-1, val-2 (2f+1 = 3) form PrepareQC
	var prepQC *QuorumCertificate
	for _, vID := range []string{"val-0", "val-1", "val-2"} {
		qc, _, err := eng.CastVote(vID, PhasePrepare, 0, 1, prop.BlockHash)
		if err != nil {
			t.Fatalf("PREPARE vote by %s failed: %v", vID, err)
		}
		if qc != nil {
			prepQC = qc
		}
	}
	if prepQC == nil || len(prepQC.Signers) != 3 {
		t.Fatalf("expected 3-signer PrepareQC, got %+v", prepQC)
	}
	if err := eng.VerifyQuorumCertificate(prepQC); err != nil {
		t.Fatalf("VerifyQuorumCertificate(prepQC) failed: %v", err)
	}

	// Honest validators val-0, val-1, val-2 form CommitQC and finalize height 1
	var commitQC *QuorumCertificate
	for _, vID := range []string{"val-0", "val-1", "val-2"} {
		qc, _, err := eng.CastVote(vID, PhaseCommit, 0, 1, prop.BlockHash)
		if err != nil {
			t.Fatalf("COMMIT vote by %s failed: %v", vID, err)
		}
		if qc != nil {
			commitQC = qc
		}
	}
	if commitQC == nil || len(eng.FinalizedBlocks()) != 1 {
		t.Fatalf("expected finalized block after 3 COMMIT votes, got qc=%+v blocks=%d", commitQC, len(eng.FinalizedBlocks()))
	}

	// Trigger view change to view 1 across 3 honest validators -> leader rotates to val-1
	var vcc *ViewChangeCertificate
	for _, vID := range []string{"val-0", "val-1", "val-2"} {
		cert, err := eng.TriggerViewChange(vID, 1, "leader-timeout")
		if err != nil {
			t.Fatalf("TriggerViewChange by %s failed: %v", vID, err)
		}
		if cert != nil {
			vcc = cert
		}
	}
	if vcc == nil || vcc.NewLeader != "val-1" || eng.CurrentLeader() != "val-1" {
		t.Fatalf("expected leader rotation to val-1 at view 1, got %+v", vcc)
	}
}
