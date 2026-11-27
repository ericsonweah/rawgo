// Package tutte implements a zero-dependency bivariate Tutte polynomial T_G(x,y)
// deletion-contraction solver, all-terminal network reliability R_G(p), chromatic
// polynomial P_G(k), spanning tree/forest enumeration, and Stanley acyclic orientations.
package tutte

import (
	"errors"
	"math"
)

// Edge represents an undirected multigraph edge (u, v).
type Edge struct {
	U int `json:"u"`
	V int `json:"v"`
}

// Config parameterizes a Tutte polynomial and network reliability analysis.
type Config struct {
	NumVertices     int     `json:"numVertices"`
	Edges           []Edge  `json:"edges"`
	EdgeReliability float64 `json:"edgeReliability"` // p in (0, 1) for R_G(p)
	ColorCountK     int     `json:"colorCountK"`     // k for chromatic polynomial P_G(k)
}

// Analysis summarizes the bivariate Tutte polynomial T_G(x,y) and invariant evaluations.
type Analysis struct {
	NumVertices            int         `json:"numVertices"`
	NumEdges               int         `json:"numEdges"`
	ConnectedComponents    int         `json:"connectedComponents"`
	Coefficients           [][]int64   `json:"coefficients"` // [i][j] coefficient of x^i y^j
	SpanningTrees          int64       `json:"spanningTrees"`          // T(1,1)
	SpanningForests        int64       `json:"spanningForests"`        // T(2,1)
	ConnectedSpanningGraph int64       `json:"connectedSpanningGraph"` // T(1,2)
	AcyclicOrientations    int64       `json:"acyclicOrientations"`    // T(2,0) (Stanley's theorem)
	ChromaticColoringsK    int64       `json:"chromaticColoringsK"`    // P_G(k)
	AllTerminalReliability float64     `json:"allTerminalReliability"` // R_G(p)
}

func countComponents(n int, edges []Edge) int {
	parent := make([]int, n)
	for i := 0; i < n; i++ {
		parent[i] = i
	}
	var find func(int) int
	find = func(x int) int {
		if parent[x] != x {
			parent[x] = find(parent[x])
		}
		return parent[x]
	}
	comps := n
	for _, e := range edges {
		ru, rv := find(e.U), find(e.V)
		if ru != rv {
			parent[ru] = rv
			comps--
		}
	}
	return comps
}

func isBridge(n int, edges []Edge, idx int) bool {
	baseComps := countComponents(n, edges)
	rem := make([]Edge, 0, len(edges)-1)
	for i, e := range edges {
		if i != idx {
			rem = append(rem, e)
		}
	}
	return countComponents(n, rem) > baseComps
}

