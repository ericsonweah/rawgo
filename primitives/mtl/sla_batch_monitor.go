package mtl

import (
	"math"
	"sort"
)

// TraceRobustnessEntry records the quantitative MTL robustness rho(formula, trace_i, 0)
// and earliest point-wise predicate margin breach for a single execution trace.
type TraceRobustnessEntry struct {
	TraceID            string  `json:"trace_id"`
	RobustnessRho      float64 `json:"robustness_rho"`
	Satisfied          bool    `json:"satisfied"`
	FirstNegativeTime  float64 `json:"first_negative_time,omitempty"`
	HasNegativeInstant bool    `json:"has_negative_instant"`
}

// NamedSignalTrace associates an identifier (e.g. workflow RunID) with a real-time signal trace.
type NamedSignalTrace struct {
	TraceID string         `json:"trace_id"`
	Samples []SignalSample `json:"samples"`
}

// SLABatchReport aggregates quantitative Metric Temporal Logic robustness across a batch of traces.
type SLABatchReport struct {
	TraceCount      int                    `json:"trace_count"`
	SatisfiedCount  int                    `json:"satisfied_count"`
	BreachCount     int                    `json:"breach_count"`
	BreachFraction  float64                `json:"breach_fraction"`
	MinRobustness   float64                `json:"min_robustness"`
	P05Robustness   float64                `json:"p05_robustness"`
	MedianRobustness float64               `json:"median_robustness"`
	P95Robustness   float64                `json:"p95_robustness"`
	Entries         []TraceRobustnessEntry `json:"entries"`
}

func quantileSorted(sorted []float64, q float64) float64 {
	n := len(sorted)
	if n == 0 {
		return math.NaN()
	}
	if n == 1 || q <= 0 {
		return sorted[0]
	}
	if q >= 1 {
		return sorted[n-1]
	}
	pos := q * float64(n-1)
	lo := int(math.Floor(pos))
	hi := int(math.Ceil(pos))
	if lo == hi {
		return sorted[lo]
	}
	frac := pos - float64(lo)
	return sorted[lo]*(1.0-frac) + sorted[hi]*frac
}

// EvaluateSLARobustnessBatch evaluates a Metric Temporal Logic SLA specification across a fleet
// of execution traces and computes worst-case, p05, median, and p95 quantitative robustness margins.
func EvaluateSLARobustnessBatch(traces []NamedSignalTrace, spec *MTLFormula) SLABatchReport {
	if len(traces) == 0 || spec == nil {
		return SLABatchReport{}
	}
	entries := make([]TraceRobustnessEntry, len(traces))
	rhos := make([]float64, 0, len(traces))
	var satCount, breachCount int

	for i, tr := range traces {
		rho := EvaluateMTLRobustness(tr.Samples, spec, 0)
		sat := rho >= 0 && !math.IsNaN(rho) && !math.IsInf(rho, -1)
		if sat {
			satCount++
		} else {
			breachCount++
		}

		var firstNegT float64
		hasNeg := false
		for j := range tr.Samples {
			// Check instantaneous satisfaction when spec is an outer Always operator
			checkFormula := spec
			if spec.Op == "always" && spec.Left != nil {
				checkFormula = spec.Left
			}
			inst := EvaluateMTLRobustness(tr.Samples, checkFormula, j)
			if inst < 0 {
				hasNeg = true
				firstNegT = tr.Samples[j].Time
				break
			}
		}

		entries[i] = TraceRobustnessEntry{
			TraceID:            tr.TraceID,
			RobustnessRho:      rho,
			Satisfied:          sat,
			FirstNegativeTime:  firstNegT,
			HasNegativeInstant: hasNeg,
		}
		rhos = append(rhos, rho)
	}

	sort.Float64s(rhos)
	return SLABatchReport{
		TraceCount:       len(traces),
		SatisfiedCount:   satCount,
		BreachCount:      breachCount,
		BreachFraction:   float64(breachCount) / float64(len(traces)),
		MinRobustness:    rhos[0],
		P05Robustness:    quantileSorted(rhos, 0.05),
		MedianRobustness: quantileSorted(rhos, 0.50),
		P95Robustness:    quantileSorted(rhos, 0.95),
		Entries:          entries,
	}
}

// BuildLinearSagaSLASpec constructs a canonical bounded-liveness + latency-ceiling MTL formula:
//
//	Always_[0, horizon] (latency_ms <= maxLatencyMs)  AND  Eventually_[0, settleDeadline] (unconsumed_tokens <= 0)
func BuildLinearSagaSLASpec(horizon, maxLatencyMs, settleDeadline float64) *MTLFormula {
	return &MTLFormula{
		Op: "and",
		Left: &MTLFormula{
			Op:    "always",
			Start: 0,
			End:   horizon,
			Left: &MTLFormula{
				Op:        "leq",
				Signal:    "latency_ms",
				Threshold: maxLatencyMs,
			},
		},
		Right: &MTLFormula{
			Op:    "eventually",
			Start: 0,
			End:   settleDeadline,
			Left: &MTLFormula{
				Op:        "leq",
				Signal:    "unconsumed_tokens",
				Threshold: 0.0,
			},
		},
	}
}
