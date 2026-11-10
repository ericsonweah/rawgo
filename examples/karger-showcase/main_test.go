package main

import (
	"math"
	"testing"
)

func TestKargerShowcase(t *testing.T) {
	res, err := runShowcase()
	if err != nil {
		t.Fatalf("runShowcase failed: %v", err)
	}
	if math.Abs(res.MinCutWeight-3.0) > 1e-9 || !res.PartitionValidVerified || !res.CutCapacityExactVerified || !res.StoerWagnerMatchVerified {
		t.Fatalf("unexpected karger showcase result: %+v", res)
	}
}
