package main

import "testing"

func TestManacherShowcase(t *testing.T) {
	res, err := runShowcase()
	if err != nil {
		t.Fatalf("runShowcase failed: %v", err)
	}
	if !res.CenterRadiiExactVerified || !res.EertreeMultiplicitySumVerified || !res.RichnessBoundVerified || !res.MinPartitionExactVerified {
		t.Fatalf("certificates failed: %+v", res)
	}
}
