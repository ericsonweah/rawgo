// Package fst implements Daciuk-Mihov incremental Minimal Acyclic Deterministic Subsequential
// Finite-State Transducers (MA-FST) with output canonicalization and Levenshtein automaton
// intersection, alongside Mehryar Mohri's Weighted Finite-State Transducers (WFST) over
// Tropical and Log semirings with 3-state epsilon-filter composition and shortest-path
// decoding — 100% zero third-party dependencies.
package fst

import (
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
)

// ============================================================================
// Part 1: Daciuk-Mihov Minimal Acyclic Subsequential FST (MA-FST)
// ============================================================================

// LexiconEntry binds a UTF-8 string key to an unsigned 64-bit transduction weight/value.
type LexiconEntry struct {
	Key   string `json:"key"`
	Value uint64 `json:"value"`
}

// FSTEdge is a deterministic byte transition carrying an additive subsequential output.
type FSTEdge struct {
	Label  byte   `json:"label"`
	Output uint64 `json:"output"`
	Target int    `json:"target"`
}

// FSTState is a canonical immutable state in a compiled MinimalFST.
type FSTState struct {
	ID          int       `json:"id"`
	Final       bool      `json:"final"`
	FinalOutput uint64    `json:"final_output"`
	Edges       []FSTEdge `json:"edges"`
}

// MinimalFST is a compiled Minimal Acyclic Deterministic Subsequential Finite-State Transducer.
type MinimalFST struct {
	Root                        int        `json:"root"`
	States                      []FSTState `json:"states"`
	NumEntries                  int        `json:"num_entries"`
	NumTransitions              int        `json:"num_transitions"`
	UnminimizedTrieStates       int        `json:"unminimized_trie_states"`
	StateCompressionRatio       float64    `json:"state_compression_ratio"`
	MyhillNerodeMinimalVerified bool       `json:"myhill_nerode_minimal_verified"`
	ExactBijectionVerified      bool       `json:"exact_bijection_verified"`
}

// FuzzyMatch represents an approximate dictionary hit within Levenshtein edit distance k.
type FuzzyMatch struct {
	Key      string `json:"key"`
	Value    uint64 `json:"value"`
	Distance int    `json:"distance"`
}

type tempState struct {
	final       bool
	finalOutput uint64
	edges       []FSTEdge
}

func (ts *tempState) reset() {
	ts.final = false
	ts.finalOutput = 0
	ts.edges = ts.edges[:0]
}

func stateSignature(ts *tempState) string {
	var sb strings.Builder
	if ts.final {
		sb.WriteString(fmt.Sprintf("F:%d|", ts.finalOutput))
	} else {
		sb.WriteString("N|")
	}
	for _, e := range ts.edges {
		sb.WriteString(fmt.Sprintf("%02x:%d->%d;", e.Label, e.Output, e.Target))
	}
	return sb.String()
}

