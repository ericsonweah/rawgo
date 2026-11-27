package mvc_test

import (
	"testing"

	"github.com/ericsonweah/rawgo/mvc"
	"github.com/ericsonweah/rawgo/primitives/deolindalyndon"
	"github.com/ericsonweah/rawgo/primitives/kingrao"
	"github.com/ericsonweah/rawgo/primitives/sidiw"
	"github.com/ericsonweah/rawgo/primitives/twoalphabet"
)

func TestWave80MVCComposition(t *testing.T) {
	bundle, err := mvc.VerifyWave80Assurance(
		twoalphabet.PresetTwoAlphabetSpec("clean_ordered_seccomp_stream", "mvc-twa-541"),
		kingrao.PresetKingRaoSpec("designated_game_fabric_optimal", "mvc-krg-542"),
		deolindalyndon.PresetDeolindaLyndonSpec("clean_lyndon_tree_traces", "mvc-dln-543"),
		sidiw.PresetSidiWSpec("sidi_w_asymptotic_equilibrium", "mvc-sdw-544"),
	)
	if err != nil {
		t.Fatalf("VerifyWave80Assurance: %v", err)
	}
	if !bundle.AllPassed || bundle.HighestOrdinal != 544 {
		t.Fatalf("unexpected Wave 80 bundle: %+v", bundle)
	}
}
