package mvc

import (
	"testing"

	"github.com/ericsonweah/rawgo/primitives/idrs"
	"github.com/ericsonweah/rawgo/primitives/kirkpatrickseidel"
	"github.com/ericsonweah/rawgo/primitives/ridderroot"
	"github.com/ericsonweah/rawgo/primitives/tarjanlca"
)

func TestWave51MVCComposition(t *testing.T) {
	bundle, err := VerifyWave51Assurance(
		tarjanlca.PresetTarjanLCASpec("certified_tarjan_offline_lca_blast_contained", "mvc-tarjan-lca"),
		kirkpatrickseidel.PresetKirkpatrickSeidelSpec("certified_kirkpatrick_seidel_bridge_safe", "mvc-ks-bridge"),
		idrs.PresetIDRSSpec("certified_idrs_sonneveld_subspace_converged", "mvc-idrs"),
		ridderroot.PresetRidderRootSpec("certified_ridders_exponential_bracket_optimal", "mvc-ridders"),
	)
	if err != nil {
		t.Fatalf("VerifyWave51Assurance failed: %v", err)
	}
	if !bundle.AllPassed {
		t.Fatalf("expected AllPassed=true, got %+v", bundle)
	}
}
