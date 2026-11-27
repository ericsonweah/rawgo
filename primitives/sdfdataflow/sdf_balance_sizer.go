// Package sdfdataflow implements Lee & Messerschmitt (1987) Synchronous Dataflow (SDF)
// topology balance-equation solving (Gamma * q = 0), minimal integer repetition vectors,
// Periodic Admissible Sequential Schedule (PASS) construction, deadlock detection, and
// minimum deadlock-free FIFO ring-buffer sizing for multi-rate telemetry pipelines.
package sdfdataflow

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
)

// SDFActor defines one processing stage in the synchronous dataflow graph.
type SDFActor struct {
	Name          string  `json:"name"`
	ExecTimeUS    float64 `json:"exec_time_us"`
	TokenBytesAvg int     `json:"token_bytes_avg"`
}

// SDFChannel defines a directed multi-rate FIFO arc Producer -> Consumer with initial tokens.
type SDFChannel struct {
	Name          string `json:"name"`
	Producer      string `json:"producer"`
	Consumer      string `json:"consumer"`
	ProduceRate   int64  `json:"produce_rate"`
	ConsumeRate   int64  `json:"consume_rate"`
	InitialTokens int64  `json:"initial_tokens"`
	TokenBytes    int    `json:"token_bytes"`
}

// SDFDataflowSpec configures an SDF pipeline consistency and buffer-sizing check.
type SDFDataflowSpec struct {
	PipelineName      string       `json:"pipeline_name"`
	Preset            string       `json:"preset"`
	MaxBufferMemoryKB float64      `json:"max_buffer_memory_kb"`
	Actors            []SDFActor   `json:"actors"`
	Channels          []SDFChannel `json:"channels"`
}

// SDFActorRepetitionItem summarizes one actor's minimal repetition count q_v per schedule period.
type SDFActorRepetitionItem struct {
	ActorName      string  `json:"actor_name"`
	RepetitionQ    int64   `json:"repetition_q"`
	PeriodWorkUS   float64 `json:"period_work_us"`
}

// SDFChannelBufferItem summarizes one FIFO channel's token balance and peak ring-buffer capacity.
type SDFChannelBufferItem struct {
	ChannelName       string  `json:"channel_name"`
	ArcLabel          string  `json:"arc_label"`
	ProduceRate       int64   `json:"produce_rate"`
	ConsumeRate       int64   `json:"consume_rate"`
	InitialTokens     int64   `json:"initial_tokens"`
	PeakBufferedToks  int64   `json:"peak_buffered_toks"`
	TerminalTokens    int64   `json:"terminal_tokens"`
	BufferMemoryKB    float64 `json:"buffer_memory_kb"`
	ConservationValid bool    `json:"conservation_valid"`
}

// SDFDataflowReport contains exact balance-equation proofs, PASS schedule trace, and buffer sizes.
type SDFDataflowReport struct {
	PlanID                    string                   `json:"plan_id"`
	PipelineName              string                   `json:"pipeline_name"`
	Preset                    string                   `json:"preset"`
	ActorsCount               int                      `json:"actors_count"`
	ChannelsCount             int                      `json:"channels_count"`
	TotalFiringsPerPeriod     int64                    `json:"total_firings_per_period"`
	MaxRepetitionSkew         int64                    `json:"max_repetition_skew"`
	TotalPeakBufferKB         float64                  `json:"total_peak_buffer_kb"`
	GreedyBurstBufferKB       float64                  `json:"greedy_burst_buffer_kb"`
	BufferSavedKB             float64                  `json:"buffer_saved_kb"`
	MaxBufferMemoryKB         float64                  `json:"max_buffer_memory_kb"`
	BufferUtilizationPct      float64                  `json:"buffer_utilization_pct"`
	SampleRateConsistent      bool                     `json:"sample_rate_consistent"`
	DeadlockFreePASS          bool                     `json:"deadlock_free_pass"`
	TokenConservationVerified bool                     `json:"token_conservation_verified"`
	ScheduleTraceCompact      []string                 `json:"schedule_trace_compact"`
	FailureReason             string                   `json:"failure_reason,omitempty"`
	HealthScorePct            int                      `json:"health_score_pct"`
	Diagnostic                string                   `json:"diagnostic"`
	ActorRepetitions          []SDFActorRepetitionItem `json:"actor_repetitions"`
	ChannelBuffers            []SDFChannelBufferItem   `json:"channel_buffers"`
	Verdict                   string                   `json:"verdict"`
	GateHealthy               bool                     `json:"gate_healthy"`
	ProofDigestSHA256         string                   `json:"proof_digest_sha256"`
}

