package sketch

import "testing"

func TestAnalyzeStreamingDDoSSketchWindow(t *testing.T) {
	cleanRep, err := AnalyzeStreamingDDoSSketchWindow(DDoSSketchTelemetrySpec{
		Preset: "organic_multi_tenant_traffic",
	})
	if err != nil {
		t.Fatalf("organic_multi_tenant_traffic: %v", err)
	}
	if cleanRep.MitigationTriggered || cleanRep.Verdict != "NOMINAL_SUBLINEAR_CLEAN" || cleanRep.MemorySavingsPct < 80 {
		t.Fatalf("unexpected cleanRep: %+v", cleanRep)
	}

	floodRep, err := AnalyzeStreamingDDoSSketchWindow(DDoSSketchTelemetrySpec{
		Preset: "volumetric_syn_amplification_flood",
	})
	if err != nil {
		t.Fatalf("volumetric_syn_amplification_flood: %v", err)
	}
	if !floodRep.MitigationTriggered || floodRep.Verdict != "MITIGATED_VOLUMETRIC_HEAVY_HITTER" || floodRep.BlockedCuckooCount < 1 {
		t.Fatalf("expected MITIGATED_VOLUMETRIC_HEAVY_HITTER, got %+v", floodRep)
	}

	carpetRep, err := AnalyzeStreamingDDoSSketchWindow(DDoSSketchTelemetrySpec{
		Preset: "cardinality_carpet_bomb_scan",
	})
	if err != nil {
		t.Fatalf("cardinality_carpet_bomb_scan: %v", err)
	}
	if !carpetRep.MitigationTriggered || carpetRep.Verdict != "MITIGATED_CARDINALITY_SURGE" || carpetRep.HLLDistinctSourceIPs < 2500 {
		t.Fatalf("expected MITIGATED_CARDINALITY_SURGE with HLL >= 2500, got %+v", carpetRep)
	}
}
