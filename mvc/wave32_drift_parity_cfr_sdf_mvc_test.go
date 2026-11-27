package mvc

import (
	"testing"

	"github.com/ericsonweah/rawgo/primitives/cfrregret"
	"github.com/ericsonweah/rawgo/primitives/driftpenalty"
	"github.com/ericsonweah/rawgo/primitives/paritygame"
	"github.com/ericsonweah/rawgo/primitives/sdfdataflow"
)

func TestWave32MVCComposition(t *testing.T) {
	bundle, err := VerifyWave32Assurance(
		driftpenalty.PresetDriftPenaltySpec("certified_slater_lyapunov_v_balanced", "mvc-dpp"),
		paritygame.PresetParityGameSpec("certified_omega_liveness_winning_controller", "mvc-pg"),
		cfrregret.PresetCFRRegretSpec("certified_honeytoken_cfr_nash_shield", "mvc-cfr"),
		sdfdataflow.PresetSDFDataflowSpec("certified_consistent_pass_bounded_buffers", "mvc-sdf"),
	)
	if err != nil {
		t.Fatalf("VerifyWave32Assurance failed: %v", err)
	}
	if !bundle.AllPassed {
		t.Fatalf("expected AllPassed=true, got %+v", bundle)
	}
}
