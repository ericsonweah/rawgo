package mvc

import (
	"testing"

	"github.com/ericsonweah/rawgo/primitives/goldensection"
	"github.com/ericsonweah/rawgo/primitives/kargermincut"
	"github.com/ericsonweah/rawgo/primitives/symmlq"
	"github.com/ericsonweah/rawgo/primitives/tarjanbridge"
)

func TestWave47MVCComposition(t *testing.T) {
	bundle, err := VerifyWave47Assurance(
		tarjanbridge.PresetTarjanBridgeSpec("certified_biconnected_zero_spof_fabric", "mvc-tarjanbridge"),
		kargermincut.PresetKargerMinCutSpec("certified_stoer_wagner_backbone_mincut_safe", "mvc-kargermincut"),
		symmlq.PresetSYMMLQSpec("certified_symmlq_indefinite_lanczos_converged", "mvc-symmlq"),
		goldensection.PresetGoldenSectionSpec("certified_golden_fibonacci_unimodal_optimal", "mvc-goldensection"),
	)
	if err != nil {
		t.Fatalf("VerifyWave47Assurance failed: %v", err)
	}
	if !bundle.AllPassed {
		t.Fatalf("expected AllPassed=true, got %+v", bundle)
	}
}
