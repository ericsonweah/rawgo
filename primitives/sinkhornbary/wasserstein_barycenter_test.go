package sinkhornbary

import (
	"encoding/json"
	"testing"
)

func TestSinkhornBarycenterAllRegimes(t *testing.T) {
	repCert, err := ComputeWassersteinBarycenter(PresetSinkhornBarySpec("certified_coherent_multiregion_barycenter", "test-skb-cert"))
	if err != nil {
		t.Fatalf("certified ComputeWassersteinBarycenter failed: %v", err)
	}
	if repCert.Verdict != "CERTIFIED_WASSERSTEIN_BARYCENTER_COHERENT" || !repCert.GateHealthy {
		t.Fatalf("expected CERTIFIED_WASSERSTEIN_BARYCENTER_COHERENT, got %s (%s)", repCert.Verdict, repCert.Diagnostic)
	}
	if !repCert.BregmanConverged {
		t.Fatalf("expected Bregman marginal convergence: %+v", repCert)
	}

	repWarn, err := ComputeWassersteinBarycenter(PresetSinkhornBarySpec("bimodal_regional_skew_dispersion_warn", "test-skb-warn"))
	if err != nil {
		t.Fatalf("warn ComputeWassersteinBarycenter failed: %v", err)
	}
	if repWarn.Verdict != "WARN_HIGH_FRECHET_REGIONAL_DISPERSION" || !repWarn.GateHealthy {
		t.Fatalf("expected WARN_HIGH_FRECHET_REGIONAL_DISPERSION, got %s (%s)", repWarn.Verdict, repWarn.Diagnostic)
	}
	// Verify displacement interpolation eliminated Euclidean bimodal ghost peaks!
	if repWarn.WassersteinPeakModes != 1 || repWarn.EuclideanGhostModes < 2 {
		t.Fatalf("expected 1 Wasserstein mode vs >=2 Euclidean ghost modes, got W=%d E=%d",
			repWarn.WassersteinPeakModes, repWarn.EuclideanGhostModes)
	}

	repBad, err := ComputeWassersteinBarycenter(PresetSinkhornBarySpec("tail_shifted_barycenter_p95_sla_breach", "test-skb-bad"))
	if err != nil {
		t.Fatalf("breach ComputeWassersteinBarycenter failed: %v", err)
	}
	if repBad.Verdict != "VIOLATED_BARYCENTER_P95_SLA_BREACH" || repBad.GateHealthy {
		t.Fatalf("expected VIOLATED_BARYCENTER_P95_SLA_BREACH & !GateHealthy, got %s (%s)", repBad.Verdict, repBad.Diagnostic)
	}

	for _, rep := range []*SinkhornBaryReport{repCert, repWarn, repBad} {
		if _, jErr := json.Marshal(rep); jErr != nil {
			t.Fatalf("json.Marshal failed for %s: %v", rep.Preset, jErr)
		}
	}
}
