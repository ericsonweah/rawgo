package mvc

import (
	"testing"

	"github.com/ericsonweah/rawgo/primitives/blackwell"
	"github.com/ericsonweah/rawgo/primitives/convexhull"
	"github.com/ericsonweah/rawgo/primitives/intervalode"
	"github.com/ericsonweah/rawgo/primitives/meanpayoff"
)

func TestWave33MVCComposition(t *testing.T) {
	bundle, err := VerifyWave33Assurance(
		meanpayoff.PresetMeanPayoffSpec("certified_zwick_paterson_throughput_floor", "mvc-mpg"),
		intervalode.PresetIntervalODESpec("certified_lohner_qr_thermal_safe_tube", "mvc-ode"),
		blackwell.PresetBlackwellSpec("certified_blackwell_polytope_interior", "mvc-bkw"),
		convexhull.PresetConvexHullSpec("certified_interior_pareto_hull_envelope", "mvc-cvh"),
	)
	if err != nil {
		t.Fatalf("VerifyWave33Assurance failed: %v", err)
	}
	if !bundle.AllPassed {
		t.Fatalf("expected AllPassed=true, got %+v", bundle)
	}
}