// BuildMinimalLexiconFST constructs a minimal subsequential transducer from strictly
// lexicographically sorted LexiconEntry items in O(|input|) time via Daciuk-Mihov state
// equivalence hashing and common-prefix output pushing.
func BuildMinimalLexiconFST(entries []LexiconEntry) (*MinimalFST, error) {
	if len(entries) == 0 {
		return nil, errors.New("fst: entries must be non-empty")
	}
	for i := 1; i < len(entries); i++ {
		if entries[i].Key <= entries[i-1].Key {
			return nil, fmt.Errorf("fst: keys must be strictly sorted (%q after %q)", entries[i].Key, entries[i-1].Key)
		}
	}

	var compiled []FSTState
	registry := make(map[string]int)

	freeze := func(ts *tempState) int {
		sig := stateSignature(ts)
		if id, ok := registry[sig]; ok {
			return id
		}
		id := len(compiled)
		edgesCopy := make([]FSTEdge, len(ts.edges))
		copy(edgesCopy, ts.edges)
		compiled = append(compiled, FSTState{
			ID:          id,
			Final:       ts.final,
			FinalOutput: ts.finalOutput,
			Edges:       edgesCopy,
		})
		registry[sig] = id
		return id
	}

	maxLen := 0
	for _, e := range entries {
		if len(e.Key) > maxLen {
			maxLen = len(e.Key)
		}
	}
	frontier := make([]tempState, maxLen+1)

	var prevKey string
	hasPrev := false
	unminimizedCount := 1 // root

	for _, entry := range entries {
		key := entry.Key
		val := entry.Value

		lcp := 0
		if hasPrev {
			for lcp < len(prevKey) && lcp < len(key) && prevKey[lcp] == key[lcp] {
				lcp++
			}
			// 1. Freeze suffix states of prevKey from len(prevKey) down to lcp + 1
			for i := len(prevKey); i >= lcp+1; i-- {
				childID := freeze(&frontier[i])
				frontier[i].reset()
				lastIdx := len(frontier[i-1].edges) - 1
				frontier[i-1].edges[lastIdx].Target = childID
			}
		}
		unminimizedCount += len(key) - lcp

		// 2. Push outputs along existing shared prefix 0 .. lcp-1 BEFORE adding new suffix edges
		remaining := val
		for i := 0; i < lcp; i++ {
			lastIdx := len(frontier[i].edges) - 1
			existingOut := frontier[i].edges[lastIdx].Output
			common := existingOut
			if remaining < common {
				common = remaining
			}
			suffixDiff := existingOut - common
			frontier[i].edges[lastIdx].Output = common
			remaining -= common
			if suffixDiff > 0 {
				nextState := &frontier[i+1]
				for j := range nextState.edges {
					nextState.edges[j].Output += suffixDiff
				}
				if nextState.final {
					nextState.finalOutput += suffixDiff
				}
			}
		}

		// 3. Add diverging suffix transitions lcp .. len(key)-1
		if len(key) == 0 {
			frontier[0].final = true
			frontier[0].finalOutput = remaining
		} else {
			for i := lcp; i < len(key); i++ {
				frontier[i+1].reset()
				edgeOut := uint64(0)
				if i == lcp {
					edgeOut = remaining
					remaining = 0
				}
				frontier[i].edges = append(frontier[i].edges, FSTEdge{
					Label:  key[i],
					Output: edgeOut,
					Target: -1,
				})
			}
			frontier[len(key)].final = true
			frontier[len(key)].finalOutput = 0
		}

		prevKey = key
		hasPrev = true
	}

	// Freeze remaining frontier down to root
	for i := len(prevKey); i >= 1; i-- {
		childID := freeze(&frontier[i])
		frontier[i].reset()
		lastIdx := len(frontier[i-1].edges) - 1
		frontier[i-1].edges[lastIdx].Target = childID
	}
	rootID := freeze(&frontier[0])

	numTrans := 0
	for _, st := range compiled {
		numTrans += len(st.Edges)
	}
	ratio := 1.0
	if len(compiled) > 0 {
		ratio = float64(unminimizedCount) / float64(len(compiled))
	}

	fstObj := &MinimalFST{
		Root:                  rootID,
		States:                compiled,
		NumEntries:            len(entries),
		NumTransitions:        numTrans,
		UnminimizedTrieStates: unminimizedCount,
		StateCompressionRatio: ratio,
	}
	fstObj.MyhillNerodeMinimalVerified = fstObj.VerifyMyhillNerodeMinimality()
	fstObj.ExactBijectionVerified = fstObj.verifyExactBijection(entries)
	return fstObj, nil
}

// Lookup performs exact O(|key|) subsequential output accumulation.
func (f *MinimalFST) Lookup(key string) (uint64, bool) {
	if f == nil || len(f.States) == 0 {
		return 0, false
	}
	curr := f.Root
	var acc uint64
	for i := 0; i < len(key); i++ {
		b := key[i]
		edges := f.States[curr].Edges
		idx := sort.Search(len(edges), func(k int) bool { return edges[k].Label >= b })
		if idx >= len(edges) || edges[idx].Label != b {
			return 0, false
		}
		acc += edges[idx].Output
		curr = edges[idx].Target
	}
	st := f.States[curr]
	if !st.Final {
		return 0, false
	}
	return acc + st.FinalOutput, true
}

// PrefixSearch returns all (Key, Value) pairs starting with prefix in lexicographical order.
func (f *MinimalFST) PrefixSearch(prefix string) []LexiconEntry {
	if f == nil || len(f.States) == 0 {
		return nil
	}
	curr := f.Root
	var acc uint64
	for i := 0; i < len(prefix); i++ {
		b := prefix[i]
		edges := f.States[curr].Edges
		idx := sort.Search(len(edges), func(k int) bool { return edges[k].Label >= b })
		if idx >= len(edges) || edges[idx].Label != b {
			return nil
		}
		acc += edges[idx].Output
		curr = edges[idx].Target
	}
	var out []LexiconEntry
	var dfs func(stateID int, buf []byte, sum uint64)
	dfs = func(stateID int, buf []byte, sum uint64) {
		st := f.States[stateID]
		if st.Final {
			out = append(out, LexiconEntry{Key: string(buf), Value: sum + st.FinalOutput})
		}
		for _, e := range st.Edges {
			dfs(e.Target, append(buf, e.Label), sum+e.Output)
		}
	}
	dfs(curr, []byte(prefix), acc)
	return out
}

