package mvc

import (
	"testing"

	"github.com/ericsonweah/rawgo/primitives/gaussjacobi"
	"github.com/ericsonweah/rawgo/primitives/heavyedgepath"
	"github.com/ericsonweah/rawgo/primitives/karkkainensanders"
	"github.com/ericsonweah/rawgo/primitives/simonstrings"
)

func TestWave66MVCComposition(t *testing.T) {
	bundle, err := VerifyWave66Assurance(
		simonstrings.PresetSimonSpec("certified_simon_sparse_automaton_clean", "mvc-simonstrings-484"),
		heavyedgepath.PresetHeavyEdgeSpec("certified_heavy_light_sleator_tarjan_optimal", "mvc-heavyedgepath-485"),
		karkkainensanders.PresetKarkkainenSandersSpec("certified_dc7_karkkainen_sanders_clean", "mvc-dc7-486"),
		gaussjacobi.PresetGaussJacobiSpec("certified_gauss_jacobi_beta_optimal", "mvc-gaussjacobi-487"),
	)
	if err != nil {
		t.Fatalf("VerifyWave66Assurance failed: %v", err)
	}
	if !bundle.AllPassed {
		t.Fatalf("expected AllPassed=true, got %+v", bundle)
	}
	if !bundle.SimonStrings.SparseBackEdgeBoundMOK || !bundle.HeavyEdgePath.LightEdgeLogBoundOK || !bundle.KarkkainenSanders.DifferenceCoverMod7ValidOK || !bundle.GaussJacobi.MomentExact2NMinus1OK {
		t.Fatalf("expected all Wave 66 mathematical invariants verified, got si=%+v he=%+v ks=%+v gj=%+v",
			bundle.SimonStrings, bundle.HeavyEdgePath, bundle.KarkkainenSanders, bundle.GaussJacobi)
	}
}
