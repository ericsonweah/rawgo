package mvc

import (
	"testing"

	"github.com/ericsonweah/rawgo/primitives/crochemore"
	"github.com/ericsonweah/rawgo/primitives/kargerstein"
	"github.com/ericsonweah/rawgo/primitives/remez"
	"github.com/ericsonweah/rawgo/primitives/smithsearch"
)

func TestWave70MVCComposition(t *testing.T) {
	bundle, err := VerifyWave70Assurance(
		smithsearch.PresetSmithSearchSpec("certified_smith_dualstride_clean", "mvc-smith-501"),
		kargerstein.PresetKargerSteinSpec("certified_kargerstein_fastcut_resilient", "mvc-ks-502"),
		crochemore.PresetCrochemoreSpec("certified_crochemore_partition_clean", "mvc-croch-503"),
		remez.PresetRemezSpec("certified_remez_minimax_optimal", "mvc-remez-504"),
	)
	if err != nil {
		t.Fatalf("VerifyWave70Assurance failed: %v", err)
	}
	if !bundle.AllPassed || bundle.HighestOrdinal != 504 {
		t.Fatalf("expected AllPassed=true and HighestOrdinal=504, got %+v", bundle)
	}
}
