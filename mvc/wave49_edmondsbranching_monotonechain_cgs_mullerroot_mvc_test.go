package mvc

import (
	"testing"

	"github.com/ericsonweah/rawgo/primitives/cgs"
	"github.com/ericsonweah/rawgo/primitives/edmondsbranching"
	"github.com/ericsonweah/rawgo/primitives/monotonechain"
	"github.com/ericsonweah/rawgo/primitives/mullerroot"
)

func TestWave49MVCComposition(t *testing.T) {
	bundle, err := VerifyWave49Assurance(
		edmondsbranching.PresetEdmondsBranchingSpec("certified_edmonds_arborescence_cycle_contracted", "mvc-edmondsbranching"),
		monotonechain.PresetMonotoneChainSpec("certified_monotone_chain_bichain_safe", "mvc-monotonechain"),
		cgs.PresetCGSSpec("certified_cgs_polynomial_squared_converged", "mvc-cgs"),
		mullerroot.PresetMullerRootSpec("certified_muller_parabolic_superlinear_optimal", "mvc-mullerroot"),
	)
	if err != nil {
		t.Fatalf("VerifyWave49Assurance failed: %v", err)
	}
	if !bundle.AllPassed {
		t.Fatalf("expected AllPassed=true, got %+v", bundle)
	}
}
