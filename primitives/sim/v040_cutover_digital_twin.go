package sim

import (
	"container/heap"
	"fmt"
	"math"
	"sort"
	"strings"
)

// CutoverTwinScenario configures a seeded discrete-event network, retry, and queue-drain
// digital twin simulation prior to production release rollout.
type CutoverTwinScenario struct {
	ScenarioLabel          string  `json:"scenario_label"`
	TargetRPS              float64 `json:"target_rps"`
	BaseServiceLatencyMS   float64 `json:"base_service_latency_ms"`
	WorkerReplicas         int     `json:"worker_replicas"`
	PerReplicaConcurrency  int     `json:"per_replica_concurrency"`
	MaxQueueDepth          int     `json:"max_queue_depth"`
	ClientTimeoutMS        float64 `json:"client_timeout_ms"`
	MaxRetries             int     `json:"max_retries"`
	RetryBackoffMS         float64 `json:"retry_backoff_ms"`
	CanaryTrafficPct       float64 `json:"canary_traffic_pct"`
	DurationSec            float64 `json:"duration_sec"`
	DrainExistingInFlight  int     `json:"drain_existing_in_flight"`
	InjectNetworkPartition bool    `json:"inject_network_partition"`
	PartitionDurationMS    float64 `json:"partition_duration_ms"`
	PartitionDropPct       float64 `json:"partition_drop_pct"`
	Seed                   uint64  `json:"seed"`
}

// CutoverTwinBucket summarizes empirical metrics within one discrete time slice of the simulation.
type CutoverTwinBucket struct {
	BucketIndex      int     `json:"bucket_index"`
	WindowStartMS    float64 `json:"window_start_ms"`
	WindowEndMS      float64 `json:"window_end_ms"`
	Phase            string  `json:"phase"`
	DispatchedCount  int     `json:"dispatched_count"`
	RetryCount       int     `json:"retry_count"`
	DroppedCount     int     `json:"dropped_count"`
	BucketP99MS      float64 `json:"bucket_p99_ms"`
	PeakQueueInSlice int     `json:"peak_queue_in_slice"`
}

// CutoverTwinReport captures predicted tail latency, retry amplification, queue saturation,
// USL capacity ceiling, and rollout gate verdict for a CutoverTwinScenario.
type CutoverTwinReport struct {
	ScenarioLabel            string              `json:"scenario_label"`
	Seed                     uint64              `json:"seed"`
	EffectiveServers         int                 `json:"effective_servers"`
	OriginatingRequests      int                 `json:"originating_requests"`
	TotalDispatchedAttempts  int                 `json:"total_dispatched_attempts"`
	SucceededRequests        int                 `json:"succeeded_requests"`
	QueueRejectedAttempts    int                 `json:"queue_rejected_attempts"`
	TimedOutAttempts         int                 `json:"timed_out_attempts"`
	ExhaustedRequests        int                 `json:"exhausted_requests"`
	RetryAmplificationFactor float64             `json:"retry_amplification_factor"`
	SuccessRatePct           float64             `json:"success_rate_pct"`
	QueueDropPct             float64             `json:"queue_drop_pct"`
	P50LatencyMS             float64             `json:"p50_latency_ms"`
	P95LatencyMS             float64             `json:"p95_latency_ms"`
	P99LatencyMS             float64             `json:"p99_latency_ms"`
	MaxQueueDepthObserved    int                 `json:"max_queue_depth_observed"`
	DrainCompletionMS        float64             `json:"drain_completion_ms"`
	SteadyStateUtilization   float64             `json:"steady_state_utilization"`
	AnalyticalErlangCWaitMS  float64             `json:"analytical_erlang_c_wait_ms"`
	USLPeakConcurrency       float64             `json:"usl_peak_concurrency"`
	USLPredictedMaxRPS       float64             `json:"usl_predicted_max_rps"`
	Verdict                  string              `json:"verdict"`
	GatePassed               bool                `json:"gate_passed"`
	TimelineBuckets          []CutoverTwinBucket `json:"timeline_buckets"`
	Recommendations          []string            `json:"recommendations"`
}

