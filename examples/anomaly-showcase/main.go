package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/anomaly"
)

func runDemo() (map[string]any, error) {
	hw, err := anomaly.NewHoltWinters(0.3, 0.1, 0.4, 6, 3.5)
	if err != nil {
		return nil, err
	}
	cycle := []float64{15, 30, 50, 30, 15, 5}
	series := make([]float64, 36)
	for i := range series {
		series[i] = 200.0 + cycle[i%6] + float64(i%3)*0.5
	}
	series[26] = 490.0 // latency spike anomaly

	var hwAnomalies []anomaly.ObservationResult
	for _, v := range series {
		res := hw.Observe(v)
		if res.IsAnomaly {
			hwAnomalies = append(hwAnomalies, res)
		}
	}
	esd := anomaly.DetectSeasonalESD(series, 6, 3, 4.0)
	return map[string]any{
		"holt_winters_anomalies": hwAnomalies,
		"seasonal_esd_outliers":  esd,
		"detected_spike_index":   len(esd) == 1 && esd[0].Index == 26,
	}, nil
}

func main() {
	res, err := runDemo()
	if err != nil {
		fmt.Fprintf(os.Stderr, "anomaly-showcase error: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(res)
}
