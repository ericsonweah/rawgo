package monitor

import "testing"

func TestMonitorTSDBSampleSink(t *testing.T) {
	defer RegisterTSDBSampleSink(nil)
	var gotMetric string
	var gotVal float64
	RegisterTSDBSampleSink(func(metric string, labels map[string]string, timestampMs int64, value float64) {
		gotMetric = metric
		gotVal = value
	})
	EmitTSDBSample("rawgo_cpu_usage_ratio", map[string]string{"host": "node-1"}, 1700000000000, 0.42)
	if gotMetric != "rawgo_cpu_usage_ratio" || gotVal != 0.42 {
		t.Fatalf("unexpected sink capture: metric=%q val=%v", gotMetric, gotVal)
	}
}
