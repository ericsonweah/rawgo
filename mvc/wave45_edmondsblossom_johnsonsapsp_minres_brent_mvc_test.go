package mvc

import (
	"testing"

	"github.com/ericsonweah/rawgo/primitives/brent"
	"github.com/ericsonweah/rawgo/primitives/edmondsblossom"
	"github.com/ericsonweah/rawgo/primitives/johnsonsapsp"
	"github.com/ericsonweah/rawgo/primitives/minres"
)

func TestWave45MVCComposition(t *testing.T) {
	bundle, err := VerifyWave45Assurance(
		edmondsblossom.PresetEdmondsBlossomSpec("certified_blossom_perfect_failover_paired", "mvc-edmondsblossom"),
		johnsonsapsp.PresetJohnsonsAPSPSpec("certified_johnson_apsp_potential_balanced", "mvc-johnsonsapsp"),
		minres.PresetMINRESSpec("certified_minres_indefinite_saddle_converged", "mvc-minres"),
		brent.PresetBrentSpec("certified_brent_parabolic_equilibrium_optimal", "mvc-brent"),
	)
	if err != nil {
		t.Fatalf("VerifyWave45Assurance failed: %v", err)
	}
	if !bundle.AllPassed {
		t.Fatalf("expected AllPassed=true, got %+v", bundle)
	}
}
