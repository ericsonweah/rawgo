package raft

import (
	"errors"
	"testing"
)

func TestBFTQuorumGuardInRaft(t *testing.T) {
	guard, err := NewBFTQuorumGuard([]string{"peer-1", "peer-2", "peer-3", "peer-4"}, "raft-bft-secret")
	if err != nil {
		t.Fatalf("NewBFTQuorumGuard failed: %v", err)
	}
	honestEntry := LogEntry{
		Term:    2,
		Index:   10,
		Type:    EntryCommand,
		Key:     "balance:alice",
		Command: []byte("set:5000"),
	}
	forgedEntry := LogEntry{
		Term:    2,
		Index:   10,
		Type:    EntryCommand,
		Key:     "balance:alice",
		Command: []byte("set:999999"),
	}

	// peer-4 votes for honestEntry, then equivocates on forgedEntry -> slashed
	if _, _, err := guard.RecordVote("peer-4", honestEntry); err != nil {
		t.Fatalf("peer-4 first vote failed: %v", err)
	}
	_, ev, err := guard.RecordVote("peer-4", forgedEntry)
	if !errors.Is(err, ErrBFTEquivocation) || ev == nil || ev.PeerID != "peer-4" {
		t.Fatalf("expected ErrBFTEquivocation for peer-4, got err=%v ev=%+v", err, ev)
	}

	// Honest peers peer-1, peer-2, peer-3 reach 2f+1 = 3 quorum
	var qc *BFTLogQuorumCertificate
	for _, p := range []string{"peer-1", "peer-2", "peer-3"} {
		cert, _, err := guard.RecordVote(p, honestEntry)
		if err != nil {
			t.Fatalf("RecordVote for %s failed: %v", p, err)
		}
		if cert != nil {
			qc = cert
		}
	}
	if qc == nil || len(qc.Signers) != 3 {
		t.Fatalf("expected 3-signer BFTLogQuorumCertificate, got %+v", qc)
	}
}
