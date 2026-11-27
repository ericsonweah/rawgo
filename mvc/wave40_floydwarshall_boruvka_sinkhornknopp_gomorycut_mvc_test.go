package mvc

import (
	"testing"

	"github.com/ericsonweah/rawgo/primitives/boruvka"
	"github.com/ericsonweah/rawgo/primitives/floydwarshall"
	"github.com/ericsonweah/rawgo/primitives/gomorycut"
	"github.com/ericsonweah/rawgo/primitives/sinkhornknopp"
)

func TestWave40MVCComposition(t *testing.T) {
	bundle, err := VerifyWave40Assurance(
		floydwarshall.PresetFloydWarshallSpec("certified_floyd_warshall_all_pairs_metric", "mvc-floydwarshall"),
		boruvka.PresetBoruvkaSpec("certified_boruvka_mst_cut_optimal", "mvc-boruvka"),
		sinkhornknopp.PresetSinkhornKnoppSpec("certified_sinkhorn_marginals_balanced", "mvc-sinkhornknopp"),
		gomorycut.PresetGomoryCutSpec("certified_gomory_integral_optimum", "mvc-gomorycut"),
	)
	if err != nil {
		t.Fatalf("VerifyWave40Assurance failed: %v", err)
	}
	if !bundle.AllPassed {
		t.Fatalf("expected AllPassed=true, got %+v", bundle)
	}
}
