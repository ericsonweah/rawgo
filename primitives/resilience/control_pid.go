package resilience

import (
	"math"
)

// KalmanPIDConcurrencyController combines a 1D scalar Kalman Filter (filtering noisy P99 RTT
// measurements) with an Anti-Windup PID Controller to dynamically adjust service bulkhead
// concurrency limits toward a target SLO latency natively inside primitives/resilience.
type KalmanPIDConcurrencyController struct {
	TargetLatencyMs float64
	MinLimit        int
	MaxLimit        int
	CurrentLimit    float64
	// Scalar Kalman Filter state
	estLatency float64
	errCov     float64
	processQ   float64
	measureR   float64
	// Anti-windup PID state
	Kp       float64
	Ki       float64
	Kd       float64
	integral float64
	prevErr  float64
	hasPrev  bool
}

// NewKalmanPIDConcurrencyController creates a closed-loop latency-SLO concurrency limit controller.
func NewKalmanPIDConcurrencyController(targetLatencyMs float64, initialLimit, minLimit, maxLimit int) *KalmanPIDConcurrencyController {
	if minLimit < 1 {
		minLimit = 1
	}
	if maxLimit < minLimit {
		maxLimit = minLimit * 10
	}
	return &KalmanPIDConcurrencyController{
		TargetLatencyMs: targetLatencyMs,
		MinLimit:        minLimit,
		MaxLimit:        maxLimit,
		CurrentLimit:    float64(initialLimit),
		estLatency:      targetLatencyMs,
		errCov:          1.0,
		processQ:        0.05,
		measureR:        0.5,
		Kp:              0.4,
		Ki:              0.15,
		Kd:              0.05,
	}
}

// ObserveAndAdjust filters the observed sampleLatencyMs with the scalar Kalman filter and
// updates the concurrency limit via the anti-windup PID control law.
func (c *KalmanPIDConcurrencyController) ObserveAndAdjust(sampleLatencyMs float64) (newLimit int, filteredLatencyMs float64) {
	// 1. Scalar Kalman Predict & Update
	pPred := c.errCov + c.processQ
	kalmanGain := pPred / (pPred + c.measureR)
	c.estLatency = c.estLatency + kalmanGain*(sampleLatencyMs-c.estLatency)
	c.errCov = (1.0 - kalmanGain) * pPred

	// 2. Error > 0 when filtered latency is below target (headroom to increase concurrency);
	//    Error < 0 when filtered latency exceeds target (must shed concurrency).
	errVal := (c.TargetLatencyMs - c.estLatency) / math.Max(1.0, c.TargetLatencyMs)
	deriv := 0.0
	if c.hasPrev {
		deriv = errVal - c.prevErr
	}
	c.prevErr = errVal
	c.hasPrev = true

	candInt := c.integral + errVal
	delta := (c.Kp*errVal + c.Ki*candInt + c.Kd*deriv) * float64(c.MaxLimit-c.MinLimit) * 0.1
	rawNext := c.CurrentLimit + delta

	clamped := math.Max(float64(c.MinLimit), math.Min(float64(c.MaxLimit), rawNext))
	if rawNext == clamped {
		c.integral = candInt
	}
	c.CurrentLimit = clamped
	return int(math.Round(clamped)), c.estLatency
}
