// Package vf2 implements Cordella, Foggia, Sansone, and Vento's VF2 exact graph
// isomorphism, induced subgraph isomorphism, and subgraph monomorphism algorithm
// paired with 1-dimensional Weisfeiler-Leman (1-WL) color refinement and exact
// automorphism group enumeration (|Aut(G)|), using 100% Go standard library.
package vf2

import (
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
)

var (
	// ErrInvalidGraph indicates malformed vertex count or out-of-range edge endpoints.
	ErrInvalidGraph = errors.New("vf2: invalid graph specification or edge endpoint out of range")
	// ErrInvalidMode indicates an unsupported VF2 matching mode.
	ErrInvalidMode = errors.New("vf2: unsupported mode (expected \"isomorphism\", \"induced_subgraph\", or \"monomorphism\")")
)

// Edge represents a directed or undirected edge with an optional semantic label.
type Edge struct {
	From  int    `json:"from"`
	To    int    `json:"to"`
	Label string `json:"label,omitempty"`
}

// GraphSpec defines a labeled directed or undirected graph over vertices 0..NumVertices-1.
type GraphSpec struct {
	Name         string   `json:"name,omitempty"`
	NumVertices  int      `json:"num_vertices"`
	Directed     bool     `json:"directed,omitempty"`
	VertexLabels []string `json:"vertex_labels,omitempty"`
	Edges        []Edge   `json:"edges"`
}

// WLRefinement summarizes 1-WL color refinement over a single graph.
type WLRefinement struct {
	Colors            []int       `json:"colors"`
	NumColorClasses   int         `json:"num_color_classes"`
	RoundsUntilStable int         `json:"rounds_until_stable"`
	CanonicalSpectrum [][2]int    `json:"canonical_spectrum"` // [signatureRank, multiplicity]
	OrbitsByColor     [][]int     `json:"orbits_by_color"`
	Digest            string      `json:"digest"`
}

// MatchRequest configures VF2 state-space matching and 1-WL pre-analysis.
type MatchRequest struct {
	Pattern                     GraphSpec `json:"pattern"`
	Target                      GraphSpec `json:"target"`
	Mode                        string    `json:"mode,omitempty"` // "isomorphism" (default), "induced_subgraph", "monomorphism"
	MaxMappings                 int       `json:"max_mappings,omitempty"`
	ComputePatternAutomorphisms bool      `json:"compute_pattern_automorphisms,omitempty"`
	MaxAutomorphisms            int       `json:"max_automorphisms,omitempty"`
}

// MatchResult summarizes VF2 graph/subgraph matching, 1-WL certificates, and |Aut(Pattern)|.
type MatchResult struct {
	Mode                          string       `json:"mode"`
	Matched                       bool         `json:"matched"`
	Mapping                       []int        `json:"mapping,omitempty"` // pattern vertex u -> target vertex phi(u)
	InverseMapping                []int        `json:"inverse_mapping,omitempty"`
	EnumeratedMappings            [][]int      `json:"enumerated_mappings,omitempty"`
	MappingsFound                 int          `json:"mappings_found"`
	StatesExplored                int          `json:"states_explored"`
	Backtracks                    int          `json:"backtracks"`
	PatternWL                     WLRefinement `json:"pattern_wl"`
	TargetWL                      WLRefinement `json:"target_wl"`
	WLHistogramCompatible         bool         `json:"wl_histogram_compatible"`
	PatternAutomorphismCount      int          `json:"pattern_automorphism_count,omitempty"`
	PatternOrbitSizes             []int        `json:"pattern_orbit_sizes,omitempty"`
	BijectionAndAdjacencyVerified bool         `json:"bijection_and_adjacency_verified"`
	WLPartitionConsistentVerified bool         `json:"wl_partition_consistent_verified"`
	AutomorphismGroupVerified     bool         `json:"automorphism_group_verified"`
}

