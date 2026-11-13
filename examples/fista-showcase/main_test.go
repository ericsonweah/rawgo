package main

import (
	"testing"

	"github.com/ericsonweah/rawgo/primitives/fista"
)

func TestFISTAShowcase(t *testing.T) {
	res, err := fista.Solve(fista.BuildCorrelatedLassoFISTABenchmark())
	if err != nil || !res.SubdifferentialKKTVerified || !res.AccelerationOverISTAVerified {
		t.Fatalf("fista showcase failed: err=%v res=%+v", err, res)
	}
}
