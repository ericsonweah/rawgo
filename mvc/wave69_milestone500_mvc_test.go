package mvc

import (
	"testing"

	"github.com/ericsonweah/rawgo/primitives/barycentric"
	"github.com/ericsonweah/rawgo/primitives/haoorlin"
	"github.com/ericsonweah/rawgo/primitives/mainlorentz"
	"github.com/ericsonweah/rawgo/primitives/newtoncotes"
	"github.com/ericsonweah/rawgo/primitives/raita"
)

func TestWave69Milestone500MVCComposition(t *testing.T) {
	t.Parallel()

	bundle, err := VerifyWave69Milestone500Assurance(
		raita.PresetRaitaSpec("certified_raita_lfm_clean", "mvc-raita-496"),
		haoorlin.PresetHaoOrlinSpec("certified_haoorlin_dircut_resilient", "mvc-haoorlin-497"),
		mainlorentz.PresetMainLorentzSpec("certified_mainlorentz_trace_clean", "mvc-mainlorentz-498"),
		newtoncotes.PresetNewtonCotesSpec("optimal_newtoncotes_boole_sla", "mvc-newtoncotes-499"),
		barycentric.PresetBarycentricSpec("milestone500_barycentric_spectral_optimal", "mvc-barycentric-500"),
	)
	if err != nil {
		t.Fatalf("VerifyWave69Milestone500Assurance: %v", err)
	}
	if !bundle.AllPassed || bundle.MilestoneOrdinal != 500 {
		t.Fatalf("expected AllPassed=true and MilestoneOrdinal=500, got %+v", bundle)
	}
}
