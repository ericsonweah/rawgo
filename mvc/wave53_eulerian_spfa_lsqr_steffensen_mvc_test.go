package mvc

import (
	"testing"

	"github.com/ericsonweah/rawgo/primitives/eulerian"
	"github.com/ericsonweah/rawgo/primitives/lsqr"
	"github.com/ericsonweah/rawgo/primitives/spfa"
	"github.com/ericsonweah/rawgo/primitives/steffensen"
)

func TestWave53MVCComposition(t *testing.T) {
	bundle, err := VerifyWave53Assurance(
		eulerian.PresetEulerianSpec("certified_hierholzer_closed_eulerian_ring", "mvc-eulerian"),
		spfa.PresetSPFASpec("certified_spfa_slf_lll_peering_optimal", "mvc-spfa"),
		lsqr.PresetLSQRSpec("certified_lsqr_golub_kahan_damped_optimal", "mvc-lsqr"),
		steffensen.PresetSteffensenSpec("certified_steffensen_aitken_quadratic_optimal", "mvc-steffensen"),
	)
	if err != nil {
		t.Fatalf("VerifyWave53Assurance failed: %v", err)
	}
	if !bundle.AllPassed {
		t.Fatalf("expected AllPassed=true, got %+v", bundle)
	}
}
