package main

import (
	"testing"

	"github.com/ericsonweah/rawgo/primitives/lattice"
)

func TestLatticeShowcaseEndToEnd(t *testing.T) {
	rep, err := runReport()
	if err != nil {
		t.Fatalf("runReport failed: %v", err)
	}
	lllRes := rep["lll"].(*lattice.LLLResult)
	if !lllRes.SizeReduced || !lllRes.LovaszSatisfied {
		t.Fatalf("expected valid LLL reduction")
	}
	cvpRes := rep["cvp"].(*lattice.CVPResult)
	if !cvpRes.ApproximationOK {
		t.Fatalf("expected Babai CVP approximation OK")
	}
	sisRes := rep["sis"].(*lattice.SISResult)
	if !sisRes.SyndromeZeroMod {
		t.Fatalf("expected SIS collision syndrome zero mod q")
	}
}
