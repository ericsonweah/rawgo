package mvc

import (
	"testing"

	"github.com/ericsonweah/rawgo/primitives/astar"
	"github.com/ericsonweah/rawgo/primitives/conjugategrad"
	"github.com/ericsonweah/rawgo/primitives/karmarkar"
	"github.com/ericsonweah/rawgo/primitives/kruskal"
)

func TestWave41MVCComposition(t *testing.T) {
	bundle, err := VerifyWave41Assurance(
		astar.PresetAStarSpec("certified_astar_admissible_consistent", "mvc-astar"),
		kruskal.PresetKruskalSpec("certified_kruskal_matroid_basis_optimal", "mvc-kruskal"),
		conjugategrad.PresetConjugateGradSpec("certified_pcg_krylov_well_conditioned", "mvc-conjugategrad"),
		karmarkar.PresetKarmarkarSpec("certified_karmarkar_central_path_optimal", "mvc-karmarkar"),
	)
	if err != nil {
		t.Fatalf("VerifyWave41Assurance failed: %v", err)
	}
	if !bundle.AllPassed {
		t.Fatalf("expected AllPassed=true, got %+v", bundle)
	}
}
