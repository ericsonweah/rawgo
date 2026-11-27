package dantzigwolfe

import (
	"encoding/json"
	"testing"
)

func TestDantzigWolfeColumnGenAllRegimes(t *testing.T) {
	repCert, err := OptimizeDantzigWolfePacking(PresetDantzigWolfeSpec("certified_column_gen_irup_optimal", "test-dw-cert"))
	if err != nil {
		t.Fatalf("certified OptimizeDantzigWolfePacking failed: %v", err)
	}
	if repCert.Verdict != "CERTIFIED_DANTZIG_WOLFE_OPTIMAL_PACKING" || !repCert.GateSafe {
		t.Fatalf("expected CERTIFIED_DANTZIG_WOLFE_OPTIMAL_PACKING, got %s (%s)", repCert.Verdict, repCert.Diagnostic)
	}
	if !repCert.PricingOptimalityProved || !repCert.DemandCoverageVerified || repCert.HostsSavedVsFFD < 1 {
		t.Fatalf("expected pricing optimality, demand coverage, and hosts saved vs FFD: %+v", repCert)
	}

	repWarn, err := OptimizeDantzigWolfePacking(PresetDantzigWolfeSpec("tight_fragmentation_near_cap_warn", "test-dw-warn"))
	if err != nil {
		t.Fatalf("warn OptimizeDantzigWolfePacking failed: %v", err)
	}
	if repWarn.Verdict != "WARN_FRAGMENTATION_INTEGRALITY_GAP_TIGHT" || !repWarn.GateSafe {
		t.Fatalf("expected WARN_FRAGMENTATION_INTEGRALITY_GAP_TIGHT, got %s (%s)", repWarn.Verdict, repWarn.Diagnostic)
	}

	repBad, err := OptimizeDantzigWolfePacking(PresetDantzigWolfeSpec("exceeded_fleet_capacity_lower_bound_breach", "test-dw-bad"))
	if err != nil {
		t.Fatalf("breach OptimizeDantzigWolfePacking failed: %v", err)
	}
	if repBad.Verdict != "VIOLATED_FARLEY_DUAL_BOUND_FLEET_OVERFLOW" || repBad.GateSafe {
		t.Fatalf("expected VIOLATED_FARLEY_DUAL_BOUND_FLEET_OVERFLOW & !GateSafe, got %s (%s)", repBad.Verdict, repBad.Diagnostic)
	}

	for _, rep := range []*DantzigWolfeReport{repCert, repWarn, repBad} {
		if _, jErr := json.Marshal(rep); jErr != nil {
			t.Fatalf("json.Marshal failed for %s: %v", rep.Preset, jErr)
		}
	}
}
