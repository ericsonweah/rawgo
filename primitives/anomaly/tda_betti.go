// Origin: github.com/ericsonweah/rawgo/primitives/tda (Topological Data Analysis Takens Phase-Space Loop Detector)
package anomaly

import (
	"math"
	"sort"
)

// TopologicalRegimeReport reports Takens phase-space H_0/H_1 topological metrics for a time series.
type TopologicalRegimeReport struct {
	NumPoints       int     `json:"num_points"`
	NumSimplices    int     `json:"num_simplices"`
	MaxH1Persistence float64 `json:"max_h1_persistence"`
	Betti0AtMid     int     `json:"betti_0_at_mid"`
	Betti1AtMid     int     `json:"betti_1_at_mid"`
	IsPeriodicAttractor bool `json:"is_periodic_attractor"`
}

// DetectTakensTopologicalRegime embeds a 1D time series into 2D phase space (series[t], series[t+tau])
// and computes Z_2 persistent homology on its Vietoris-Rips complex to detect periodic limit cycles.
func DetectTakensTopologicalRegime(series []float64, tau int, maxRadius float64) (*TopologicalRegimeReport, error) {
	if tau < 1 || len(series) <= tau+2 {
		return nil, ErrInvalidHoltWintersParams
	}
	n := len(series) - tau
	points := make([][2]float64, n)
	for t := 0; t < n; t++ {
		points[t] = [2]float64{series[t], series[t+tau]}
	}

	type simp struct {
		v    [3]int
		dim  int
		filt float64
	}
	dist := make([][]float64, n)
	for i := 0; i < n; i++ {
		dist[i] = make([]float64, n)
	}
	for i := 0; i < n; i++ {
		for j := i + 1; j < n; j++ {
			dx := points[i][0] - points[j][0]
			dy := points[i][1] - points[j][1]
			d := math.Sqrt(dx*dx + dy*dy)
			dist[i][j] = d
			dist[j][i] = d
		}
	}

	var simplices []simp
	for i := 0; i < n; i++ {
		simplices = append(simplices, simp{v: [3]int{i, -1, -1}, dim: 0, filt: 0})
	}
	for i := 0; i < n; i++ {
		for j := i + 1; j < n; j++ {
			if dist[i][j] <= maxRadius {
				simplices = append(simplices, simp{v: [3]int{i, j, -1}, dim: 1, filt: dist[i][j]})
			}
		}
	}
	for i := 0; i < n; i++ {
		for j := i + 1; j < n; j++ {
			if dist[i][j] > maxRadius {
				continue
			}
			for k := j + 1; k < n; k++ {
				if dist[i][k] <= maxRadius && dist[j][k] <= maxRadius {
					f := math.Max(dist[i][j], math.Max(dist[i][k], dist[j][k]))
					simplices = append(simplices, simp{v: [3]int{i, j, k}, dim: 2, filt: f})
				}
			}
		}
	}

	sort.Slice(simplices, func(a, b int) bool {
		if math.Abs(simplices[a].filt-simplices[b].filt) > 1e-12 {
			return simplices[a].filt < simplices[b].filt
		}
		if simplices[a].dim != simplices[b].dim {
			return simplices[a].dim < simplices[b].dim
		}
		for idx := 0; idx < 3; idx++ {
			if simplices[a].v[idx] != simplices[b].v[idx] {
				return simplices[a].v[idx] < simplices[b].v[idx]
			}
		}
		return false
	})

	keyOf := func(dim int, v0, v1 int) uint64 {
		return (uint64(dim) << 32) | (uint64(v0&0xFFFF) << 16) | uint64(v1&0xFFFF)
	}
	m := len(simplices)
	idxMap := make(map[uint64]int, m)
	for idx, s := range simplices {
		if s.dim == 0 {
			idxMap[keyOf(0, s.v[0], 0)] = idx
		} else if s.dim == 1 {
			idxMap[keyOf(1, s.v[0], s.v[1])] = idx
		}
	}

	cols := make([][]int, m)
	for j, s := range simplices {
		if s.dim == 1 {
			r0 := idxMap[keyOf(0, s.v[0], 0)]
			r1 := idxMap[keyOf(0, s.v[1], 0)]
			if r0 > r1 {
				r0, r1 = r1, r0
			}
			cols[j] = []int{r0, r1}
		} else if s.dim == 2 {
			r0 := idxMap[keyOf(1, s.v[1], s.v[2])]
			r1 := idxMap[keyOf(1, s.v[0], s.v[2])]
			r2 := idxMap[keyOf(1, s.v[0], s.v[1])]
			c := []int{r0, r1, r2}
			sort.Ints(c)
			cols[j] = c
		}
	}

	xorCols := func(a, b []int) []int {
		out := make([]int, 0, len(a)+len(b))
		i, k := 0, 0
		for i < len(a) && k < len(b) {
			if a[i] < b[k] {
				out = append(out, a[i])
				i++
			} else if a[i] > b[k] {
				out = append(out, b[k])
				k++
			} else {
				i++
				k++
			}
		}
		for i < len(a) {
			out = append(out, a[i])
			i++
		}
		for k < len(b) {
			out = append(out, b[k])
			k++
		}
		return out
	}

	pivotOwner := make(map[int]int, m)
	paired := make([]bool, m)
	var maxH1 float64
	midScale := maxRadius * 0.45
	betti0, betti1 := 0, 0

	for j := 0; j < m; j++ {
		for len(cols[j]) > 0 {
			low := cols[j][len(cols[j])-1]
			owner, ok := pivotOwner[low]
			if !ok {
				break
			}
			cols[j] = xorCols(cols[j], cols[owner])
		}
		if len(cols[j]) > 0 {
			low := cols[j][len(cols[j])-1]
			pivotOwner[low] = j
			paired[low] = true
			paired[j] = true
			dim := simplices[low].dim
			birth := simplices[low].filt
			death := simplices[j].filt
			if dim == 1 && death-birth > maxH1 {
				maxH1 = death - birth
			}
			if birth <= midScale && midScale < death {
				if dim == 0 {
					betti0++
				} else if dim == 1 {
					betti1++
				}
			}
		}
	}
	for i := 0; i < m; i++ {
		if !paired[i] && len(cols[i]) == 0 && simplices[i].dim <= 1 {
			birth := simplices[i].filt
			if simplices[i].dim == 1 && maxRadius-birth > maxH1 {
				maxH1 = maxRadius - birth
			}
			if birth <= midScale {
				if simplices[i].dim == 0 {
					betti0++
				} else if simplices[i].dim == 1 {
					betti1++
				}
			}
		}
	}

	return &TopologicalRegimeReport{
		NumPoints:           n,
		NumSimplices:        m,
		MaxH1Persistence:    maxH1,
		Betti0AtMid:         betti0,
		Betti1AtMid:         betti1,
		IsPeriodicAttractor: maxH1 > 0.35,
	}, nil
}
