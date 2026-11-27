package anomaly

import (
	"math"
	"testing"
)

func TestHoltWintersSeasonalESDAndCUSUMChangePoint(t *testing.T) {
	hw, err := NewHoltWinters(0.3, 0.1, 0.4, 8, 3.5)
	if err != nil {
		t.Fatalf("NewHoltWinters failed: %v", err)
	}

	seasonPattern := []float64{10, 20, 35, 50, 35, 20, 10, 5}
	series := make([]float64, 64)
	for i := range series {
		series[i] = 100.0 + seasonPattern[i%8] + 0.25*float64(i%4)
	}
	// Inject 2 extreme seasonal anomalies at indices 35 and 51
	series[35] += 180.0
	series[51] -= 160.0

	var hwFlagged []int
	for i, v := range series {
		obs := hw.Observe(v)
		if obs.IsAnomaly {
			hwFlagged = append(hwFlagged, i)
		}
	}
	if len(hwFlagged) != 2 || hwFlagged[0] != 35 || hwFlagged[1] != 51 {
		t.Fatalf("expected HoltWinters to flag indices [35, 51], got %v", hwFlagged)
	}

	forecasts := hw.Forecast(4)
	if len(forecasts) != 4 || math.IsNaN(forecasts[0]) {
		t.Fatalf("expected 4 valid HoltWinters forecasts, got %v", forecasts)
	}

	// Test Seasonal Hybrid ESD on the same series
	esdOutliers := DetectSeasonalESD(series, 8, 5, 4.0)
	if len(esdOutliers) != 2 || esdOutliers[0].Index != 35 || esdOutliers[1].Index != 51 {
		t.Fatalf("expected DetectSeasonalESD to isolate indices [35, 51], got %+v", esdOutliers)
	}

	// Test two-sided tabular CUSUM regime shift detector
	cusum := NewCUSUMDetector(50.0, 2.0, 15.0)
	var cp *ChangePointEvent
	for i := 0; i < 20; i++ {
		val := 50.0
		if i >= 10 {
			val = 62.0 // sustained +12 upward mean shift
		}
		if ev := cusum.Update(val); ev != nil && cp == nil {
			cp = ev
		}
	}
	if cp == nil || cp.Direction != "upward_shift" || cp.Step < 10 {
		t.Fatalf("expected upward_shift CUSUM change-point after step 10, got %+v", cp)
	}
}
