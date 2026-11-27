// Package anomaly provides a zero-dependency time-series anomaly detection engine
// implementing Holt-Winters triple-exponential smoothing, Seasonal Hybrid Extreme
// Studentized Deviate (S-H-ESD) outlier detection, and two-sided tabular CUSUM
// regime change-point detection.
package anomaly

import (
	"errors"
	"math"
	"sort"
)

var (
	// ErrInvalidHoltWintersParams is returned when alpha, beta, gamma, or seasonLength are invalid.
	ErrInvalidHoltWintersParams = errors.New("anomaly: require alpha, beta, gamma in (0,1) and seasonLength >= 2")
)

// ObservationResult reports the forecast, residual, and anomaly status of a streaming point.
type ObservationResult struct {
	Step      int     `json:"step"`
	Actual    float64 `json:"actual"`
	Forecast  float64 `json:"forecast"`
	Residual  float64 `json:"residual"`
	ZScore    float64 `json:"z_score"`
	IsAnomaly bool    `json:"is_anomaly"`
}

// HoltWinters implements additive triple-exponential smoothing (level, trend, seasonality)
// with adaptive residual deviation tracking.
type HoltWinters struct {
	alpha        float64
	beta         float64
	gamma        float64
	seasonLen    int
	zThreshold   float64
	level        float64
	trend        float64
	seasonals    []float64
	residualMAD  float64
	step         int
	warmupBuffer []float64
}

// NewHoltWinters creates a new additive Holt-Winters forecaster and streaming anomaly detector.
func NewHoltWinters(alpha, beta, gamma float64, seasonLength int, zThreshold float64) (*HoltWinters, error) {
	if alpha <= 0 || alpha >= 1 || beta <= 0 || beta >= 1 || gamma <= 0 || gamma >= 1 || seasonLength < 2 {
		return nil, ErrInvalidHoltWintersParams
	}
	if zThreshold <= 0 {
		zThreshold = 3.5
	}
	return &HoltWinters{
		alpha:        alpha,
		beta:         beta,
		gamma:        gamma,
		seasonLen:    seasonLength,
		zThreshold:   zThreshold,
		seasonals:    make([]float64, seasonLength),
		residualMAD:  1.0,
		warmupBuffer: make([]float64, 0, seasonLength),
	}, nil
}

// Observe ingests the next streaming observation, updates level/trend/seasonal state,
// and flags points whose deviation exceeds zThreshold after the initial seasonal cycle.
func (hw *HoltWinters) Observe(y float64) ObservationResult {
	idx := hw.step
	sIdx := idx % hw.seasonLen
	hw.step++

	if idx < hw.seasonLen {
		hw.warmupBuffer = append(hw.warmupBuffer, y)
		if len(hw.warmupBuffer) == hw.seasonLen {
			sum := 0.0
			for _, v := range hw.warmupBuffer {
				sum += v
			}
			avg := sum / float64(hw.seasonLen)
			hw.level = avg
			hw.trend = (hw.warmupBuffer[hw.seasonLen-1] - hw.warmupBuffer[0]) / float64(hw.seasonLen)
			for i, v := range hw.warmupBuffer {
				hw.seasonals[i] = v - avg
			}
		}
		return ObservationResult{
			Step:      idx,
			Actual:    y,
			Forecast:  y,
			Residual:  0,
			ZScore:    0,
			IsAnomaly: false,
		}
	}

	forecast := hw.level + hw.trend + hw.seasonals[sIdx]
	residual := y - forecast
	absRes := math.Abs(residual)

	denom := 1.4826 * hw.residualMAD
	if denom < 1e-6 {
		denom = 1e-6
	}
	zScore := absRes / denom
	isAnomaly := idx >= 2*hw.seasonLen && zScore > hw.zThreshold

	// If not an extreme outlier (or gently dampened), update state
	effectiveY := y
	if isAnomaly {
		// Winsorize extreme spike during state update so a single spike doesn't corrupt the seasonal template
		if residual > 0 {
			effectiveY = forecast + hw.zThreshold*denom
		} else {
			effectiveY = forecast - hw.zThreshold*denom
		}
	}

	prevLevel := hw.level
	hw.level = hw.alpha*(effectiveY-hw.seasonals[sIdx]) + (1.0-hw.alpha)*(prevLevel+hw.trend)
	hw.trend = hw.beta*(hw.level-prevLevel) + (1.0-hw.beta)*hw.trend
	hw.seasonals[sIdx] = hw.gamma*(effectiveY-hw.level) + (1.0-hw.gamma)*hw.seasonals[sIdx]
	if !isAnomaly {
		hw.residualMAD = 0.15*absRes + 0.85*hw.residualMAD
	}

	return ObservationResult{
		Step:      idx,
		Actual:    y,
		Forecast:  forecast,
		Residual:  residual,
		ZScore:    zScore,
		IsAnomaly: isAnomaly,
	}
}

// Forecast predicts the next steps observations ahead from the current Holt-Winters state.
func (hw *HoltWinters) Forecast(steps int) []float64 {
	if steps <= 0 {
		return nil
	}
	out := make([]float64, steps)
	for m := 1; m <= steps; m++ {
		sIdx := (hw.step + m - 1) % hw.seasonLen
		out[m-1] = hw.level + float64(m)*hw.trend + hw.seasonals[sIdx]
	}
	return out
}

