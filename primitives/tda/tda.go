// Package tda provides a zero-dependency Topological Data Analysis (Persistent Homology)
// engine implementing Vietoris-Rips simplicial complex filtration, Z_2 boundary matrix
// reduction (Edelsbrunner-Letscher-Zomorodian), Betti number curves, persistence entropy,
// and Takens time-delay phase-space embedding using only the Go standard library.
package tda

import (
	"errors"
	"math"
	"sort"
)

var (
	ErrEmptyPointCloud    = errors.New("tda: point cloud must not be empty")
	ErrDimensionMismatch  = errors.New("tda: inconsistent point dimensions")
	ErrInvalidMaxDim      = errors.New("tda: max homology dimension must be 0, 1, or 2")
	ErrInvalidDelayParams = errors.New("tda: invalid Takens delay embedding parameters")
)

// Simplex represents a k-simplex in a filtered simplicial complex.
type Simplex struct {
	Vertices   []int   `json:"vertices"`
	Dimension  int     `json:"dimension"`
	Filtration float64 `json:"filtration"`
}

// PersistenceInterval represents a topological feature's birth and death scale in H_k.
type PersistenceInterval struct {
	Dimension   int     `json:"dimension"`
	Birth       float64 `json:"birth"`
	Death       float64 `json:"death"`
	Persistence float64 `json:"persistence"`
	IsInfinite  bool    `json:"is_infinite"`
}

// HomologySummary aggregates persistent homology results across dimensions.
type HomologySummary struct {
	NumSimplices   int                   `json:"num_simplices"`
	Intervals      []PersistenceInterval `json:"intervals"`
	MaxH1Lifetime  float64               `json:"max_h1_lifetime"`
	EntropyH0      float64               `json:"entropy_h0"`
	EntropyH1      float64               `json:"entropy_h1"`
	BettiAtMid     []int                 `json:"betti_at_mid"`
}

// EuclideanDistance computes the L2 distance between two D-dimensional points.
func EuclideanDistance(a, b []float64) float64 {
	var sum float64
	for i := range a {
		d := a[i] - b[i]
		sum += d * d
	}
	return math.Sqrt(sum)
}

// BuildVietorisRipsComplex constructs a filtered Vietoris-Rips simplicial complex up to
// simplex dimension maxSimplexDim (1 for H_0, 2 for H_0 and H_1) with diameter <= maxRadius.
func BuildVietorisRipsComplex(points [][]float64, maxSimplexDim int, maxRadius float64) ([]Simplex, error) {
	n := len(points)
	if n == 0 {
		return nil, ErrEmptyPointCloud
	}
	dim := len(points[0])
	if dim == 0 {
		return nil, ErrDimensionMismatch
	}
	for i := 1; i < n; i++ {
		if len(points[i]) != dim {
			return nil, ErrDimensionMismatch
		}
	}
	if maxSimplexDim < 1 || maxSimplexDim > 3 {
		return nil, ErrInvalidMaxDim
	}

	dist := make([][]float64, n)
	for i := 0; i < n; i++ {
		dist[i] = make([]float64, n)
	}
	for i := 0; i < n; i++ {
		for j := i + 1; j < n; j++ {
			d := EuclideanDistance(points[i], points[j])
			dist[i][j] = d
			dist[j][i] = d
		}
	}

	var simplices []Simplex
	// 0-simplices (vertices)
	for i := 0; i < n; i++ {
		simplices = append(simplices, Simplex{
			Vertices:   []int{i},
			Dimension:  0,
			Filtration: 0.0,
		})
	}

	// 1-simplices (edges)
	if maxSimplexDim >= 1 {
		for i := 0; i < n; i++ {
			for j := i + 1; j < n; j++ {
				if dist[i][j] <= maxRadius {
					simplices = append(simplices, Simplex{
						Vertices:   []int{i, j},
						Dimension:  1,
						Filtration: dist[i][j],
					})
				}
			}
		}
	}

	// 2-simplices (triangles, needed to bound 1-cycles in H_1)
	if maxSimplexDim >= 2 {
		for i := 0; i < n; i++ {
			for j := i + 1; j < n; j++ {
				if dist[i][j] > maxRadius {
					continue
				}
				for k := j + 1; k < n; k++ {
					if dist[i][k] <= maxRadius && dist[j][k] <= maxRadius {
						f := math.Max(dist[i][j], math.Max(dist[i][k], dist[j][k]))
						simplices = append(simplices, Simplex{
							Vertices:   []int{i, j, k},
							Dimension:  2,
							Filtration: f,
						})
					}
				}
			}
		}
	}

	// Sort by filtration value ascending, then dimension ascending, then vertices lexicographically
	sort.Slice(simplices, func(a, b int) bool {
		if math.Abs(simplices[a].Filtration-simplices[b].Filtration) > 1e-12 {
			return simplices[a].Filtration < simplices[b].Filtration
		}
		if simplices[a].Dimension != simplices[b].Dimension {
			return simplices[a].Dimension < simplices[b].Dimension
		}
		for idx := 0; idx < len(simplices[a].Vertices) && idx < len(simplices[b].Vertices); idx++ {
			if simplices[a].Vertices[idx] != simplices[b].Vertices[idx] {
				return simplices[a].Vertices[idx] < simplices[b].Vertices[idx]
			}
		}
		return len(simplices[a].Vertices) < len(simplices[b].Vertices)
	})

	return simplices, nil
}

