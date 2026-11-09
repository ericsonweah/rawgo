package tsdb

import (
	"math"
	"testing"
)

func TestAnalyzeSeriesSpectrumAndKalmanInTSDB(t *testing.T) {
	samples := make([]Sample, 64)
	for i := 0; i < 64; i++ {
		tm := float64(i) / 64.0
		samples[i] = Sample{
			TimestampMs: int64(i * 15),
			Value:       4.0 * math.Sin(2.0*math.Pi*8.0*tm),
		}
	}
	rep := AnalyzeSeriesSpectrumAndKalman(samples, 64.0, 1)
	if len(rep.DominantPeaks) != 1 || math.Abs(rep.DominantPeaks[0].FrequencyHz-8.0) > 1e-6 {
		t.Fatalf("expected 8 Hz dominant peak, got %+v", rep.DominantPeaks)
	}
	if len(rep.SmoothedValues) != 64 {
		t.Fatalf("expected 64 smoothed values, got %d", len(rep.SmoothedValues))
	}
}
