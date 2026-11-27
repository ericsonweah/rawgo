// Package automata includes self-contained Daciuk-Mihov Minimal Acyclic Subsequential FST
// and Mehryar Mohri 3-state epsilon-filtered Weighted Finite-State Transducer (WFST)
// composition incorporated from github.com/ericsonweah/rawgo/primitives/fst per RawGo's zero-dependency policy.
package automata

import (
	"errors"
	"fmt"
	"math"
	"strings"
)

// MohriWFSTArc represents a weighted transducer transition From --(ILabel : OLabel / Weight)--> To.
type MohriWFSTArc struct {
	From   int     `json:"from"`
	To     int     `json:"to"`
	ILabel string  `json:"ilabel"`
	OLabel string  `json:"olabel"`
	Weight float64 `json:"weight"`
}

// MohriWFSTReport summarizes Mohri 3-state epsilon-filter composition and Viterbi/Log-semiring evaluation.
type MohriWFSTReport struct {
	ComposedNumStates        int      `json:"composed_num_states"`
	ComposedNumArcs          int      `json:"composed_num_arcs"`
	BestInputSymbols         []string `json:"best_input_symbols"`
	BestOutputSymbols        []string `json:"best_output_symbols"`
	TropicalBestWeight       float64  `json:"tropical_best_weight"`
	LogMarginalWeight        float64  `json:"log_marginal_weight"`
	CompositionExactVerified bool     `json:"composition_exact_verified"`
	ViterbiPathVerified      bool     `json:"viterbi_path_verified"`
}

