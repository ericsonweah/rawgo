package processmine

import (
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
)

var (
	// ErrEmptyEventLog is returned when an event log contains no traces or events.
	ErrEmptyEventLog = errors.New("processmine: event log is empty")
)

// TraceEvent represents a single timestamped activity occurrence within a process case.
type TraceEvent struct {
	Activity    string `json:"activity"`
	TimestampMs int64  `json:"timestamp_ms"`
}

// Trace represents an ordered sequence of events for a single CaseID.
type Trace struct {
	CaseID string       `json:"case_id"`
	Events []TraceEvent `json:"events"`
}

// FootprintRelation encodes the Alpha-miner footprint between two activities.
type FootprintRelation string

const (
	RelCausal   FootprintRelation = "->" // a -> b
	RelInvCause FootprintRelation = "<-" // b -> a
	RelParallel FootprintRelation = "||" // a || b
	RelChoice   FootprintRelation = "#"  // a # b
)

// CausalPlace represents an internal Petri-net place P(Inputs -> Outputs) discovered by Alpha mining.
type CausalPlace struct {
	ID      string   `json:"id"`
	Inputs  []string `json:"inputs"`
	Outputs []string `json:"outputs"`
}

// WorkflowNet is a discovered Petri/Workflow net with a unique source place i_L, sink place o_L,
// activities, and internal causal places.
type WorkflowNet struct {
	Activities      []string                                     `json:"activities"`
	StartActivities []string                                     `json:"start_activities"`
	EndActivities   []string                                     `json:"end_activities"`
	Footprint       map[string]map[string]FootprintRelation      `json:"footprint"`
	Places          []CausalPlace                                `json:"places"`
	DirectCounts    map[string]map[string]int                    `json:"direct_counts"`
}

// DiscoverAlphaNet runs Van der Aalst's Alpha-algorithm on traces to discover the footprint matrix,
// start/end transitions, and maximal causal places.
func DiscoverAlphaNet(traces []Trace) (*WorkflowNet, error) {
	if len(traces) == 0 {
		return nil, ErrEmptyEventLog
	}
	actSet := make(map[string]bool)
	startSet := make(map[string]bool)
	endSet := make(map[string]bool)
	direct := make(map[string]map[string]int)

	totalEvents := 0
	for _, tr := range traces {
		if len(tr.Events) == 0 {
			continue
		}
		totalEvents += len(tr.Events)
		startSet[tr.Events[0].Activity] = true
		endSet[tr.Events[len(tr.Events)-1].Activity] = true
		for i, ev := range tr.Events {
			actSet[ev.Activity] = true
			if i+1 < len(tr.Events) {
				next := tr.Events[i+1].Activity
				if direct[ev.Activity] == nil {
					direct[ev.Activity] = make(map[string]int)
				}
				direct[ev.Activity][next]++
			}
		}
	}
	if totalEvents == 0 {
		return nil, ErrEmptyEventLog
	}

	activities := sortedKeys(actSet)
	starts := sortedKeys(startSet)
	ends := sortedKeys(endSet)

	// 1. Build Footprint Matrix
	footprint := make(map[string]map[string]FootprintRelation, len(activities))
	for _, a := range activities {
		footprint[a] = make(map[string]FootprintRelation, len(activities))
		for _, b := range activities {
			ab := direct[a][b] > 0
			ba := direct[b][a] > 0
			switch {
			case ab && !ba:
				footprint[a][b] = RelCausal
			case !ab && ba:
				footprint[a][b] = RelInvCause
			case ab && ba:
				footprint[a][b] = RelParallel
			default:
				footprint[a][b] = RelChoice
			}
		}
	}

	// 2. Enumerate candidate causal pairs (A, B) of size 1..2 where:
	//    - all a1, a2 in A have a1 # a2
	//    - all b1, b2 in B have b1 # b2
	//    - all a in A, b in B have a -> b
	choiceSubsets := buildChoiceSubsets(activities, footprint)
	var candidatePlaces []CausalPlace
	for _, setA := range choiceSubsets {
		for _, setB := range choiceSubsets {
			allCausal := true
			for _, a := range setA {
				for _, b := range setB {
					if footprint[a][b] != RelCausal {
						allCausal = false
						break
					}
				}
				if !allCausal {
					break
				}
			}
			if allCausal {
				candidatePlaces = append(candidatePlaces, CausalPlace{
					Inputs:  setA,
					Outputs: setB,
				})
			}
		}
	}

	// 3. Filter to maximal causal places Y_L
	var maximalPlaces []CausalPlace
	for i, p := range candidatePlaces {
		isSub := false
		for j, q := range candidatePlaces {
			if i == j {
				continue
			}
			if isSubset(p.Inputs, q.Inputs) && isSubset(p.Outputs, q.Outputs) {
				isSub = true
				break
			}
		}
		if !isSub {
			p.ID = fmt.Sprintf("p(%s->%s)", strings.Join(p.Inputs, ","), strings.Join(p.Outputs, ","))
			maximalPlaces = append(maximalPlaces, p)
		}
	}

	return &WorkflowNet{
		Activities:      activities,
		StartActivities: starts,
		EndActivities:   ends,
		Footprint:       footprint,
		Places:          maximalPlaces,
		DirectCounts:    direct,
	}, nil
}

