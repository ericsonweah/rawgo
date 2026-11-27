package mvc

import (
	"testing"

	"github.com/ericsonweah/rawgo/primitives/galilseiferas"
	"github.com/ericsonweah/rawgo/primitives/gaussradau"
	"github.com/ericsonweah/rawgo/primitives/scapegoattree"
	"github.com/ericsonweah/rawgo/primitives/ukkonenlcp"
)

func TestWave62MVCComposition(t *testing.T) {
	bundle, err := VerifyWave62Assurance(
		galilseiferas.PresetGalilSeiferasSpec("certified_galil_seiferas_constant_space_clean", "mvc-galilseiferas"),
		scapegoattree.PresetScapegoatSpec("certified_scapegoat_alpha_balanced_optimal", "mvc-scapegoattree"),
		ukkonenlcp.PresetUkkonenLCPSpec("certified_ukkonenlcp_phi_conservation_clean", "mvc-ukkonenlcp"),
		gaussradau.PresetGaussRadauSpec("certified_gauss_radau_left_pinned_optimal", "mvc-gaussradau"),
	)
	if err != nil {
		t.Fatalf("VerifyWave62Assurance failed: %v", err)
	}
	if !bundle.AllPassed {
		t.Fatalf("expected AllPassed=true, got %+v", bundle)
	}
	if !bundle.GalilSeiferas.FourPowerFreeSuffixOK || !bundle.ScapegoatTree.AlphaHeightBoundOK || !bundle.UkkonenLCP.SuffixLinkConservationOK || !bundle.GaussRadau.Degree4And8ExactOK {
		t.Fatalf("expected all Wave 62 mathematical invariants verified, got gs=%+v sg=%+v uk=%+v gr=%+v",
			bundle.GalilSeiferas, bundle.ScapegoatTree, bundle.UkkonenLCP, bundle.GaussRadau)
	}
}
