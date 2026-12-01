package resilience

import (
	"fmt"
	"math"
	"slices"
)

// CanaryGateAction describes the rollout transition recommended by EvaluateCanarySLOGate.
type CanaryGateAction string

const (
	CanaryActionHold            CanaryGateAction = "hold"
	CanaryActionAdvance         CanaryGateAction = "advance"
	CanaryActionPromoteComplete CanaryGateAction = "promote_complete"
	CanaryActionRollback        CanaryGateAction = "rollback"
)

// CanarySLOPolicy defines progressive traffic-step progression and SLO error/latency budgets.
type CanarySLOPolicy struct {
	Steps                  []int   `json:"steps"`
	MinSampleCount         int     `json:"min_sample_count"`
	MinAbortSampleCount    int     `json:"min_abort_sample_count"`
	MaxErrorRate           float64 `json:"max_error_rate"`
	MaxP95LatencyMS        float64 `json:"max_p95_latency_ms"`
	MaxConsecutiveFailures int     `json:"max_consecutive_failures"`
}

// CanaryObservationWindow captures observed telemetry for the current canary traffic step.
type CanaryObservationWindow struct {
	CurrentWeightPct    int       `json:"current_weight_pct"`
	TotalRequests       int       `json:"total_requests"`
	ErrorCount          int       `json:"error_count"`
	LatenciesMS         []float64 `json:"latencies_ms,omitempty"`
	P95LatencyMS        float64   `json:"p95_latency_ms,omitempty"`
	ConsecutiveFailures int       `json:"consecutive_failures"`
}

// CanaryGateDecision summarizes the evaluated SLO metrics and recommended traffic action.
type CanaryGateDecision struct {
	Action            CanaryGateAction `json:"action"`
	CurrentWeightPct  int              `json:"current_weight_pct"`
	NextWeightPct     int              `json:"next_weight_pct"`
	StepIndex         int              `json:"step_index"`
	TotalSteps        int              `json:"total_steps"`
	ObservedErrorRate float64          `json:"observed_error_rate"`
	ObservedP95MS     float64          `json:"observed_p95_ms"`
	SLOBreached       bool             `json:"slo_breached"`
	Reason            string           `json:"reason"`
}

func normalizeCanarySteps(raw []int) []int {
	var clean []int
	for _, s := range raw {
		if s > 0 && s <= 100 && !slices.Contains(clean, s) {
			clean = append(clean, s)
		}
	}
	slices.Sort(clean)
	if len(clean) == 0 {
		return []int{10, 50, 100}
	}
	if clean[len(clean)-1] < 100 {
		clean = append(clean, 100)
	}
	return clean
}

func computeNearestRankP95(latencies []float64, fallback float64) float64 {
	if len(latencies) == 0 {
		return max(0, fallback)
	}
	cp := make([]float64, 0, len(latencies))
	for _, v := range latencies {
		if !math.IsNaN(v) && !math.IsInf(v, 0) && v >= 0 {
			cp = append(cp, v)
		}
	}
	if len(cp) == 0 {
		return max(0, fallback)
	}
	slices.Sort(cp)
	idx := int(math.Ceil(0.95*float64(len(cp)))) - 1
	if idx < 0 {
		idx = 0
	}
	if idx >= len(cp) {
		idx = len(cp) - 1
	}
	return cp[idx]
}

