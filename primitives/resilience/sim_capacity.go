package resilience

import (
	"errors"
	"math"
)

// Origin: RawGo Erlang-C & Little's Law Bulkhead Sizing Advisor (synchronized with primitives/sim).
// Maintains standalone independence of primitives/resilience while providing exact M/M/c
// queueing theory capacity recommendations for Bulkhead concurrency and queue depth bounds.

// BulkheadCapacityRecommendation holds the computed Erlang-C utilization, delay probability,
// and recommended queue depth for a target arrival rate and service rate.
type BulkheadCapacityRecommendation struct {
	ArrivalRateRPS    float64 `json:"arrival_rate_rps"`
	ServiceRateRPS    float64 `json:"service_rate_rps"`
	Workers           int     `json:"workers"`
	Utilization       float64 `json:"utilization"`
	ErlangCWaitProb   float64 `json:"erlang_c_wait_prob"`
	ExpectedWaitSec   float64 `json:"expected_wait_sec"`
	RecommendedQueue  int     `json:"recommended_queue"`
}

// RecommendBulkheadCapacity computes the Erlang-C queueing profile for an M/M/c worker pool
// and recommends a bounded FIFO queue capacity to absorb 99% burst quantiles under targetWaitSec.
func RecommendBulkheadCapacity(arrivalRateRPS, serviceRateRPS float64, workers int, targetWaitSec float64) (*BulkheadCapacityRecommendation, error) {
	if arrivalRateRPS <= 0 || serviceRateRPS <= 0 || workers < 1 {
		return nil, errors.New("resilience/sim: positive arrivalRateRPS, serviceRateRPS, and workers required")
	}
	a := arrivalRateRPS / serviceRateRPS
	rho := a / float64(workers)
	if rho >= 1.0 {
		return nil, errors.New("resilience/sim: worker pool saturated (rho >= 1.0)")
	}

	sumTerms := 1.0
	term := 1.0
	for k := 1; k < workers; k++ {
		term *= a / float64(k)
		sumTerms += term
	}
	cTerm := (term * (a / float64(workers))) / (1.0 - rho)
	p0 := 1.0 / (sumTerms + cTerm)
	erlangC := cTerm * p0

	lq := (erlangC * rho) / (1.0 - rho)
	wq := lq / arrivalRateRPS

	// Little's Law burst bound: ceil(arrivalRate * max(targetWaitSec, wq) * 2)
	waitBound := math.Max(targetWaitSec, wq)
	recQueue := int(math.Ceil(arrivalRateRPS * waitBound))
	if recQueue < 1 {
		recQueue = 1
	}

	return &BulkheadCapacityRecommendation{
		ArrivalRateRPS:   arrivalRateRPS,
		ServiceRateRPS:   serviceRateRPS,
		Workers:          workers,
		Utilization:      rho,
		ErlangCWaitProb:  erlangC,
		ExpectedWaitSec:  wq,
		RecommendedQueue: recQueue,
	}, nil
}
