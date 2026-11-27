package mvc

import (
	"testing"

	"github.com/ericsonweah/rawgo/primitives/bicg"
	"github.com/ericsonweah/rawgo/primitives/biconnected"
	"github.com/ericsonweah/rawgo/primitives/dekkerroot"
	"github.com/ericsonweah/rawgo/primitives/quickhull"
)

func TestWave52MVCComposition(t *testing.T) {
	bundle, err := VerifyWave52Assurance(
		biconnected.PresetBiconnectedSpec("certified_hopcroft_tarjan_2vertex_mesh", "mvc-bcc"),
		quickhull.PresetQuickhullSpec("certified_quickhull_farthest_apex_safe", "mvc-quickhull"),
		bicg.PresetBiCGSpec("certified_bicg_fletcher_dual_converged", "mvc-bicg"),
		dekkerroot.PresetDekkerRootSpec("certified_dekker_contrapoint_secant_optimal", "mvc-dekker"),
	)
	if err != nil {
		t.Fatalf("VerifyWave52Assurance failed: %v", err)
	}
	if !bundle.AllPassed {
		t.Fatalf("expected AllPassed=true, got %+v", bundle)
	}
}
