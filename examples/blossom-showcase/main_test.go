package main

import "testing"

func TestBlossomShowcase(t *testing.T) {
	res, err := runShowcase()
	if err != nil {
		t.Fatalf("runShowcase failed: %v", err)
	}
	if res.Cardinality != 4 || !res.StrongDualityVerified || !res.TutteBergeVerified {
		t.Fatalf("unexpected blossom showcase result: %+v", res)
	}
}
