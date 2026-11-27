package main

import "testing"

func TestLBMShowcase(t *testing.T) {
	res, err := runSummary()
	if err != nil {
		t.Fatalf("runSummary failed: %v", err)
	}
	if res.MeanUx <= 0 || res.MaxAbsVorticity <= 0 || res.MassDrift > 1e-9 {
		t.Fatalf("unexpected LBM summary: %+v", res)
	}
}
