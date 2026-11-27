package eulertourtree

import "testing"

func TestEulerTourHenzingerKingSubtreeOracleAndPresets(t *testing.T) {
	clean, err := CertifyEulerTourTree(PresetEulerTourSpec("certified_euler_tour_henzinger_king_optimal", "ett-clean"))
	if err != nil {
		t.Fatalf("CertifyEulerTourTree clean: %v", err)
	}
	if clean.Verdict != "CERTIFIED_EULER_TOUR_SUBTREE_OPTIMAL" || !clean.GateEulerTourSafe || !clean.TourLength3KMinus2OK || !clean.SubtreeAggregateOracleOK || !clean.AcyclicForestComponentsOK {
		t.Fatalf("unexpected clean EulerTour report: %+v", clean)
	}

	warnRep, err := CertifyEulerTourTree(PresetEulerTourSpec("subtree_cut_rejoin_near_cap_warn", "ett-warn"))
	if err != nil {
		t.Fatalf("CertifyEulerTourTree warn: %v", err)
	}
	if warnRep.Verdict != "WARN_EULER_TOUR_REJOIN_NEAR_CAP" || !warnRep.GateEulerTourSafe {
		t.Fatalf("unexpected warn EulerTour report: %+v", warnRep)
	}

	brkRep, err := CertifyEulerTourTree(PresetEulerTourSpec("adversarial_tour_churn_cap_breach", "ett-breach"))
	if err != nil {
		t.Fatalf("CertifyEulerTourTree breach: %v", err)
	}
	if brkRep.Verdict != "BREACH_EULER_TOUR_CHURN_EXCEEDED" || brkRep.GateEulerTourSafe {
		t.Fatalf("unexpected breach EulerTour report: %+v", brkRep)
	}
}
