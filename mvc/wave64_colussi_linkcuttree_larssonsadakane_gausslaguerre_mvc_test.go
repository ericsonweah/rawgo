package mvc

import (
	"testing"

	"github.com/ericsonweah/rawgo/primitives/colussi"
	"github.com/ericsonweah/rawgo/primitives/gausslaguerre"
	"github.com/ericsonweah/rawgo/primitives/larssonsadakane"
	"github.com/ericsonweah/rawgo/primitives/linkcuttree"
)

func TestWave64MVCComposition(t *testing.T) {
	bundle, err := VerifyWave64Assurance(
		colussi.PresetColussiSpec("certified_colussi_partition_bound_clean", "mvc-colussi"),
		linkcuttree.PresetLinkCutSpec("certified_linkcut_sleator_tarjan_optimal", "mvc-linkcuttree"),
		larssonsadakane.PresetLarssonSadakaneSpec("certified_larsson_sadakane_doubling_clean", "mvc-larssonsadakane"),
		gausslaguerre.PresetGaussLaguerreSpec("certified_gauss_laguerre_tail_optimal", "mvc-gausslaguerre-479"),
	)
	if err != nil {
		t.Fatalf("VerifyWave64Assurance failed: %v", err)
	}
	if !bundle.AllPassed {
		t.Fatalf("expected AllPassed=true, got %+v", bundle)
	}
	if !bundle.Colussi.PartitionBijectionOK || !bundle.LinkCutTree.SplayPathAggExactOK || !bundle.LarssonSadakane.SingletonRunSkipValidOK || !bundle.GaussLaguerre.MomentExact2NMinus1OK {
		t.Fatalf("expected all Wave 64 mathematical invariants verified, got co=%+v lc=%+v ls=%+v gl=%+v",
			bundle.Colussi, bundle.LinkCutTree, bundle.LarssonSadakane, bundle.GaussLaguerre)
	}
}
