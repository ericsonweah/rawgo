package tarjanvishkin

import "testing"

func TestTarjanVishkinPresetsOpenEarAndOracleParity(t *testing.T) {
	opt, err := CertifyTarjanVishkin(PresetTarjanVishkinSpec("certified_tarjan_vishkin_open_ear_optimal", "tv-opt"))
	if err != nil {
		t.Fatalf("optimal preset error: %v", err)
	}
	if !opt.GateTarjanVishkinSafe || opt.Verdict != "CERTIFIED_TARJAN_VISHKIN_EAR_OPTIMAL" {
		t.Fatalf("unexpected optimal verdict: %+v", opt)
	}
	if !opt.WhitneyOpenEarValidOK || !opt.MengerTwoVertexDisjointOK || !opt.VertexDeletionOracleExactOK {
		t.Fatalf("invariants failed on optimal preset: %+v", opt)
	}
	if opt.OpenEarsCount != 9 || opt.ArticulationCutVertices != 0 || opt.BridgeEdgesCount != 0 {
		t.Fatalf("expected 9 open ears and 0 cuts/bridges, got ears=%d cuts=%d bridges=%d", opt.OpenEarsCount, opt.ArticulationCutVertices, opt.BridgeEdgesCount)
	}
	opt2, _ := CertifyTarjanVishkin(PresetTarjanVishkinSpec("certified_tarjan_vishkin_open_ear_optimal", "tv-opt"))
	if opt.ProofDigestSHA256 != opt2.ProofDigestSHA256 {
		t.Fatalf("non-deterministic digest: %s vs %s", opt.ProofDigestSHA256, opt2.ProofDigestSHA256)
	}

	warn, err := CertifyTarjanVishkin(PresetTarjanVishkinSpec("ear_stretch_latency_near_cap_warn", "tv-warn"))
	if err != nil {
		t.Fatalf("warn preset error: %v", err)
	}
	if !warn.GateTarjanVishkinSafe || warn.Verdict != "WARN_TARJAN_VISHKIN_EAR_STRETCH_NEAR_CAP" || warn.ClampedLatencyRingPct < 75 || warn.ClampedLatencyRingPct >= 100 {
		t.Fatalf("unexpected warn report: verdict=%s safe=%v ring=%d (peak=%d/%d)", warn.Verdict, warn.GateTarjanVishkinSafe, warn.ClampedLatencyRingPct, warn.PeakCombinedDisjointMS, warn.MaxCombinedPathMSCap)
	}

	breach, err := CertifyTarjanVishkin(PresetTarjanVishkinSpec("articulation_cut_vertex_breach", "tv-breach"))
	if err != nil {
		t.Fatalf("breach preset error: %v", err)
	}
	if breach.GateTarjanVishkinSafe || breach.Verdict != "BREACH_TARJAN_VISHKIN_ARTICULATION_CUT" || breach.ArticulationCutVertices == 0 || !breach.VertexDeletionOracleExactOK {
		t.Fatalf("unexpected breach report: %+v", breach)
	}
}