// ESDOutlier represents a point flagged by Seasonal Hybrid ESD.
type ESDOutlier struct {
	Index    int     `json:"index"`
	Value    float64 `json:"value"`
	Residual float64 `json:"residual"`
	Score    float64 `json:"score"`
}

func medianSlice(vals []float64) float64 {
	if len(vals) == 0 {
		return 0
	}
	cp := make([]float64, len(vals))
	copy(cp, vals)
	sort.Float64s(cp)
	mid := len(cp) / 2
	if len(cp)%2 == 1 {
		return cp[mid]
	}
	return 0.5 * (cp[mid-1] + cp[mid])
}

// DetectSeasonalESD performs Seasonal Hybrid Extreme Studentized Deviate (S-H-ESD)
// outlier detection by decomposing seasonal medians and global baseline median before
// iteratively extracting up to maxAnomalies outliers whose robust MAD z-score exceeds zThreshold.
func DetectSeasonalESD(series []float64, seasonLength, maxAnomalies int, zThreshold float64) []ESDOutlier {
	n := len(series)
	if n < 4 || seasonLength < 1 {
		return nil
	}
	if zThreshold <= 0 {
		zThreshold = 3.5
	}
	if maxAnomalies <= 0 {
		maxAnomalies = n / 10
		if maxAnomalies < 1 {
			maxAnomalies = 1
		}
	}

	// 1. Compute seasonal median for each phase k in 0..seasonLength-1
	seasonalMedians := make([]float64, seasonLength)
	for k := 0; k < seasonLength; k++ {
		var bucket []float64
		for i := k; i < n; i += seasonLength {
			bucket = append(bucket, series[i])
		}
		seasonalMedians[k] = medianSlice(bucket)
	}

	// 2. Deseasonalize and subtract global median trend
	deseason := make([]float64, n)
	for i := 0; i < n; i++ {
		deseason[i] = series[i] - seasonalMedians[i%seasonLength]
	}
	baseMedian := medianSlice(deseason)

	residuals := make([]float64, n)
	for i := 0; i < n; i++ {
		residuals[i] = deseason[i] - baseMedian
	}

	removed := make(map[int]bool)
	var outliers []ESDOutlier

	for iter := 0; iter < maxAnomalies; iter++ {
		var active []float64
		for i, r := range residuals {
			if !removed[i] {
				active = append(active, r)
			}
		}
		if len(active) < 3 {
			break
		}
		med := medianSlice(active)
		absDevs := make([]float64, len(active))
		for i, v := range active {
			absDevs[i] = math.Abs(v - med)
		}
		mad := medianSlice(absDevs) * 1.4826
		if mad < 1e-6 {
			mad = 1e-6
		}

		bestIdx := -1
		bestScore := -1.0
		for i, r := range residuals {
			if removed[i] {
				continue
			}
			score := math.Abs(r-med) / mad
			if score > bestScore {
				bestScore = score
				bestIdx = i
			}
		}

		if bestIdx == -1 || bestScore < zThreshold {
			break
		}
		removed[bestIdx] = true
		outliers = append(outliers, ESDOutlier{
			Index:    bestIdx,
			Value:    series[bestIdx],
			Residual: residuals[bestIdx],
			Score:    bestScore,
		})
	}

	sort.Slice(outliers, func(i, j int) bool {
		return outliers[i].Index < outliers[j].Index
	})
	return outliers
}

// ChangePointEvent reports a regime shift detected by two-sided tabular CUSUM.
type ChangePointEvent struct {
	Step      int     `json:"step"`
	Value     float64 `json:"value"`
	Direction string  `json:"direction"` // "upward_shift" or "downward_shift"
	StatValue float64 `json:"stat_value"`
}

// CUSUMDetector implements a two-sided tabular Page-Hinkley / CUSUM mean-shift detector.
type CUSUMDetector struct {
	targetMean float64
	slack      float64
	threshold  float64
	posSum     float64
	negSum     float64
	step       int
}

// NewCUSUMDetector creates a two-sided tabular CUSUM detector for baseline mean targetMean,
// allowance slack delta, and decision threshold h.
func NewCUSUMDetector(targetMean, slack, threshold float64) *CUSUMDetector {
	return &CUSUMDetector{
		targetMean: targetMean,
		slack:      slack,
		threshold:  threshold,
	}
}

// Update ingests a new observation y and returns a non-nil ChangePointEvent if either
// the upward or downward cumulative sum crosses threshold.
func (d *CUSUMDetector) Update(y float64) *ChangePointEvent {
	idx := d.step
	d.step++

	d.posSum = math.Max(0, d.posSum+(y-d.targetMean-d.slack))
	d.negSum = math.Max(0, d.negSum+(d.targetMean-d.slack-y))

	if d.posSum > d.threshold {
		stat := d.posSum
		d.posSum = 0
		return &ChangePointEvent{
			Step:      idx,
			Value:     y,
			Direction: "upward_shift",
			StatValue: stat,
		}
	}
	if d.negSum > d.threshold {
		stat := d.negSum
		d.negSum = 0
		return &ChangePointEvent{
			Step:      idx,
			Value:     y,
			Direction: "downward_shift",
			StatValue: stat,
		}
	}
	return nil
}
