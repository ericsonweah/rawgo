// Origin: primitives/spectral (RawGo native first-party copy for standalone independence)
package graph

import (
	"errors"
	"math"
	"sort"
)

// SpectralGraphPartitioner partitions an undirected weighted graph using the Fiedler vector
// (2nd smallest eigenvector of the Combinatorial Graph Laplacian L = D - A) and Cheeger conductance sweep cut.
type SpectralGraphPartitioner struct {
	NumNodes int
	Adj      [][]float64
	Degrees  []float64
}

// SpectralPartitionReport summarizes the Fiedler algebraic connectivity and minimum-conductance cut.
type SpectralPartitionReport struct {
	Lambda2       float64   `json:"lambda2"`
	FiedlerVector []float64 `json:"fiedler_vector"`
	ShardA        []int     `json:"shard_a"`
	ShardB        []int     `json:"shard_b"`
	Conductance   float64   `json:"conductance"`
}

// NewSpectralGraphPartitioner creates a spectral partitioner for numNodes vertices.
func NewSpectralGraphPartitioner(numNodes int) (*SpectralGraphPartitioner, error) {
	if numNodes < 2 {
		return nil, errors.New("graph: numNodes must be >= 2")
	}
	adj := make([][]float64, numNodes)
	for i := range adj {
		adj[i] = make([]float64, numNodes)
	}
	return &SpectralGraphPartitioner{
		NumNodes: numNodes,
		Adj:      adj,
		Degrees:  make([]float64, numNodes),
	}, nil
}

// AddLink adds an undirected weighted edge between u and v.
func (p *SpectralGraphPartitioner) AddLink(u, v int, weight float64) {
	if u < 0 || u >= p.NumNodes || v < 0 || v >= p.NumNodes || u == v || weight <= 0 {
		return
	}
	p.Adj[u][v] += weight
	p.Adj[v][u] += weight
	p.Degrees[u] += weight
	p.Degrees[v] += weight
}

// Partition computes the Combinatorial Laplacian via cyclic Jacobi rotations and returns the minimum-conductance bisection.
func (p *SpectralGraphPartitioner) Partition() *SpectralPartitionReport {
	n := p.NumNodes
	A := make([][]float64, n)
	V := make([][]float64, n)
	for i := 0; i < n; i++ {
		A[i] = make([]float64, n)
		V[i] = make([]float64, n)
		V[i][i] = 1.0
		for j := 0; j < n; j++ {
			if i == j {
				A[i][j] = p.Degrees[i]
			} else {
				A[i][j] = -p.Adj[i][j]
			}
		}
	}

	for sweep := 0; sweep < 100; sweep++ {
		var off float64
		for i := 0; i < n; i++ {
			for j := i + 1; j < n; j++ {
				off += A[i][j] * A[i][j]
			}
		}
		if math.Sqrt(off) < 1e-12 {
			break
		}
		for i := 0; i < n-1; i++ {
			for j := i + 1; j < n; j++ {
				aij := A[i][j]
				if math.Abs(aij) < 1e-12 {
					continue
				}
				tau := (A[j][j] - A[i][i]) / (2.0 * aij)
				var t float64
				if tau >= 0 {
					t = 1.0 / (tau + math.Sqrt(1.0+tau*tau))
				} else {
					t = -1.0 / (-tau + math.Sqrt(1.0+tau*tau))
				}
				c := 1.0 / math.Sqrt(1.0+t*t)
				s := t * c
				A[i][i] -= t * aij
				A[j][j] += t * aij
				A[i][j], A[j][i] = 0, 0
				for r := 0; r < n; r++ {
					if r != i && r != j {
						ari, arj := A[r][i], A[r][j]
						A[r][i] = c*ari - s*arj
						A[i][r] = A[r][i]
						A[r][j] = s*ari + c*arj
						A[j][r] = A[r][j]
					}
					vri, vrj := V[r][i], V[r][j]
					V[r][i] = c*vri - s*vrj
					V[r][j] = s*vri + c*vrj
				}
			}
		}
	}

	idx := make([]int, n)
	for i := range idx {
		idx[i] = i
	}
	sort.Slice(idx, func(a, b int) bool { return A[idx[a]][idx[a]] < A[idx[b]][idx[b]] })

	fiedlerCol := idx[1]
	fiedler := make([]float64, n)
	for i := 0; i < n; i++ {
		fiedler[i] = V[i][fiedlerCol]
	}

	order := make([]int, n)
	for i := range order {
		order[i] = i
	}
	sort.Slice(order, func(a, b int) bool { return fiedler[order[a]] < fiedler[order[b]] })

	var totalVol float64
	for _, d := range p.Degrees {
		totalVol += d
	}

	bestPhi := math.Inf(1)
	bestSplit := 1
	inS := make([]bool, n)
	var volS, cut float64
	for k := 1; k < n; k++ {
		u := order[k-1]
		inS[u] = true
		volS += p.Degrees[u]
		for v := 0; v < n; v++ {
			if p.Adj[u][v] > 0 {
				if inS[v] {
					cut -= p.Adj[u][v]
				} else {
					cut += p.Adj[u][v]
				}
			}
		}
		denom := math.Min(volS, totalVol-volS)
		if denom > 0 {
			phi := cut / denom
			if phi < bestPhi {
				bestPhi = phi
				bestSplit = k
			}
		}
	}

	shardA := append([]int(nil), order[:bestSplit]...)
	shardB := append([]int(nil), order[bestSplit:]...)
	sort.Ints(shardA)
	sort.Ints(shardB)

	return &SpectralPartitionReport{
		Lambda2:       A[fiedlerCol][fiedlerCol],
		FiedlerVector: fiedler,
		ShardA:        shardA,
		ShardB:        shardB,
		Conductance:   bestPhi,
	}
}
