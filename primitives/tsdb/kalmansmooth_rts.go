package tsdb

import (
	"errors"
	"math"
)

// RTSSmoothedSeries holds the forward Kalman filtered and backward Rauch-Tung-Striebel smoothed
// values and posterior variances for a 1D random-walk-with-drift time series.
type RTSSmoothedSeries struct {
	FilteredValues      []float64 `json:"filtered_values"`
	SmoothedValues      []float64 `json:"smoothed_values"`
	FilteredVariances   []float64 `json:"filtered_variances"`
	SmoothedVariances   []float64 `json:"smoothed_variances"`
	VarianceReductionPc float64   `json:"variance_reduction_pc"`
}

// SmoothTimeSeriesRTS1D applies a forward Kalman filter and backward Rauch-Tung-Striebel (RTS)
// fixed-interval smoother over a 1D metric series (interpolating NaN missing points).
func SmoothTimeSeriesRTS1D(values []float64, processVar, measVar float64) (RTSSmoothedSeries, error) {
	n := len(values)
	if n == 0 || processVar <= 0 || measVar <= 0 {
		return RTSSmoothedSeries{}, errors.New("tsdb: requires non-empty values and positive variances")
	}
	xPred := make([]float64, n)
	pPred := make([]float64, n)
	xFilt := make([]float64, n)
	pFilt := make([]float64, n)

	currX := 0.0
	if !math.IsNaN(values[0]) {
		currX = values[0]
	}
	currP := measVar * 2.0

	for k := 0; k < n; k++ {
		xp := currX
		pp := currP + processVar
		if k == 0 {
			pp = currP
		}
		xPred[k] = xp
		pPred[k] = pp

		z := values[k]
		if math.IsNaN(z) {
			currX = xp
			currP = pp
		} else {
			gain := pp / (pp + measVar)
			currX = xp + gain*(z-xp)
			currP = (1.0 - gain) * pp
		}
		xFilt[k] = currX
		pFilt[k] = currP
	}

	xSmooth := make([]float64, n)
	pSmooth := make([]float64, n)
	xSmooth[n-1] = xFilt[n-1]
	pSmooth[n-1] = pFilt[n-1]

	for k := n - 2; k >= 0; k-- {
		g := pFilt[k] / pPred[k+1]
		xSmooth[k] = xFilt[k] + g*(xSmooth[k+1]-xPred[k+1])
		pSmooth[k] = pFilt[k] + g*g*(pSmooth[k+1]-pPred[k+1])
	}

	var sumFV, sumSV float64
	for k := 0; k < n; k++ {
		sumFV += pFilt[k]
		sumSV += pSmooth[k]
	}
	var red float64
	if sumFV > 0 {
		red = 100.0 * (sumFV - sumSV) / sumFV
	}

	return RTSSmoothedSeries{
		FilteredValues:      xFilt,
		SmoothedValues:      xSmooth,
		FilteredVariances:   pFilt,
		SmoothedVariances:   pSmooth,
		VarianceReductionPc: red,
	}, nil
}
