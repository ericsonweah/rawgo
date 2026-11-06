package main

import (
	"context"
	"testing"
)

func TestJournalShowcaseEndToEnd(t *testing.T) {
	dir := t.TempDir()
	summary, err := runShowcase(context.Background(), dir)
	if err != nil {
		t.Fatalf("runShowcase failed: %v", err)
	}

	// Alice: +100_00 - 25_00 - 2_00 = 73_00 cents.
	if got := summary.Balances["acct:alice"]; got != 73_00 {
		t.Fatalf("acct:alice balance = %d, want 7300", got)
	}
	// Bob: +50_00 + 25_00 + 10_00 = 85_00 cents.
	if got := summary.Balances["acct:bob"]; got != 85_00 {
		t.Fatalf("acct:bob balance = %d, want 8500", got)
	}
	if summary.ProjectorCheckpointSeq != 6 {
		t.Fatalf("ProjectorCheckpointSeq = %d, want 6", summary.ProjectorCheckpointSeq)
	}
	if summary.AuditRecordsStreamed != 5 || summary.AuditStreamedBytes <= 0 {
		t.Fatalf("unexpected audit stats: count=%d bytes=%d", summary.AuditRecordsStreamed, summary.AuditStreamedBytes)
	}
	if summary.LiveFollowedSeq != 6 {
		t.Fatalf("LiveFollowedSeq = %d, want 6", summary.LiveFollowedSeq)
	}
	// Segment 1 holds records 1..2 because the 2-record atomic batch (3..4) rotated to Segment 2
	// so the batch would not split across segments (MaxSegmentRecords=3).
	if summary.SegmentsReclaimed != 1 || summary.LaggingConsumerGapFrom != 1 || summary.LaggingConsumerGapTo != 2 {
		t.Fatalf("unexpected retention gap summary: %+v", summary)
	}
	if !summary.Verification.Valid || summary.Verification.FirstSeq != 3 || summary.Verification.LastSeq != 6 {
		t.Fatalf("unexpected offline VerificationReport: %+v", summary.Verification)
	}
}
