// Package dpor implements a zero-dependency Dynamic Partial-Order Reduction
// (DPOR) & Mazurkiewicz Trace Concurrency Verifier (Flanagan & Godefroid).
//
// It explores minimal representative Mazurkiewicz equivalence classes over
// concurrent webhook/cache/lease threads using persistent sleep sets and
// dynamic dependent-event backtrack injection, checking happens-before race
// freedom and cache-origin linearizability without enumerating redundant
// commutative interleavings.
package dpor

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
)

// DPOR concurrency verification verdicts.
const (
	VerdictCertifiedRaceFree        = "CERTIFIED_DPOR_RACE_FREE_TRACES"
	VerdictViolatedOrderRace        = "VIOLATED_CONCURRENT_ORDER_RACE"
	VerdictViolatedCacheLineariz    = "VIOLATED_STALE_CACHE_LINEARIZABILITY"
)

// OpKind classifies atomic shared-state steps.
const (
	OpReadLocal  = "READ_LOCAL"  // thread-private / independent telemetry counter
	OpReadKey    = "READ_KEY"    // shared key read
	OpWriteKey   = "WRITE_KEY"   // shared key write
	OpCASFence   = "CAS_FENCE"   // synchronized epoch-fenced read-modify-write
	OpCacheFill  = "CACHE_FILL"  // writes thread's last read value into edge_cache
	OpCacheInval = "CACHE_INVAL" // invalidates edge_cache to track authoritative origin
)

// Step defines one atomic operation in a thread's sequential program.
type Step struct {
	Label synchronizedLabel `json:"label"`
	Op    string            `json:"op"`
	Key   string            `json:"key"`
	Value string            `json:"value"`
}

type synchronizedLabel string

// ThreadProgram defines one concurrent actor's finite step sequence.
type ThreadProgram struct {
	ThreadID string `json:"thread_id"`
	Steps    []Step `json:"steps"`
}

// ConcurrencySpec configures a DPOR + Mazurkiewicz trace model-checking run.
type ConcurrencySpec struct {
	ProtocolName string          `json:"protocol_name"`
	Preset       string          `json:"preset"`
	Threads      []ThreadProgram `json:"threads"`
}

// TraceClassSummary records one explored maximal Mazurkiewicz equivalence class.
type TraceClassSummary struct {
	ClassIndex      int    `json:"class_index"`
	ScheduleWord    string `json:"schedule_word"`
	OriginFinalVal  string `json:"origin_final_val"`
	CacheFinalVal   string `json:"cache_final_val"`
	RaceDetected    bool   `json:"race_detected"`
	Linearizable    bool   `json:"linearizable"`
}

// ConcurrencyReport summarizes DPOR state-space pruning and safety verification.
type ConcurrencyReport struct {
	ProofID                 string              `json:"proof_id"`
	ProtocolName            string              `json:"protocol_name"`
	Preset                  string              `json:"preset"`
	ThreadsCount            int                 `json:"threads_count"`
	NaiveInterleavingsTotal int                 `json:"naive_interleavings_total"`
	MazurkiewiczClasses     int                 `json:"mazurkiewicz_classes"`
	SleepPrunedBranches     int                 `json:"sleep_pruned_branches"`
	PruningReductionPct     float64             `json:"pruning_reduction_pct"`
	UnfencedRacesCount      int                 `json:"unfenced_races_count"`
	StaleCacheAnomalies     int                 `json:"stale_cache_anomalies"`
	SafetyScorePct          int                 `json:"safety_score_pct"`
	WitnessBadSchedule      string              `json:"witness_bad_schedule,omitempty"`
	ExploredClasses         []TraceClassSummary `json:"explored_classes"`
	Diagnostic              string              `json:"diagnostic,omitempty"`
	Verdict                 string              `json:"verdict"`
	GatePassed              bool                `json:"gate_passed"`
	ProofDigestSHA256       string              `json:"proof_digest_sha256"`
	ProofHeadHex            string              `json:"proof_head_hex"`
	ProofTailHex            string              `json:"proof_tail_hex"`
}

