package mvc

import (
	"testing"

	"github.com/ericsonweah/rawgo/primitives/conjugateresidual"
	"github.com/ericsonweah/rawgo/primitives/frankwolfelp"
	"github.com/ericsonweah/rawgo/primitives/grahamscan"
	"github.com/ericsonweah/rawgo/primitives/kuhnmunkres"
)

func TestWave46MVCComposition(t *testing.T) {
	bundle, err := VerifyWave46Assurance(
		kuhnmunkres.PresetKuhnMunkresSpec("certified_kuhn_munkres_numa_bijection_optimal", "mvc-kuhnmunkres"),
		grahamscan.PresetGrahamScanSpec("certified_graham_hull_pareto_envelope_safe", "mvc-grahamscan"),
		conjugateresidual.PresetConjugateResidualSpec("certified_cr_indefinite_conservation_converged", "mvc-conjugateresidual"),
		frankwolfelp.PresetFrankWolfeLPSpec("certified_frank_wolfe_polytope_optimal", "mvc-frankwolfelp"),
	)
	if err != nil {
		t.Fatalf("VerifyWave46Assurance failed: %v", err)
	}
	if !bundle.AllPassed {
		t.Fatalf("expected AllPassed=true, got %+v", bundle)
	}
}