// EvaluateCanarySLOGate evaluates observed canary error rate, p95 latency, and consecutive probe failures
// against policy, recommending immediate rollback on SLO breach, hold while gathering samples, or progressive advancement.
func EvaluateCanarySLOGate(policy CanarySLOPolicy, obs CanaryObservationWindow) CanaryGateDecision {
	steps := normalizeCanarySteps(policy.Steps)
	minSamples := max(1, policy.MinSampleCount)
	minAbort := policy.MinAbortSampleCount
	if minAbort <= 0 {
		minAbort = min(3, minSamples)
	}
	maxConsec := policy.MaxConsecutiveFailures
	if maxConsec <= 0 {
		maxConsec = 2
	}

	var errRate float64
	if obs.TotalRequests > 0 {
		errRate = float64(max(0, obs.ErrorCount)) / float64(obs.TotalRequests)
	}
	p95 := computeNearestRankP95(obs.LatenciesMS, obs.P95LatencyMS)

	curStepIdx := 0
	for i, st := range steps {
		if obs.CurrentWeightPct >= st {
			curStepIdx = i
		}
	}

	// 1. Immediate rollback on consecutive probe failures
	if obs.ConsecutiveFailures >= maxConsec {
		return CanaryGateDecision{
			Action:            CanaryActionRollback,
			CurrentWeightPct:  obs.CurrentWeightPct,
			NextWeightPct:     0,
			StepIndex:         curStepIdx,
			TotalSteps:        len(steps),
			ObservedErrorRate: errRate,
			ObservedP95MS:     p95,
			SLOBreached:       true,
			Reason:            fmt.Sprintf("consecutive failures %d >= threshold %d", obs.ConsecutiveFailures, maxConsec),
		}
	}

	// 2. Rollback on error-rate or p95 latency SLO breach once minimum abort sample floor is met
	if obs.TotalRequests >= minAbort {
		if policy.MaxErrorRate > 0 && errRate > policy.MaxErrorRate {
			return CanaryGateDecision{
				Action:            CanaryActionRollback,
				CurrentWeightPct:  obs.CurrentWeightPct,
				NextWeightPct:     0,
				StepIndex:         curStepIdx,
				TotalSteps:        len(steps),
				ObservedErrorRate: errRate,
				ObservedP95MS:     p95,
				SLOBreached:       true,
				Reason:            fmt.Sprintf("error rate %.2f%% exceeded SLO budget %.2f%%", errRate*100, policy.MaxErrorRate*100),
			}
		}
		if policy.MaxP95LatencyMS > 0 && p95 > policy.MaxP95LatencyMS {
			return CanaryGateDecision{
				Action:            CanaryActionRollback,
				CurrentWeightPct:  obs.CurrentWeightPct,
				NextWeightPct:     0,
				StepIndex:         curStepIdx,
				TotalSteps:        len(steps),
				ObservedErrorRate: errRate,
				ObservedP95MS:     p95,
				SLOBreached:       true,
				Reason:            fmt.Sprintf("p95 latency %.1f ms exceeded SLO budget %.1f ms", p95, policy.MaxP95LatencyMS),
			}
		}
	}

	// 3. Hold at current step if sample window is still warming up
	if obs.TotalRequests < minSamples {
		holdWeight := obs.CurrentWeightPct
		if holdWeight <= 0 {
			holdWeight = steps[0]
		}
		return CanaryGateDecision{
			Action:            CanaryActionHold,
			CurrentWeightPct:  obs.CurrentWeightPct,
			NextWeightPct:     holdWeight,
			StepIndex:         curStepIdx,
			TotalSteps:        len(steps),
			ObservedErrorRate: errRate,
			ObservedP95MS:     p95,
			SLOBreached:       false,
			Reason:            fmt.Sprintf("warming sample window (%d/%d requests)", obs.TotalRequests, minSamples),
		}
	}

	// 4. Advance to next higher weight step or complete 100% promotion
	for i, st := range steps {
		if st > obs.CurrentWeightPct {
			if st >= 100 {
				return CanaryGateDecision{
					Action:            CanaryActionPromoteComplete,
					CurrentWeightPct:  obs.CurrentWeightPct,
					NextWeightPct:     100,
					StepIndex:         i,
					TotalSteps:        len(steps),
					ObservedErrorRate: errRate,
					ObservedP95MS:     p95,
					Reason:            fmt.Sprintf("SLO healthy (err=%.2f%%, p95=%.1f ms); promoting to 100%%", errRate*100, p95),
				}
			}
			return CanaryGateDecision{
				Action:            CanaryActionAdvance,
				CurrentWeightPct:  obs.CurrentWeightPct,
				NextWeightPct:     st,
				StepIndex:         i,
				TotalSteps:        len(steps),
				ObservedErrorRate: errRate,
				ObservedP95MS:     p95,
				Reason:            fmt.Sprintf("SLO healthy (err=%.2f%%, p95=%.1f ms); advancing canary %d%% -> %d%%", errRate*100, p95, obs.CurrentWeightPct, st),
			}
		}
	}

	return CanaryGateDecision{
		Action:            CanaryActionPromoteComplete,
		CurrentWeightPct:  obs.CurrentWeightPct,
		NextWeightPct:     100,
		StepIndex:         len(steps) - 1,
		TotalSteps:        len(steps),
		ObservedErrorRate: errRate,
		ObservedP95MS:     p95,
		Reason:            "canary completed all rollout steps within SLO budget",
	}
}