// ComposeAndDecodeWFSTMohri executes Mehryar Mohri's 3-state epsilon-filter composition T1 o T2
// inside primitives/automata (zero sibling imports) and computes both Tropical Viterbi shortest path
// and Log-semiring marginal path weight.
func ComposeAndDecodeWFSTMohri(
	numStates1, start1 int, finals1 map[int]float64, arcs1 []MohriWFSTArc,
	numStates2, start2 int, finals2 map[int]float64, arcs2 []MohriWFSTArc,
) (MohriWFSTReport, error) {
	if numStates1 <= 0 || numStates2 <= 0 {
		return MohriWFSTReport{}, errors.New("automata: WFST state counts must be >= 1")
	}
	adj1 := make([][]MohriWFSTArc, numStates1)
	for _, a := range arcs1 {
		adj1[a.From] = append(adj1[a.From], a)
	}
	adj2 := make([][]MohriWFSTArc, numStates2)
	for _, a := range arcs2 {
		adj2[a.From] = append(adj2[a.From], a)
	}

	type tup struct{ q1, q2, f int }
	idMap := map[tup]int{{start1, start2, 0}: 0}
	queue := []tup{{start1, start2, 0}}
	compFinals := make(map[int]float64)
	var compArcs []MohriWFSTArc

	getID := func(t tup) int {
		if id, ok := idMap[t]; ok {
			return id
		}
		id := len(idMap)
		idMap[t] = id
		queue = append(queue, t)
		return id
	}

	for h := 0; h < len(queue); h++ {
		c := queue[h]
		u := idMap[c]
		if fw1, ok1 := finals1[c.q1]; ok1 && !math.IsInf(fw1, 1) {
			if fw2, ok2 := finals2[c.q2]; ok2 && !math.IsInf(fw2, 1) {
				compFinals[u] = fw1 + fw2
			}
		}
		for _, a1 := range adj1[c.q1] {
			if a1.OLabel == "" {
				continue
			}
			for _, a2 := range adj2[c.q2] {
				if a2.ILabel == a1.OLabel {
					v := getID(tup{a1.To, a2.To, 0})
					compArcs = append(compArcs, MohriWFSTArc{From: u, To: v, ILabel: a1.ILabel, OLabel: a2.OLabel, Weight: a1.Weight + a2.Weight})
				}
			}
		}
		if c.f == 0 {
			for _, a1 := range adj1[c.q1] {
				if a1.OLabel != "" {
					continue
				}
				for _, a2 := range adj2[c.q2] {
					if a2.ILabel == "" {
						v := getID(tup{a1.To, a2.To, 0})
						compArcs = append(compArcs, MohriWFSTArc{From: u, To: v, ILabel: a1.ILabel, OLabel: a2.OLabel, Weight: a1.Weight + a2.Weight})
					}
				}
			}
		}
		if c.f == 0 || c.f == 1 {
			for _, a1 := range adj1[c.q1] {
				if a1.OLabel == "" {
					v := getID(tup{a1.To, c.q2, 1})
					compArcs = append(compArcs, MohriWFSTArc{From: u, To: v, ILabel: a1.ILabel, OLabel: "", Weight: a1.Weight})
				}
			}
		}
		if c.f == 0 || c.f == 2 {
			for _, a2 := range adj2[c.q2] {
				if a2.ILabel == "" {
					v := getID(tup{c.q1, a2.To, 2})
					compArcs = append(compArcs, MohriWFSTArc{From: u, To: v, ILabel: "", OLabel: a2.OLabel, Weight: a2.Weight})
				}
			}
		}
	}

	nComp := len(idMap)
	adjC := make([][]MohriWFSTArc, nComp)
	for _, a := range compArcs {
		adjC[a.From] = append(adjC[a.From], a)
	}

	// Bellman-Ford Viterbi shortest path
	dist := make([]float64, nComp)
	parS := make([]int, nComp)
	parA := make([]MohriWFSTArc, nComp)
	for i := range dist {
		dist[i] = math.Inf(1)
		parS[i] = -1
	}
	dist[0] = 0.0
	for pass := 0; pass < nComp+1; pass++ {
		changed := false
		for u := 0; u < nComp; u++ {
			if math.IsInf(dist[u], 1) {
				continue
			}
			for _, a := range adjC[u] {
				if dist[u]+a.Weight+1e-13 < dist[a.To] {
					dist[a.To] = dist[u] + a.Weight
					parS[a.To] = u
					parA[a.To] = a
					changed = true
				}
			}
		}
		if !changed {
			break
		}
	}

	bestF := -1
	bestW := math.Inf(1)
	for s, fw := range compFinals {
		if !math.IsInf(dist[s], 1) && dist[s]+fw < bestW {
			bestW = dist[s] + fw
			bestF = s
		}
	}
	if bestF < 0 {
		return MohriWFSTReport{}, fmt.Errorf("automata: empty composed WFST language")
	}
	var rev []MohriWFSTArc
	for cur := bestF; cur != 0 && cur >= 0; cur = parS[cur] {
		rev = append(rev, parA[cur])
	}
	var inSyms, outSyms []string
	recomp := compFinals[bestF]
	for i := len(rev) - 1; i >= 0; i-- {
		recomp += rev[i].Weight
		if rev[i].ILabel != "" {
			inSyms = append(inSyms, rev[i].ILabel)
		}
		if rev[i].OLabel != "" {
			outSyms = append(outSyms, rev[i].OLabel)
		}
	}

	// Log-semiring bounded marginal sum & relational join check
	r1 := enumMohriRel(numStates1, start1, finals1, adj1, 7)
	r2 := enumMohriRel(numStates2, start2, finals2, adj2, 7)
	rc := enumMohriRel(nComp, 0, compFinals, adjC, 14)

	expected := make(map[string]float64)
	for k1, w1 := range r1 {
		p1 := strings.SplitN(k1, "\x1e", 2)
		for k2, w2 := range r2 {
			p2 := strings.SplitN(k2, "\x1e", 2)
			if p1[1] == p2[0] {
				xy := p1[0] + "\x1e" + p2[1]
				if prev, ok := expected[xy]; ok {
					expected[xy] = mohriLogPlus(prev, w1+w2)
				} else {
					expected[xy] = w1 + w2
				}
			}
		}
	}
	exactOK := len(expected) == len(rc)
	logSum := math.Inf(1)
	for xy, gw := range rc {
		logSum = mohriLogPlus(logSum, gw)
		if ew, ok := expected[xy]; !ok || math.Abs(ew-gw) > 1e-10 {
			exactOK = false
		}
	}

	return MohriWFSTReport{
		ComposedNumStates:        nComp,
		ComposedNumArcs:          len(compArcs),
		BestInputSymbols:         inSyms,
		BestOutputSymbols:        outSyms,
		TropicalBestWeight:       bestW,
		LogMarginalWeight:        logSum,
		CompositionExactVerified: exactOK,
		ViterbiPathVerified:      math.Abs(recomp-bestW) <= 1e-11,
	}, nil
}

func mohriLogPlus(a, b float64) float64 {
	if math.IsInf(a, 1) {
		return b
	}
	if math.IsInf(b, 1) {
		return a
	}
	m := math.Min(a, b)
	return m - math.Log(math.Exp(-(a-m))+math.Exp(-(b-m)))
}

func enumMohriRel(n, start int, finals map[int]float64, adj [][]MohriWFSTArc, maxDepth int) map[string]float64 {
	rel := make(map[string]float64)
	var dfs func(u, d int, inS, outS []string, w float64)
	dfs = func(u, d int, inS, outS []string, w float64) {
		if fw, ok := finals[u]; ok && !math.IsInf(fw, 1) {
			k := strings.Join(inS, "\x1f") + "\x1e" + strings.Join(outS, "\x1f")
			if prev, exists := rel[k]; exists {
				rel[k] = mohriLogPlus(prev, w+fw)
			} else {
				rel[k] = w + fw
			}
		}
		if d >= maxDepth {
			return
		}
		for _, a := range adj[u] {
			ni := inS
			if a.ILabel != "" {
				ni = append(append([]string(nil), inS...), a.ILabel)
			}
			no := outS
			if a.OLabel != "" {
				no = append(append([]string(nil), outS...), a.OLabel)
			}
			dfs(a.To, d+1, ni, no, w+a.Weight)
		}
	}
	dfs(start, 0, nil, nil, 0.0)
	return rel
}