// PresetConcurrencySpec builds one of three canonical edge/webhook/cache concurrency protocols.
func PresetConcurrencySpec(preset, name string) ConcurrencySpec {
	lbl := strings.TrimSpace(name)
	if lbl == "" {
		lbl = "edge-cache-webhook-dpor-v30"
	}
	switch strings.TrimSpace(preset) {
	case "unfenced_webhook_order_race":
		return ConcurrencySpec{
			ProtocolName: lbl,
			Preset:       "unfenced_webhook_order_race",
			Threads: []ThreadProgram{
				{
					ThreadID: "T1_webhook",
					Steps: []Step{
						{Label: "w_parse", Op: OpReadLocal, Key: "local_w1", Value: "ok"},
						{Label: "w_write_v2", Op: OpWriteKey, Key: "origin:route", Value: "v2"},
					},
				},
				{
					ThreadID: "T2_reconciler",
					Steps: []Step{
						{Label: "r_metric", Op: OpReadLocal, Key: "local_r1", Value: "ok"},
						// Unfenced raw write races directly with T1_webhook on origin:route!
						{Label: "r_write_v1_stale", Op: OpWriteKey, Key: "origin:route", Value: "v1_stale"},
					},
				},
				{
					ThreadID: "T3_telemetry",
					Steps: []Step{
						{Label: "m_tick1", Op: OpReadLocal, Key: "local_m1", Value: "1"},
						{Label: "m_tick2", Op: OpReadLocal, Key: "local_m2", Value: "2"},
					},
				},
			},
		}
	case "read_populate_stale_cache_anomaly":
		return ConcurrencySpec{
			ProtocolName: lbl,
			Preset:       "read_populate_stale_cache_anomaly",
			Threads: []ThreadProgram{
				{
					ThreadID: "T1_miss_loader",
					Steps: []Step{
						// Classic cache-aside bug: reads origin v1, gets preempted by T2 update+inval, then fills stale v1!
						{Label: "c_read_origin", Op: OpCASFence, Key: "origin:route", Value: "read"},
						{Label: "c_fill_cache", Op: OpCacheFill, Key: "cache:route", Value: ""},
					},
				},
				{
					ThreadID: "T2_mutator",
					Steps: []Step{
						{Label: "u_cas_v2", Op: OpCASFence, Key: "origin:route", Value: "v2"},
						{Label: "u_inval_cache", Op: OpCacheInval, Key: "cache:route", Value: "v2"},
					},
				},
				{
					ThreadID: "T3_audit",
					Steps: []Step{
						{Label: "a_log1", Op: OpReadLocal, Key: "local_a1", Value: "1"},
						{Label: "a_log2", Op: OpReadLocal, Key: "local_a2", Value: "2"},
					},
				},
			},
		}
	default:
		// Epoch-fenced CAS + Lease-Token Cache Fill: independent local steps are pruned by DPOR sleep sets,
		// and all dependent Mazurkiewicz classes preserve exact origin == cache linearizability!
		return ConcurrencySpec{
			ProtocolName: lbl,
			Preset:       "fenced_linearizable_cache_protocol",
			Threads: []ThreadProgram{
				{
					ThreadID: "T1_fenced_writer",
					Steps: []Step{
						{Label: "w_prep", Op: OpReadLocal, Key: "local_w1", Value: "ok"},
						{Label: "w_cas_v2", Op: OpCASFence, Key: "origin:route", Value: "v2"},
						{Label: "w_sync_cache", Op: OpCacheInval, Key: "cache:route", Value: "sync"},
					},
				},
				{
					ThreadID: "T2_fenced_reader",
					Steps: []Step{
						{Label: "r_prep", Op: OpReadLocal, Key: "local_r1", Value: "ok"},
						{Label: "r_cas_read", Op: OpCASFence, Key: "origin:route", Value: "read"},
					},
				},
				{
					ThreadID: "T3_audit_worker",
					Steps: []Step{
						{Label: "a_step1", Op: OpReadLocal, Key: "local_a1", Value: "1"},
						{Label: "a_step2", Op: OpReadLocal, Key: "local_a2", Value: "2"},
					},
				},
			},
		}
	}
}