// CutoverTwinComparison compares a baseline twin scenario against a candidate/fault twin scenario.
type CutoverTwinComparison struct {
	Baseline              CutoverTwinReport `json:"baseline"`
	Candidate             CutoverTwinReport `json:"candidate"`
	P99DeltaMS            float64           `json:"p99_delta_ms"`
	RetryAmpDelta         float64           `json:"retry_amp_delta"`
	SuccessRateDeltaPct   float64           `json:"success_rate_delta_pct"`
	CandidateRecommended  bool              `json:"candidate_recommended"`
	Summary               string            `json:"summary"`
}

type twinEvKind int

const (
	twinEvAttemptArrival twinEvKind = iota
	twinEvWorkerFinish
)

type twinEvent struct {
	timeMS      float64
	seq         uint64
	kind        twinEvKind
	reqID       int
	attempt     int
	originMS    float64
	isDrainSeed bool
}

type twinEventHeap []twinEvent

func (h twinEventHeap) Len() int { return len(h) }
func (h twinEventHeap) Less(i, j int) bool {
	if h[i].timeMS == h[j].timeMS {
		return h[i].seq < h[j].seq
	}
	return h[i].timeMS < h[j].timeMS
}
func (h twinEventHeap) Swap(i, j int) { h[i], h[j] = h[j], h[i] }
func (h *twinEventHeap) Push(x any)   { *h = append(*h, x.(twinEvent)) }
func (h *twinEventHeap) Pop() any {
	old := *h
	n := len(old)
	it := old[n-1]
	*h = old[:n-1]
	return it
}

type queuedTwinAttempt struct {
	reqID       int
	attempt     int
	originMS    float64
	enqueuedMS  float64
	isDrainSeed bool
}

func roundTwin2(v float64) float64 {
	return math.Round(v*100.0) / 100.0
}

func roundTwin3(v float64) float64 {
	return math.Round(v*1000.0) / 1000.0
}

func percentileSorted(vals []float64, q float64) float64 {
	if len(vals) == 0 {
		return 0
	}
	idx := int(math.Ceil(q*float64(len(vals)))) - 1
	if idx < 0 {
		idx = 0
	}
	if idx >= len(vals) {
		idx = len(vals) - 1
	}
	return vals[idx]
}

