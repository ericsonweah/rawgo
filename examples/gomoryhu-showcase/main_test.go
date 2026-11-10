package main

import "testing"

func TestGomoryHuShowcase(t *testing.T) {
	res, err := runDemo()
	if err != nil {
		t.Fatalf("runDemo failed: %v", err)
	}
	if !res.AllPairsCutExactMatchVerified || !res.UltrametricInequalityVerified || res.GlobalMinCut != 11 {
		t.Fatalf("unexpected Gomory-Hu showcase result: %+v", res)
	}
}
