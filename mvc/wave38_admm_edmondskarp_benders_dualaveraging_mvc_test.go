package mvc

import (
	"testing"

	"github.com/ericsonweah/rawgo/primitives/admmconvex"
	"github.com/ericsonweah/rawgo/primitives/bendersdecomp"
	"github.com/ericsonweah/rawgo/primitives/dualaveraging"
	"github.com/ericsonweah/rawgo/primitives/edmondskarp"
)

func TestWave38MVCComposition(t *testing.T) {
	bundle, err := VerifyWave38Assurance(
		admmconvex.PresetADMMConvexSpec("certified_admm_consensus_power_optimal", "mvc-admm"),
		edmondskarp.PresetEdmondsKarpSpec("certified_maxflow_mincut_fabric_optimal", "mvc-edmondskarp"),
		bendersdecomp.PresetBendersDecompSpec("certified_benders_stochastic_failover_optimal", "mvc-benders"),
		dualaveraging.PresetDualAveragingSpec("certified_dual_averaging_ergodic_optimal", "mvc-dualaveraging"),
	)
	if err != nil {
		t.Fatalf("VerifyWave38Assurance failed: %v", err)
	}
	if !bundle.AllPassed {
		t.Fatalf("expected AllPassed=true, got %+v", bundle)
	}
}