// FuzzyLevenshteinSearch intersects a dynamic Levenshtein DP row with the MA-FST DAG
// to retrieve all dictionary entries within edit distance <= maxEdits.
func (f *MinimalFST) FuzzyLevenshteinSearch(query string, maxEdits int) []FuzzyMatch {
	if f == nil || len(f.States) == 0 || maxEdits < 0 {
		return nil
	}
	qBytes := []byte(query)
	m := len(qBytes)
	initRow := make([]int, m+1)
	for j := 0; j <= m; j++ {
		initRow[j] = j
	}

	var hits []FuzzyMatch
	var dfs func(stateID int, prefix []byte, outSum uint64, prevRow []int)
	dfs = func(stateID int, prefix []byte, outSum uint64, prevRow []int) {
		st := f.States[stateID]
		if st.Final && prevRow[m] <= maxEdits {
			hits = append(hits, FuzzyMatch{
				Key:      string(prefix),
				Value:    outSum + st.FinalOutput,
				Distance: prevRow[m],
			})
		}
		for _, e := range st.Edges {
			nextRow := make([]int, m+1)
			nextRow[0] = prevRow[0] + 1
			rowMin := nextRow[0]
			for j := 1; j <= m; j++ {
				cost := 0
				if e.Label != qBytes[j-1] {
					cost = 1
				}
				ins := nextRow[j-1] + 1
				del := prevRow[j] + 1
				sub := prevRow[j-1] + cost
				best := ins
				if del < best {
					best = del
				}
				if sub < best {
					best = sub
				}
				nextRow[j] = best
				if best < rowMin {
					rowMin = best
				}
			}
			if rowMin <= maxEdits {
				dfs(e.Target, append(prefix, e.Label), outSum+e.Output, nextRow)
			}
		}
	}
	dfs(f.Root, nil, 0, initRow)
	return hits
}

// VerifyMyhillNerodeMinimality independently computes the canonical right-language transduction
// map of every reachable state and verifies that all states are pairwise Myhill-Nerode distinguishable.
func (f *MinimalFST) VerifyMyhillNerodeMinimality() bool {
	if f == nil || len(f.States) == 0 {
		return false
	}
	memo := make(map[int]string, len(f.States))
	var rightLang func(id int) string
	rightLang = func(id int) string {
		if s, ok := memo[id]; ok {
			return s
		}
		st := f.States[id]
		var parts []string
		if st.Final {
			parts = append(parts, fmt.Sprintf("$=%d", st.FinalOutput))
		}
		for _, e := range st.Edges {
			sub := rightLang(e.Target)
			// Expand suffix mappings shifted by e.Output? No: in canonical subsequential normal form,
			// the state's right-language function g_q(w) = e.Output + g_{target}(w')!
			// Let's materialize exact (suffix -> output) pairs to test semantic functional equivalence,
			// not just syntactic edge identity!
			_ = sub
		}
		var pairs []string
		var enum func(curr int, sfx []byte, sum uint64)
		enum = func(curr int, sfx []byte, sum uint64) {
			cst := f.States[curr]
			if cst.Final {
				pairs = append(pairs, fmt.Sprintf("%x:%d", sfx, sum+cst.FinalOutput))
			}
			for _, ed := range cst.Edges {
				enum(ed.Target, append(sfx, ed.Label), sum+ed.Output)
			}
		}
		enum(id, nil, 0)
		sig := strings.Join(pairs, ",")
		memo[id] = sig
		return sig
	}

	seenLang := make(map[string]int, len(f.States))
	for _, st := range f.States {
		lang := rightLang(st.ID)
		if lang == "" {
			return false // dead state should never exist
		}
		if _, dup := seenLang[lang]; dup {
			return false
		}
		seenLang[lang] = st.ID
	}
	return true
}

func (f *MinimalFST) verifyExactBijection(entries []LexiconEntry) bool {
	all := f.PrefixSearch("")
	if len(all) != len(entries) {
		return false
	}
	for i, got := range all {
		if got.Key != entries[i].Key || got.Value != entries[i].Value {
			return false
		}
	}
	return true
}

// ============================================================================
// Part 2: Mehryar Mohri Weighted Finite-State Transducers (WFST)
// ============================================================================

// SemiringKind identifies the algebraic semiring for WFST weights.
type SemiringKind string

const (
	// TropicalSemiring uses (min, +, +Inf, 0) for Viterbi / shortest-edit-distance decoding.
	TropicalSemiring SemiringKind = "tropical"
	// LogSemiring uses (-ln(e^-x + e^-y), +, +Inf, 0) for exact marginal log-probability summation.
	LogSemiring SemiringKind = "log"
)