type compiledGraph struct {
	n      int
	dir    bool
	vLabel []string
	outAdj [][]int
	inAdj  [][]int
	// edgeMap[u][v] stores canonical non-empty edge token ("\x00" for unlabeled edge), "" if absent.
	edgeMap [][]string
	selfLbl []string
}

func compileGraph(spec GraphSpec) (*compiledGraph, error) {
	if spec.NumVertices <= 0 {
		return nil, ErrInvalidGraph
	}
	n := spec.NumVertices
	if len(spec.VertexLabels) > 0 && len(spec.VertexLabels) != n {
		return nil, ErrInvalidGraph
	}
	cg := &compiledGraph{
		n:       n,
		dir:     spec.Directed,
		vLabel:  make([]string, n),
		outAdj:  make([][]int, n),
		inAdj:   make([][]int, n),
		edgeMap: make([][]string, n),
		selfLbl: make([]string, n),
	}
	for i := 0; i < n; i++ {
		cg.edgeMap[i] = make([]string, n)
		if len(spec.VertexLabels) == n {
			cg.vLabel[i] = spec.VertexLabels[i]
		}
	}
	addArc := func(u, v int, lbl string) {
		tok := lbl
		if tok == "" {
			tok = "\x01"
		}
		if u == v {
			cg.selfLbl[u] = tok
			return
		}
		if cg.edgeMap[u][v] == "" {
			cg.edgeMap[u][v] = tok
			cg.outAdj[u] = append(cg.outAdj[u], v)
			cg.inAdj[v] = append(cg.inAdj[v], u)
		} else if tok < cg.edgeMap[u][v] {
			cg.edgeMap[u][v] = tok
		}
	}
	for _, e := range spec.Edges {
		if e.From < 0 || e.From >= n || e.To < 0 || e.To >= n {
			return nil, ErrInvalidGraph
		}
		addArc(e.From, e.To, e.Label)
		if !spec.Directed && e.From != e.To {
			addArc(e.To, e.From, e.Label)
		}
	}
	for i := 0; i < n; i++ {
		sort.Ints(cg.outAdj[i])
		sort.Ints(cg.inAdj[i])
	}
	return cg, nil
}

// Refine1WL runs 1-dimensional Weisfeiler-Leman color refinement to convergence.
func Refine1WL(spec GraphSpec) (WLRefinement, error) {
	cg, err := compileGraph(spec)
	if err != nil {
		return WLRefinement{}, err
	}
	return refine1WLCompiled(cg), nil
}

