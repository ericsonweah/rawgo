package mvc

import (
	"testing"

	"github.com/ericsonweah/rawgo/primitives/crochemoreperrin"
	"github.com/ericsonweah/rawgo/primitives/eulertourtree"
	"github.com/ericsonweah/rawgo/primitives/gausshermite"
	"github.com/ericsonweah/rawgo/primitives/manbermyers"
)

func TestWave65MVCComposition(t *testing.T) {
	bundle, err := VerifyWave65Assurance(
		crochemoreperrin.PresetCrochemorePerrinSpec("certified_crochemore_perrin_twoway_clean", "mvc-crochemoreperrin-480"),
		eulertourtree.PresetEulerTourSpec("certified_euler_tour_henzinger_king_optimal", "mvc-eulertourtree"),
		manbermyers.PresetManberMyersSpec("certified_manber_myers_bucket_lcp_clean", "mvc-manbermyers"),
		gausshermite.PresetGaussHermiteSpec("certified_gauss_hermite_shock_optimal", "mvc-gausshermite-483"),
	)
	if err != nil {
		t.Fatalf("VerifyWave65Assurance failed: %v", err)
	}
	if !bundle.AllPassed {
		t.Fatalf("expected AllPassed=true, got %+v", bundle)
	}
	if !bundle.CrochemorePerrin.CriticalFactTheoremOK || !bundle.EulerTourTree.TourLength3KMinus2OK || !bundle.ManberMyers.LCPAccelIntervalExactOK || !bundle.GaussHermite.MomentExact2NMinus1OK {
		t.Fatalf("expected all Wave 65 mathematical invariants verified, got cp=%+v et=%+v mm=%+v gh=%+v",
			bundle.CrochemorePerrin, bundle.EulerTourTree, bundle.ManberMyers, bundle.GaussHermite)
	}
}
