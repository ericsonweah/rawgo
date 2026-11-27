package mvc

import (
	"testing"

	"github.com/ericsonweah/rawgo/primitives/berryravindran"
	"github.com/ericsonweah/rawgo/primitives/floaterhormann"
	"github.com/ericsonweah/rawgo/primitives/gusfield"
	"github.com/ericsonweah/rawgo/primitives/kolpakovkucherov"
)

func TestWave71MVCComposition(t *testing.T) {
	bundle, err := VerifyWave71Assurance(
		berryravindran.PresetBerryRavindranSpec("certified_berryravindran_clean", "mvc-br-505"),
		gusfield.PresetGusfieldSpec("certified_gusfield_allpairs_resilient", "mvc-gf-506"),
		kolpakovkucherov.PresetKolpakovSpec("certified_kolpakov_runs_clean", "mvc-kk-507"),
		floaterhormann.PresetFloaterHormannSpec("certified_floaterhormann_polefree_optimal", "mvc-fh-508"),
	)
	if err != nil {
		t.Fatalf("VerifyWave71Assurance failed: %v", err)
	}
	if !bundle.AllPassed || bundle.HighestOrdinal != 508 {
		t.Fatalf("expected AllPassed=true and HighestOrdinal=508, got %+v", bundle)
	}
}