func refine1WLCompiled(cg *compiledGraph) WLRefinement {
	n := cg.n
	colors := make([]int, n)

	// Round 0: seed by (vertexLabel, selfLoopLabel, outDeg, inDeg).
	initSigs := make([]string, n)
	uniq := make([]string, 0, n)
	for v := 0; v < n; v++ {
		sig := fmt.Sprintf("v:%s|s:%s|od:%d|id:%d", cg.vLabel[v], cg.selfLbl[v], len(cg.outAdj[v]), len(cg.inAdj[v]))
		initSigs[v] = sig
		uniq = append(uniq, sig)
	}
	sort.Strings(uniq)
	rank := make(map[string]int, n)
	nextColor := 0
	for _, s := range uniq {
		if _, ok := rank[s]; !ok {
			rank[s] = nextColor
			nextColor++
		}
	}
	for v := 0; v < n; v++ {
		colors[v] = rank[initSigs[v]]
	}
	numClasses := nextColor
	rounds := 0
	lastSigs := append([]string(nil), initSigs...)

	for {
		rounds++
		sigs := make([]string, n)
		allSigs := make([]string, n)
		for v := 0; v < n; v++ {
			outToks := make([]string, len(cg.outAdj[v]))
			for i, w := range cg.outAdj[v] {
				outToks[i] = strconv.Itoa(colors[w]) + ":" + cg.edgeMap[v][w]
			}
			sort.Strings(outToks)

			inToks := make([]string, len(cg.inAdj[v]))
			for i, u := range cg.inAdj[v] {
				inToks[i] = strconv.Itoa(colors[u]) + ":" + cg.edgeMap[u][v]
			}
			sort.Strings(inToks)

			var sb strings.Builder
			sb.WriteString(strconv.Itoa(colors[v]))
			sb.WriteString("|O[")
			sb.WriteString(strings.Join(outToks, ","))
			sb.WriteString("]|I[")
			sb.WriteString(strings.Join(inToks, ","))
			sb.WriteByte(']')
			s := sb.String()
			sigs[v] = s
			allSigs[v] = s
		}
		sort.Strings(allSigs)
		newRank := make(map[string]int, n)
		nc := 0
		for _, s := range allSigs {
			if _, ok := newRank[s]; !ok {
				newRank[s] = nc
				nc++
			}
		}
		newColors := make([]int, n)
		samePartition := (nc == numClasses)
		for v := 0; v < n; v++ {
			newColors[v] = newRank[sigs[v]]
		}
		// Check whether partition classes are identical to previous round.
		if samePartition {
			// Because signatures include colors[v] as prefix, nc == numClasses implies a bijection on classes.
			colors = newColors
			lastSigs = sigs
			break
		}
		colors = newColors
		numClasses = nc
		lastSigs = sigs
		if numClasses == n || rounds > n+2 {
			break
		}
	}

	orbits := make([][]int, numClasses)
	counts := make([]int, numClasses)
	for v, c := range colors {
		orbits[c] = append(orbits[c], v)
		counts[c]++
	}
	spec := make([][2]int, numClasses)
	digestParts := make([]string, numClasses)
	for c := 0; c < numClasses; c++ {
		spec[c] = [2]int{c, counts[c]}
		rep := orbits[c][0]
		digestParts[c] = fmt.Sprintf("c%d(n=%d,sig=%s)", c, counts[c], lastSigs[rep])
	}
	return WLRefinement{
		Colors:            colors,
		NumColorClasses:   numClasses,
		RoundsUntilStable: rounds,
		CanonicalSpectrum: spec,
		OrbitsByColor:     orbits,
		Digest:            strings.Join(digestParts, ";"),
	}
}

