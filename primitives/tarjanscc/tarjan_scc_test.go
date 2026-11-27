package tarjanscc

import (
	"testing"
)

func TestCondenseTarjanSCCAnd2SATPresets(t *testing.T) {
	optRep, err := CondenseTarjanSCC(PresetTarjanSCCSpec("certified_tarjan_dag_2sat_condensation", "rollout-opt"))
	if err != nil {
		t.Fatalf("CondenseTarjanSCC optimal failed: %v", err)
	}
	if optRep.Verdict != "CERTIFIED_TARJAN_DAG_2SAT_REALIZABLE" || !optRep.GateRealizable {
		t.Fatalf("expected CERTIFIED_TARJAN_DAG_2SAT_REALIZABLE, got %+v", optRep)
	}
	if !optRep.QuotientDAGAcyclicVerified || !optRep.TwoSATSatisfiable || !optRep.AllClausesVerified || optRep.MaxSCCSize != 1 {
		t.Fatalf("expected singleton DAG SCCs and valid 2-SAT model, got %+v", optRep)
	}

	warnRep, err := CondenseTarjanSCC(PresetTarjanSCCSpec("coupled_tight_entangled_scc_wave_warn", "rollout-warn"))
	if err != nil {
		t.Fatalf("CondenseTarjanSCC warn failed: %v", err)
	}
	if warnRep.Verdict != "WARN_TARJAN_COUPLED_SCC_LOCKSTEP" || !warnRep.GateRealizable || warnRep.MaxSCCSize != 2 {
		t.Fatalf("expected WARN_TARJAN_COUPLED_SCC_LOCKSTEP with lockstep SCC=2, got %+v", warnRep)
	}

	brkRep, err := CondenseTarjanSCC(PresetTarjanSCCSpec("circular_dependency_2sat_contradiction_breach", "rollout-breach"))
	if err != nil {
		t.Fatalf("CondenseTarjanSCC breach failed: %v", err)
	}
	if brkRep.Verdict != "VIOLATED_TARJAN_CYCLE_OR_2SAT_UNSAT" || brkRep.GateRealizable || brkRep.TwoSATSatisfiable {
		t.Fatalf("expected VIOLATED_TARJAN_CYCLE_OR_2SAT_UNSAT with 2-SAT UNSAT witness, got %+v", brkRep)
	}
}
