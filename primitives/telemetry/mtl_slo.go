// Origin: primitives/mtl (RawGo native first-party copy for standalone independence)
package telemetry

import "math"

// MTLSample represents a timestamped telemetry signal sample for SLO monitoring.
type MTLSample struct {
	TimestampSec float64            `json:"timestamp_sec"`
	Metrics      map[string]float64 `json:"metrics"`
}

// MTLSLOMonitor evaluates Metric Temporal Logic (MTL) quantitative robustness over telemetry traces
// for bounded response-time recovery and span interval consistency.
type MTLSLOMonitor struct {
	MaxLatencyMs       float64
	RecoveryWindowSec  float64
	SafeLatencyBoundMs float64
}

// NewMTLSLOMonitor creates a bounded-response MTL SLO monitor:
// Always_[0, T] ( latency_ms <= MaxLatencyMs OR Eventually_[0, RecoveryWindowSec] ( latency_ms <= SafeLatencyBoundMs ) ).
func NewMTLSLOMonitor(maxLatencyMs, recoveryWindowSec, safeLatencyBoundMs float64) *MTLSLOMonitor {
	return &MTLSLOMonitor{
		MaxLatencyMs:       maxLatencyMs,
		RecoveryWindowSec:  recoveryWindowSec,
		SafeLatencyBoundMs: safeLatencyBoundMs,
	}
}

// EvaluateRobustness computes the continuous quantitative robustness degree rho of the bounded recovery SLO.
func (m *MTLSLOMonitor) EvaluateRobustness(samples []MTLSample) float64 {
	if len(samples) == 0 {
		return math.Inf(-1)
	}
	minAlways := math.Inf(1)
	for i := range samples {
		t0 := samples[i].TimestampSec
		lat := samples[i].Metrics["latency_ms"]
		// Disjunct 1: latency_ms <= MaxLatencyMs
		rhoBound := m.MaxLatencyMs - lat

		// Disjunct 2: Eventually_[0, RecoveryWindowSec] ( latency_ms <= SafeLatencyBoundMs )
		maxEventually := math.Inf(-1)
		for j := i; j < len(samples); j++ {
			dt := samples[j].TimestampSec - t0
			if dt >= -1e-9 && dt <= m.RecoveryWindowSec+1e-9 {
				rhoRec := m.SafeLatencyBoundMs - samples[j].Metrics["latency_ms"]
				if rhoRec > maxEventually {
					maxEventually = rhoRec
				}
			}
		}

		rhoStep := math.Max(rhoBound, maxEventually)
		if rhoStep < minAlways {
			minAlways = rhoStep
		}
	}
	return minAlways
}