// WFSTArc is a directed weighted transducer transition From --(ILabel : OLabel / Weight)--> To.
// Empty string "" denotes epsilon (empty transition).
type WFSTArc struct {
	From   int     `json:"from"`
	To     int     `json:"to"`
	ILabel string  `json:"ilabel"`
	OLabel string  `json:"olabel"`
	Weight float64 `json:"weight"`
}

// WFST represents a Weighted Finite-State Transducer over Tropical or Log semirings.
type WFST struct {
	Semiring     SemiringKind    `json:"semiring"`
	NumStates    int             `json:"num_states"`
	StartState   int             `json:"start_state"`
	FinalWeights map[int]float64 `json:"final_weights"`
	Arcs         []WFSTArc       `json:"arcs"`
}

// WFSTCompositionResult wraps T1 o T2 together with independent relational-join verification.
type WFSTCompositionResult struct {
	Composed                      WFST    `json:"composed"`
	FilterStatesVisited           int     `json:"filter_states_visited"`
	SemiringEquivalenceMaxAbsDiff float64 `json:"semiring_equivalence_max_abs_diff"`
	CompositionExactVerified      bool    `json:"composition_exact_verified"`
}

// WFSTPathResult summarizes optimal Tropical Viterbi path and total semiring weight.
type WFSTPathResult struct {
	Found                   bool     `json:"found"`
	InputSymbols            []string `json:"input_symbols"`
	OutputSymbols           []string `json:"output_symbols"`
	BestPathWeight          float64  `json:"best_path_weight"`
	TotalSemiringWeight     float64  `json:"total_semiring_weight"`
	PathCertificateVerified bool     `json:"path_certificate_verified"`
}

func semiringZero() float64 { return math.Inf(1) }
func semiringOne() float64  { return 0.0 }

func semiringPlus(kind SemiringKind, a, b float64) float64 {
	if math.IsInf(a, 1) {
		return b
	}
	if math.IsInf(b, 1) {
		return a
	}
	if kind == LogSemiring {
		m := a
		if b < m {
			m = b
		}
		return m - math.Log(math.Exp(-(a-m))+math.Exp(-(b-m)))
	}
	if a < b {
		return a
	}
	return b
}

func semiringTimes(a, b float64) float64 {
	if math.IsInf(a, 1) || math.IsInf(b, 1) {
		return math.Inf(1)
	}
	return a + b
}

