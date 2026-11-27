package mvc

import (
	"testing"

	"github.com/ericsonweah/rawgo/primitives/corecoalition"
	"github.com/ericsonweah/rawgo/primitives/eprocess"
	"github.com/ericsonweah/rawgo/primitives/ramadge"
	"github.com/ericsonweah/rawgo/primitives/sosprog"
)

func TestWave27MVCComposition(t *testing.T) {
	okBundle, err := VerifyWave27Assurance(
		ramadge.PresetPlantSpec("certified_controllable_canary_supervisor", "mvc-ramadge"),
		sosprog.PresetBarrierPolynomialSpec("certified_sos_gram_psd_barrier", "mvc-sos"),
		eprocess.PresetEProcessSpec("null_safe_optional_stopping_canary", "mvc-eprocess"),
		corecoalition.PresetCooperativeCostSpec("certified_submodular_core_nucleolus", "mvc-coalition"),
	)
	if err != nil {
		t.Fatalf("VerifyWave27Assurance failed: %v", err)
	}
	if !okBundle.AllPassed {
		t.Fatalf("expected all 4 Wave 27 gates passed, got rw=%s sos=%s ep=%s cc=%s",
			okBundle.Ramadge.Verdict, okBundle.SOSProg.Verdict, okBundle.EProcess.Verdict, okBundle.CoreCoalition.Verdict)
	}

	failBundle, err := VerifyWave27Assurance(
		ramadge.PresetPlantSpec("uncontrollable_cascade_unpreventable", "mvc-ramadge-fail"),
		sosprog.PresetBarrierPolynomialSpec("indefinite_thermal_runaway_counterexample", "mvc-sos-fail"),
		eprocess.PresetEProcessSpec("ville_threshold_crossed_canary_regression", "mvc-eprocess-fail"),
		corecoalition.PresetCooperativeCostSpec("blocking_subcoalition_defection_subsidy", "mvc-coalition-fail"),
	)
	if err != nil {
		t.Fatalf("VerifyWave27Assurance fail bundle erred: %v", err)
	}
	if failBundle.AllPassed || failBundle.Ramadge.GateAllowed || failBundle.SOSProg.GateCertified || failBundle.EProcess.GateHealthy || failBundle.CoreCoalition.GateStable {
		t.Fatalf("expected all 4 fault drills rejected")
	}
}
