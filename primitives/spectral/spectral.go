package spectral

import (
	"errors"
	"math"
	"sort"
)

// WeightedGraph represents an undirected weighted graph for spectral analysis.
type WeightedGraph struct {
	NumNodes int         `json:"num_nodes"`
	Adj      [][]float64 `json:"adj"`
	Degrees  []float64   `json:"degrees"`
}

// SpectralBisectionResult holds the Fiedler vector, algebraic connectivity, optimal sweep-cut partition, and Cheeger bounds.
type SpectralBisectionResult struct {
	AlgebraicConnectivity float64   `json:"algebraic_connectivity"`
	NormalizedLambda2     float64   `json:"normalized_lambda2"`
	FiedlerVector         []float64 `json:"fiedler_vector"`
	PartitionA            []int     `json:"partition_a"`
	PartitionB            []int     `json:"partition_b"`
	CutWeight             float64   `json:"cut_weight"`
	Conductance           float64   `json:"conductance"`
	CheegerLowerBound     float64   `json:"cheeger_lower_bound"`
	CheegerUpperBound     float64   `json:"cheeger_upper_bound"`
	CheegerSatisfied      bool      `json:"cheeger_satisfied"`
}

// NewWeightedGraph constructs an undirected weighted graph with numNodes vertices.
func NewWeightedGraph(numNodes int) (*WeightedGraph, error) {
	if numNodes < 2 {
		return nil, errors.New("spectral: graph must have at least 2 nodes")
	}
	adj := make([][]float64, numNodes)
	for i := range adj {
		adj[i] = make([]float64, numNodes)
	}
	return &WeightedGraph{
		NumNodes: numNodes,
		Adj:      adj,
		Degrees:  make([]float64, numNodes),
	}, nil
}

// AddUndirectedEdge adds a positive weight to undirected edge (u, v).
func (g *WeightedGraph) AddUndirectedEdge(u, v int, weight float64) error {
	if u < 0 || u >= g.NumNodes || v < 0 || v >= g.NumNodes || u == v {
		return errors.New("spectral: invalid vertex indices")
	}
	if weight <= 0 {
		return errors.New("spectral: edge weight must be positive")
	}
	g.Adj[u][v] += weight
	g.Adj[v][u] += weight
	g.Degrees[u] += weight
	g.Degrees[v] += weight
	return nil
}

// CombinatorialLaplacian returns L = D - A.
func (g *WeightedGraph) CombinatorialLaplacian() [][]float64 {
	n := g.NumNodes
	L := make([][]float64, n)
	for i := 0; i < n; i++ {
		L[i] = make([]float64, n)
		for j := 0; j < n; j++ {
			if i == j {
				L[i][j] = g.Degrees[i]
			} else {
				L[i][j] = -g.Adj[i][j]
			}
		}
	}
	return L
}

// NormalizedLaplacian returns L_sym = I - D^{-1/2} A D^{-1/2}.
func (g *WeightedGraph) NormalizedLaplacian() [][]float64 {
	n := g.NumNodes
	L := make([][]float64, n)
	for i := 0; i < n; i++ {
		L[i] = make([]float64, n)
		for j := 0; j < n; j++ {
			if i == j {
				if g.Degrees[i] > 0 {
					L[i][j] = 1.0
				}
			} else if g.Degrees[i] > 0 && g.Degrees[j] > 0 && g.Adj[i][j] != 0 {
				L[i][j] = -g.Adj[i][j] / math.Sqrt(g.Degrees[i]*g.Degrees[j])
			}
		}
	}
	return L
}

