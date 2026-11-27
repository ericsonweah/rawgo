package nagamochi_test

import (
	"testing"

	"github.com/ericsonweah/rawgo/primitives/nagamochi"
)

func TestCertifyNagamochiPresetsAndKForestTheorem(t *testing.T) {
	opt, err := nagamochi.CertifyNagamochi(nagamochi.PresetNagamochiSpec("certified_nagamochi_k_forest_optimal", "mesh-nag-opt"))
	if err != nil {
		t.Fatalf("optimal preset: %v", err)
	}
	if !opt.GateNagamochiSafe || opt.Verdict != "CERTIFIED_NAGAMOCHI_K_FOREST_OPTIMAL" {
		t.Fatalf("unexpected optimal report: %+v", opt)
	}
	if !opt.ForestsAcyclicBoundOK || !opt.SparsifierPreservesKCutsOK || !opt.MaxFlowOracleExactMinCutOK {
		t.Fatalf("expected all mathematical theorems true: %+v", opt)
	}
	if opt.SparsifierEdgesKept > opt.SparsifierBoundCap || opt.PrunedRedundantEdges <= 0 {
		t.Fatalf("expected k(|V|-1) sparsification with pruned edges: kept=%d cap=%d pruned=%d", opt.SparsifierEdgesKept, opt.SparsifierBoundCap, opt.PrunedRedundantEdges)
	}

	warnRep, err := nagamochi.CertifyNagamochi(nagamochi.PresetNagamochiSpec("sparsifier_diameter_near_cap_warn", "mesh-nag-warn"))
	if err != nil {
		t.Fatalf("warn preset: %v", err)
	}
	if !warnRep.GateNagamochiSafe || warnRep.Verdict != "WARN_NAGAMOCHI_DIAMETER_NEAR_CAP" {
		t.Fatalf("unexpected warn report: %+v", warnRep)
	}

	breach, err := nagamochi.CertifyNagamochi(nagamochi.PresetNagamochiSpec("bridge_cut_deficit_nagamochi_breach", "mesh-nag-breach"))
	if err != nil {
		t.Fatalf("breach preset: %v", err)
	}
	if breach.GateNagamochiSafe || breach.Verdict != "BREACH_NAGAMOCHI_MINCUT_DEFICIT" || breach.GlobalMinCutLambda != 1 {
		t.Fatalf("expected bridge min-cut lambda=1 breach, got %+v", breach)
	}
}