// ComposeWFST computes Mehryar Mohri's 3-state epsilon-filtered composition T1 o T2,
// guaranteeing exact path-multiplicity preservation in both idempotent (Tropical) and
// non-idempotent (Log) semirings.
func ComposeWFST(t1, t2 WFST) (WFSTCompositionResult, error) {
	if t1.Semiring != t2.Semiring {
		return WFSTCompositionResult{}, errors.New("fst: ComposeWFST requires matching semirings")
	}
	if t1.NumStates <= 0 || t2.NumStates <= 0 {
		return WFSTCompositionResult{}, errors.New("fst: transducers must have >= 1 state")
	}
	kind := t1.Semiring

	adj1 := make([][]WFSTArc, t1.NumStates)
	for _, a := range t1.Arcs {
		if a.From >= 0 && a.From < t1.NumStates {
			adj1[a.From] = append(adj1[a.From], a)
		}
	}
	adj2 := make([][]WFSTArc, t2.NumStates)
	for _, a := range t2.Arcs {
		if a.From >= 0 && a.From < t2.NumStates {
			adj2[a.From] = append(adj2[a.From], a)
		}
	}

	// Tuple (q1, q2, filterState) where filterState in {0, 1, 2}:
	//   0: initial / post-match / lockstep (e1:eps_out, e2:eps_in)
	//   1: T1 emitted output-epsilon alone (only T1 output-epsilon or symbol match allowed)
	//   2: T2 consumed input-epsilon alone (only T2 input-epsilon or symbol match allowed)
	type compTuple struct {
		q1, q2, f int
	}
	stateID := map[compTuple]int{{t1.StartState, t2.StartState, 0}: 0}
	queue := []compTuple{{t1.StartState, t2.StartState, 0}}
	finals := make(map[int]float64)
	var rawArcs []WFSTArc

	getID := func(tup compTuple) int {
		if id, ok := stateID[tup]; ok {
			return id
		}
		id := len(stateID)
		stateID[tup] = id
		queue = append(queue, tup)
		return id
	}

	for head := 0; head < len(queue); head++ {
		cur := queue[head]
		u := stateID[cur]
		if fw1, ok1 := t1.FinalWeights[cur.q1]; ok1 && !math.IsInf(fw1, 1) {
			if fw2, ok2 := t2.FinalWeights[cur.q2]; ok2 && !math.IsInf(fw2, 1) {
				finals[u] = semiringTimes(fw1, fw2)
			}
		}

		// 1. Symbol matching: a1.OLabel != "" && a1.OLabel == a2.ILabel -> f' = 0
		for _, a1 := range adj1[cur.q1] {
			if a1.OLabel == "" {
				continue
			}
			for _, a2 := range adj2[cur.q2] {
				if a2.ILabel == a1.OLabel {
					v := getID(compTuple{a1.To, a2.To, 0})
					rawArcs = append(rawArcs, WFSTArc{
						From:   u,
						To:     v,
						ILabel: a1.ILabel,
						OLabel: a2.OLabel,
						Weight: semiringTimes(a1.Weight, a2.Weight),
					})
				}
			}
		}

		// 2. Lockstep simultaneous epsilon: only from f == 0 -> f' = 0
		if cur.f == 0 {
			for _, a1 := range adj1[cur.q1] {
				if a1.OLabel != "" {
					continue
				}
				for _, a2 := range adj2[cur.q2] {
					if a2.ILabel != "" {
						continue
					}
					v := getID(compTuple{a1.To, a2.To, 0})
					rawArcs = append(rawArcs, WFSTArc{
						From:   u,
						To:     v,
						ILabel: a1.ILabel,
						OLabel: a2.OLabel,
						Weight: semiringTimes(a1.Weight, a2.Weight),
					})
				}
			}
		}

		// 3. T1 output-epsilon alone (T2 stays at q2): allowed when f == 0 or f == 1 -> f' = 1
		// Wait: to avoid duplicating a lockstep path when T2 later takes input-epsilon, note that
		// from f == 1, T2 input-epsilon is FORBIDDEN (until next non-eps match or acceptance)!
		// Therefore a path with u T1-eps and v T2-eps has:
		// - if u > v: v lockstep moves in f=0, then (u-v) T1-alone moves in f=1 -> UNIQUE!
		// - if v > u: u lockstep moves in f=0, then (v-u) T2-alone moves in f=2 -> UNIQUE!
		// - if u == v: u lockstep moves in f=0 -> UNIQUE!
		if cur.f == 0 || cur.f == 1 {
			for _, a1 := range adj1[cur.q1] {
				if a1.OLabel == "" {
					v := getID(compTuple{a1.To, cur.q2, 1})
					rawArcs = append(rawArcs, WFSTArc{
						From:   u,
						To:     v,
						ILabel: a1.ILabel,
						OLabel: "",
						Weight: a1.Weight,
					})
				}
			}
		}

		// 4. T2 input-epsilon alone (T1 stays at q1): allowed when f == 0 or f == 2 -> f' = 2
		if cur.f == 0 || cur.f == 2 {
			for _, a2 := range adj2[cur.q2] {
				if a2.ILabel == "" {
					v := getID(compTuple{cur.q1, a2.To, 2})
					rawArcs = append(rawArcs, WFSTArc{
						From:   u,
						To:     v,
						ILabel: "",
						OLabel: a2.OLabel,
						Weight: a2.Weight,
					})
				}
			}
		}
	}

	rawComposed := WFST{
		Semiring:     kind,
		NumStates:    len(stateID),
		StartState:   0,
		FinalWeights: finals,
		Arcs:         rawArcs,
	}
	trimmed := trimCoaccessibleWFST(rawComposed)

	// Independent relational join verification on bounded-depth paths
	maxDiff, okVerify := verifyBoundedCompositionEquivalence(t1, t2, trimmed, 7)

	return WFSTCompositionResult{
		Composed:                      trimmed,
		FilterStatesVisited:           len(stateID),
		SemiringEquivalenceMaxAbsDiff: maxDiff,
		CompositionExactVerified:      okVerify,
	}, nil
}