// JacobiSymmetricEigen computes eigenvalues (sorted ascending) and orthonormal eigenvectors (each row k is the k-th eigenvector)
// of a real symmetric matrix using the cyclic Jacobi eigenvalue algorithm.
func JacobiSymmetricEigen(matrix [][]float64, maxSweeps int, tol float64) ([]float64, [][]float64) {
	n := len(matrix)
	A := make([][]float64, n)
	V := make([][]float64, n)
	for i := 0; i < n; i++ {
		A[i] = make([]float64, n)
		copy(A[i], matrix[i])
		V[i] = make([]float64, n)
		V[i][i] = 1.0
	}
	if maxSweeps <= 0 {
		maxSweeps = 100
	}
	if tol <= 0 {
		tol = 1e-12
	}

	for sweep := 0; sweep < maxSweeps; sweep++ {
		var offDiagNorm float64
		for p := 0; p < n; p++ {
			for q := p + 1; q < n; q++ {
				offDiagNorm += A[p][q] * A[p][q]
			}
		}
		if math.Sqrt(offDiagNorm) < tol {
			break
		}

		for p := 0; p < n-1; p++ {
			for q := p + 1; q < n; q++ {
				apq := A[p][q]
				if math.Abs(apq) < tol {
					continue
				}
				app := A[p][p]
				aqq := A[q][q]
				tau := (aqq - app) / (2.0 * apq)
				var t float64
				if tau >= 0 {
					t = 1.0 / (tau + math.Sqrt(1.0+tau*tau))
				} else {
					t = -1.0 / (-tau + math.Sqrt(1.0+tau*tau))
				}
				c := 1.0 / math.Sqrt(1.0+t*t)
				s := t * c

				A[p][p] = app - t*apq
				A[q][q] = aqq + t*apq
				A[p][q] = 0.0
				A[q][p] = 0.0

				for r := 0; r < n; r++ {
					if r != p && r != q {
						arp := A[r][p]
						arq := A[r][q]
						A[r][p] = c*arp - s*arq
						A[p][r] = A[r][p]
						A[r][q] = s*arp + c*arq
						A[q][r] = A[r][q]
					}
					vrp := V[r][p]
					vrq := V[r][q]
					V[r][p] = c*vrp - s*vrq
					V[r][q] = s*vrp + c*vrq
				}
			}
		}
	}

	type eigenPair struct {
		val float64
		vec []float64
	}
	pairs := make([]eigenPair, n)
	for j := 0; j < n; j++ {
		vec := make([]float64, n)
		for i := 0; i < n; i++ {
			vec[i] = V[i][j]
		}
		// Canonicalize sign so first non-trivial component is positive
		for i := 0; i < n; i++ {
			if math.Abs(vec[i]) > 1e-9 {
				if vec[i] < 0 {
					for k := range vec {
						vec[k] = -vec[k]
					}
				}
				break
			}
		}
		val := A[j][j]
		if math.Abs(val) < 1e-12 {
			val = 0
		}
		pairs[j] = eigenPair{val: val, vec: vec}
	}

	sort.Slice(pairs, func(i, j int) bool {
		return pairs[i].val < pairs[j].val
	})

	vals := make([]float64, n)
	vecs := make([][]float64, n)
	for i := 0; i < n; i++ {
		vals[i] = pairs[i].val
		vecs[i] = pairs[i].vec
	}
	return vals, vecs
}

// ComputeFiedlerBisection extracts the Fiedler vector (v_2), algebraic connectivity (lambda_2),
// optimal sweep-cut Cheeger conductance, and verifies Cheeger's inequality.
func ComputeFiedlerBisection(g *WeightedGraph) (*SpectralBisectionResult, error) {
	if g == nil || g.NumNodes < 2 {
		return nil, errors.New("spectral: graph must have at least 2 nodes")
	}
	combL := g.CombinatorialLaplacian()
	combVals, combVecs := JacobiSymmetricEigen(combL, 120, 1e-12)

	normL := g.NormalizedLaplacian()
	normVals, _ := JacobiSymmetricEigen(normL, 120, 1e-12)

	lambda2 := combVals[1]
	normLambda2 := normVals[1]
	fiedler := combVecs[1]

	// Order vertices by Fiedler vector coordinate
	order := make([]int, g.NumNodes)
	for i := range order {
		order[i] = i
	}
	sort.Slice(order, func(i, j int) bool {
		if math.Abs(fiedler[order[i]]-fiedler[order[j]]) < 1e-12 {
			return order[i] < order[j]
		}
		return fiedler[order[i]] < fiedler[order[j]]
	})

	var totalVol float64
	for _, d := range g.Degrees {
		totalVol += d
	}

	bestConductance := math.Inf(1)
	bestCut := 0.0
	bestSplit := 1

	inS := make([]bool, g.NumNodes)
	var volS float64
	var cut float64

	for k := 1; k < g.NumNodes; k++ {
		u := order[k-1]
		inS[u] = true
		volS += g.Degrees[u]
		for v := 0; v < g.NumNodes; v++ {
			if g.Adj[u][v] > 0 {
				if inS[v] {
					cut -= g.Adj[u][v]
				} else {
					cut += g.Adj[u][v]
				}
			}
		}
		volBar := totalVol - volS
		denom := math.Min(volS, volBar)
		if denom > 0 {
			phi := cut / denom
			if phi < bestConductance {
				bestConductance = phi
				bestCut = cut
				bestSplit = k
			}
		}
	}

	partA := append([]int(nil), order[:bestSplit]...)
	partB := append([]int(nil), order[bestSplit:]...)
	sort.Ints(partA)
	sort.Ints(partB)

	cheegerLow := 0.5 * normLambda2
	cheegerHigh := math.Sqrt(2.0 * normLambda2)
	satisfied := bestConductance+1e-9 >= cheegerLow && bestConductance-1e-9 <= cheegerHigh

	return &SpectralBisectionResult{
		AlgebraicConnectivity: lambda2,
		NormalizedLambda2:     normLambda2,
		FiedlerVector:         fiedler,
		PartitionA:            partA,
		PartitionB:            partB,
		CutWeight:             bestCut,
		Conductance:           bestConductance,
		CheegerLowerBound:     cheegerLow,
		CheegerUpperBound:     cheegerHigh,
		CheegerSatisfied:      satisfied,
	}, nil
}