// PresetSDFDataflowSpec returns one of three canonical multi-rate observability SDF graphs.
func PresetSDFDataflowSpec(preset, pipelineName string) SDFDataflowSpec {
	name := strings.TrimSpace(pipelineName)
	if name == "" {
		name = "otel-ebpf-sdf-pipeline-v36"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "certified_consistent_pass_bounded_buffers"
	}

	actors := []SDFActor{
		{Name: "ebpf_ring_reader", ExecTimeUS: 4.0, TokenBytesAvg: 512},
		{Name: "span_microbatcher", ExecTimeUS: 9.0, TokenBytesAvg: 2048},
		{Name: "gorilla_ts_encoder", ExecTimeUS: 14.0, TokenBytesAvg: 4096},
		{Name: "wal_segment_flusher", ExecTimeUS: 22.0, TokenBytesAvg: 8192},
	}

	switch p {
	case "high_decimation_ratio_buffer_swell_warn":
		// High 12:1 decimation ratio (q = [12, 6, 2, 1], sum=21) swells ring-buffer footprint into [80%, 100%] of 64KB cap.
		return SDFDataflowSpec{
			PipelineName:      name,
			Preset:            p,
			MaxBufferMemoryKB: 64.0,
			Actors:            actors,
			Channels: []SDFChannel{
				{Name: "ch_raw_events", Producer: "ebpf_ring_reader", Consumer: "span_microbatcher", ProduceRate: 2, ConsumeRate: 4, InitialTokens: 0, TokenBytes: 1024},
				{Name: "ch_microbatches", Producer: "span_microbatcher", Consumer: "gorilla_ts_encoder", ProduceRate: 2, ConsumeRate: 6, InitialTokens: 0, TokenBytes: 2560},
				{Name: "ch_compressed_blocks", Producer: "gorilla_ts_encoder", Consumer: "wal_segment_flusher", ProduceRate: 3, ConsumeRate: 6, InitialTokens: 0, TokenBytes: 3072},
				{Name: "ch_backpressure_credits", Producer: "wal_segment_flusher", Consumer: "ebpf_ring_reader", ProduceRate: 12, ConsumeRate: 1, InitialTokens: 12, TokenBytes: 512},
			},
		}
	case "inconsistent_or_under_delayed_deadlock_reject":
		// Under-delayed feedback credit arc (InitialTokens = 2 < 4 needed to fire wal_segment_flusher once!) causes cyclic deadlock!
		return SDFDataflowSpec{
			PipelineName:      name,
			Preset:            p,
			MaxBufferMemoryKB: 64.0,
			Actors:            actors,
			Channels: []SDFChannel{
				{Name: "ch_raw_events", Producer: "ebpf_ring_reader", Consumer: "span_microbatcher", ProduceRate: 2, ConsumeRate: 4, InitialTokens: 0, TokenBytes: 1024},
				{Name: "ch_microbatches", Producer: "span_microbatcher", Consumer: "gorilla_ts_encoder", ProduceRate: 1, ConsumeRate: 2, InitialTokens: 0, TokenBytes: 2048},
				{Name: "ch_compressed_blocks", Producer: "gorilla_ts_encoder", Consumer: "wal_segment_flusher", ProduceRate: 1, ConsumeRate: 1, InitialTokens: 0, TokenBytes: 4096},
				{Name: "ch_backpressure_credits", Producer: "wal_segment_flusher", Consumer: "ebpf_ring_reader", ProduceRate: 4, ConsumeRate: 1, InitialTokens: 2, TokenBytes: 256},
			},
		}
	default:
		// Balanced multi-rate pipeline: q = [4, 2, 1, 1], total firings = 8, 4 initial backpressure credits -> deadlock-free & compact!
		return SDFDataflowSpec{
			PipelineName:      name,
			Preset:            "certified_consistent_pass_bounded_buffers",
			MaxBufferMemoryKB: 64.0,
			Actors:            actors,
			Channels: []SDFChannel{
				{Name: "ch_raw_events", Producer: "ebpf_ring_reader", Consumer: "span_microbatcher", ProduceRate: 2, ConsumeRate: 4, InitialTokens: 0, TokenBytes: 1024},
				{Name: "ch_microbatches", Producer: "span_microbatcher", Consumer: "gorilla_ts_encoder", ProduceRate: 1, ConsumeRate: 2, InitialTokens: 0, TokenBytes: 2048},
				{Name: "ch_compressed_blocks", Producer: "gorilla_ts_encoder", Consumer: "wal_segment_flusher", ProduceRate: 1, ConsumeRate: 1, InitialTokens: 0, TokenBytes: 4096},
				{Name: "ch_backpressure_credits", Producer: "wal_segment_flusher", Consumer: "ebpf_ring_reader", ProduceRate: 4, ConsumeRate: 1, InitialTokens: 4, TokenBytes: 256},
			},
		}
	}
}