func trimCoaccessibleWFST(w WFST) WFST {
	rev := make([][]int, w.NumStates)
	for _, a := range w.Arcs {
		rev[a.To] = append(rev[a.To], a.From)
	}
	coacc := make([]bool, w.NumStates)
	var q []int
	for s, fw := range w.FinalWeights {
		if !math.IsInf(fw, 1) {
			coacc[s] = true
			q = append(q, s)
		}
	}
	for h := 0; h < len(q); h++ {
		u := q[h]
		for _, prev := range rev[u] {
			if !coacc[prev] {
				coacc[prev] = true
				q = append(q, prev)
			}
		}
	}
	if !coacc[w.StartState] {
		return WFST{
			Semiring:     w.Semiring,
			NumStates:    1,
			StartState:   0,
			FinalWeights: map[int]float64{},
		}
	}
	remap := map[int]int{w.StartState: 0}
	for s := 0; s < w.NumStates; s++ {
		if coacc[s] && s != w.StartState {
			remap[s] = len(remap)
		}
	}
	newFinals := make(map[int]float64)
	for s, fw := range w.FinalWeights {
		if ns, ok := remap[s]; ok {
			newFinals[ns] = fw
		}
	}
	var newArcs []WFSTArc
	for _, a := range w.Arcs {
		u, ok1 := remap[a.From]
		v, ok2 := remap[a.To]
		if ok1 && ok2 {
			newArcs = append(newArcs, WFSTArc{
				From:   u,
				To:     v,
				ILabel: a.ILabel,
				OLabel: a.OLabel,
				Weight: a.Weight,
			})
		}
	}
	return WFST{
		Semiring:     w.Semiring,
		NumStates:    len(remap),
		StartState:   0,
		FinalWeights: newFinals,
		Arcs:         newArcs,
	}
}

// ShortestPathWFST computes the single-source optimal Viterbi path and total semiring
// path-sum weight on a WFST using Bellman-Ford / semiring queue relaxation.
func ShortestPathWFST(w WFST) (WFSTPathResult, error) {
	if w.NumStates <= 0 || w.StartState < 0 || w.StartState >= w.NumStates {
		return WFSTPathResult{}, errors.New("fst: invalid WFST start/state count")
	}
	adj := make([][]WFSTArc, w.NumStates)
	for _, a := range w.Arcs {
		adj[a.From] = append(adj[a.From], a)
	}

	// 1. Tropical Viterbi shortest path with parent arc tracking
	dist := make([]float64, w.NumStates)
	parentState := make([]int, w.NumStates)
	parentArc := make([]WFSTArc, w.NumStates)
	for i := range dist {
		dist[i] = semiringZero()
		parentState[i] = -1
	}
	dist[w.StartState] = semiringOne()

	for pass := 0; pass < w.NumStates+2; pass++ {
		changed := false
		for u := 0; u < w.NumStates; u++ {
			if math.IsInf(dist[u], 1) {
				continue
			}
			for _, a := range adj[u] {
				cand := dist[u] + a.Weight
				if cand+1e-13 < dist[a.To] {
					dist[a.To] = cand
					parentState[a.To] = u
					parentArc[a.To] = a
					changed = true
				}
			}
		}
		if !changed {
			break
		}
	}

	bestFinal := -1
	bestWeight := semiringZero()
	for s, fw := range w.FinalWeights {
		if !math.IsInf(dist[s], 1) && !math.IsInf(fw, 1) {
			tot := dist[s] + fw
			if tot < bestWeight {
				bestWeight = tot
				bestFinal = s
			}
		}
	}
	if bestFinal < 0 {
		return WFSTPathResult{Found: false, BestPathWeight: semiringZero(), TotalSemiringWeight: semiringZero()}, nil
	}

	var revArcs []WFSTArc
	cur := bestFinal
	steps := 0
	for cur != w.StartState && steps <= w.NumStates+2 {
		revArcs = append(revArcs, parentArc[cur])
		cur = parentState[cur]
		steps++
	}
	var inSyms, outSyms []string
	recomputed := w.FinalWeights[bestFinal]
	for i := len(revArcs) - 1; i >= 0; i-- {
		a := revArcs[i]
		recomputed += a.Weight
		if a.ILabel != "" {
			inSyms = append(inSyms, a.ILabel)
		}
		if a.OLabel != "" {
			outSyms = append(outSyms, a.OLabel)
		}
	}

	// 2. Total semiring path-sum weight (exact on DAGs, bounded depth fallback if cyclic)
	totalSum := computeBoundedTotalSemiringWeight(w, w.NumStates+4)

	return WFSTPathResult{
		Found:                   true,
		InputSymbols:            inSyms,
		OutputSymbols:           outSyms,
		BestPathWeight:          bestWeight,
		TotalSemiringWeight:     totalSum,
		PathCertificateVerified: cur == w.StartState && math.Abs(recomputed-bestWeight) <= 1e-11,
	}, nil
}

