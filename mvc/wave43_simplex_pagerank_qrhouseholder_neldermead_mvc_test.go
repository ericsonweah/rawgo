package mvc

import (
	"testing"

	"github.com/ericsonweah/rawgo/primitives/neldermead"
	"github.com/ericsonweah/rawgo/primitives/pagerank"
	"github.com/ericsonweah/rawgo/primitives/qrhouseholder"
	"github.com/ericsonweah/rawgo/primitives/simplex"
)

func TestWave43MVCComposition(t *testing.T) {
	bundle, err := VerifyWave43Assurance(
		simplex.PresetSimplexSpec("certified_simplex_vertex_optimal", "mvc-simplex"),
		pagerank.PresetPageRankSpec("certified_pagerank_spectral_balanced", "mvc-pagerank"),
		qrhouseholder.PresetQRHouseholderSpec("certified_rrqr_full_rank_orthogonal", "mvc-qrhouseholder"),
		neldermead.PresetNelderMeadSpec("certified_nelder_mead_simplex_optimal", "mvc-neldermead"),
	)
	if err != nil {
		t.Fatalf("VerifyWave43Assurance failed: %v", err)
	}
	if !bundle.AllPassed {
		t.Fatalf("expected AllPassed=true, got %+v", bundle)
	}
}
