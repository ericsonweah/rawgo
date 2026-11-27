// Package monitor includes self-contained Peaks-Over-Threshold Generalized Pareto Distribution (GPD)
// tail latency SLO auditing incorporated from github.com/ericsonweah/rawgo/primitives/evt per RawGo's zero-dependency policy.
package monitor

import (
	"math"
	"sort"
)

// TailLatencyEVTReport summarizes Peaks-Over-Threshold GPD p99.9 VaR and Expected Shortfall for latency SLOs.
type TailLatencyEVTReport struct {
	ThresholdMs         float64 `json:"threshold_ms"`
	ExceedanceCount     int     `json:"exceedance_count"`
	ShapeXi             float64 `json:"shape_xi"`
	ScaleSigma          float64 `json:"scale_sigma"`
	VaR999Ms            float64 `json:"var_999_ms"`
	ExpectedShortfallMs float64 `json:"expected_shortfall_ms"`
	SLOBreached         bool    `json:"slo_breached"`
}

// EvaluateTailLatencyEVTSLO fits a Generalized Pareto Distribution (GPD) to latency exceedances above
// thresholdMs and checks whether the extreme 99.9% Expected Shortfall breaches maxAllowedESMs.
func EvaluateTailLatencyEVTSLO(latenciesMs []float64, thresholdMs, maxAllowedESMs float64) *TailLatencyEVTReport {
	var exc []float64
	for _, x := range latenciesMs {
		if x > thresholdMs {
			exc = append(exc, x-thresholdMs)
		}
	}
	sort.Float64s(exc)
	k := len(exc)
	if k < 2 {
		return &TailLatencyEVTReport{ThresholdMs: thresholdMs}
	}
	var s0, s1 float64
	for j, y := range exc {
		s0 += y
		s1 += (float64(k-1-j) / float64(k-1)) * y
	}
	a0 := s0 / float64(k)
	a1 := s1 / float64(k)
	denom := a0 - 2.0*a1
	xi := 0.0
	sigma := a0
	if math.Abs(denom) > 1e-12 && a0 > 0 {
		xi = 2.0 - a0/denom
		sigma = (2.0 * a0 * a1) / denom
	}
	if xi > 0.9 {
		xi = 0.9
	}
	if xi < -0.9 {
		xi = -0.9
	}
	ratio := (float64(len(latenciesMs)) / float64(k)) * 0.001 // 1 - 0.999
	var var999, es999 float64
	if math.Abs(xi) < 1e-7 {
		var999 = thresholdMs - sigma*math.Log(ratio)
		es999 = var999 + sigma
	} else {
		var999 = thresholdMs + (sigma/xi)*(math.Pow(ratio, -xi)-1.0)
		es999 = (var999 + sigma - xi*thresholdMs) / (1.0 - xi)
	}
	return &TailLatencyEVTReport{
		ThresholdMs:         thresholdMs,
		ExceedanceCount:     k,
		ShapeXi:             xi,
		ScaleSigma:          sigma,
		VaR999Ms:            var999,
		ExpectedShortfallMs: es999,
		SLOBreached:         es999 > maxAllowedESMs,
	}
}
