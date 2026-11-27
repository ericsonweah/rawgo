package mvc

import (
	"testing"

	"github.com/ericsonweah/rawgo/primitives/dialshortest"
	"github.com/ericsonweah/rawgo/primitives/floydcycle"
	"github.com/ericsonweah/rawgo/primitives/illinoisroot"
	"github.com/ericsonweah/rawgo/primitives/lsmr"
)

func TestWave54MVCComposition(t *testing.T) {
	bundle, err := VerifyWave54Assurance(
		floydcycle.PresetFloydCycleSpec("certified_brent_floyd_steady_heartbeat_orbit", "mvc-floydcycle"),
		dialshortest.PresetDialShortestSpec("certified_dial_modulo_bucket_linear_optimal", "mvc-dialshortest"),
		lsmr.PresetLSMRSpec("certified_lsmr_fong_saunders_monotone_optimal", "mvc-lsmr"),
		illinoisroot.PresetIllinoisRootSpec("certified_illinois_half_retention_optimal", "mvc-illinoisroot"),
	)
	if err != nil {
		t.Fatalf("VerifyWave54Assurance failed: %v", err)
	}
	if !bundle.AllPassed {
		t.Fatalf("expected AllPassed=true, got %+v", bundle)
	}
}