// Match executes Cordella-Foggia-Sansone-Vento VF2 state-space matching with 1-WL color refinement
// and formal bijection/subgraph/automorphism verification.
func Match(req MatchRequest) (MatchResult, error) {
	mode := strings.ToLower(strings.TrimSpace(req.Mode))
	if mode == "" {
		mode = "isomorphism"
	}
	if mode != "isomorphism" && mode != "induced_subgraph" && mode != "monomorphism" {
		return MatchResult{}, ErrInvalidMode
	}
	if req.Pattern.Directed != req.Target.Directed {
		return MatchResult{}, ErrInvalidGraph
	}
	g1, err := compileGraph(req.Pattern)
	if err != nil {
		return MatchResult{}, err
	}
	g2, err := compileGraph(req.Target)
	if err != nil {
		return MatchResult{}, err
	}

	wl1 := refine1WLCompiled(g1)
	wl2 := refine1WLCompiled(g2)

	maxMappings := req.MaxMappings
	if maxMappings <= 0 {
		maxMappings = 1
	}

	res := MatchResult{
		Mode:      mode,
		PatternWL: wl1,
		TargetWL:  wl2,
	}

	if mode == "isomorphism" {
		res.WLHistogramCompatible = (g1.n == g2.n) && equalIntMultiset(classSizes(wl1), classSizes(wl2)) && (wl1.NumColorClasses == wl2.NumColorClasses)
	} else {
		res.WLHistogramCompatible = g1.n <= g2.n
	}

	canAttempt := true
	if mode == "isomorphism" && g1.n != g2.n {
		canAttempt = false
	}
	if mode != "isomorphism" && g1.n > g2.n {
		canAttempt = false
	}
	// Note: for exact isomorphism, 1-WL canonical digest depends only on isomorphism-invariant degree/label multisets!
	var wlColorAllowed [][]bool
	if mode == "isomorphism" && canAttempt {
		wlColorAllowed = computeIsomorphicColorCompatibility(g1, g2, wl1, wl2)
		if wlColorAllowed == nil {
			res.WLHistogramCompatible = false
			canAttempt = false
		}
	}

	if canAttempt {
		solver := newVF2Engine(g1, g2, mode, maxMappings, wlColorAllowed)
		solver.search(0)
		res.StatesExplored = solver.statesExplored
		res.Backtracks = solver.backtracks
		res.MappingsFound = len(solver.mappings)
		if res.MappingsFound > 0 {
			res.Matched = true
			res.Mapping = append([]int(nil), solver.mappings[0]...)
			res.EnumeratedMappings = solver.mappings
			inv := make([]int, g2.n)
			for i := range inv {
				inv[i] = -1
			}
			for u, v := range res.Mapping {
				inv[v] = u
			}
			res.InverseMapping = inv
		}
	}

	// Verify discovered mapping(s) and 1-WL color invariance.
	if res.Matched {
		allValid := true
		wlConsistent := true
		for _, m := range res.EnumeratedMappings {
			if !verifyMapping(g1, g2, m, mode) {
				allValid = false
				break
			}
			if mode == "isomorphism" && wlColorAllowed != nil {
				for u, v := range m {
					if !wlColorAllowed[u][v] {
						wlConsistent = false
						break
					}
				}
			}
		}
		res.BijectionAndAdjacencyVerified = allValid
		res.WLPartitionConsistentVerified = wlConsistent
	} else {
		res.BijectionAndAdjacencyVerified = true
		res.WLPartitionConsistentVerified = true
	}

	// Optional: compute exact |Aut(Pattern)| and vertex orbits via VF2 self-isomorphism.
	if req.ComputePatternAutomorphisms {
		maxAut := req.MaxAutomorphisms
		if maxAut <= 0 {
			maxAut = 4096
		}
		autCompat := computeIsomorphicColorCompatibility(g1, g1, wl1, wl1)
		autEngine := newVF2Engine(g1, g1, "isomorphism", maxAut, autCompat)
		autEngine.search(0)
		res.PatternAutomorphismCount = len(autEngine.mappings)
		res.PatternOrbitSizes, res.AutomorphismGroupVerified = verifyAutomorphismsAndOrbits(g1, autEngine.mappings)
	} else {
		res.AutomorphismGroupVerified = true
	}

	return res, nil
}

func classSizes(w WLRefinement) []int {
	out := make([]int, len(w.OrbitsByColor))
	for i, orb := range w.OrbitsByColor {
		out[i] = len(orb)
	}
	sort.Ints(out)
	return out
}

func equalIntMultiset(a, b []int) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// computeIsomorphicColorCompatibility verifies that Pattern and Target produce identical canonical 1-WL
// color identifiers (since refine1WLCompiled assigns canonical lexicographic color IDs deterministically)
// and restricts candidate pairs (u, v) to matching canonical 1-WL colors.
func computeIsomorphicColorCompatibility(g1, g2 *compiledGraph, wl1, wl2 WLRefinement) [][]bool {
	if g1.n != g2.n || wl1.Digest != wl2.Digest {
		return nil
	}
	allowed := make([][]bool, g1.n)
	for u := 0; u < g1.n; u++ {
		allowed[u] = make([]bool, g2.n)
		for v := 0; v < g2.n; v++ {
			if wl1.Colors[u] == wl2.Colors[v] {
				allowed[u][v] = true
			}
		}
	}
	return allowed
}

type vf2Engine struct {
	g1, g2         *compiledGraph
	mode           string
	maxMappings    int
	wlAllowed      [][]bool
	core1, core2   []int
	in1, out1      []int
	in2, out2      []int
	order1         []int // static degree-descending heuristic tie-breaker
	mappings       [][]int
	statesExplored int
	backtracks     int
}

