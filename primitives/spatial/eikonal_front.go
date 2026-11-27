package spatial

import (
	"container/heap"
	"fmt"
	"math"
)

// SpatialEikonalGridPoint represents a 2D grid coordinate and arrival time T.
type SpatialEikonalGridPoint struct {
	X int     `json:"x"`
	Y int     `json:"y"`
	T float64 `json:"t"`
}

// SpatialEikonalFrontReport summarizes a 2D Fast Marching Eikonal wavefront propagation and geodesic trace.
type SpatialEikonalFrontReport struct {
	Width                           int                       `json:"width"`
	Height                          int                       `json:"height"`
	GridSpacing                     float64                   `json:"grid_spacing"`
	TargetArrivalTime               float64                   `json:"target_arrival_time"`
	GeodesicPath                    []SpatialEikonalGridPoint `json:"geodesic_path"`
	MaxUpwindPDEResidual            float64                   `json:"max_upwind_pde_residual"`
	CausalityMonotonicityVerified   bool                      `json:"causality_monotonicity_verified"`
	UpwindEikonalResidualVerified   bool                      `json:"upwind_eikonal_residual_verified"`
	GeodesicMonotoneDescentVerified bool                      `json:"geodesic_monotone_descent_verified"`
}

type spatialFMMNode struct {
	x, y int
	t    float64
}

type spatialFMMHeap []spatialFMMNode

func (h spatialFMMHeap) Len() int           { return len(h) }
func (h spatialFMMHeap) Less(i, j int) bool { return h[i].t < h[j].t }
func (h spatialFMMHeap) Swap(i, j int)      { h[i], h[j] = h[j], h[i] }
func (h *spatialFMMHeap) Push(x any)        { *h = append(*h, x.(spatialFMMNode)) }
func (h *spatialFMMHeap) Pop() any {
	old := *h
	n := len(old)
	it := old[n-1]
	*h = old[:n-1]
	return it
}

func spatialSolveUpwindQuad(tx, ty, h, speed float64) float64 {
	s := h / speed
	if math.IsInf(tx, 1) && math.IsInf(ty, 1) {
		return math.Inf(1)
	}
	if math.IsInf(tx, 1) {
		return ty + s
	}
	if math.IsInf(ty, 1) {
		return tx + s
	}
	if math.Abs(tx-ty) >= s {
		return math.Min(tx, ty) + s
	}
	disc := 2.0*s*s - (tx-ty)*(tx-ty)
	if disc < 0 {
		disc = 0
	}
	return 0.5 * (tx + ty + math.Sqrt(disc))
}

