package kaczmarz

import (
	"math"
	"testing"
)

func TestReconstructKaczmarzTomographyPresets(t *testing.T) {
	optRep, err := ReconstructKaczmarzTomography(PresetKaczmarzSpec("certified_kaczmarz_tomography_healthy", "tomo-opt"))
	if err != nil {
		t.Fatalf("ReconstructKaczmarzTomography optimal failed: %v", err)
	}
	if optRep.Verdict != "CERTIFIED_KACZMARZ_TOMOGRAPHY_CONVERGED" || !optRep.GateHealthy {
		t.Fatalf("expected CERTIFIED_KACZMARZ_TOMOGRAPHY_CONVERGED, got %+v", optRep)
	}
	if !optRep.LeastSquaresConvergedOK || math.Abs(optRep.PeakHopLatencyMS-16.5) > 1e-3 {
		t.Fatalf("expected exact reconstruction of 16.5ms peak hop, got %+v", optRep)
	}

	warnRep, err := ReconstructKaczmarzTomography(PresetKaczmarzSpec("elevated_hidden_hop_bottleneck_warn", "tomo-warn"))
	if err != nil {
		t.Fatalf("ReconstructKaczmarzTomography warn failed: %v", err)
	}
	if warnRep.Verdict != "WARN_KACZMARZ_HIDDEN_HOP_NEAR_CAP" || !warnRep.GateHealthy || warnRep.PeakBottleneckHop != "pg-primary" {
		t.Fatalf("expected WARN_KACZMARZ_HIDDEN_HOP_NEAR_CAP on pg-primary, got %+v", warnRep)
	}

	brkRep, err := ReconstructKaczmarzTomography(PresetKaczmarzSpec("severe_silent_gray_failure_hop_breach", "tomo-breach"))
	if err != nil {
		t.Fatalf("ReconstructKaczmarzTomography breach failed: %v", err)
	}
	if brkRep.Verdict != "VIOLATED_KACZMARZ_GRAY_FAILURE_BREACH" || brkRep.GateHealthy || brkRep.PeakBottleneckHop != "vector-index" {
		t.Fatalf("expected VIOLATED_KACZMARZ_GRAY_FAILURE_BREACH on vector-index, got %+v", brkRep)
	}
}
