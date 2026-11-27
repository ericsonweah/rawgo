// Package sim provides a zero-dependency discrete-event queueing simulator,
// analytical Erlang-C M/M/c solver, and Universal Scalability Law (USL) capacity
// planner.
package sim

import (
	"container/heap"
	"errors"
	"math"
	"sort"
)

var (
	// ErrUnstableQueue is returned when arrivalRate >= servers * serviceRate (utilization >= 1.0).
	ErrUnstableQueue = errors.New("sim: unstable queue (arrival rate >= total service capacity, rho >= 1)")
	// ErrInvalidQueueParams is returned when arrivalRate, serviceRate, or servers are non-positive.
	ErrInvalidQueueParams = errors.New("sim: arrivalRate, serviceRate, and servers must be positive")
)

// MMcAnalyticalMetrics holds exact steady-state Erlang-C queueing metrics for an M/M/c system.
type MMcAnalyticalMetrics struct {
	ArrivalRate       float64 `json:"arrival_rate"`
	ServiceRate       float64 `json:"service_rate"`
	Servers           int     `json:"servers"`
	Utilization       float64 `json:"utilization"`         // rho = lambda / (c * mu)
	ProbZero          float64 `json:"prob_zero"`           // P_0
	ErlangCProbWait   float64 `json:"erlang_c_prob_wait"`  // C(c, a) = P(wait > 0)
	ExpectedQueueLen  float64 `json:"expected_queue_len"`  // L_q
	ExpectedInSystem  float64 `json:"expected_in_system"`  // L = lambda * W
	ExpectedQueueWait float64 `json:"expected_queue_wait"` // W_q
	ExpectedSojourn   float64 `json:"expected_sojourn"`    // W = W_q + 1/mu
}

// SolveMMc computes the exact analytical Erlang-C steady-state metrics for an M/M/c queue.
func SolveMMc(arrivalRate, serviceRate float64, servers int) (*MMcAnalyticalMetrics, error) {
	if arrivalRate <= 0 || serviceRate <= 0 || servers < 1 {
		return nil, ErrInvalidQueueParams
	}
	a := arrivalRate / serviceRate
	rho := a / float64(servers)
	if rho >= 1.0 {
		return nil, ErrUnstableQueue
	}

	// Compute sum_{k=0}^{c-1} a^k / k! and (a^c / c!) * (1 / (1 - rho))
	sumTerms := 1.0
	term := 1.0
	for k := 1; k < servers; k++ {
		term *= a / float64(k)
		sumTerms += term
	}
	cTerm := (term * (a / float64(servers))) / (1.0 - rho)
	p0 := 1.0 / (sumTerms + cTerm)
	erlangC := cTerm * p0

	lq := (erlangC * rho) / (1.0 - rho)
	wq := lq / arrivalRate
	w := wq + (1.0 / serviceRate)
	l := arrivalRate * w

	return &MMcAnalyticalMetrics{
		ArrivalRate:       arrivalRate,
		ServiceRate:       serviceRate,
		Servers:           servers,
		Utilization:       rho,
		ProbZero:          p0,
		ErlangCProbWait:   erlangC,
		ExpectedQueueLen:  lq,
		ExpectedInSystem:  l,
		ExpectedQueueWait: wq,
		ExpectedSojourn:   w,
	}, nil
}

// USLReport summarizes Gunther's Universal Scalability Law at concurrency N.
type USLReport struct {
	Concurrency        int     `json:"concurrency"`
	BaseThroughput     float64 `json:"base_throughput"`
	SigmaContention    float64 `json:"sigma_contention"`
	KappaCoherency     float64 `json:"kappa_coherency"`
	RelativeCapacity   float64 `json:"relative_capacity"`
	PredictedThroughput float64 `json:"predicted_throughput"`
	PeakConcurrency    float64 `json:"peak_concurrency"`
}

// EvaluateUSL evaluates Gunther's Universal Scalability Law:
// C(N) = N / (1 + sigma*(N-1) + kappa*N*(N-1)).
func EvaluateUSL(concurrency int, baseThroughput, sigma, kappa float64) *USLReport {
	if concurrency < 1 {
		concurrency = 1
	}
	n := float64(concurrency)
	denom := 1.0 + sigma*(n-1.0) + kappa*n*(n-1.0)
	rel := n / denom
	var peak float64
	if kappa > 0 && sigma < 1.0 {
		peak = math.Sqrt((1.0 - sigma) / kappa)
	}
	return &USLReport{
		Concurrency:         concurrency,
		BaseThroughput:      baseThroughput,
		SigmaContention:     sigma,
		KappaCoherency:      kappa,
		RelativeCapacity:    rel,
		PredictedThroughput: baseThroughput * rel,
		PeakConcurrency:     peak,
	}
}

type simEventType int

const (
	evArrival simEventType = iota
	evDeparture
)

type simEvent struct {
	timestamp float64
	seq       uint64
	evType    simEventType
	reqID     int
	attempt   int
	arrivedAt float64
}

type eventHeap []simEvent

