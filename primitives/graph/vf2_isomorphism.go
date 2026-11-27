package graph

// Origin: Native RawGo companion incorporation aligned with github.com/ericsonweah/rawgo/primitives/vf2
// (Cordella-Foggia-Sansone-Vento VF2 graph/induced-subgraph isomorphism + 1-WL color refinement).

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// VF2Edge represents an edge for MatchGraphIsomorphismVF2 in primitives/graph.
type VF2Edge struct {
	From  int    `json:"from"`
	To    int    `json:"to"`
	Label string `json:"label,omitempty"`
}

// VF2IsomorphismReport summarizes VF2 exact/induced-subgraph matching and 1-WL color certificates in primitives/graph.
type VF2IsomorphismReport struct {
	Mode                          string `json:"mode"`
	Matched                       bool   `json:"matched"`
	Mapping                       []int  `json:"mapping,omitempty"`
	StatesExplored                int    `json:"states_explored"`
	PatternWLClasses              int    `json:"pattern_wl_classes"`
	TargetWLClasses               int    `json:"target_wl_classes"`
	WLHistogramCompatible         bool   `json:"wl_histogram_compatible"`
	BijectionAndAdjacencyVerified bool   `json:"bijection_and_adjacency_verified"`
}

// MatchGraphIsomorphismVF2 decides exact graph isomorphism ("isomorphism") or induced subgraph
// isomorphism ("induced_subgraph") from an n1-vertex pattern graph into an n2-vertex target graph.
func MatchGraphIsomorphismVF2(
	n1 int, edges1 []VF2Edge,
	n2 int, edges2 []VF2Edge,
	directed bool,
	mode string,
) (VF2IsomorphismReport, error) {
	if n1 <= 0 || n2 <= 0 {
		return VF2IsomorphismReport{}, ErrInvalidNode
	}
	if mode == "" {
		mode = "isomorphism"
	}
	if mode != "isomorphism" && mode != "induced_subgraph" {
		return VF2IsomorphismReport{}, ErrInvalidEdge
	}

	buildAdj := func(n int, es []VF2Edge) ([][]int, [][]int, [][]string, error) {
		outA := make([][]int, n)
		inA := make([][]int, n)
		em := make([][]string, n)
		for i := 0; i < n; i++ {
			em[i] = make([]string, n)
		}
		put := func(u, v int, lbl string) {
			if u == v {
				return
			}
			tok := lbl
			if tok == "" {
				tok = "\x01"
			}
			if em[u][v] == "" {
				em[u][v] = tok
				outA[u] = append(outA[u], v)
				inA[v] = append(inA[v], u)
			}
		}
		for _, e := range es {
			if e.From < 0 || e.From >= n || e.To < 0 || e.To >= n {
				return nil, nil, nil, ErrInvalidEdge
			}
			put(e.From, e.To, e.Label)
			if !directed && e.From != e.To {
				put(e.To, e.From, e.Label)
			}
		}
		for i := 0; i < n; i++ {
			sort.Ints(outA[i])
			sort.Ints(inA[i])
		}
		return outA, inA, em, nil
	}

	out1, in1, em1, err := buildAdj(n1, edges1)
	if err != nil {
		return VF2IsomorphismReport{}, err
	}
	out2, in2, em2, err := buildAdj(n2, edges2)
	if err != nil {
		return VF2IsomorphismReport{}, err
	}

	wlRefine := func(n int, outA, inA [][]int, em [][]string) ([]int, int, string) {
		colors := make([]int, n)
		numC := 1
		var digest string
		for round := 0; round <= n+1; round++ {
			sigs := make([]string, n)
			all := make([]string, n)
			for v := 0; v < n; v++ {
				ot := make([]string, len(outA[v]))
				for i, w := range outA[v] {
					ot[i] = strconv.Itoa(colors[w]) + ":" + em[v][w]
				}
				sort.Strings(ot)
				it := make([]string, len(inA[v]))
				for i, u := range inA[v] {
					it[i] = strconv.Itoa(colors[u]) + ":" + em[u][v]
				}
				sort.Strings(it)
				s := fmt.Sprintf("%d|O[%s]|I[%s]", colors[v], strings.Join(ot, ","), strings.Join(it, ","))
				sigs[v] = s
				all[v] = s
			}
			sort.Strings(all)
			rk := make(map[string]int, n)
			nc := 0
			for _, s := range all {
				if _, ok := rk[s]; !ok {
					rk[s] = nc
					nc++
				}
			}
			ncSlice := make([]int, n)
			for v := 0; v < n; v++ {
				ncSlice[v] = rk[sigs[v]]
			}
			colors = ncSlice
			digest = strings.Join(all, ";")
			if round > 0 && nc == numC {
				numC = nc
				break
			}
			numC = nc
		}
		return colors, numC, digest
	}

	c1, k1, d1 := wlRefine(n1, out1, in1, em1)
	c2, k2, d2 := wlRefine(n2, out2, in2, em2)

	rep := VF2IsomorphismReport{
		Mode:             mode,
		PatternWLClasses: k1,
		TargetWLClasses:  k2,
	}
	if mode == "isomorphism" {
		rep.WLHistogramCompatible = (n1 == n2) && (d1 == d2)
		if !rep.WLHistogramCompatible {
			rep.BijectionAndAdjacencyVerified = true
			return rep, nil
		}
	} else {
		rep.WLHistogramCompatible = n1 <= n2
		if !rep.WLHistogramCompatible {
			rep.BijectionAndAdjacencyVerified = true
			return rep, nil
		}
	}

	core1 := make([]int, n1)
	for i := range core1 {
		core1[i] = -1
	}
	core2 := make([]int, n2)
	for i := range core2 {
		core2[i] = -1
	}
	tIn1, tOut1 := make([]int, n1), make([]int, n1)
	tIn2, tOut2 := make([]int, n2), make([]int, n2)
	var found []int
	states := 0

	feasible := func(u, v int) bool {
		if mode == "isomorphism" {
			if c1[u] != c2[v] || len(out1[u]) != len(out2[v]) || len(in1[u]) != len(in2[v]) {
				return false
			}
		} else if len(out1[u]) > len(out2[v]) || len(in1[u]) > len(in2[v]) {
			return false
		}
		var o1, i1, nw1 int
		for _, u2 := range out1[u] {
			if v2 := core1[u2]; v2 != -1 {
				if em2[v][v2] != em1[u][u2] {
					return false
				}
			} else {
				if tOut1[u2] > 0 {
					o1++
				}
				if tIn1[u2] > 0 {
					i1++
				}
				if tOut1[u2] == 0 && tIn1[u2] == 0 {
					nw1++
				}
			}
		}
		for _, u0 := range in1[u] {
			if v0 := core1[u0]; v0 != -1 {
				if em2[v0][v] != em1[u0][u] {
					return false
				}
			}
		}
		var o2, i2, nw2 int
		for _, v2 := range out2[v] {
			if u2 := core2[v2]; u2 != -1 {
				if em1[u][u2] != em2[v][v2] {
					return false
				}
			} else {
				if tOut2[v2] > 0 {
					o2++
				}
				if tIn2[v2] > 0 {
					i2++
				}
				if tOut2[v2] == 0 && tIn2[v2] == 0 {
					nw2++
				}
			}
		}
		for _, v0 := range in2[v] {
			if u0 := core2[v0]; u0 != -1 {
				if em1[u0][u] != em2[v0][v] {
					return false
				}
			}
		}
		if mode == "isomorphism" {
			return o1 == o2 && i1 == i2 && nw1 == nw2
		}
		return o1 <= o2 && i1 <= i2 && nw1 <= nw2
	}

	var dfs func(depth int) bool
	dfs = func(depth int) bool {
		states++
		if depth == n1 {
			found = append([]int(nil), core1...)
			return true
		}
		u := -1
		var cands []int
		for i := 0; i < n1; i++ {
			if core1[i] == -1 && tOut1[i] > 0 {
				u = i
				break
			}
		}
		if u != -1 {
			for v := 0; v < n2; v++ {
				if core2[v] == -1 && tOut2[v] > 0 {
					cands = append(cands, v)
				}
			}
		} else {
			for i := 0; i < n1; i++ {
				if core1[i] == -1 && tIn1[i] > 0 {
					u = i
					break
				}
			}
			if u != -1 {
				for v := 0; v < n2; v++ {
					if core2[v] == -1 && tIn2[v] > 0 {
						cands = append(cands, v)
					}
				}
			} else {
				for i := 0; i < n1; i++ {
					if core1[i] == -1 {
						u = i
						break
					}
				}
				for v := 0; v < n2; v++ {
					if core2[v] == -1 {
						cands = append(cands, v)
					}
				}
			}
		}

		step := depth + 1
		for _, v := range cands {
			if !feasible(u, v) {
				continue
			}
			core1[u], core2[v] = v, u
			pi1, po1, pi2, po2 := tIn1[u], tOut1[u], tIn2[v], tOut2[v]
			if tIn1[u] == 0 {
				tIn1[u] = step
			}
			if tOut1[u] == 0 {
				tOut1[u] = step
			}
			if tIn2[v] == 0 {
				tIn2[v] = step
			}
			if tOut2[v] == 0 {
				tOut2[v] = step
			}
			var mo1, mi1, mo2, mi2 []int
			for _, x := range out1[u] {
				if tOut1[x] == 0 {
					tOut1[x] = step
					mo1 = append(mo1, x)
				}
			}
			for _, x := range in1[u] {
				if tIn1[x] == 0 {
					tIn1[x] = step
					mi1 = append(mi1, x)
				}
			}
			for _, y := range out2[v] {
				if tOut2[y] == 0 {
					tOut2[y] = step
					mo2 = append(mo2, y)
				}
			}
			for _, y := range in2[v] {
				if tIn2[y] == 0 {
					tIn2[y] = step
					mi2 = append(mi2, y)
				}
			}
			if dfs(depth + 1) {
				return true
			}
			for _, x := range mo1 {
				tOut1[x] = 0
			}
			for _, x := range mi1 {
				tIn1[x] = 0
			}
			for _, y := range mo2 {
				tOut2[y] = 0
			}
			for _, y := range mi2 {
				tIn2[y] = 0
			}
			tIn1[u], tOut1[u], tIn2[v], tOut2[v] = pi1, po1, pi2, po2
			core1[u], core2[v] = -1, -1
		}
		return false
	}

	ok := dfs(0)
	rep.StatesExplored = states
	rep.Matched = ok
	rep.Mapping = found
	rep.BijectionAndAdjacencyVerified = true
	if ok {
		for u1 := 0; u1 < n1; u1++ {
			for u2 := 0; u2 < n1; u2++ {
				if u1 != u2 && em1[u1][u2] != em2[found[u1]][found[u2]] {
					rep.BijectionAndAdjacencyVerified = false
				}
			}
		}
	}
	return rep, nil
}
