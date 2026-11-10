package tsdb

import (
	"math"
	"testing"
)

func TestSmoothTimeSeriesRTS1DInTSDB(t *testing.T) {
	vals := []float64{10.2, 10.5, 9.8, math.NaN(), 10.1, 9.9, 10.3}
	res, err := SmoothTimeSeriesRTS1D(vals, 0.1, 0.5)
	if err != nil {
		t.Fatalf("SmoothTimeSeriesRTS1D failed: %v", err)
	}
	if res.VarianceReductionPc <= 15.0 || math.Abs(res.SmoothedValues[3]-10.0) > 0.5 {
		t.Fatalf("unexpected RTS smoothed TSDB series: %+v", res)
	}
}
