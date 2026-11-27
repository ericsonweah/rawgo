package main

import (
	"testing"

	"github.com/ericsonweah/rawgo/primitives/etdrk4"
)

func TestETDRK4ShowcaseBenchmarks(t *testing.T) {
	b, err := etdrk4.Integrate(etdrk4.BuildManufacturedFourthOrderBiharmonicBenchmark())
	if err != nil || !b.CancellationFreeContourOK || !b.FourthOrderConvergenceVerified {
		t.Fatalf("biharmonic showcase failed: err=%v res=%+v", err, b)
	}
	ks, err := etdrk4.Integrate(etdrk4.BuildKuramotoSivashinskyETDRK4Benchmark())
	if err != nil || !ks.CancellationFreeContourOK || !ks.FourthOrderConvergenceVerified {
		t.Fatalf("kuramoto-sivashinsky showcase failed: err=%v res=%+v", err, ks)
	}
}
