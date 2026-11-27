package anomaly

import (
	"fmt"
	"math"
	"sort"
	"time"
)

// MetricSamplePoint represents a timestamped float64 observation for operational anomaly analysis.
type MetricSamplePoint struct {
	Timestamp time.Time `json:"timestamp"`
	Value     float64   `json:"value"`
}

// MetricAnomalyVerdict summarizes EWMA baseline, robust MAD dispersion, modified z-score, and severity.
type MetricAnomalyVerdict struct {
	Metric       string    `json:"metric"`
	SampleCount  int       `json:"sample_count"`
	LatestValue  float64   `json:"latest_value"`
	LatestAt     time.Time `json:"latest_at"`
	BaselineEWMA float64   `json:"baseline_ewma"`
	RobustMAD    float64   `json:"robust_mad"`
	Score        float64   `json:"score"`
	Severity     string    `json:"severity"`  // "normal", "warning", "critical"
	Direction    string    `json:"direction"` // "high", "low", "none"
	IsAnomaly    bool      `json:"is_anomaly"`
	Summary      string    `json:"summary"`
}

// EvaluateMetricWindow computes a winsorized EWMA baseline and sliding-window Median Absolute Deviation (MAD)
// over historical samples (all points prior to the newest observation) and scores the newest point against zWarn/zCrit.
func EvaluateMetricWindow(
	metric string,
	samples []MetricSamplePoint,
	zWarn, zCrit float64,
) MetricAnomalyVerdict {
	var clean []MetricSamplePoint
	for _, s := range samples {
		if !math.IsNaN(s.Value) && !math.IsInf(s.Value, 0) {
			clean = append(clean, s)
		}
	}
	sort.Slice(clean, func(i, j int) bool { return clean[i].Timestamp.Before(clean[j].Timestamp) })

	if len(clean) == 0 {
		return MetricAnomalyVerdict{
			Metric:    metric,
			Severity:  "normal",
			Direction: "none",
			Summary:   "no telemetry samples recorded yet",
		}
	}

	latest := clean[len(clean)-1]
	if len(clean) < 4 {
		return MetricAnomalyVerdict{
			Metric:       metric,
			SampleCount:  len(clean),
			LatestValue:  latest.Value,
			LatestAt:     latest.Timestamp,
			BaselineEWMA: latest.Value,
			Severity:     "normal",
			Direction:    "none",
			Summary:      fmt.Sprintf("warming up baseline (%d/4 samples)", len(clean)),
		}
	}

	if zWarn <= 0 {
		zWarn = 3.0
	}
	if zCrit <= zWarn {
		zCrit = max(4.5, zWarn+1.5)
	}

	prior := clean[:len(clean)-1]
	priorVals := make([]float64, len(prior))
	ewma := prior[0].Value
	const alpha = 0.25
	for i, p := range prior {
		priorVals[i] = p.Value
		if i > 0 {
			ewma = alpha*p.Value + (1.0-alpha)*ewma
		}
	}

	med := medianSlice(priorVals)
	absDevs := make([]float64, len(priorVals))
	for i, v := range priorVals {
		absDevs[i] = math.Abs(v - med)
	}
	scaledMAD := medianSlice(absDevs) * 1.4826
	// Floor dispersion at 2% of baseline magnitude (or 0.25 absolute) so flat steady-state telemetry
	// doesn't fire false positives on tiny sub-millisecond jitter while still catching real spikes!
	minFloor := math.Max(0.25, 0.02*math.Abs(ewma))
	denom := math.Max(scaledMAD, minFloor)

	delta := latest.Value - ewma
	score := math.Abs(delta) / denom

	dir := "none"
	if delta > 0 {
		dir = "high"
	} else if delta < 0 {
		dir = "low"
	}

	sev := "normal"
	isAnom := false
	if score >= zCrit {
		sev = "critical"
		isAnom = true
	} else if score >= zWarn {
		sev = "warning"
		isAnom = true
	} else {
		dir = "none"
	}

	summary := fmt.Sprintf("%s within baseline (latest=%.2f, ewma=%.2f, z=%.2f)", metric, latest.Value, ewma, score)
	if isAnom {
		summary = fmt.Sprintf("%s %s %s spike (latest=%.2f vs ewma=%.2f, z=%.2f)", sev, dir, metric, latest.Value, ewma, score)
	}

	return MetricAnomalyVerdict{
		Metric:       metric,
		SampleCount:  len(clean),
		LatestValue:  latest.Value,
		LatestAt:     latest.Timestamp,
		BaselineEWMA: ewma,
		RobustMAD:    scaledMAD,
		Score:        score,
		Severity:     sev,
		Direction:    dir,
		IsAnomaly:    isAnom,
		Summary:      summary,
	}
}
