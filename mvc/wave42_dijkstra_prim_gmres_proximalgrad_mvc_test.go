package mvc

import (
	"testing"

	"github.com/ericsonweah/rawgo/primitives/dijkstra"
	"github.com/ericsonweah/rawgo/primitives/gmres"
	"github.com/ericsonweah/rawgo/primitives/prim"
	"github.com/ericsonweah/rawgo/primitives/proximalgrad"
)

func TestWave42MVCComposition(t *testing.T) {
	bundle, err := VerifyWave42Assurance(
		dijkstra.PresetDijkstraSpec("certified_dijkstra_arborescence_optimal", "mvc-dijkstra"),
		prim.PresetPrimSpec("certified_prim_cut_bottleneck_optimal", "mvc-prim"),
		gmres.PresetGMRESSpec("certified_gmres_arnoldi_non_symmetric", "mvc-gmres"),
		proximalgrad.PresetProximalGradSpec("certified_fista_sparse_pruning_optimal", "mvc-proximalgrad"),
	)
	if err != nil {
		t.Fatalf("VerifyWave42Assurance failed: %v", err)
	}
	if !bundle.AllPassed {
		t.Fatalf("expected AllPassed=true, got %+v", bundle)
	}
}