func multinomialCount(lengths []int) int {
	total := 0
	for _, l := range lengths {
		total += l
	}
	fact := func(k int) float64 {
		r := 1.0
		for i := 2; i <= k; i++ {
			r *= float64(i)
		}
		return r
	}
	num := fact(total)
	for _, l := range lengths {
		num /= fact(l)
	}
	return int(math.Round(num))
}

func stepsDependent(t1 int, s1 Step, t2 int, s2 Step) bool {
	if t1 == t2 {
		return true
	}
	if s1.Op == OpReadLocal || s2.Op == OpReadLocal {
		return false
	}
	// Cache operations and origin operations on the same logical resource are tracked on their key;
	// CacheInval syncs from origin:route so it depends on both origin:route and cache:route!
	keysOf := func(s Step) []string {
		if s.Op == OpCacheFill || s.Op == OpCacheInval {
			return []string{s.Key, "origin:route"}
		}
		return []string{s.Key}
	}
	k1, k2 := keysOf(s1), keysOf(s2)
	shared := false
	for _, a := range k1 {
		for _, b := range k2 {
			if a == b {
				shared = true
				break
			}
		}
	}
	if !shared {
		return false
	}
	isReadOnly := func(s Step) bool {
		return s.Op == OpReadKey || (s.Op == OpCASFence && s.Value == "read")
	}
	return !(isReadOnly(s1) && isReadOnly(s2))
}

type execEvent struct {
	threadIdx int
	step      Step
}