func simplexKey(verts []int) uint64 {
	// Pack up to 3 vertex indices (each < 65536) into a uint64 key
	var k uint64 = uint64(len(verts)) << 48
	for i, v := range verts {
		k |= (uint64(v) & 0xFFFF) << (16 * i)
	}
	return k
}

// xorSortedColumns computes the symmetric difference of two sorted int slices (Z_2 addition).
func xorSortedColumns(a, b []int) []int {
	out := make([]int, 0, len(a)+len(b))
	i, j := 0, 0
	for i < len(a) && j < len(b) {
		if a[i] < b[j] {
			out = append(out, a[i])
			i++
		} else if a[i] > b[j] {
			out = append(out, b[j])
			j++
		} else {
			i++
			j++
		}
	}
	for i < len(a) {
		out = append(out, a[i])
		i++
	}
	for j < len(b) {
		out = append(out, b[j])
		j++
	}
	return out
}

// ComputePersistentHomology runs Z_2 boundary matrix reduction on a Vietoris-Rips filtration
// of points up to maxHomologyDim (0 or 1) and returns the PersistenceIntervals and summary.
func ComputePersistentHomology(points [][]float64, maxHomologyDim int, maxRadius float64) (*HomologySummary, error) {
	if maxHomologyDim < 0 || maxHomologyDim > 1 {
		return nil, ErrInvalidMaxDim
	}
	simplices, err := BuildVietorisRipsComplex(points, maxHomologyDim+1, maxRadius)
	if err != nil {
		return nil, err
	}

	m := len(simplices)
	indexOf := make(map[uint64]int, m)
	for idx, s := range simplices {
		indexOf[simplexKey(s.Vertices)] = idx
	}

	// Build sparse boundary columns over Z_2
	columns := make([][]int, m)
	for j, s := range simplices {
		if s.Dimension == 0 {
			continue
		}
		k := len(s.Vertices)
		col := make([]int, 0, k)
		face := make([]int, k-1)
		for omit := 0; omit < k; omit++ {
			pos := 0
			for vIdx := 0; vIdx < k; vIdx++ {
				if vIdx != omit {
					face[pos] = s.Vertices[vIdx]
					pos++
				}
			}
			if rowIdx, ok := indexOf[simplexKey(face)]; ok {
				col = append(col, rowIdx)
			}
		}
		sort.Ints(col)
		columns[j] = col
	}

	// Standard Z_2 column reduction: pivotOwner[row] = column j that has low(j) == row
	pivotOwner := make(map[int]int, m)
	paired := make([]bool, m)
	var intervals []PersistenceInterval
	var maxH1 float64

	for j := 0; j < m; j++ {
		for len(columns[j]) > 0 {
			low := columns[j][len(columns[j])-1]
			owner, exists := pivotOwner[low]
			if !exists {
				break
			}
			columns[j] = xorSortedColumns(columns[j], columns[owner])
		}
		if len(columns[j]) > 0 {
			low := columns[j][len(columns[j])-1]
			pivotOwner[low] = j
			paired[low] = true
			paired[j] = true

			dim := simplices[low].Dimension
			if dim <= maxHomologyDim {
				birth := simplices[low].Filtration
				death := simplices[j].Filtration
				pers := death - birth
				if pers > 1e-12 {
					intervals = append(intervals, PersistenceInterval{
						Dimension:   dim,
						Birth:       birth,
						Death:       death,
						Persistence: pers,
						IsInfinite:  false,
					})
					if dim == 1 && pers > maxH1 {
						maxH1 = pers
					}
				}
			}
		}
	}

	// Unpaired zero-columns represent essential homology classes with Death clamped to maxRadius
	for i := 0; i < m; i++ {
		if !paired[i] && len(columns[i]) == 0 && simplices[i].Dimension <= maxHomologyDim {
			dim := simplices[i].Dimension
			birth := simplices[i].Filtration
			clamped := math.Max(0, maxRadius-birth)
			intervals = append(intervals, PersistenceInterval{
				Dimension:   dim,
				Birth:       birth,
				Death:       maxRadius,
				Persistence: clamped,
				IsInfinite:  true,
			})
			if dim == 1 && clamped > maxH1 {
				maxH1 = clamped
			}
		}
	}

	return &HomologySummary{
		NumSimplices:  m,
		Intervals:     intervals,
		MaxH1Lifetime: maxH1,
		EntropyH0:     PersistenceEntropy(intervals, 0, maxRadius),
		EntropyH1:     PersistenceEntropy(intervals, 1, maxRadius),
		BettiAtMid:    BettiNumbersAtScale(intervals, maxRadius*0.5, maxHomologyDim),
	}, nil
}