func buildChoiceSubsets(activities []string, fp map[string]map[string]FootprintRelation) [][]string {
	var out [][]string
	// Size-1 subsets (where a # a, i.e., no self-loop)
	for _, a := range activities {
		if fp[a][a] == RelChoice {
			out = append(out, []string{a})
		}
	}
	// Size-2 subsets {a1, a2} where a1 # a2
	for i := 0; i < len(activities); i++ {
		for j := i + 1; j < len(activities); j++ {
			a1, a2 := activities[i], activities[j]
			if fp[a1][a1] == RelChoice && fp[a2][a2] == RelChoice && fp[a1][a2] == RelChoice {
				out = append(out, []string{a1, a2})
			}
		}
	}
	return out
}

func isSubset(sub, super []string) bool {
	if len(sub) > len(super) {
		return false
	}
	set := make(map[string]bool, len(super))
	for _, s := range super {
		set[s] = true
	}
	for _, s := range sub {
		if !set[s] {
			return false
		}
	}
	return true
}

func sortedKeys(m map[string]bool) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// HeuristicArc represents a noise-filtered dependency arc discovered by the Heuristic Miner.
type HeuristicArc struct {
	From            string  `json:"from"`
	To              string  `json:"to"`
	Frequency       int     `json:"frequency"`
	DependencyScore float64 `json:"dependency_score"`
}

// DiscoverHeuristicDependencies computes Weijters' Heuristic Miner dependency measure
// D(a => b) = (|a > b| - |b > a|) / (|a > b| + |b > a| + 1) and returns arcs exceeding threshold.
func DiscoverHeuristicDependencies(traces []Trace, minFreq int, threshold float64) ([]HeuristicArc, error) {
	net, err := DiscoverAlphaNet(traces)
	if err != nil {
		return nil, err
	}
	if minFreq <= 0 {
		minFreq = 1
	}
	var arcs []HeuristicArc
	for _, a := range net.Activities {
		for _, b := range net.Activities {
			ab := net.DirectCounts[a][b]
			if ab < minFreq {
				continue
			}
			ba := net.DirectCounts[b][a]
			var score float64
			if a == b {
				score = float64(ab) / float64(ab+1)
			} else {
				score = float64(ab-ba) / float64(ab+ba+1)
			}
			if score >= threshold {
				arcs = append(arcs, HeuristicArc{
					From:            a,
					To:              b,
					Frequency:       ab,
					DependencyScore: score,
				})
			}
		}
	}
	return arcs, nil
}

// ConformanceReport holds Token-Replay conformance metrics for an event log against a WorkflowNet.
type ConformanceReport struct {
	ProducedTokens  int      `json:"produced_tokens"`
	ConsumedTokens  int      `json:"consumed_tokens"`
	MissingTokens   int      `json:"missing_tokens"`
	RemainingTokens int      `json:"remaining_tokens"`
	Fitness         float64  `json:"fitness"`
	DeviantCases    []string `json:"deviant_cases"`
}