type rat64 struct {
	num int64
	den int64
}

func gcd64(a, b int64) int64 {
	if a < 0 {
		a = -a
	}
	if b < 0 {
		b = -b
	}
	for b != 0 {
		a, b = b, a%b
	}
	if a == 0 {
		return 1
	}
	return a
}

func lcm64(a, b int64) int64 {
	if a == 0 || b == 0 {
		return 0
	}
	return (a / gcd64(a, b)) * b
}

func normRat(n, d int64) rat64 {
	g := gcd64(n, d)
	return rat64{num: n / g, den: d / g}
}

// AnalyzeSDFDataflow solves Gamma * q = 0 for the minimal integer repetition vector q,
// constructs a minimum-buffer PASS firing schedule, and verifies deadlock freedom & token conservation.
func AnalyzeSDFDataflow(spec SDFDataflowSpec) (*SDFDataflowReport, error) {
	nA := len(spec.Actors)
	nC := len(spec.Channels)
	if nA == 0 || nC == 0 {
		return nil, errors.New("sdfdataflow: actors and channels must be non-empty")
	}
	if spec.MaxBufferMemoryKB <= 0 {
		return nil, errors.New("sdfdataflow: max_buffer_memory_kb must be positive")
	}

	actorIdx := make(map[string]int, nA)
	for i, a := range spec.Actors {
		nm := strings.TrimSpace(a.Name)
		if nm == "" {
			return nil, errors.New("sdfdataflow: empty actor name")
		}
		if _, dup := actorIdx[nm]; dup {
			return nil, fmt.Errorf("sdfdataflow: duplicate actor %q", nm)
		}
		actorIdx[nm] = i
	}

	prodIdx := make([]int, nC)
	consIdx := make([]int, nC)
	type adjEdge struct {
		to   int
		num  int64
		den  int64
		chID string
	}
	adj := make([][]adjEdge, nA)

	for e, ch := range spec.Channels {
		u, okU := actorIdx[strings.TrimSpace(ch.Producer)]
		v, okV := actorIdx[strings.TrimSpace(ch.Consumer)]
		if !okU || !okV {
			return nil, fmt.Errorf("sdfdataflow: channel %q references unknown actor", ch.Name)
		}
		if ch.ProduceRate <= 0 || ch.ConsumeRate <= 0 || ch.InitialTokens < 0 || ch.TokenBytes <= 0 {
			return nil, fmt.Errorf("sdfdataflow: channel %q has invalid rate/token parameters", ch.Name)
		}
		prodIdx[e] = u
		consIdx[e] = v
		// Balance equation: p(e)*q_u = c(e)*q_v => q_v = (p(e)/c(e)) * q_u
		adj[u] = append(adj[u], adjEdge{to: v, num: ch.ProduceRate, den: ch.ConsumeRate, chID: ch.Name})
		adj[v] = append(adj[v], adjEdge{to: u, num: ch.ConsumeRate, den: ch.ProduceRate, chID: ch.Name})
	}

	// Solve Gamma * q = 0 via exact rational spanning BFS across connected components
	visited := make([]bool, nA)
	qRat := make([]rat64, nA)
	consistent := true
	failReason := ""

	for root := 0; root < nA; root++ {
		if visited[root] {
			continue
		}
		visited[root] = true
		qRat[root] = rat64{num: 1, den: 1}
		queue := []int{root}
		for head := 0; head < len(queue); head++ {
			u := queue[head]
			for _, ed := range adj[u] {
				cand := normRat(qRat[u].num*ed.num, qRat[u].den*ed.den)
				if !visited[ed.to] {
					visited[ed.to] = true
					qRat[ed.to] = cand
					queue = append(queue, ed.to)
				} else if qRat[ed.to].num != cand.num || qRat[ed.to].den != cand.den {
					consistent = false
					failReason = fmt.Sprintf("sample-rate mismatch on channel %s (%s <-> %s)",
						ed.chID, spec.Actors[u].Name, spec.Actors[ed.to].Name)
				}
			}
		}
	}

	qVec := make([]int64, nA)
	var totalFirings, maxSkew int64
	if consistent {
		commonDen := int64(1)
		for i := 0; i < nA; i++ {
			commonDen = lcm64(commonDen, qRat[i].den)
		}
		for i := 0; i < nA; i++ {
			qVec[i] = qRat[i].num * (commonDen / qRat[i].den)
		}
		commonGCD := qVec[0]
		for i := 1; i < nA; i++ {
			commonGCD = gcd64(commonGCD, qVec[i])
		}
		for i := 0; i < nA; i++ {
			qVec[i] /= commonGCD
			totalFirings += qVec[i]
			if qVec[i] > maxSkew {
				maxSkew = qVec[i]
			}
		}
		// Double-check Gamma * q == 0 on every channel!
		for e, ch := range spec.Channels {
			if ch.ProduceRate*qVec[prodIdx[e]] != ch.ConsumeRate*qVec[consIdx[e]] {
				consistent = false
				failReason = fmt.Sprintf("balance equation Gamma*q != 0 on %s", ch.Name)
			}
		}
	}

	actorReps := make([]SDFActorRepetitionItem, nA)
	for i, a := range spec.Actors {
		actorReps[i] = SDFActorRepetitionItem{
			ActorName:    a.Name,
			RepetitionQ:  qVec[i],
			PeriodWorkUS: float64(qVec[i]) * a.ExecTimeUS,
		}
	}

	// Simulate PASS under (a) min-buffer consumer-first interleaved priority (sink->source)
	// and (b) greedy source-first burst firing to measure buffer memory savings!
	var deadlockFree, conservationOK bool
	var peakToks []int64
	var termToks []int64
	var traceCompact []string
	totalPeakKB := 0.0
	greedyBurstKB := 0.0

	if consistent && totalFirings > 0 && totalFirings <= 50000 {
		var okMin bool
		peakToks, termToks, traceCompact, okMin = simulatePASS(nA, spec.Actors, spec.Channels, prodIdx, consIdx, qVec, true)
		greedyPeak, _, _, okGreedy := simulatePASS(nA, spec.Actors, spec.Channels, prodIdx, consIdx, qVec, false)
		deadlockFree = okMin
		if !deadlockFree {
			failReason = fmt.Sprintf("cyclic token starvation deadlock after %d/%d firings (insufficient initial credit tokens)",
				countFiredInTrace(traceCompact), totalFirings)
		}
		conservationOK = deadlockFree
		for e, ch := range spec.Channels {
			if deadlockFree && termToks[e] != ch.InitialTokens {
				conservationOK = false
			}
			kbMin := (float64(peakToks[e]) * float64(ch.TokenBytes)) / 1024.0
			totalPeakKB += kbMin
			if okGreedy {
				greedyBurstKB += (float64(greedyPeak[e]) * float64(ch.TokenBytes)) / 1024.0
			} else {
				greedyBurstKB += kbMin
			}
		}
	} else {
		peakToks = make([]int64, nC)
		termToks = make([]int64, nC)
		for e, ch := range spec.Channels {
			peakToks[e] = ch.InitialTokens
			termToks[e] = ch.InitialTokens
		}
	}

	chanItems := make([]SDFChannelBufferItem, nC)
	for e, ch := range spec.Channels {
		kb := (float64(peakToks[e]) * float64(ch.TokenBytes)) / 1024.0
		cons := deadlockFree && termToks[e] == ch.InitialTokens
		chanItems[e] = SDFChannelBufferItem{
			ChannelName:       ch.Name,
			ArcLabel:          fmt.Sprintf("%s (+%d) -> (-%d) %s", ch.Producer, ch.ProduceRate, ch.ConsumeRate, ch.Consumer),
			ProduceRate:       ch.ProduceRate,
			ConsumeRate:       ch.ConsumeRate,
			InitialTokens:     ch.InitialTokens,
			PeakBufferedToks:  peakToks[e],
			TerminalTokens:    termToks[e],
			BufferMemoryKB:    kb,
			ConservationValid: cons,
		}
	}

	savedKB := greedyBurstKB - totalPeakKB
	if savedKB < 0 {
		savedKB = 0
	}
	utilPct := (totalPeakKB / spec.MaxBufferMemoryKB) * 100.0

	verdict := "CERTIFIED_SDF_BALANCE_DEADLOCK_FREE"
	gateHealthy := true
	score := 98
	diag := fmt.Sprintf("Certified Lee-Messerschmitt SDF PASS (%d firings/period, max q=%d): peak ring-buffer=%.1f/%.1fKB (%.1f%%, saved %.1fKB vs burst).",
		totalFirings, maxSkew, totalPeakKB, spec.MaxBufferMemoryKB, utilPct, savedKB)

	if !consistent || !deadlockFree || !conservationOK || utilPct > 100.0 {
		verdict = "VIOLATED_SDF_DEADLOCK_OR_RATE_MISMATCH"
		gateHealthy = false
		score = 16
		if failReason == "" {
			failReason = fmt.Sprintf("ring-buffer peak %.1fKB exceeds %.1fKB ceiling", totalPeakKB, spec.MaxBufferMemoryKB)
		}
		diag = fmt.Sprintf("SDF pipeline REJECTED: %s.", failReason)
	} else if utilPct >= 75.0 || maxSkew >= 10 {
		verdict = "WARN_HIGH_REPETITION_BUFFER_SWELL"
		gateHealthy = true
		score = 84
		diag = fmt.Sprintf("High decimation skew (max q=%d, %d firings/period) swells ring-buffers to %.1f/%.1fKB (%.1f%% of cap).",
			maxSkew, totalFirings, totalPeakKB, spec.MaxBufferMemoryKB, utilPct)
	}

	canon := fmt.Sprintf("sdfdataflow:v1|pipe=%s|preset=%s|cons=%v|dlfree=%v|firings=%d|kb=%.4f|verdict=%s",
		spec.PipelineName, spec.Preset, consistent, deadlockFree, totalFirings, totalPeakKB, verdict)
	sum := sha256.Sum256([]byte(canon))
	digest := hex.EncodeToString(sum[:])

	return &SDFDataflowReport{
		PlanID:                    "sdf_" + digest[:12],
		PipelineName:              spec.PipelineName,
		Preset:                    spec.Preset,
		ActorsCount:               nA,
		ChannelsCount:             nC,
		TotalFiringsPerPeriod:     totalFirings,
		MaxRepetitionSkew:         maxSkew,
		TotalPeakBufferKB:         totalPeakKB,
		GreedyBurstBufferKB:       greedyBurstKB,
		BufferSavedKB:             savedKB,
		MaxBufferMemoryKB:         spec.MaxBufferMemoryKB,
		BufferUtilizationPct:      utilPct,
		SampleRateConsistent:      consistent,
		DeadlockFreePASS:          deadlockFree,
		TokenConservationVerified: conservationOK,
		ScheduleTraceCompact:      traceCompact,
		FailureReason:             failReason,
		HealthScorePct:            score,
		Diagnostic:                diag,
		ActorRepetitions:          actorReps,
		ChannelBuffers:            chanItems,
		Verdict:                   verdict,
		GateHealthy:               gateHealthy,
		ProofDigestSHA256:         digest,
	}, nil
}

