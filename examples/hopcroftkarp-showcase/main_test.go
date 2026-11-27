package main

import (
	"testing"

	"github.com/ericsonweah/rawgo/primitives/hopcroftkarp"
)

func TestHopcroftKarpShowcase(t *testing.T) {
	r1, err := hopcroftkarp.Solve(hopcroftkarp.BuildSparseDAEBlockTriangularBenchmark())
	if err != nil || !r1.DMBlockUpperTriangularVerified || len(r1.DulmageMendelsohn.FineSquareBlocks) != 3 {
		t.Fatalf("showcase DAE check failed: err=%v res=%+v", err, r1)
	}
	r2, err := hopcroftkarp.Solve(hopcroftkarp.BuildOverconstrainedHallDeficiencyBenchmark())
	if err != nil || !r2.HallDeficiencyCertificateVerified || r2.HallDeficiency != 1 {
		t.Fatalf("showcase Hall check failed: err=%v res=%+v", err, r2)
	}
}