// SolveSpatialEikonalFastMarching2D solves |\nabla T(x,y)| * F(x,y) = 1 over a 2D spatial speed field
// using Sethian's Fast Marching Method and extracts the minimum-arrival-time geodesic path.
func SolveSpatialEikonalFastMarching2D(speedField [][]float64, spacing float64, seedX, seedY, targetX, targetY int) (SpatialEikonalFrontReport, error) {
	h := len(speedField)
	if h < 2 || len(speedField[0]) < 2 {
		return SpatialEikonalFrontReport{}, fmt.Errorf("spatial: speedField must be at least 2x2")
	}
	w := len(speedField[0])
	if spacing <= 0 {
		spacing = 1.0
	}
	if seedX < 0 || seedX >= w || seedY < 0 || seedY >= h || targetX < 0 || targetX >= w || targetY < 0 || targetY >= h {
		return SpatialEikonalFrontReport{}, fmt.Errorf("spatial: seed or target out of bounds")
	}
	for y := 0; y < h; y++ {
		if len(speedField[y]) != w {
			return SpatialEikonalFrontReport{}, fmt.Errorf("spatial: ragged speedField row %d", y)
		}
		for x := 0; x < w; x++ {
			if speedField[y][x] <= 0 {
				return SpatialEikonalFrontReport{}, fmt.Errorf("spatial: non-positive speed at (%d,%d)", x, y)
			}
		}
	}

	const (
		stFar    = 0
		stNarrow = 1
		stFrozen = 2
	)
	T := make([][]float64, h)
	state := make([][]int, h)
	for y := 0; y < h; y++ {
		T[y] = make([]float64, w)
		state[y] = make([]int, w)
		for x := 0; x < w; x++ {
			T[y][x] = math.Inf(1)
		}
	}
	T[seedY][seedX] = 0.0
	state[seedY][seedX] = stNarrow

	pq := &spatialFMMHeap{}
	heap.Init(pq)
	heap.Push(pq, spatialFMMNode{x: seedX, y: seedY, t: 0.0})

	dirs := [4][2]int{{-1, 0}, {1, 0}, {0, -1}, {0, 1}}
	prevT := -1.0
	causality := true

	for pq.Len() > 0 {
		cur := heap.Pop(pq).(spatialFMMNode)
		if state[cur.y][cur.x] == stFrozen {
			continue
		}
		state[cur.y][cur.x] = stFrozen
		if cur.t+1e-12 < prevT {
			causality = false
		}
		prevT = cur.t

		for _, d := range dirs {
			nx, ny := cur.x+d[0], cur.y+d[1]
			if nx < 0 || nx >= w || ny < 0 || ny >= h || state[ny][nx] == stFrozen {
				continue
			}
			tx := math.Inf(1)
			if nx > 0 && state[ny][nx-1] == stFrozen && T[ny][nx-1] < tx {
				tx = T[ny][nx-1]
			}
			if nx+1 < w && state[ny][nx+1] == stFrozen && T[ny][nx+1] < tx {
				tx = T[ny][nx+1]
			}
			ty := math.Inf(1)
			if ny > 0 && state[ny-1][nx] == stFrozen && T[ny-1][nx] < ty {
				ty = T[ny-1][nx]
			}
			if ny+1 < h && state[ny+1][nx] == stFrozen && T[ny+1][nx] < ty {
				ty = T[ny+1][nx]
			}
			tCand := spatialSolveUpwindQuad(tx, ty, spacing, speedField[ny][nx])
			if tCand < T[ny][nx] {
				T[ny][nx] = tCand
				state[ny][nx] = stNarrow
				heap.Push(pq, spatialFMMNode{x: nx, y: ny, t: tCand})
			}
		}
	}

	maxRes := 0.0
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			if x == seedX && y == seedY {
				continue
			}
			tij := T[y][x]
			tx := math.Inf(1)
			if x > 0 && T[y][x-1] < tx {
				tx = T[y][x-1]
			}
			if x+1 < w && T[y][x+1] < tx {
				tx = T[y][x+1]
			}
			ty := math.Inf(1)
			if y > 0 && T[y-1][x] < ty {
				ty = T[y-1][x]
			}
			if y+1 < h && T[y+1][x] < ty {
				ty = T[y+1][x]
			}
			gx := math.Max((tij-tx)/spacing, 0.0)
			gy := math.Max((tij-ty)/spacing, 0.0)
			res := math.Abs(gx*gx + gy*gy - 1.0/(speedField[y][x]*speedField[y][x]))
			if res > maxRes {
				maxRes = res
			}
		}
	}

	var geoPath []SpatialEikonalGridPoint
	curX, curY := targetX, targetY
	geoMonotone := true
	for step := 0; step < w*h; step++ {
		curT := T[curY][curX]
		geoPath = append(geoPath, SpatialEikonalGridPoint{X: curX, Y: curY, T: curT})
		if curX == seedX && curY == seedY {
			break
		}
		bestX, bestY := curX, curY
		bestT := curT
		for dy := -1; dy <= 1; dy++ {
			for dx := -1; dx <= 1; dx++ {
				if dx == 0 && dy == 0 {
					continue
				}
				nx, ny := curX+dx, curY+dy
				if nx >= 0 && nx < w && ny >= 0 && ny < h && T[ny][nx] < bestT {
					bestT = T[ny][nx]
					bestX, bestY = nx, ny
				}
			}
		}
		if bestX == curX && bestY == curY {
			geoMonotone = false
			break
		}
		curX, curY = bestX, bestY
	}

	return SpatialEikonalFrontReport{
		Width:                           w,
		Height:                          h,
		GridSpacing:                     spacing,
		TargetArrivalTime:               T[targetY][targetX],
		GeodesicPath:                    geoPath,
		MaxUpwindPDEResidual:            maxRes,
		CausalityMonotonicityVerified:   causality,
		UpwindEikonalResidualVerified:   maxRes <= 1e-9,
		GeodesicMonotoneDescentVerified: geoMonotone && len(geoPath) >= 1,
	}, nil
}