// CheckTokenReplayConformance replays traces on net and computes the Van der Aalst token-replay
// fitness metric in [0, 1].
func CheckTokenReplayConformance(net *WorkflowNet, traces []Trace) ConformanceReport {
	if net == nil || len(traces) == 0 {
		return ConformanceReport{}
	}
	startSet := make(map[string]bool, len(net.StartActivities))
	for _, s := range net.StartActivities {
		startSet[s] = true
	}
	endSet := make(map[string]bool, len(net.EndActivities))
	for _, e := range net.EndActivities {
		endSet[e] = true
	}

	var pTotal, cTotal, mTotal, rTotal int
	var deviant []string

	for _, tr := range traces {
		if len(tr.Events) == 0 {
			continue
		}
		tokens := make(map[string]int, len(net.Places)+2)
		// Environment produces 1 token into source place i_L
		tokens["i_L"] = 1
		pCase := 1
		cCase := 0
		mCase := 0

		for _, ev := range tr.Events {
			act := ev.Activity
			// If start activity, consume from i_L
			if startSet[act] {
				cCase++
				if tokens["i_L"] > 0 {
					tokens["i_L"]--
				} else {
					mCase++
				}
			}
			// Consume 1 token from every place where act is an output transition
			for _, pl := range net.Places {
				if containsStr(pl.Outputs, act) {
					cCase++
					if tokens[pl.ID] > 0 {
						tokens[pl.ID]--
					} else {
						mCase++
					}
				}
			}
			// Produce 1 token into every place where act is an input transition
			for _, pl := range net.Places {
				if containsStr(pl.Inputs, act) {
					tokens[pl.ID]++
					pCase++
				}
			}
			// If end activity, produce into sink place o_L
			if endSet[act] {
				tokens["o_L"]++
				pCase++
			}
		}

		// Environment consumes 1 token from sink place o_L
		cCase++
		if tokens["o_L"] > 0 {
			tokens["o_L"]--
		} else {
			mCase++
		}

		// Count remaining tokens across all places
		rCase := 0
		for _, count := range tokens {
			if count > 0 {
				rCase += count
			}
		}
		if mCase > 0 || rCase > 0 {
			deviant = append(deviant, tr.CaseID)
		}
		pTotal += pCase
		cTotal += cCase
		mTotal += mCase
		rTotal += rCase
	}

	fitness := 1.0
	if cTotal > 0 && pTotal > 0 {
		term1 := 1.0 - float64(mTotal)/float64(cTotal)
		term2 := 1.0 - float64(rTotal)/float64(pTotal)
		fitness = 0.5*math.Max(0, term1) + 0.5*math.Max(0, term2)
	}

	return ConformanceReport{
		ProducedTokens:  pTotal,
		ConsumedTokens:  cTotal,
		MissingTokens:   mTotal,
		RemainingTokens: rTotal,
		Fitness:         fitness,
		DeviantCases:    deviant,
	}
}

func containsStr(slice []string, target string) bool {
	for _, s := range slice {
		if s == target {
			return true
		}
	}
	return false
}

// EdgeSojournStats reports latency statistics for a directly-follows transition edge.
type EdgeSojournStats struct {
	From    string  `json:"from"`
	To      string  `json:"to"`
	Count   int     `json:"count"`
	MeanMs  float64 `json:"mean_ms"`
	P95Ms   int64   `json:"p95_ms"`
	MaxMs   int64   `json:"max_ms"`
}

// AnalyzeBottlenecks computes sojourn times across all directly-follows edges and returns
// them sorted descending by MeanMs so the primary process bottleneck is first.
func AnalyzeBottlenecks(traces []Trace) []EdgeSojournStats {
	samples := make(map[string][]int64)
	edgePair := make(map[string][2]string)

	for _, tr := range traces {
		for i := 0; i+1 < len(tr.Events); i++ {
			a := tr.Events[i]
			b := tr.Events[i+1]
			dt := b.TimestampMs - a.TimestampMs
			if dt < 0 {
				dt = 0
			}
			k := a.Activity + "->" + b.Activity
			samples[k] = append(samples[k], dt)
			edgePair[k] = [2]string{a.Activity, b.Activity}
		}
	}

	out := make([]EdgeSojournStats, 0, len(samples))
	for k, vals := range samples {
		sort.Slice(vals, func(i, j int) bool { return vals[i] < vals[j] })
		var sum int64
		for _, v := range vals {
			sum += v
		}
		p95Idx := int(math.Ceil(0.95*float64(len(vals)))) - 1
		if p95Idx < 0 {
			p95Idx = 0
		}
		pair := edgePair[k]
		out = append(out, EdgeSojournStats{
			From:   pair[0],
			To:     pair[1],
			Count:  len(vals),
			MeanMs: float64(sum) / float64(len(vals)),
			P95Ms:  vals[p95Idx],
			MaxMs:  vals[len(vals)-1],
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].MeanMs == out[j].MeanMs {
			return out[i].From < out[j].From
		}
		return out[i].MeanMs > out[j].MeanMs
	})
	return out
}
