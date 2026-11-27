package main

import "testing"

func TestPeggerShowcase(t *testing.T) {
	res, err := runShowcase()
	if err != nil {
		t.Fatalf("runShowcase failed: %v", err)
	}
	if !res.Matched || !res.FullInputMatched || res.ConsumedBytes != 12 || !res.LinearBoundVerified {
		t.Fatalf("unexpected showcase result: %+v", res)
	}
}