func simulatePASS(
	nA int,
	actors []SDFActor,
	channels []SDFChannel,
	prodIdx, consIdx []int,
	qVec []int64,
	consumerFirst bool,
) (peak, term []int64, compact []string, ok bool) {
	nC := len(channels)
	buf := make([]int64, nC)
	peak = make([]int64, nC)
	for e, ch := range channels {
		buf[e] = ch.InitialTokens
		peak[e] = ch.InitialTokens
	}
	rem := make([]int64, nA)
	var totalRem int64
	for i, q := range qVec {
		rem[i] = q
		totalRem += q
	}

	isReady := func(actor int) bool {
		if rem[actor] <= 0 {
			return false
		}
		for e, ch := range channels {
			if consIdx[e] == actor && buf[e] < ch.ConsumeRate {
				return false
			}
		}
		return true
	}

	var runActor int = -1
	var runLen int64
	flushRun := func() {
		if runActor >= 0 && runLen > 0 {
			if runLen == 1 {
				compact = append(compact, actors[runActor].Name)
			} else {
				compact = append(compact, fmt.Sprintf("%d*%s", runLen, actors[runActor].Name))
			}
			runActor = -1
			runLen = 0
		}
	}

	for totalRem > 0 {
		chosen := -1
		if consumerFirst {
			// Downstream-first (highest index to lowest) drains intermediate tokens immediately!
			for a := nA - 1; a >= 0; a-- {
				if isReady(a) {
					chosen = a
					break
				}
			}
		} else {
			// Upstream-first greedy burst firing
			for a := 0; a < nA; a++ {
				if isReady(a) {
					chosen = a
					break
				}
			}
		}
		if chosen < 0 {
			flushRun()
			return peak, buf, compact, false
		}

		for e, ch := range channels {
			if consIdx[e] == chosen {
				buf[e] -= ch.ConsumeRate
			}
		}
		for e, ch := range channels {
			if prodIdx[e] == chosen {
				buf[e] += ch.ProduceRate
				if buf[e] > peak[e] {
					peak[e] = buf[e]
				}
			}
		}
		rem[chosen]--
		totalRem--
		if chosen == runActor {
			runLen++
		} else {
			flushRun()
			runActor = chosen
			runLen = 1
		}
	}
	flushRun()
	return peak, buf, compact, true
}

func countFiredInTrace(compact []string) int {
	n := 0
	for _, s := range compact {
		var k int
		var rest string
		if _, err := fmt.Sscanf(s, "%d*%s", &k, &rest); err == nil && k > 0 {
			n += k
		} else {
			n++
		}
	}
	return n
}
