package waveletrg_test

import (
	"testing"

	"github.com/ericsonweah/rawgo/primitives/waveletrg"
)

func TestWaveletRGHurstAndMultifractalCascadeAnalyzer(t *testing.T) {
	ergRep, err := waveletrg.AnalyzeWaveletRGCascade(waveletrg.WaveletRGSpec{
		StreamName: "ergodic-poisson-stream",
		Preset:     "ergodic_poisson_short_range_flow",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if ergRep.Verdict != "ERGODIC_SHORT_RANGE_STABLE" || ergRep.CascadeAnomalyDetected || !ergRep.ParsevalExactVerified {
		t.Fatalf("expected ERGODIC_SHORT_RANGE_STABLE with Parseval exactness, got %+v", ergRep)
	}

	hurstRep, err := waveletrg.AnalyzeWaveletRGCascade(waveletrg.WaveletRGSpec{
		StreamName: "long-range-hurst-stream",
		Preset:     "long_range_hurst_syn_flood_persistence",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if hurstRep.Verdict != "PERSISTENT_LONG_RANGE_HURST_ALERT" || !hurstRep.CascadeAnomalyDetected || hurstRep.EstimatedHurstExponentH < 0.72 || !hurstRep.ParsevalExactVerified {
		t.Fatalf("expected PERSISTENT_LONG_RANGE_HURST_ALERT, got %+v", hurstRep)
	}

	cascRep, err := waveletrg.AnalyzeWaveletRGCascade(waveletrg.WaveletRGSpec{
		StreamName: "binomial-microburst-cascade",
		Preset:     "multifractal_binomial_microburst_cascade",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cascRep.Verdict != "MULTIFRACTAL_CASCADE_INTERMITTENCY_DETECTED" || !cascRep.CascadeAnomalyDetected || !cascRep.ParsevalExactVerified {
		t.Fatalf("expected MULTIFRACTAL_CASCADE_INTERMITTENCY_DETECTED, got %+v", cascRep)
	}
}
