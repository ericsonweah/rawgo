package anomaly

import (
	"testing"
	"time"
)

func TestEvaluateMetricWindowEWMAAndRobustMAD(t *testing.T) {
	base := time.Date(2026, 11, 19, 15, 0, 0, 0, time.UTC)
	steady := []float64{18.0, 19.2, 17.8, 18.5, 19.0, 18.3, 18.7}
	pts := make([]MetricSamplePoint, 0, len(steady)+1)
	for i, v := range steady {
		pts = append(pts, MetricSamplePoint{
			Timestamp: base.Add(time.Duration(i) * time.Minute),
			Value:     v,
		})
	}

	normalVerdict := EvaluateMetricWindow("probe_latency_ms", pts, 3.0, 5.0)
	if normalVerdict.IsAnomaly || normalVerdict.Severity != "normal" {
		t.Fatalf("expected steady latency series to be normal, got %+v", normalVerdict)
	}

	spikePts := append(pts, MetricSamplePoint{
		Timestamp: base.Add(8 * time.Minute),
		Value:     245.0,
	})
	critVerdict := EvaluateMetricWindow("probe_latency_ms", spikePts, 3.0, 5.0)
	if !critVerdict.IsAnomaly || critVerdict.Severity != "critical" || critVerdict.Direction != "high" {
		t.Fatalf("expected critical high anomaly on 245ms spike, got %+v", critVerdict)
	}
}
