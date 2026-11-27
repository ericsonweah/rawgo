package mvc

import (
	"testing"

	"github.com/ericsonweah/rawgo/primitives/apostolico"
	"github.com/ericsonweah/rawgo/primitives/dc3skew"
	"github.com/ericsonweah/rawgo/primitives/filonquad"
	"github.com/ericsonweah/rawgo/primitives/wbtree"
)

func TestWave63MVCComposition(t *testing.T) {
	bundle, err := VerifyWave63Assurance(
		apostolico.PresetApostolicoSpec("certified_apostolico_three_halves_clean", "mvc-apostolico"),
		wbtree.PresetWBTreeSpec("certified_wbtree_delta3_gamma2_optimal", "mvc-wbtree"),
		dc3skew.PresetDC3SkewSpec("certified_dc3_skew_mod3_linear_clean", "mvc-dc3skew"),
		filonquad.PresetFilonQuadSpec("certified_filon_oscillatory_optimal", "mvc-filonquad-475"),
	)
	if err != nil {
		t.Fatalf("VerifyWave63Assurance failed: %v", err)
	}
	if !bundle.AllPassed {
		t.Fatalf("expected AllPassed=true, got %+v", bundle)
	}
	if !bundle.Apostolico.ThreeHalvesNBoundOK || !bundle.WBTree.RankSelectBijectionOK || !bundle.DC3Skew.CoverMod3PartitionOK || !bundle.FilonQuad.HighFreqQuadraticExactOK {
		t.Fatalf("expected all Wave 63 mathematical invariants verified, got ap=%+v wb=%+v dc=%+v fq=%+v",
			bundle.Apostolico, bundle.WBTree, bundle.DC3Skew, bundle.FilonQuad)
	}
}