// BettiNumbersAtScale returns [beta_0, ..., beta_{maxDim}] at filtration scale epsilon.
func BettiNumbersAtScale(intervals []PersistenceInterval, epsilon float64, maxDim int) []int {
	betti := make([]int, maxDim+1)
	for _, iv := range intervals {
		if iv.Dimension >= 0 && iv.Dimension <= maxDim {
			if iv.Birth <= epsilon && (iv.IsInfinite || epsilon < iv.Death) {
				betti[iv.Dimension]++
			}
		}
	}
	return betti
}

// PersistenceEntropy computes the Shannon entropy of persistence lifetimes in dimension dim,
// clamping infinite intervals to maxScale.
func PersistenceEntropy(intervals []PersistenceInterval, dim int, maxScale float64) float64 {
	var lifetimes []float64
	var total float64
	for _, iv := range intervals {
		if iv.Dimension != dim {
			continue
		}
		l := iv.Persistence
		if iv.IsInfinite || math.IsInf(l, 1) {
			l = maxScale - iv.Birth
		}
		if l > 1e-12 {
			lifetimes = append(lifetimes, l)
			total += l
		}
	}
	if total <= 0 || len(lifetimes) == 0 {
		return 0
	}
	var ent float64
	for _, l := range lifetimes {
		p := l / total
		ent -= p * math.Log(p)
	}
	return ent
}

// Wasserstein1Distance computes the L1 persistence distance between two diagrams in dimension dim.
func Wasserstein1Distance(diagA, diagB []PersistenceInterval, dim int, maxScale float64) float64 {
	extract := func(d []PersistenceInterval) []PersistenceInterval {
		var out []PersistenceInterval
		for _, iv := range d {
			if iv.Dimension == dim {
				cp := iv
				if cp.IsInfinite || math.IsInf(cp.Death, 1) {
					cp.Death = maxScale
					cp.Persistence = math.Max(0, maxScale-cp.Birth)
				}
				out = append(out, cp)
			}
		}
		sort.Slice(out, func(i, j int) bool {
			return out[i].Persistence > out[j].Persistence
		})
		return out
	}
	a := extract(diagA)
	b := extract(diagB)
	n := len(a)
	if len(b) > n {
		n = len(b)
	}
	var dist float64
	for i := 0; i < n; i++ {
		if i < len(a) && i < len(b) {
			dist += math.Abs(a[i].Birth-b[i].Birth) + math.Abs(a[i].Death-b[i].Death)
		} else if i < len(a) {
			dist += a[i].Persistence * 0.5
		} else {
			dist += b[i].Persistence * 0.5
		}
	}
	return dist
}

// TakensDelayEmbedding embeds a 1D time series into an m-dimensional phase-space point cloud
// with lag tau: X_t = (series[t], series[t+tau], ..., series[t+(m-1)*tau]).
func TakensDelayEmbedding(series []float64, embedDim, tau int) ([][]float64, error) {
	if embedDim < 1 || tau < 1 {
		return nil, ErrInvalidDelayParams
	}
	span := (embedDim - 1) * tau
	if len(series) <= span {
		return nil, ErrInvalidDelayParams
	}
	numPoints := len(series) - span
	cloud := make([][]float64, numPoints)
	for t := 0; t < numPoints; t++ {
		pt := make([]float64, embedDim)
		for d := 0; d < embedDim; d++ {
			pt[d] = series[t+d*tau]
		}
		cloud[t] = pt
	}
	return cloud, nil
}