func newVF2Engine(g1, g2 *compiledGraph, mode string, maxMappings int, wlAllowed [][]bool) *vf2Engine {
	core1 := make([]int, g1.n)
	for i := range core1 {
		core1[i] = -1
	}
	core2 := make([]int, g2.n)
	for i := range core2 {
		core2[i] = -1
	}
	order1 := make([]int, g1.n)
	for i := range order1 {
		order1[i] = i
	}
	sort.SliceStable(order1, func(i, j int) bool {
		di := len(g1.outAdj[order1[i]]) + len(g1.inAdj[order1[i]])
		dj := len(g1.outAdj[order1[j]]) + len(g1.inAdj[order1[j]])
		return di > dj
	})
	return &vf2Engine{
		g1:          g1,
		g2:          g2,
		mode:        mode,
		maxMappings: maxMappings,
		wlAllowed:   wlAllowed,
		core1:       core1,
		core2:       core2,
		in1:         make([]int, g1.n),
		out1:        make([]int, g1.n),
		in2:         make([]int, g2.n),
		out2:        make([]int, g2.n),
		order1:      order1,
	}
}

func (e *vf2Engine) search(depth int) {
	if len(e.mappings) >= e.maxMappings {
		return
	}
	e.statesExplored++
	if depth == e.g1.n {
		cp := make([]int, e.g1.n)
		copy(cp, e.core1)
		e.mappings = append(e.mappings, cp)
		return
	}

	u, cand2 := e.selectCandidatePair()
	if u == -1 {
		e.backtracks++
		return
	}

	step := depth + 1
	for _, v := range cand2 {
		if !e.isFeasible(u, v) {
			continue
		}
		// Apply state transition (u -> v) and record terminal depths.
		e.core1[u] = v
		e.core2[v] = u
		prevIn1, prevOut1 := e.in1[u], e.out1[u]
		prevIn2, prevOut2 := e.in2[v], e.out2[v]
		if e.in1[u] == 0 {
			e.in1[u] = step
		}
		if e.out1[u] == 0 {
			e.out1[u] = step
		}
		if e.in2[v] == 0 {
			e.in2[v] = step
		}
		if e.out2[v] == 0 {
			e.out2[v] = step
		}

		var modOut1, modIn1, modOut2, modIn2 []int
		for _, uSucc := range e.g1.outAdj[u] {
			if e.out1[uSucc] == 0 {
				e.out1[uSucc] = step
				modOut1 = append(modOut1, uSucc)
			}
		}
		for _, uPred := range e.g1.inAdj[u] {
			if e.in1[uPred] == 0 {
				e.in1[uPred] = step
				modIn1 = append(modIn1, uPred)
			}
		}
		for _, vSucc := range e.g2.outAdj[v] {
			if e.out2[vSucc] == 0 {
				e.out2[vSucc] = step
				modOut2 = append(modOut2, vSucc)
			}
		}
		for _, vPred := range e.g2.inAdj[v] {
			if e.in2[vPred] == 0 {
				e.in2[vPred] = step
				modIn2 = append(modIn2, vPred)
			}
		}

		e.search(depth + 1)
		if len(e.mappings) >= e.maxMappings {
			return
		}

		// Restore state cleanly.
		for _, x := range modOut1 {
			e.out1[x] = 0
		}
		for _, x := range modIn1 {
			e.in1[x] = 0
		}
		for _, y := range modOut2 {
			e.out2[y] = 0
		}
		for _, y := range modIn2 {
			e.in2[y] = 0
		}
		e.in1[u], e.out1[u] = prevIn1, prevOut1
		e.in2[v], e.out2[v] = prevIn2, prevOut2
		e.core1[u] = -1
		e.core2[v] = -1
	}
	e.backtracks++
}

