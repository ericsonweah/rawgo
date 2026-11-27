package vcs

import (
	"testing"
)

func TestComputeCSAMaximalExactMatchAnchorsInVCS(t *testing.T) {
	base := []byte("func Alpha() { return 1 }\nfunc Beta() { return 2 }\n")
	target := []byte("func Beta() { return 2 }\n// inserted comment\nfunc Alpha() { return 1 }\n")

	anchors := ComputeCSAMaximalExactMatchAnchors(base, target, 8)
	if len(anchors) < 2 {
		t.Fatalf("expected at least 2 MEM copy anchors for reordered functions, got %+v", anchors)
	}
	if anchors[0].Length < 20 || anchors[1].Length < 20 {
		t.Fatalf("expected full function-body MEM copy anchors >= 20 bytes, got %+v", anchors)
	}
}