func computeBoundedTotalSemiringWeight(w WFST, maxSteps int) float64 {
	adj := make([][]WFSTArc, w.NumStates)
	for _, a := range w.Arcs {
		adj[a.From] = append(adj[a.From], a)
	}
	cur := make([]float64, w.NumStates)
	for i := range cur {
		cur[i] = semiringZero()
	}
	cur[w.StartState] = semiringOne()
	total := semiringZero()

	for step := 0; step <= maxSteps; step++ {
		for s, fw := range w.FinalWeights {
			if !math.IsInf(cur[s], 1) && !math.IsInf(fw, 1) {
				total = semiringPlus(w.Semiring, total, semiringTimes(cur[s], fw))
			}
		}
		next := make([]float64, w.NumStates)
		for i := range next {
			next[i] = semiringZero()
		}
		anyActive := false
		for u := 0; u < w.NumStates; u++ {
			if math.IsInf(cur[u], 1) {
				continue
			}
			for _, a := range adj[u] {
				next[a.To] = semiringPlus(w.Semiring, next[a.To], semiringTimes(cur[u], a.Weight))
				anyActive = true
			}
		}
		if !anyActive {
			break
		}
		cur = next
	}
	return total
}

func enumerateRelationMap(w WFST, maxDepth int) map[string]float64 {
	adj := make([][]WFSTArc, w.NumStates)
	for _, a := range w.Arcs {
		adj[a.From] = append(adj[a.From], a)
	}
	rel := make(map[string]float64)
	var dfs func(u, depth int, inSeq, outSeq []string, acc float64)
	dfs = func(u, depth int, inSeq, outSeq []string, acc float64) {
		if fw, ok := w.FinalWeights[u]; ok && !math.IsInf(fw, 1) {
			key := strings.Join(inSeq, "\x1f") + "\x1e" + strings.Join(outSeq, "\x1f")
			prev, exists := rel[key]
			if !exists {
				rel[key] = semiringTimes(acc, fw)
			} else {
				rel[key] = semiringPlus(w.Semiring, prev, semiringTimes(acc, fw))
			}
		}
		if depth >= maxDepth {
			return
		}
		for _, a := range adj[u] {
			ni := inSeq
			if a.ILabel != "" {
				ni = append(append([]string(nil), inSeq...), a.ILabel)
			}
			no := outSeq
			if a.OLabel != "" {
				no = append(append([]string(nil), outSeq...), a.OLabel)
			}
			dfs(a.To, depth+1, ni, no, semiringTimes(acc, a.Weight))
		}
	}
	dfs(w.StartState, 0, nil, nil, semiringOne())
	return rel
}

func verifyBoundedCompositionEquivalence(t1, t2, comp WFST, maxDepth int) (float64, bool) {
	r1 := enumerateRelationMap(t1, maxDepth)
	r2 := enumerateRelationMap(t2, maxDepth)
	rc := enumerateRelationMap(comp, maxDepth*2)

	// Relational semiring join: (R1 o R2)(x, y) = (+) _z R1(x, z) (*) R2(z, y)
	expected := make(map[string]float64)
	for k1, w1 := range r1 {
		p1 := strings.SplitN(k1, "\x1e", 2)
		x, z1 := p1[0], p1[1]
		for k2, w2 := range r2 {
			p2 := strings.SplitN(k2, "\x1e", 2)
			z2, y := p2[0], p2[1]
			if z1 == z2 {
				xy := x + "\x1e" + y
				prod := semiringTimes(w1, w2)
				if prev, ok := expected[xy]; ok {
					expected[xy] = semiringPlus(t1.Semiring, prev, prod)
				} else {
					expected[xy] = prod
				}
			}
		}
	}

	if len(expected) != len(rc) {
		return math.Inf(1), false
	}
	maxDiff := 0.0
	for xy, expW := range expected {
		gotW, ok := rc[xy]
		if !ok {
			return math.Inf(1), false
		}
		diff := math.Abs(expW - gotW)
		if diff > maxDiff {
			maxDiff = diff
		}
	}
	return maxDiff, maxDiff <= 1e-10
}

// ============================================================================
// Canonical Benchmarks
// ============================================================================

// BuildLexiconMAFSTBenchmark builds a canonical morphological suffix-sharing dictionary
// demonstrating heavy Daciuk-Mihov suffix merging and output canonicalization.
func BuildLexiconMAFSTBenchmark() (*MinimalFST, error) {
	entries := []LexiconEntry{
		{Key: "compile", Value: 50},
		{Key: "compiled", Value: 75},
		{Key: "compiler", Value: 140},
		{Key: "compilers", Value: 145},
		{Key: "compiling", Value: 110},
		{Key: "compute", Value: 120},
		{Key: "computed", Value: 145},
		{Key: "computer", Value: 210},
		{Key: "computers", Value: 215},
		{Key: "computing", Value: 180},
		{Key: "decode", Value: 200},
		{Key: "decoded", Value: 225},
		{Key: "decoder", Value: 290},
		{Key: "decoders", Value: 295},
		{Key: "decoding", Value: 260},
		{Key: "encode", Value: 240},
		{Key: "encoded", Value: 265},
		{Key: "encoder", Value: 330},
		{Key: "encoders", Value: 335},
		{Key: "encoding", Value: 300},
		{Key: "graph", Value: 90},
		{Key: "grapheme", Value: 135},
		{Key: "graphic", Value: 150},
		{Key: "graphics", Value: 155},
		{Key: "graphs", Value: 95},
		{Key: "transduce", Value: 300},
		{Key: "transduced", Value: 325},
		{Key: "transducer", Value: 390},
		{Key: "transducers", Value: 395},
		{Key: "transducing", Value: 360},
	}
	return BuildMinimalLexiconFST(entries)
}

