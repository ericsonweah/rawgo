package main

import (
	"math"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/gp"
)

func TestGPShowcaseEndToEnd(t *testing.T) {
	rep, err := runReport()
	if err != nil {
		t.Fatalf("runReport failed: %v", err)
	}
	rec := rep["recommendation"].(*gp.BayesOptRecommendation)
	if math.Abs(rec.BestEIPoint[0]-1.57) > 1e-6 || rec.BestEIScore <= 0 {
		t.Fatalf("unexpected BayesOpt recommendation: %+v", rec)
	}
}