func (h eventHeap) Len() int { return len(h) }
func (h eventHeap) Less(i, j int) bool {
	if h[i].timestamp == h[j].timestamp {
		return h[i].seq < h[j].seq
	}
	return h[i].timestamp < h[j].timestamp
}
func (h eventHeap) Swap(i, j int)       { h[i], h[j] = h[j], h[i] }
func (h *eventHeap) Push(x any)         { *h = append(*h, x.(simEvent)) }
func (h *eventHeap) Pop() any           { old := *h; n := len(old); item := old[n-1]; *h = old[:n-1]; return item }

// SimulationConfig configures a deterministic discrete-event M/M/c queue simulation.
type SimulationConfig struct {
	ArrivalRate  float64 `json:"arrival_rate"`
	ServiceRate  float64 `json:"service_rate"`
	Servers      int     `json:"servers"`
	MaxQueueSize int     `json:"max_queue_size"` // 0 = unbounded
	MaxCustomers int     `json:"max_customers"`
	Seed         uint64  `json:"seed"`
}

// SimulationResult summarizes the empirical metrics of a discrete-event simulation run.
type SimulationResult struct {
	CompletedRequests int     `json:"completed_requests"`
	DroppedRequests   int     `json:"dropped_requests"`
	AvgWaitTime       float64 `json:"avg_wait_time"`
	AvgSojournTime    float64 `json:"avg_sojourn_time"`
	P50Sojourn        float64 `json:"p50_sojourn"`
	P95Sojourn        float64 `json:"p95_sojourn"`
	P99Sojourn        float64 `json:"p99_sojourn"`
}

// SimulateMMcQueue runs a deterministic discrete-event simulation of an M/M/c queueing system.
func SimulateMMcQueue(cfg SimulationConfig) (*SimulationResult, error) {
	if cfg.ArrivalRate <= 0 || cfg.ServiceRate <= 0 || cfg.Servers < 1 {
		return nil, ErrInvalidQueueParams
	}
	maxCust := cfg.MaxCustomers
	if maxCust <= 0 {
		maxCust = 2000
	}
	rng := cfg.Seed
	if rng == 0 {
		rng = 0x123456789ABCDEF0
	}
	nextUniform := func() float64 {
		rng += 0x9E3779B97F4A7C15
		z := rng
		z = (z ^ (z >> 30)) * 0xBF58476D1CE4E5B9
		z = (z ^ (z >> 27)) * 0x94D049BB133111EB
		z ^= z >> 31
		// Map to (0, 1) open interval
		u := float64(z>>11) / float64(uint64(1)<<53)
		if u <= 1e-12 {
			u = 1e-12
		}
		if u >= 1.0-1e-12 {
			u = 1.0 - 1e-12
		}
		return u
	}
	nextExp := func(rate float64) float64 {
		return -math.Log(nextUniform()) / rate
	}

	var pq eventHeap
	heap.Init(&pq)
	var seq uint64
	pushEv := func(ev simEvent) {
		seq++
		ev.seq = seq
		heap.Push(&pq, ev)
	}

	// Schedule initial customer arrivals
	t := 0.0
	for id := 0; id < maxCust; id++ {
		t += nextExp(cfg.ArrivalRate)
		pushEv(simEvent{
			timestamp: t,
			evType:    evArrival,
			reqID:     id,
			arrivedAt: t,
		})
	}

	busyServers := 0
	var waitQueue []simEvent
	var waits []float64
	var sojourns []float64
	dropped := 0

	for pq.Len() > 0 {
		ev := heap.Pop(&pq).(simEvent)
		now := ev.timestamp

		switch ev.evType {
		case evArrival:
			if busyServers < cfg.Servers {
				busyServers++
				svcTime := nextExp(cfg.ServiceRate)
				waits = append(waits, 0)
				sojourns = append(sojourns, svcTime)
				pushEv(simEvent{
					timestamp: now + svcTime,
					evType:    evDeparture,
					reqID:     ev.reqID,
				})
			} else {
				if cfg.MaxQueueSize > 0 && len(waitQueue) >= cfg.MaxQueueSize {
					dropped++
					continue
				}
				waitQueue = append(waitQueue, ev)
			}
		case evDeparture:
			if len(waitQueue) > 0 {
				nextReq := waitQueue[0]
				waitQueue = waitQueue[1:]
				wTime := now - nextReq.arrivedAt
				svcTime := nextExp(cfg.ServiceRate)
				waits = append(waits, wTime)
				sojourns = append(sojourns, wTime+svcTime)
				pushEv(simEvent{
					timestamp: now + svcTime,
					evType:    evDeparture,
					reqID:     nextReq.reqID,
				})
			} else {
				busyServers--
			}
		}
	}

	if len(sojourns) == 0 {
		return &SimulationResult{DroppedRequests: dropped}, nil
	}
	var sumW, sumS float64
	for i := range sojourns {
		sumW += waits[i]
		sumS += sojourns[i]
	}
	sort.Float64s(sojourns)
	pct := func(q float64) float64 {
		idx := int(q * float64(len(sojourns)-1))
		return sojourns[idx]
	}

	return &SimulationResult{
		CompletedRequests: len(sojourns),
		DroppedRequests:   dropped,
		AvgWaitTime:       sumW / float64(len(waits)),
		AvgSojournTime:    sumS / float64(len(sojourns)),
		P50Sojourn:        pct(0.50),
		P95Sojourn:        pct(0.95),
		P99Sojourn:        pct(0.99),
	}, nil
}