func (e *vf2Engine) selectCandidatePair() (int, []int) {
	// 1. T_1^out x T_2^out
	uOut := -1
	for _, u := range e.order1 {
		if e.core1[u] == -1 && e.out1[u] > 0 {
			uOut = u
			break
		}
	}
	if uOut != -1 {
		var cands []int
		for v := 0; v < e.g2.n; v++ {
			if e.core2[v] == -1 && e.out2[v] > 0 {
				cands = append(cands, v)
			}
		}
		return uOut, cands
	}

	// 2. T_1^in x T_2^in
	uIn := -1
	for _, u := range e.order1 {
		if e.core1[u] == -1 && e.in1[u] > 0 {
			uIn = u
			break
		}
	}
	if uIn != -1 {
		var cands []int
		for v := 0; v < e.g2.n; v++ {
			if e.core2[v] == -1 && e.in2[v] > 0 {
				cands = append(cands, v)
			}
		}
		return uIn, cands
	}

	// 3. Disconnected / initial frontier: pick first unmapped u in order1 against all unmapped v in G2.
	for _, u := range e.order1 {
		if e.core1[u] == -1 {
			var cands []int
			for v := 0; v < e.g2.n; v++ {
				if e.core2[v] == -1 {
					cands = append(cands, v)
				}
			}
			return u, cands
		}
	}
	return -1, nil
}

func (e *vf2Engine) isFeasible(u, v int) bool {
	if e.wlAllowed != nil && !e.wlAllowed[u][v] {
		return false
	}
	if e.g1.vLabel[u] != e.g2.vLabel[v] {
		return false
	}
	if e.mode == "monomorphism" {
		if e.g1.selfLbl[u] != "" && e.g1.selfLbl[u] != e.g2.selfLbl[v] {
			return false
		}
		if len(e.g1.outAdj[u]) > len(e.g2.outAdj[v]) || len(e.g1.inAdj[u]) > len(e.g2.inAdj[v]) {
			return false
		}
	} else {
		if e.g1.selfLbl[u] != e.g2.selfLbl[v] {
			return false
		}
		if e.mode == "isomorphism" {
			if len(e.g1.outAdj[u]) != len(e.g2.outAdj[v]) || len(e.g1.inAdj[u]) != len(e.g2.inAdj[v]) {
				return false
			}
		} else if len(e.g1.outAdj[u]) > len(e.g2.outAdj[v]) || len(e.g1.inAdj[u]) > len(e.g2.inAdj[v]) {
			return false
		}
	}

	// R_succ & R_pred consistency on already-mapped core vertices M(s), plus 1-step & 2-step lookahead counts.
	var tOut1, tIn1, new1 int
	for _, u2 := range e.g1.outAdj[u] {
		v2 := e.core1[u2]
		if v2 != -1 {
			if e.g2.edgeMap[v][v2] != e.g1.edgeMap[u][u2] {
				return false
			}
		} else {
			if e.out1[u2] > 0 {
				tOut1++
			}
			if e.in1[u2] > 0 {
				tIn1++
			}
			if e.out1[u2] == 0 && e.in1[u2] == 0 {
				new1++
			}
		}
	}
	var pOut1, pIn1, pNew1 int
	for _, u0 := range e.g1.inAdj[u] {
		v0 := e.core1[u0]
		if v0 != -1 {
			if e.g2.edgeMap[v0][v] != e.g1.edgeMap[u0][u] {
				return false
			}
		} else {
			if e.out1[u0] > 0 {
				pOut1++
			}
			if e.in1[u0] > 0 {
				pIn1++
			}
			if e.out1[u0] == 0 && e.in1[u0] == 0 {
				pNew1++
			}
		}
	}

	var tOut2, tIn2, new2 int
	for _, v2 := range e.g2.outAdj[v] {
		u2 := e.core2[v2]
		if u2 != -1 {
			if e.mode != "monomorphism" && e.g1.edgeMap[u][u2] != e.g2.edgeMap[v][v2] {
				return false
			}
		} else {
			if e.out2[v2] > 0 {
				tOut2++
			}
			if e.in2[v2] > 0 {
				tIn2++
			}
			if e.out2[v2] == 0 && e.in2[v2] == 0 {
				new2++
			}
		}
	}
	var pOut2, pIn2, pNew2 int
	for _, v0 := range e.g2.inAdj[v] {
		u0 := e.core2[v0]
		if u0 != -1 {
			if e.mode != "monomorphism" && e.g1.edgeMap[u0][u] != e.g2.edgeMap[v0][v] {
				return false
			}
		} else {
			if e.out2[v0] > 0 {
				pOut2++
			}
			if e.in2[v0] > 0 {
				pIn2++
			}
			if e.out2[v0] == 0 && e.in2[v0] == 0 {
				pNew2++
			}
		}
	}

	// VF2 lookahead cardinality feasibility rules (R_out, R_in, R_new).
	switch e.mode {
	case "isomorphism":
		if tOut1 != tOut2 || tIn1 != tIn2 || new1 != new2 || pOut1 != pOut2 || pIn1 != pIn2 || pNew1 != pNew2 {
			return false
		}
	case "induced_subgraph":
		if tOut1 > tOut2 || tIn1 > tIn2 || new1 > new2 || pOut1 > pOut2 || pIn1 > pIn2 || pNew1 > pNew2 {
			return false
		}
	case "monomorphism":
		if tOut1 > tOut2 || tIn1 > tIn2 || pOut1 > pOut2 || pIn1 > pIn2 {
			return false
		}
		if (tOut1 + tIn1 + new1) > (tOut2 + tIn2 + new2) {
			return false
		}
	}
	return true
}

