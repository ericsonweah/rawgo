package main

import "testing"

func TestLSMShowcase(t *testing.T) {
	sum, err := runLSMShowcase(t.TempDir())
	if err != nil {
		t.Fatalf("runLSMShowcase: %v", err)
	}
	if sum.Stats.CompactionsTotal == 0 || sum.PrefixMatches != 10 {
		t.Fatalf("expected compactions > 0 and prefix_matches=10, got %+v", sum)
	}
	if !sum.SnapshotIsolated {
		t.Fatalf("expected MVCC Snapshot isolation across compaction, got %+v", sum)
	}
	if !sum.TornTailTrimmed || !sum.ManifestValid || sum.HTTPStatus != 200 {
		t.Fatalf("expected torn-tail recovery, valid MANIFEST/SSTable CRCs, and HTTP 200, got %+v", sum)
	}
}