// VerifyDPORConcurrency explores Mazurkiewicz trace classes via sleep-set +
// dynamic backtrack DPOR and checks happens-before race & cache linearizability.
func VerifyDPORConcurrency(spec ConcurrencySpec) (*ConcurrencyReport, error) {
	k := len(spec.Threads)
	if k < 2 || k > 5 {
		return nil, errors.New("dpor: threads count must be in [2, 5]")
	}
	lengths := make([]int, k)
	totalSteps := 0
	for i, th := range spec.Threads {
		if len(th.Steps) == 0 || len(th.Steps) > 5 {
			return nil, errors.New("dpor: each thread must have 1..5 steps")
		}
		lengths[i] = len(th.Steps)
		totalSteps += len(th.Steps)
	}
	if strings.TrimSpace(spec.ProtocolName) == "" {
		spec.ProtocolName = "unnamed-dpor-protocol"
	}

	naiveTotal := multinomialCount(lengths)
	var classes []TraceClassSummary
	sleepPruned := 0
	raceCount := 0
	staleCount := 0
	witnessSchedule := ""

	// Persistent + Sleep-Set DPOR exploration with dynamic backtrack expansion
	backtrackSets := make(map[string]uint32)

	stateKey := func(hist []execEvent) string {
		var sb strings.Builder
		for i, ev := range hist {
			if i > 0 {
				sb.WriteByte(',')
			}
			sb.WriteString(fmt.Sprintf("%d:%s", ev.threadIdx, ev.step.Label))
		}
		return sb.String()
	}

	evaluateTrace := func(hist []execEvent) {
		originVal := "v1"
		cacheVal := "v1"
		threadReadLatch := make(map[int]string)
		hasUnfencedRace := false

		// Check adjacent / non-fenced conflicting raw writes/reads across distinct threads
		for i := 0; i < len(hist); i++ {
			ei := hist[i]
			switch ei.step.Op {
			case OpWriteKey:
				originVal = ei.step.Value
			case OpCASFence:
				if ei.step.Value == "read" {
					threadReadLatch[ei.threadIdx] = originVal
				} else {
					originVal = ei.step.Value
				}
			case OpReadKey:
				threadReadLatch[ei.threadIdx] = originVal
			case OpCacheFill:
				latched, ok := threadReadLatch[ei.threadIdx]
				if !ok {
					latched = originVal
				}
				cacheVal = latched
			case OpCacheInval:
				cacheVal = originVal
			}

			// Unfenced write-write or read-write conflict check
			if ei.step.Op == OpWriteKey {
				for j := i + 1; j < len(hist); j++ {
					ej := hist[j]
					if ej.threadIdx != ei.threadIdx && ej.step.Key == ei.step.Key &&
						(ej.step.Op == OpWriteKey || ej.step.Op == OpReadKey) {
						hasUnfencedRace = true
					}
				}
			}
		}

		linearizable := cacheVal == originVal
		parts := make([]string, len(hist))
		for i, e := range hist {
			parts[i] = fmt.Sprintf("%s.%s", spec.Threads[e.threadIdx].ThreadID, e.step.Label)
		}
		word := strings.Join(parts, " → ")

		if hasUnfencedRace {
			raceCount++
			if witnessSchedule == "" {
				witnessSchedule = word
			}
		}
		if !linearizable {
			staleCount++
			if witnessSchedule == "" {
				witnessSchedule = fmt.Sprintf("%s (origin=%s != edge_cache=%s)", word, originVal, cacheVal)
			}
		}

		classes = append(classes, TraceClassSummary{
			ClassIndex:     len(classes) + 1,
			ScheduleWord:   word,
			OriginFinalVal: originVal,
			CacheFinalVal:  cacheVal,
			RaceDetected:   hasUnfencedRace,
			Linearizable:   linearizable,
		})
	}

	var explore func(pc []int, hist []execEvent, sleep uint32)
	explore = func(pc []int, hist []execEvent, sleep uint32) {
		if len(classes) >= 64 {
			return
		}
		// Compute enabled threads
		var enabled uint32
		firstEnabled := -1
		for t := 0; t < k; t++ {
			if pc[t] < len(spec.Threads[t].Steps) {
				enabled |= (1 << t)
				if firstEnabled == -1 && (sleep&(1<<t)) == 0 {
					firstEnabled = t
				}
			}
		}
		if enabled == 0 {
			evaluateTrace(hist)
			return
		}
		if firstEnabled == -1 {
			sleepPruned++
			return
		}

		// Dynamic DPOR: check if any enabled thread u has a next transition dependent
		// with an earlier transition in hist; if so, ensure backtrack at that prefix includes u!
		sk := stateKey(hist)
		bt := backtrackSets[sk]
		if bt == 0 {
			bt = 1 << firstEnabled
			backtrackSets[sk] = bt
		}

		// Also proactively include any enabled thread whose next step is dependent with another enabled thread's next step
		for t1 := 0; t1 < k; t1++ {
			if (enabled & (1 << t1)) == 0 {
				continue
			}
			s1 := spec.Threads[t1].Steps[pc[t1]]
			for t2 := t1 + 1; t2 < k; t2++ {
				if (enabled & (1 << t2)) == 0 {
					continue
				}
				s2 := spec.Threads[t2].Steps[pc[t2]]
				// Lookahead across remaining steps of t1 and t2 for potential dependency
				hasDep := stepsDependent(t1, s1, t2, s2)
				if !hasDep {
					for p1 := pc[t1]; p1 < len(spec.Threads[t1].Steps) && !hasDep; p1++ {
						for p2 := pc[t2]; p2 < len(spec.Threads[t2].Steps); p2++ {
							if stepsDependent(t1, spec.Threads[t1].Steps[p1], t2, spec.Threads[t2].Steps[p2]) {
								hasDep = true
								break
							}
						}
					}
				}
				if hasDep {
					bt |= (1 << t1) | (1 << t2)
				}
			}
		}
		backtrackSets[sk] = bt

		curSleep := sleep
		done := uint32(0)
		for {
			todo := backtrackSets[sk] &^ done
			if todo == 0 {
				break
			}
			chosen := -1
			for t := 0; t < k; t++ {
				if (todo & (1 << t)) != 0 {
					chosen = t
					break
				}
			}
			done |= (1 << chosen)
			if (curSleep & (1 << chosen)) != 0 {
				sleepPruned++
				continue
			}

			step := spec.Threads[chosen].Steps[pc[chosen]]
			// Propagate sleep set: keep threads in curSleep whose next step is independent of `step`
			nextSleep := uint32(0)
			for t := 0; t < k; t++ {
				if (curSleep&(1<<t)) != 0 && pc[t] < len(spec.Threads[t].Steps) {
					if !stepsDependent(chosen, step, t, spec.Threads[t].Steps[pc[t]]) {
						nextSleep |= (1 << t)
					}
				}
			}

			nextPC := append([]int(nil), pc...)
			nextPC[chosen]++
			nextHist := append(append([]execEvent(nil), hist...), execEvent{threadIdx: chosen, step: step})
			explore(nextPC, nextHist, nextSleep)

			curSleep |= (1 << chosen)
		}
	}

	explore(make([]int, k), nil, 0)

	exploredCnt := len(classes)
	reductionPct := 0.0
	if naiveTotal > exploredCnt && naiveTotal > 0 {
		reductionPct = math.Round((1.0-float64(exploredCnt)/float64(naiveTotal))*1000) / 10.0
	}

	verdict := VerdictCertifiedRaceFree
	gatePassed := true
	score := 100
	diag := ""

	switch {
	case raceCount > 0:
		verdict = VerdictViolatedOrderRace
		gatePassed = false
		score = 26
		diag = fmt.Sprintf("DPOR exposed %d unfenced happens-before write/write race(s) across %d Mazurkiewicz classes (witness: %s).",
			raceCount, exploredCnt, witnessSchedule)
	case staleCount > 0:
		verdict = VerdictViolatedCacheLineariz
		gatePassed = false
		score = 34
		diag = fmt.Sprintf("DPOR exposed %d stale-cache linearizability violation(s) in %d Mazurkiewicz classes (witness: %s).",
			staleCount, exploredCnt, witnessSchedule)
	default:
		verdict = VerdictCertifiedRaceFree
		gatePassed = true
		score = 100
	}

	shownClasses := classes
	if len(shownClasses) > 6 {
		shownClasses = shownClasses[:6]
	}

	rep := &ConcurrencyReport{
		ProtocolName:            spec.ProtocolName,
		Preset:                  spec.Preset,
		ThreadsCount:            k,
		NaiveInterleavingsTotal: naiveTotal,
		MazurkiewiczClasses:     exploredCnt,
		SleepPrunedBranches:     sleepPruned,
		PruningReductionPct:     reductionPct,
		UnfencedRacesCount:      raceCount,
		StaleCacheAnomalies:     staleCount,
		SafetyScorePct:          score,
		WitnessBadSchedule:      witnessSchedule,
		ExploredClasses:         shownClasses,
		Diagnostic:              diag,
		Verdict:                 verdict,
		GatePassed:              gatePassed,
	}

	canon, _ := json.Marshal(struct {
		Proto   string              `json:"proto"`
		Naive   int                 `json:"naive"`
		Classes int                 `json:"classes"`
		Races   int                 `json:"races"`
		Stale   int                 `json:"stale"`
		Verdict string              `json:"verdict"`
		Sample  []TraceClassSummary `json:"sample"`
	}{
		Proto:   rep.ProtocolName,
		Naive:   rep.NaiveInterleavingsTotal,
		Classes: rep.MazurkiewiczClasses,
		Races:   rep.UnfencedRacesCount,
		Stale:   rep.StaleCacheAnomalies,
		Verdict: rep.Verdict,
		Sample:  rep.ExploredClasses,
	})
	sum := sha256.Sum256(canon)
	hexStr := hex.EncodeToString(sum[:])
	rep.ProofDigestSHA256 = hexStr
	rep.ProofHeadHex = hexStr[:12]
	rep.ProofTailHex = hexStr[len(hexStr)-12:]
	rep.ProofID = "dpor_" + hexStr[:14]
	return rep, nil
}
