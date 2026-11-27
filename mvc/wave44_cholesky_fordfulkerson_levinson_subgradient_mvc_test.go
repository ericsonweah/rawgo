package mvc

import (
	"testing"

	"github.com/ericsonweah/rawgo/primitives/cholesky"
	"github.com/ericsonweah/rawgo/primitives/fordfulkerson"
	"github.com/ericsonweah/rawgo/primitives/levinson"
	"github.com/ericsonweah/rawgo/primitives/subgradient"
)

func TestWave44MVCComposition(t *testing.T) {
	bundle, err := VerifyWave44Assurance(
		cholesky.PresetCholeskySpec("certified_cholesky_spd_inertia_positive", "mvc-cholesky"),
		fordfulkerson.PresetFordFulkersonSpec("certified_scaling_maxflow_surplus", "mvc-fordfulkerson"),
		levinson.PresetLevinsonSpec("certified_levinson_schur_minimum_phase", "mvc-levinson"),
		subgradient.PresetSubgradientSpec("certified_polyak_subgradient_optimal", "mvc-subgradient"),
	)
	if err != nil {
		t.Fatalf("VerifyWave44Assurance failed: %v", err)
	}
	if !bundle.AllPassed {
		t.Fatalf("expected AllPassed=true, got %+v", bundle)
	}
}
