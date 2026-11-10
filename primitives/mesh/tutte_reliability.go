package mesh

import (
	"errors"
	"math"
)

// MeshTutteReliabilityReport summarizes all-terminal network reliability R_G(p),
// spanning tree count, and acyclic routing orientations via deletion-contraction.
type MeshTutteReliabilityReport struct {
	NumNodes               int     `json:"numNodes"`
	NumLinks               int     `json:"numLinks"`
	SpanningTrees          int64   `json:"spanningTrees"`
	AcyclicOrientations    int64   `json:"acyclicOrientations"`
	AllTerminalReliability float64 `json:"allTerminalReliability"`
}

// EvaluateMeshAllTerminalTutteReliability computes exact Tutte polynomial invariants for a mesh link topology.
func EvaluateMeshAllTerminalTutteReliability(numNodes int, links [][2]int, linkReliability float64) (MeshTutteReliabilityReport, error) {
	if numNodes <= 0 || numNodes > 14 {
		return MeshTutteReliabilityReport{}, errors.New("mesh: numNodes must be in [1, 14]")
	}
	if linkReliability <= 0 || linkReliability >= 1.0 {
		linkReliability = 0.9
	}
	type edge struct{ u, v int }
	edges := make([]edge, 0, len(links))
	for _, lk := range links {
		u, v := lk[0], lk[1]
		if u < 0 || u >= numNodes || v < 0 || v >= numNodes {
			return MeshTutteReliabilityReport{}, errors.New("mesh: link endpoint out of bounds")
		}
		if u > v {
			u, v = v, u
		}
		edges = append(edges, edge{u, v})
	}

	countComps := func(n int, es []edge) int {
		p := make([]int, n)
		for i := range p {
			p[i] = i
		}
		var find func(int) int
		find = func(x int) int {
			if p[x] != x {
				p[x] = find(p[x])
			}
			return p[x]
		}
		c := n
		for _, e := range es {
			ru, rv := find(e.u), find(e.v)
			if ru != rv {
				p[ru] = rv
				c--
			}
		}
		return c
	}

	contract := func(n int, es []edge, idx int) (int, []edge) {
		u, v := es[idx].u, es[idx].v
		if u > v {
			u, v = v, u
		}
		remap := func(x int) int {
			if x == v {
				return u
			}
			if x > v {
				return x - 1
			}
			return x
		}
		out := make([]edge, 0, len(es)-1)
		for i, e := range es {
			if i == idx {
				continue
			}
			nu, nv := remap(e.u), remap(e.v)
			if nu > nv {
				nu, nv = nv, nu
			}
			out = append(out, edge{nu, nv})
		}
		return n - 1, out
	}

	var evalTutte func(n int, es []edge, x, y float64) float64
	evalTutte = func(n int, es []edge, x, y float64) float64 {
		if len(es) == 0 {
			return 1.0
		}
		for i, e := range es {
			if e.u == e.v {
				rem := make([]edge, 0, len(es)-1)
				for j, ej := range es {
					if j != i {
						rem = append(rem, ej)
					}
				}
				return y * evalTutte(n, rem, x, y)
			}
		}
		baseC := countComps(n, es)
		for i := range es {
			rem := make([]edge, 0, len(es)-1)
			for j, ej := range es {
				if j != i {
					rem = append(rem, ej)
				}
			}
			if countComps(n, rem) > baseC {
				cn, ces := contract(n, es, i)
				return x * evalTutte(cn, ces, x, y)
			}
		}
		rem := es[1:]
		cn, ces := contract(n, es, 0)
		return evalTutte(n, rem, x, y) + evalTutte(cn, ces, x, y)
	}

	comps := countComps(numNodes, edges)
	t11 := int64(math.Round(evalTutte(numNodes, edges, 1, 1)))
	t20 := int64(math.Round(evalTutte(numNodes, edges, 2, 0)))
	rel := 0.0
	if comps == 1 {
		rank := numNodes - 1
		nullity := len(edges) - rank
		rel = math.Pow(linkReliability, float64(rank)) *
			math.Pow(1.0-linkReliability, float64(nullity)) *
			evalTutte(numNodes, edges, 1.0, 1.0/(1.0-linkReliability))
	}
	return MeshTutteReliabilityReport{
		NumNodes:               numNodes,
		NumLinks:               len(edges),
		SpanningTrees:          t11,
		AcyclicOrientations:    t20,
		AllTerminalReliability: rel,
	}, nil
}
