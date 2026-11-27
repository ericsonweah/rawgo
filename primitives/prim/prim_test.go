package prim

import (
	"math"
	"testing"
)

func TestSynthesizePrimBroadcastTreePresets(t *testing.T) {
	cert, err := SynthesizePrimBroadcastTree(PresetPrimSpec("certified_prim_cut_bottleneck_optimal", "test-prim-cert"))
	if err != nil {
		t.Fatalf("certified preset failed: %v", err)
	}
	if cert.Verdict != "CERTIFIED_PRIM_CUT_BOTTLENECK_OPTIMAL" || !cert.GateBroadcastSafe {
		t.Fatalf("expected CERTIFIED_PRIM_CUT_BOTTLENECK_OPTIMAL, got %+v", cert)
	}
	if !cert.ConnectedSpanningVerified || !cert.FundamentalCutVerified || !cert.MinimaxBottleneckVerified {
		t.Fatalf("expected connected, cut-optimal, minimax-verified MST, got %+v", cert)
	}
	if math.Abs(cert.TotalMSTWeightMicros-161.0) > 1e-6 || math.Abs(cert.MaxRootBottleneckMicros-42.0) > 1e-6 {
		t.Fatalf("unexpected MST weight %.2f or bottleneck %.2f", cert.TotalMSTWeightMicros, cert.MaxRootBottleneckMicros)
	}

	warn, err := SynthesizePrimBroadcastTree(PresetPrimSpec("wan_bottleneck_ceiling_graze_warn", "test-prim-warn"))
	if err != nil {
		t.Fatalf("warn preset failed: %v", err)
	}
	if warn.Verdict != "WARN_BOTTLENECK_NEAR_SLA_CEILING" || !warn.GateBroadcastSafe {
		t.Fatalf("expected WARN_BOTTLENECK_NEAR_SLA_CEILING, got %+v", warn)
	}

	breach, err := SynthesizePrimBroadcastTree(PresetPrimSpec("disconnected_rack_or_bottleneck_breach", "test-prim-breach"))
	if err != nil {
		t.Fatalf("breach preset failed: %v", err)
	}
	if breach.Verdict != "VIOLATED_DISCONNECTED_OR_BOTTLENECK_BREACH" || breach.GateBroadcastSafe || breach.ConnectedSpanningVerified {
		t.Fatalf("expected VIOLATED_DISCONNECTED_OR_BOTTLENECK_BREACH, got %+v", breach)
	}
}

func TestSynthesizePrimValidationAndDeterminism(t *testing.T) {
	if _, err := SynthesizePrimBroadcastTree(PrimSpec{Hosts: []string{"h1"}}); err == nil {
		t.Fatal("expected error for <2 hosts")
	}
	a, err := SynthesizePrimBroadcastTree(PresetPrimSpec("", "det-prim"))
	if err != nil {
		t.Fatal(err)
	}
	b, err := SynthesizePrimBroadcastTree(PresetPrimSpec("", "det-prim"))
	if err != nil {
		t.Fatal(err)
	}
	if a.ProofDigestSHA256 != b.ProofDigestSHA256 || a.ProofID != b.ProofID {
		t.Fatalf("non-deterministic digest: %s vs %s", a.ProofDigestSHA256, b.ProofDigestSHA256)
	}
}
