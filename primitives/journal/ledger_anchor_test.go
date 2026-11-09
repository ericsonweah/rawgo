package journal

import "testing"

func TestLedgerAnchorRegistry(t *testing.T) {
	reg := NewLedgerAnchorRegistry()
	a1 := reg.AnchorBlock(1, "blk-hash-1", "state-root-1")
	a2 := reg.AnchorBlock(2, "blk-hash-2", "state-root-2")
	if a1.AnchorHash == "" || a2.AnchorHash == "" || a1.AnchorHash == a2.AnchorHash {
		t.Fatalf("unexpected ledger anchors: %+v %+v", a1, a2)
	}
	if len(reg.Anchors()) != 2 {
		t.Fatalf("expected 2 anchors, got %d", len(reg.Anchors()))
	}
}