// BuildSpellCorrectionWFSTBenchmark constructs a noisy-channel typo transducer T_query_edit
// for input "grph" (allowing epsilon insertion & substitution) composed with a weighted lexicon
// transducer T_lex ("graph" cost 0.4, "grip" cost 1.1) over the requested semiring.
func BuildSpellCorrectionWFSTBenchmark(kind SemiringKind) (WFSTCompositionResult, WFSTPathResult, error) {
	// T1 transduces noisy observation "grph" into candidate clean strings with edit costs:
	// Path A: g -> r -> eps:a (0.8) -> p -> h  (consumes "grph", emits "graph", weight 0.8)
	// Path B: g -> r -> eps:i (0.6) -> p -> h:eps (0.3) (consumes "grph", emits "grip", weight 0.9)
	// Note at state 8 -> 6: T1 has h:eps (OLabel == "") right where T2 has eps:"[V]" (ILabel == ""),
	// directly exercising Mohri's 3-state epsilon-sequencing filter without duplicate paths!
	t1 := WFST{
		Semiring:     kind,
		NumStates:    9,
		StartState:   0,
		FinalWeights: map[int]float64{5: 0.0, 6: 0.0},
		Arcs: []WFSTArc{
			{From: 0, To: 1, ILabel: "g", OLabel: "g", Weight: 0.0},
			{From: 1, To: 2, ILabel: "r", OLabel: "r", Weight: 0.0},
			// Insertion of "a" -> "graph"
			{From: 2, To: 3, ILabel: "", OLabel: "a", Weight: 0.8},
			{From: 3, To: 4, ILabel: "p", OLabel: "p", Weight: 0.0},
			{From: 4, To: 5, ILabel: "h", OLabel: "h", Weight: 0.0},
			// Insertion of "i" + deletion of trailing "h" -> "grip"
			{From: 2, To: 7, ILabel: "", OLabel: "i", Weight: 0.6},
			{From: 7, To: 8, ILabel: "p", OLabel: "p", Weight: 0.0},
			{From: 8, To: 6, ILabel: "h", OLabel: "", Weight: 0.3},
		},
	}

	// T2 maps clean character sequences to canonical lemma tokens with language-model prior weights,
	// including input-epsilon morphological tag arcs at both internal and boundary positions.
	t2 := WFST{
		Semiring:     kind,
		NumStates:    12,
		StartState:   0,
		FinalWeights: map[int]float64{6: 0.0, 11: 0.0},
		Arcs: []WFSTArc{
			{From: 0, To: 1, ILabel: "g", OLabel: "LEMMA:graph", Weight: 0.4},
			{From: 1, To: 2, ILabel: "r", OLabel: "", Weight: 0.0},
			{From: 2, To: 3, ILabel: "", OLabel: "[N]", Weight: 0.1},
			{From: 3, To: 4, ILabel: "a", OLabel: "", Weight: 0.0},
			{From: 4, To: 5, ILabel: "p", OLabel: "", Weight: 0.0},
			{From: 5, To: 6, ILabel: "h", OLabel: "", Weight: 0.0},

			{From: 0, To: 7, ILabel: "g", OLabel: "LEMMA:grip", Weight: 1.8},
			{From: 7, To: 8, ILabel: "r", OLabel: "", Weight: 0.0},
			{From: 8, To: 9, ILabel: "i", OLabel: "", Weight: 0.0},
			{From: 9, To: 10, ILabel: "p", OLabel: "", Weight: 0.0},
			{From: 10, To: 11, ILabel: "", OLabel: "[V]", Weight: 0.2}, // simultaneous eps collision with T1's 8->6 (h:eps)!
		},
	}

	comp, err := ComposeWFST(t1, t2)
	if err != nil {
		return WFSTCompositionResult{}, WFSTPathResult{}, err
	}
	best, err := ShortestPathWFST(comp.Composed)
	if err != nil {
		return WFSTCompositionResult{}, WFSTPathResult{}, err
	}
	return comp, best, nil
}