func contractEdge(n int, edges []Edge, idx int) (int, []Edge) {
	target := edges[idx]
	u, v := target.U, target.V
	if u > v {
		u, v = v, u
	}
	if u == v {
		// Contracting a loop just removes it
		rem := make([]Edge, 0, len(edges)-1)
		for i, e := range edges {
			if i != idx {
				rem = append(rem, e)
			}
		}
		return n, rem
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
	rem := make([]Edge, 0, len(edges)-1)
	for i, e := range edges {
		if i == idx {
			continue
		}
		nu, nv := remap(e.U), remap(e.V)
		if nu > nv {
			nu, nv = nv, nu
		}
		rem = append(rem, Edge{U: nu, V: nv})
	}
	return n - 1, rem
}

func addPoly(a, b [][]int64) [][]int64 {
	degX := len(a)
	if len(b) > degX {
		degX = len(b)
	}
	degY := 0
	for _, row := range a {
		if len(row) > degY {
			degY = len(row)
		}
	}
	for _, row := range b {
		if len(row) > degY {
			degY = len(row)
		}
	}
	res := make([][]int64, degX)
	for i := 0; i < degX; i++ {
		res[i] = make([]int64, degY)
		if i < len(a) {
			copy(res[i], a[i])
		}
		if i < len(b) {
			for j := 0; j < len(b[i]); j++ {
				res[i][j] += b[i][j]
			}
		}
	}
	return res
}

func shiftX(p [][]int64) [][]int64 {
	res := make([][]int64, len(p)+1)
	degY := 0
	if len(p) > 0 {
		degY = len(p[0])
	}
	res[0] = make([]int64, degY)
	for i := range p {
		row := make([]int64, len(p[i]))
		copy(row, p[i])
		res[i+1] = row
	}
	return res
}

func shiftY(p [][]int64) [][]int64 {
	res := make([][]int64, len(p))
	for i := range p {
		row := make([]int64, len(p[i])+1)
		copy(row[1:], p[i])
		res[i] = row
	}
	return res
}

func computeTutteRec(n int, edges []Edge) [][]int64 {
	if len(edges) == 0 {
		return [][]int64{{1}}
	}
	// 1. Check for any loop edge (u == v)
	for i, e := range edges {
		if e.U == e.V {
			rem := make([]Edge, 0, len(edges)-1)
			for j, ej := range edges {
				if j != i {
					rem = append(rem, ej)
				}
			}
			return shiftY(computeTutteRec(n, rem))
		}
	}
	// 2. Check for any bridge edge
	for i := range edges {
		if isBridge(n, edges, i) {
			cn, cEdges := contractEdge(n, edges, i)
			return shiftX(computeTutteRec(cn, cEdges))
		}
	}
	// 3. Ordinary edge: T(G) = T(G \ e) + T(G / e)
	delEdges := make([]Edge, 0, len(edges)-1)
	for i := 1; i < len(edges); i++ {
		delEdges = append(delEdges, edges[i])
	}
	pDel := computeTutteRec(n, delEdges)
	cn, cEdges := contractEdge(n, edges, 0)
	pCon := computeTutteRec(cn, cEdges)
	return addPoly(pDel, pCon)
}

// EvalTutte evaluates T_G(x, y) at real (x, y).
func EvalTutte(coeffs [][]int64, x, y float64) float64 {
	sum := 0.0
	for i, row := range coeffs {
		xi := math.Pow(x, float64(i))
		for j, c := range row {
			if c == 0 {
				continue
			}
			sum += float64(c) * xi * math.Pow(y, float64(j))
		}
	}
	return sum
}

// AnalyzeTutte computes the exact bivariate Tutte polynomial T_G(x,y) and its structural invariants.
func AnalyzeTutte(cfg Config) (Analysis, error) {
	if cfg.NumVertices <= 0 || cfg.NumVertices > 16 {
		return Analysis{}, errors.New("tutte: numVertices must be in [1, 16]")
	}
	if len(cfg.Edges) > 22 {
		return Analysis{}, errors.New("tutte: edge count must be <= 22 for exact deletion-contraction")
	}
	clean := make([]Edge, 0, len(cfg.Edges))
	for _, e := range cfg.Edges {
		if e.U < 0 || e.U >= cfg.NumVertices || e.V < 0 || e.V >= cfg.NumVertices {
			return Analysis{}, errors.New("tutte: edge endpoint out of bounds")
		}
		u, v := e.U, e.V
		if u > v {
			u, v = v, u
		}
		clean = append(clean, Edge{U: u, V: v})
	}
	p := cfg.EdgeReliability
	if p <= 0 || p >= 1.0 {
		p = 0.9
	}
	k := cfg.ColorCountK
	if k <= 0 {
		k = 4
	}

	comps := countComponents(cfg.NumVertices, clean)
	coeffs := computeTutteRec(cfg.NumVertices, clean)

	t11 := int64(math.Round(EvalTutte(coeffs, 1, 1)))
	t21 := int64(math.Round(EvalTutte(coeffs, 2, 1)))
	t12 := int64(math.Round(EvalTutte(coeffs, 1, 2)))
	t20 := int64(math.Round(EvalTutte(coeffs, 2, 0)))

	// Chromatic polynomial: P_G(k) = (-1)^(V - c(G)) * k^(c(G)) * T_G(1-k, 0)
	rank := cfg.NumVertices - comps
	sign := 1.0
	if rank%2 == 1 {
		sign = -1.0
	}
	chrom := int64(math.Round(sign * math.Pow(float64(k), float64(comps)) * EvalTutte(coeffs, float64(1-k), 0)))

	// All-terminal reliability (for connected G; 0 if disconnected)
	rel := 0.0
	if comps == 1 {
		nullity := len(clean) - rank
		rel = math.Pow(p, float64(rank)) * math.Pow(1.0-p, float64(nullity)) * EvalTutte(coeffs, 1.0, 1.0/(1.0-p))
		if rel < 0 {
			rel = 0
		}
		if rel > 1 {
			rel = 1
		}
	}

	return Analysis{
		NumVertices:            cfg.NumVertices,
		NumEdges:               len(clean),
		ConnectedComponents:    comps,
		Coefficients:           coeffs,
		SpanningTrees:          t11,
		SpanningForests:        t21,
		ConnectedSpanningGraph: t12,
		AcyclicOrientations:    t20,
		ChromaticColoringsK:    chrom,
		AllTerminalReliability: rel,
	}, nil
}