// SimulateCutoverDigitalTwin runs a deterministic seeded discrete-event simulation of traffic,
// bounded worker queues, connection draining, optional network partition faults, and client retry storms.
func SimulateCutoverDigitalTwin(cfg CutoverTwinScenario) (*CutoverTwinReport, error) {
	label := strings.TrimSpace(cfg.ScenarioLabel)
	if label == "" {
		label = "canary-cutover-twin"
	}
	if cfg.TargetRPS <= 0 {
		cfg.TargetRPS = 180
	}
	if cfg.BaseServiceLatencyMS <= 0 {
		cfg.BaseServiceLatencyMS = 24
	}
	if cfg.WorkerReplicas <= 0 {
		cfg.WorkerReplicas = 3
	}
	if cfg.PerReplicaConcurrency <= 0 {
		cfg.PerReplicaConcurrency = 4
	}
	if cfg.MaxQueueDepth <= 0 {
		cfg.MaxQueueDepth = 64
	}
	if cfg.ClientTimeoutMS <= 0 {
		cfg.ClientTimeoutMS = 180
	}
	if cfg.MaxRetries < 0 {
		cfg.MaxRetries = 0
	}
	if cfg.MaxRetries > 6 {
		cfg.MaxRetries = 6
	}
	if cfg.RetryBackoffMS <= 0 {
		cfg.RetryBackoffMS = 35
	}
	if cfg.CanaryTrafficPct <= 0 || cfg.CanaryTrafficPct > 100 {
		cfg.CanaryTrafficPct = 100
	}
	if cfg.DurationSec <= 0 {
		cfg.DurationSec = 10
	}
	if cfg.DurationSec > 30 {
		cfg.DurationSec = 30
	}
	if cfg.DrainExistingInFlight < 0 {
		cfg.DrainExistingInFlight = 0
	}
	if cfg.DrainExistingInFlight > 500 {
		cfg.DrainExistingInFlight = 500
	}
	if cfg.InjectNetworkPartition {
		if cfg.PartitionDurationMS <= 0 {
			cfg.PartitionDurationMS = 2200
		}
		if cfg.PartitionDropPct <= 0 {
			cfg.PartitionDropPct = 55
		}
		if cfg.PartitionDropPct > 100 {
			cfg.PartitionDropPct = 100
		}
	}
	seed := cfg.Seed
	if seed == 0 {
		seed = 0x517CC1B727220A95
	}

	rng := seed
	nextUniform := func() float64 {
		rng += 0x9E3779B97F4A7C15
		z := rng
		z = (z ^ (z >> 30)) * 0xBF58476D1CE4E5B9
		z = (z ^ (z >> 27)) * 0x94D049BB133111EB
		z ^= z >> 31
		u := float64(z>>11) / float64(uint64(1)<<53)
		if u <= 1e-12 {
			u = 1e-12
		}
		if u >= 1.0-1e-12 {
			u = 1.0 - 1e-12
		}
		return u
	}
	nextExpMS := func(meanMS float64) float64 {
		return -math.Log(nextUniform()) * meanMS
	}

	servers := cfg.WorkerReplicas * cfg.PerReplicaConcurrency
	singleWorkerRPS := 1000.0 / cfg.BaseServiceLatencyMS
	usl := EvaluateUSL(servers, singleWorkerRPS, 0.025, 0.0008)
	// Contention factor from USL slightly stretches effective service latency at high concurrency.
	contentionStretch := float64(servers) / math.Max(1.0, usl.RelativeCapacity)
	effectiveMeanServiceMS := cfg.BaseServiceLatencyMS * contentionStretch

	serviceRatePerServerSec := 1000.0 / effectiveMeanServiceMS
	steadyRho := cfg.TargetRPS / (float64(servers) * serviceRatePerServerSec)
	var analyticalWaitMS float64
	if mmc, err := SolveMMc(cfg.TargetRPS, serviceRatePerServerSec, servers); err == nil {
		analyticalWaitMS = roundTwin2(mmc.ExpectedQueueWait * 1000.0)
	}

	horizonMS := cfg.DurationSec * 1000.0
	const numBuckets = 6
	bucketWidthMS := horizonMS / float64(numBuckets)
	partStartMS := horizonMS * 0.35
	partEndMS := partStartMS + cfg.PartitionDurationMS

	buckets := make([]CutoverTwinBucket, numBuckets)
	bucketLatencies := make([][]float64, numBuckets)
	for b := 0; b < numBuckets; b++ {
		wStart := float64(b) * bucketWidthMS
		wEnd := float64(b+1) * bucketWidthMS
		phase := "steady"
		if b == 0 && cfg.DrainExistingInFlight > 0 {
			phase = "cutover-drain"
		}
		if cfg.InjectNetworkPartition && wEnd > partStartMS && wStart < partEndMS {
			phase = "partition-fault"
		} else if cfg.InjectNetworkPartition && wStart >= partEndMS && wStart < partEndMS+bucketWidthMS {
			phase = "recovery-drain"
		}
		buckets[b] = CutoverTwinBucket{
			BucketIndex:   b,
			WindowStartMS: roundTwin2(wStart),
			WindowEndMS:   roundTwin2(wEnd),
			Phase:         phase,
		}
	}
	bucketIndexFor := func(tMS float64) int {
		idx := int(tMS / bucketWidthMS)
		if idx < 0 {
			return 0
		}
		if idx >= numBuckets {
			return numBuckets - 1
		}
		return idx
	}

	var pq twinEventHeap
	heap.Init(&pq)
	var seq uint64
	push := func(ev twinEvent) {
		seq++
		ev.seq = seq
		heap.Push(&pq, ev)
	}

	reqCounter := 0
	// Seed pre-existing in-flight requests that must drain across cutover at t = 0.
	for d := 0; d < cfg.DrainExistingInFlight; d++ {
		reqCounter++
		push(twinEvent{
			timeMS:      0,
			kind:        twinEvAttemptArrival,
			reqID:       reqCounter,
			attempt:     0,
			originMS:    0,
			isDrainSeed: true,
		})
	}

	// Schedule external Poisson arrivals up to horizonMS (bounded to 6000 originating requests for deterministic speed).
	meanInterArrivalMS := 1000.0 / cfg.TargetRPS
	curT := nextExpMS(meanInterArrivalMS)
	for curT < horizonMS && reqCounter-cfg.DrainExistingInFlight < 6000 {
		reqCounter++
		push(twinEvent{
			timeMS:   curT,
			kind:     twinEvAttemptArrival,
			reqID:    reqCounter,
			attempt:  0,
			originMS: curT,
		})
		curT += nextExpMS(meanInterArrivalMS)
	}

	originatingTotal := reqCounter
	busyWorkers := 0
	waitQueue := make([]queuedTwinAttempt, 0, cfg.MaxQueueDepth)
	maxQueueObserved := 0

	totalAttempts := 0
	queueRejected := 0
	timedOutAttempts := 0
	succeededReqs := 0
	exhaustedReqs := 0
	drainCompletionMS := 0.0
	completedE2ELatencies := make([]float64, 0, originatingTotal)
	reqCompleted := make(map[int]bool, originatingTotal)

	scheduleRetryOrFail := func(nowMS float64, reqID, attempt int, originMS float64, isDrain bool) {
		if reqCompleted[reqID] {
			return
		}
		if attempt < cfg.MaxRetries {
			backoff := cfg.RetryBackoffMS * math.Pow(2.0, float64(attempt))
			jitter := backoff * (0.75 + 0.5*nextUniform())
			push(twinEvent{
				timeMS:      nowMS + jitter,
				kind:        twinEvAttemptArrival,
				reqID:       reqID,
				attempt:     attempt + 1,
				originMS:    originMS,
				isDrainSeed: isDrain,
			})
		} else {
			exhaustedReqs++
		}
	}

	startService := func(nowMS float64, item queuedTwinAttempt) {
		busyWorkers++
		// Sample shifted-exponential + baseline floor service duration.
		svcMS := (0.35 * effectiveMeanServiceMS) + nextExpMS(0.65*effectiveMeanServiceMS)
		inPartition := cfg.InjectNetworkPartition && nowMS >= partStartMS && nowMS <= partEndMS
		partitionDropped := false
		if inPartition && (nextUniform()*100.0) < cfg.PartitionDropPct {
			partitionDropped = true
			svcMS = cfg.ClientTimeoutMS + 25.0 + nextExpMS(40.0)
		}
		finishMS := nowMS + svcMS
		push(twinEvent{
			timeMS:      finishMS,
			kind:        twinEvWorkerFinish,
			reqID:       item.reqID,
			attempt:     item.attempt,
			originMS:    item.originMS,
			isDrainSeed: item.isDrainSeed,
		})
		_ = partitionDropped
	}

	for pq.Len() > 0 {
		ev := heap.Pop(&pq).(twinEvent)
		bIdx := bucketIndexFor(ev.timeMS)

		switch ev.kind {
		case twinEvAttemptArrival:
			if reqCompleted[ev.reqID] {
				continue
			}
			totalAttempts++
			buckets[bIdx].DispatchedCount++
			if ev.attempt > 0 {
				buckets[bIdx].RetryCount++
			}
			item := queuedTwinAttempt{
				reqID:       ev.reqID,
				attempt:     ev.attempt,
				originMS:    ev.originMS,
				enqueuedMS:  ev.timeMS,
				isDrainSeed: ev.isDrainSeed,
			}
			if busyWorkers < servers {
				startService(ev.timeMS, item)
			} else if len(waitQueue) < cfg.MaxQueueDepth {
				waitQueue = append(waitQueue, item)
				if len(waitQueue) > maxQueueObserved {
					maxQueueObserved = len(waitQueue)
				}
				if len(waitQueue) > buckets[bIdx].PeakQueueInSlice {
					buckets[bIdx].PeakQueueInSlice = len(waitQueue)
				}
			} else {
				queueRejected++
				buckets[bIdx].DroppedCount++
				scheduleRetryOrFail(ev.timeMS, ev.reqID, ev.attempt, ev.originMS, ev.isDrainSeed)
			}

		case twinEvWorkerFinish:
			busyWorkers--
			attemptElapsed := ev.timeMS - ev.originMS
			// Check whether this specific attempt exceeded ClientTimeoutMS since its dispatch or total budget.
			if !reqCompleted[ev.reqID] {
				// Single-attempt timeout check:
				if attemptElapsed > cfg.ClientTimeoutMS*float64(ev.attempt+1) {
					timedOutAttempts++
					buckets[bIdx].DroppedCount++
					scheduleRetryOrFail(ev.timeMS, ev.reqID, ev.attempt, ev.originMS, ev.isDrainSeed)
				} else {
					reqCompleted[ev.reqID] = true
					succeededReqs++
					completedE2ELatencies = append(completedE2ELatencies, attemptElapsed)
					bucketLatencies[bIdx] = append(bucketLatencies[bIdx], attemptElapsed)
					if ev.isDrainSeed && ev.timeMS > drainCompletionMS {
						drainCompletionMS = ev.timeMS
					}
				}
			}

			// Drain waiting queue into freed worker slot, skipping already-expired queued attempts.
			for len(waitQueue) > 0 && busyWorkers < servers {
				nextItem := waitQueue[0]
				waitQueue = waitQueue[1:]
				if reqCompleted[nextItem.reqID] {
					continue
				}
				if ev.timeMS-nextItem.enqueuedMS > cfg.ClientTimeoutMS {
					timedOutAttempts++
					buckets[bIdx].DroppedCount++
					scheduleRetryOrFail(ev.timeMS, nextItem.reqID, nextItem.attempt, nextItem.originMS, nextItem.isDrainSeed)
					continue
				}
				startService(ev.timeMS, nextItem)
			}
		}
	}

	sort.Float64s(completedE2ELatencies)
	for b := 0; b < numBuckets; b++ {
		if len(bucketLatencies[b]) > 0 {
			sort.Float64s(bucketLatencies[b])
			buckets[b].BucketP99MS = roundTwin2(percentileSorted(bucketLatencies[b], 0.99))
		}
	}

	var ampFactor, successPct, dropPct float64
	if originatingTotal > 0 {
		ampFactor = roundTwin3(float64(totalAttempts) / float64(originatingTotal))
		successPct = roundTwin2((float64(succeededReqs) / float64(originatingTotal)) * 100.0)
	}
	if totalAttempts > 0 {
		dropPct = roundTwin2((float64(queueRejected) / float64(totalAttempts)) * 100.0)
	}

	p50 := roundTwin2(percentileSorted(completedE2ELatencies, 0.50))
	p95 := roundTwin2(percentileSorted(completedE2ELatencies, 0.95))
	p99 := roundTwin2(percentileSorted(completedE2ELatencies, 0.99))

	verdict := "SAFE_TO_ROLLOUT"
	gatePassed := true
	var recs []string

	if successPct < 95.0 || ampFactor >= 1.45 || dropPct >= 5.0 || steadyRho >= 1.0 {
		verdict = "METASTABLE_COLLAPSE_RISK"
		gatePassed = false
		recs = append(recs, fmt.Sprintf("Halt rollout: retry amplification %.2fx and success %.2f%% indicate metastable queue/retry collapse.", ampFactor, successPct))
		if steadyRho >= 0.85 {
			recs = append(recs, fmt.Sprintf("Scale WorkerReplicas above %d (current steady utilization %.2f).", cfg.WorkerReplicas, steadyRho))
		}
		if cfg.MaxRetries > 1 {
			recs = append(recs, "Cap client retries with token-bucket retry budgets (<= 10% extra load) and widenRetryBackoffMS.")
		}
	} else if successPct < 99.0 || ampFactor >= 1.15 || p99 > cfg.ClientTimeoutMS*0.85 {
		verdict = "THROTTLE_RETRIES_WARN"
		gatePassed = true
		recs = append(recs, fmt.Sprintf("Canary rollout admissible with caution: p99=%.2fms (timeout=%.0fms), retry amplification=%.2fx.", p99, cfg.ClientTimeoutMS, ampFactor))
	} else {
		recs = append(recs, fmt.Sprintf("Cutover twin healthy: p99=%.2fms, %.2f%% success, %.2fx retry amplification across %d workers.", p99, successPct, ampFactor, servers))
	}

	return &CutoverTwinReport{
		ScenarioLabel:            label,
		Seed:                     seed,
		EffectiveServers:         servers,
		OriginatingRequests:      originatingTotal,
		TotalDispatchedAttempts:  totalAttempts,
		SucceededRequests:        succeededReqs,
		QueueRejectedAttempts:    queueRejected,
		TimedOutAttempts:         timedOutAttempts,
		ExhaustedRequests:        exhaustedReqs,
		RetryAmplificationFactor: ampFactor,
		SuccessRatePct:           successPct,
		QueueDropPct:             dropPct,
		P50LatencyMS:             p50,
		P95LatencyMS:             p95,
		P99LatencyMS:             p99,
		MaxQueueDepthObserved:    maxQueueObserved,
		DrainCompletionMS:        roundTwin2(drainCompletionMS),
		SteadyStateUtilization:   roundTwin3(steadyRho),
		AnalyticalErlangCWaitMS:  analyticalWaitMS,
		USLPeakConcurrency:       roundTwin2(usl.PeakConcurrency),
		USLPredictedMaxRPS:       roundTwin2(usl.PredictedThroughput),
		Verdict:                  verdict,
		GatePassed:               gatePassed,
		TimelineBuckets:          buckets,
		Recommendations:          recs,
	}, nil
}