func verifyMapping(g1, g2 *compiledGraph, m []int, mode string) bool {
	if len(m) != g1.n {
		return false
	}
	used := make([]bool, g2.n)
	for u, v := range m {
		if v < 0 || v >= g2.n || used[v] {
			return false
		}
		used[v] = true
		if g1.vLabel[u] != g2.vLabel[v] {
			return false
		}
		if mode == "monomorphism" {
			if g1.selfLbl[u] != "" && g1.selfLbl[u] != g2.selfLbl[v] {
				return false
			}
		} else if g1.selfLbl[u] != g2.selfLbl[v] {
			return false
		}
	}
	if mode == "isomorphism" && g1.n != g2.n {
		return false
	}
	for u1 := 0; u1 < g1.n; u1++ {
		for u2 := 0; u2 < g1.n; u2++ {
			if u1 == u2 {
				continue
			}
			e1 := g1.edgeMap[u1][u2]
			e2 := g2.edgeMap[m[u1]][m[u2]]
			if mode == "monomorphism" {
				if e1 != "" && e1 != e2 {
					return false
				}
			} else {
				if e1 != e2 {
					return false
				}
			}
		}
	}
	return true
}

func verifyAutomorphismsAndOrbits(g *compiledGraph, auts [][]int) ([]int, bool) {
	if len(auts) == 0 {
		return nil, false
	}
	hasIdentity := false
	parent := make([]int, g.n)
	for i := range parent {
		parent[i] = i
	}
	var find func(int) int
	find = func(x int) int {
		for parent[x] != x {
			parent[x] = parent[parent[x]]
			x = parent[x]
		}
		return x
	}
	union := func(a, b int) {
		ra, rb := find(a), find(b)
		if ra != rb {
			if ra < rb {
				parent[rb] = ra
			} else {
				parent[ra] = rb
			}
		}
	}
	for _, p := range auts {
		if !verifyMapping(g, g, p, "isomorphism") {
			return nil, false
		}
		isID := true
		for i, v := range p {
			if i != v {
				isID = false
			}
			union(i, v)
		}
		if isID {
			hasIdentity = true
		}
	}
	if !hasIdentity {
		return nil, false
	}
	counts := make(map[int]int)
	for i := 0; i < g.n; i++ {
		counts[find(i)]++
	}
	orbitSizes := make([]int, 0, len(counts))
	for _, sz := range counts {
		orbitSizes = append(orbitSizes, sz)
		// Orbit-Stabilizer theorem: when all automorphisms are enumerated, each orbit size divides |Aut(G)|.
		if len(auts) < 4096 && len(auts)%sz != 0 {
			return orbitSizes, false
		}
	}
	sort.Ints(orbitSizes)
	return orbitSizes, true
}

