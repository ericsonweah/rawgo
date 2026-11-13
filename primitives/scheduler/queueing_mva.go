// Package scheduler includes self-contained Mean Value Analysis (MVA) and Erlang-C worker pool
// capacity planning incorporated from github.com/ericsonweah/rawgo/primitives/queueing per RawGo's zero-dependency policy.
package scheduler

// WorkerPoolCapacityPlan holds Erlang-C and Closed MVA capacity metrics for a scheduled job pipeline.
type WorkerPoolCapacityPlan struct {
	RecommendedWorkers   int       `json:"recommended_workers"`
	OfferedLoad          float64   `json:"offered_load"`
	Utilization          float64   `json:"utilization"`
	ErlangCWaitProb      float64   `json:"erlang_c_wait_prob"`
	ExpectedMeanWaitSec  float64   `json:"expected_mean_wait_sec"`
	ClosedMVAThroughput  float64   `json:"closed_mva_throughput"`
	StageQueueLengths    []float64 `json:"stage_queue_lengths"`
	BottleneckStageIndex int       `json:"bottleneck_stage_index"`
}

func schedErlangB(c int, a float64) float64 {
	b := 1.0
	for k := 1; k <= c; k++ {
		b = (a * b) / (float64(k) + a*b)
	}
	return b
}

func schedErlangC(c int, a float64) float64 {
	eb := schedErlangB(c, a)
	cf := float64(c)
	return (cf * eb) / (cf - a*(1.0-eb))
}

// PlanWorkerPoolMVACapacity determines the minimum number of workers c needed so an M/M/c job queue
// with arrival rate lambda and service rate mu achieves mean wait time <= targetMaxWaitSec,
// and computes the Closed MVA throughput and queue lengths across pipeline stage demands for N concurrent jobs.
func PlanWorkerPoolMVACapacity(lambda, mu, targetMaxWaitSec float64, stageDemands []float64, concurrentJobs int) *WorkerPoolCapacityPlan {
	offered := lambda / mu
	minWorkers := int(offered) + 1
	if minWorkers < 1 {
		minWorkers = 1
	}

	chosenC := minWorkers
	var chosenEC, chosenWait, chosenRho float64
	for c := minWorkers; c <= minWorkers+128; c++ {
		rho := offered / float64(c)
		if rho >= 1.0 {
			continue
		}
		ec := schedErlangC(c, offered)
		lq := ec * rho / (1.0 - rho)
		wq := 0.0
		if lambda > 0 {
			wq = lq / lambda
		}
		chosenC = c
		chosenEC = ec
		chosenWait = wq
		chosenRho = rho
		if wq <= targetMaxWaitSec {
			break
		}
	}

	m := len(stageDemands)
	L := make([]float64, m)
	R := make([]float64, m)
	var X float64
	bottleneck := 0
	var maxD float64
	for i, d := range stageDemands {
		if d > maxD {
			maxD = d
			bottleneck = i
		}
	}
	for n := 1; n <= concurrentJobs; n++ {
		var sumR float64
		for i := 0; i < m; i++ {
			R[i] = stageDemands[i] * (1.0 + L[i])
			sumR += R[i]
		}
		if sumR > 0 {
			X = float64(n) / sumR
		}
		for i := 0; i < m; i++ {
			L[i] = X * R[i]
		}
	}

	return &WorkerPoolCapacityPlan{
		RecommendedWorkers:   chosenC,
		OfferedLoad:          offered,
		Utilization:          chosenRho,
		ErlangCWaitProb:      chosenEC,
		ExpectedMeanWaitSec:  chosenWait,
		ClosedMVAThroughput:  X,
		StageQueueLengths:    L,
		BottleneckStageIndex: bottleneck,
	}
}
