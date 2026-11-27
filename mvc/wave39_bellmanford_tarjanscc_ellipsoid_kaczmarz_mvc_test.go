package mvc

import (
	"testing"

	"github.com/ericsonweah/rawgo/primitives/bellmanford"
	"github.com/ericsonweah/rawgo/primitives/ellipsoid"
	"github.com/ericsonweah/rawgo/primitives/kaczmarz"
	"github.com/ericsonweah/rawgo/primitives/tarjanscc"
)

func TestWave39MVCComposition(t *testing.T) {
	bundle, err := VerifyWave39Assurance(
		bellmanford.PresetBellmanFordSpec("certified_bellmanford_potential_consistent", "mvc-bellmanford"),
		tarjanscc.PresetTarjanSCCSpec("certified_tarjan_dag_2sat_condensation", "mvc-tarjanscc"),
		ellipsoid.PresetEllipsoidSpec("certified_ellipsoid_deep_cut_feasible", "mvc-ellipsoid"),
		kaczmarz.PresetKaczmarzSpec("certified_kaczmarz_tomography_healthy", "mvc-kaczmarz"),
	)
	if err != nil {
		t.Fatalf("VerifyWave39Assurance failed: %v", err)
	}
	if !bundle.AllPassed {
		t.Fatalf("expected AllPassed=true, got %+v", bundle)
	}
}