// CompareCutoverTwinScenarios evaluates baseline vs candidate scenarios with deterministic seeds.
func CompareCutoverTwinScenarios(baseline, candidate CutoverTwinScenario) (*CutoverTwinComparison, error) {
	baseRep, err := SimulateCutoverDigitalTwin(baseline)
	if err != nil {
		return nil, err
	}
	candRep, err := SimulateCutoverDigitalTwin(candidate)
	if err != nil {
		return nil, err
	}
	p99Delta := roundTwin2(candRep.P99LatencyMS - baseRep.P99LatencyMS)
	ampDelta := roundTwin3(candRep.RetryAmplificationFactor - baseRep.RetryAmplificationFactor)
	succDelta := roundTwin2(candRep.SuccessRatePct - baseRep.SuccessRatePct)
	rec := candRep.GatePassed && candRep.Verdict != "METASTABLE_COLLAPSE_RISK"
	summary := fmt.Sprintf("Candidate %s (%s): Δp99=%+.2fms, ΔretryAmp=%+.3fx, Δsuccess=%+.2f%% vs %s",
		candRep.ScenarioLabel, candRep.Verdict, p99Delta, ampDelta, succDelta, baseRep.ScenarioLabel)
	return &CutoverTwinComparison{
		Baseline:             *baseRep,
		Candidate:            *candRep,
		P99DeltaMS:           p99Delta,
		RetryAmpDelta:        ampDelta,
		SuccessRateDeltaPct:  succDelta,
		CandidateRecommended: rec,
		Summary:              summary,
	}, nil
}
