package monitor

import "testing"

func TestAnomalyAlertHoltWintersSLOInMonitor(t *testing.T) {
	mon := NewHoltWintersSLOMonitor("http_p99_latency_ms", 6, 3.5)
	pattern := []float64{10, 20, 40, 20, 10, 5}
	for i := 0; i < 30; i++ {
		v := 100.0 + pattern[i%6]
		if i == 22 {
			v = 380.0
		}
		_ = mon.RecordSample(v)
	}
	alerts := mon.Alerts()
	if len(alerts) != 1 || alerts[0].Step != 22 || alerts[0].Regime != "seasonal_spike" {
		t.Fatalf("expected 1 seasonal_spike alert at step 22, got %+v", alerts)
	}
}