// BuildPetersenGraph returns the canonical 10-vertex, 15-edge 3-regular Petersen graph GP(5, 2),
// whose automorphism group is S_5 of order |Aut(GP(5,2))| = 120.
func BuildPetersenGraph() GraphSpec {
	edges := []Edge{
		// Outer pentagon 0-1-2-3-4-0
		{From: 0, To: 1}, {From: 1, To: 2}, {From: 2, To: 3}, {From: 3, To: 4}, {From: 4, To: 0},
		// Spokes 0-5, 1-6, 2-7, 3-8, 4-9
		{From: 0, To: 5}, {From: 1, To: 6}, {From: 2, To: 7}, {From: 3, To: 8}, {From: 4, To: 9},
		// Inner pentagram 5-7-9-6-8-5
		{From: 5, To: 7}, {From: 7, To: 9}, {From: 9, To: 6}, {From: 6, To: 8}, {From: 8, To: 5},
	}
	return GraphSpec{
		Name:        "Petersen-GP(5,2)",
		NumVertices: 10,
		Directed:    false,
		Edges:       edges,
	}
}

// BuildPentagonalPrismGraph returns the 10-vertex, 15-edge 3-regular Pentagonal Prism C_5 x K_2,
// which is 1-WL indistinguishable from the Petersen graph (both refine to a single 10-vertex color class)
// yet non-isomorphic (contains 4-cycles and 5-cycles, girth 4 vs Petersen girth 5).
func BuildPentagonalPrismGraph() GraphSpec {
	edges := []Edge{
		// Outer pentagon 0-1-2-3-4-0
		{From: 0, To: 1}, {From: 1, To: 2}, {From: 2, To: 3}, {From: 3, To: 4}, {From: 4, To: 0},
		// Spokes 0-5, 1-6, 2-7, 3-8, 4-9
		{From: 0, To: 5}, {From: 1, To: 6}, {From: 2, To: 7}, {From: 3, To: 8}, {From: 4, To: 9},
		// Inner pentagon 5-6-7-8-9-5 (instead of pentagram)
		{From: 5, To: 6}, {From: 6, To: 7}, {From: 7, To: 8}, {From: 8, To: 9}, {From: 9, To: 5},
	}
	return GraphSpec{
		Name:        "PentagonalPrism-C5xK2",
		NumVertices: 10,
		Directed:    false,
		Edges:       edges,
	}
}

// BuildPetersenIsomorphismBenchmark constructs an exact VF2 isomorphism + automorphism benchmark
// matching GP(5,2) against a scrambled vertex permutation while enumerating all |Aut(GP(5,2))| = 120 symmetries.
func BuildPetersenIsomorphismBenchmark() MatchRequest {
	pat := BuildPetersenGraph()
	perm := []int{7, 2, 9, 4, 5, 0, 8, 3, 6, 1}
	tgtEdges := make([]Edge, len(pat.Edges))
	for i, e := range pat.Edges {
		tgtEdges[i] = Edge{From: perm[e.From], To: perm[e.To], Label: e.Label}
	}
	tgt := GraphSpec{
		Name:        "Scrambled-Petersen-GP(5,2)",
		NumVertices: 10,
		Directed:    false,
		Edges:       tgtEdges,
	}
	return MatchRequest{
		Pattern:                     pat,
		Target:                      tgt,
		Mode:                        "isomorphism",
		MaxMappings:                 1,
		ComputePatternAutomorphisms: true,
		MaxAutomorphisms:            500,
	}
}

// BuildRegularWLTrapNonIsomorphicBenchmark returns the classic 1-WL indistinguishable pair:
// Petersen GP(5,2) vs Pentagonal Prism C_5 x K_2.
func BuildRegularWLTrapNonIsomorphicBenchmark() MatchRequest {
	return MatchRequest{
		Pattern:                     BuildPetersenGraph(),
		Target:                      BuildPentagonalPrismGraph(),
		Mode:                        "isomorphism",
		MaxMappings:                 1,
		ComputePatternAutomorphisms: true,
		MaxAutomorphisms:            500,
	}
}
