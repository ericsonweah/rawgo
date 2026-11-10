package eikonal

import (
	"container/heap"
	"fmt"
	"math"
)

// GridPoint represents a 2D grid index (X, Y).
type GridPoint struct {
	X int     `json:"x"`
	Y int     `json:"y"`
	T float64 `json:"t"`
}

// EikonalRequest configures a 2D Fast Marching Eikonal PDE solve |\nabla T(x,y)| * F(x,y) = 1.
type EikonalRequest struct {
	Width       int         `json:"width"`
	Height      int         `json:"height"`
	GridSpacing float64     `json:"grid_spacing"`
	SpeedField  [][]float64 `json:"speed_field,omitempty"` // Height x Width positive speed F(y,x); defaults to 1.0
	Seeds       []GridPoint `json:"seeds"`                 // Initial zero-level-set sources (T = 0 or specified T >= 0)
	TargetX     int         `json:"target_x"`
	TargetY     int         `json:"target_y"`
}

// EikonalResult reports the 2D arrival-time field T(y,x), backtracked geodesic path from Target to Seeds,
// upwind Godunov PDE residual, and Fast Marching causality invariants.
type EikonalResult struct {
	Width                           int         `json:"width"`
	Height                          int         `json:"height"`
	GridSpacing                     float64     `json:"grid_spacing"`
	ArrivalTime                     [][]float64 `json:"arrival_time"`
	TargetArrivalTime               float64     `json:"target_arrival_time"`
	GeodesicPath                    []GridPoint `json:"geodesic_path"`
	MaxUpwindPDEResidual            float64     `json:"max_upwind_pde_residual"`
	CausalityMonotonicityVerified   bool        `json:"causality_monotonicity_verified"`
	UpwindEikonalResidualVerified   bool        `json:"upwind_eikonal_residual_verified"`
	GeodesicMonotoneDescentVerified bool        `json:"geodesic_monotone_descent_verified"`
}

type fmmNode struct {
	x, y int
	t    float64
}

type fmmHeap []fmmNode

func (h fmmHeap) Len() int           { return len(h) }
func (h fmmHeap) Less(i, j int) bool { return h[i].t < h[j].t }
func (h fmmHeap) Swap(i, j int)      { h[i], h[j] = h[j], h[i] }
func (h *fmmHeap) Push(x any)        { *h = append(*h, x.(fmmNode)) }
func (h *fmmHeap) Pop() any {
	old := *h
	n := len(old)
	it := old[n-1]
	*h = old[:n-1]
	return it
}

func solveUpwindQuadratic(tx, ty, h, speed float64) float64 {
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

// SolveEikonalFMM2D solves the 2D Eikonal equation |\nabla T(x,y)| * F(x,y) = 1 via James Sethian's
// Fast Marching Method (FMM) and extracts the minimum-time geodesic path from (TargetX, TargetY) to the seed front.
func SolveEikonalFMM2D(req EikonalRequest) (EikonalResult, error) {
	w := req.Width
	h := req.Height
	if w < 2 || h < 2 {
		return EikonalResult{}, fmt.Errorf("eikonal: width and height must be >= 2")
	}
	if len(req.Seeds) == 0 {
		return EikonalResult{}, fmt.Errorf("eikonal: at least one seed point is required")
	}
	dx := req.GridSpacing
	if dx <= 0 {
		dx = 1.0
	}

	speed := make([][]float64, h)
	for y := 0; y < h; y++ {
		speed[y] = make([]float64, w)
		for x := 0; x < w; x++ {
			f := 1.0
			if len(req.SpeedField) == h && len(req.SpeedField[y]) == w {
				f = req.SpeedField[y][x]
			}
			if f <= 0 || math.IsNaN(f) {
				return EikonalResult{}, fmt.Errorf("eikonal: speed_field[%d][%d] must be > 0", y, x)
			}
			speed[y][x] = f
		}
	}

	const (
		stateFar    = 0
		stateNarrow = 1
		stateFrozen = 2
	)

	T := make([][]float64, h)
	state := make([][]int, h)
	isSeed := make([][]bool, h)
	for y := 0; y < h; y++ {
		T[y] = make([]float64, w)
		state[y] = make([]int, w)
		isSeed[y] = make([]bool, w)
		for x := 0; x < w; x++ {
			T[y][x] = math.Inf(1)
		}
	}

	pq := &fmmHeap{}
	heap.Init(pq)

	for _, sd := range req.Seeds {
		if sd.X < 0 || sd.X >= w || sd.Y < 0 || sd.Y >= h || sd.T < 0 {
			return EikonalResult{}, fmt.Errorf("eikonal: invalid seed %+v", sd)
		}
		if sd.T < T[sd.Y][sd.X] {
			T[sd.Y][sd.X] = sd.T
			state[sd.Y][sd.X] = stateNarrow
			isSeed[sd.Y][sd.X] = true
			heap.Push(pq, fmmNode{x: sd.X, y: sd.Y, t: sd.T})
		}
	}

	dirs := [4][2]int{{-1, 0}, {1, 0}, {0, -1}, {0, 1}}

	frozenMinNeighbor := func(x, y int) (tx, ty float64) {
		tx = math.Inf(1)
		if x > 0 && state[y][x-1] == stateFrozen && T[y][x-1] < tx {
			tx = T[y][x-1]
		}
		if x+1 < w && state[y][x+1] == stateFrozen && T[y][x+1] < tx {
			tx = T[y][x+1]
		}
		ty = math.Inf(1)
		if y > 0 && state[y-1][x] == stateFrozen && T[y-1][x] < ty {
			ty = T[y-1][x]
		}
		if y+1 < h && state[y+1][x] == stateFrozen && T[y+1][x] < ty {
			ty = T[y+1][x]
		}
		return tx, ty
	}

	prevFrozenT := -1.0
	causalityMonotone := true

	for pq.Len() > 0 {
		cur := heap.Pop(pq).(fmmNode)
		if state[cur.y][cur.x] == stateFrozen {
			continue
		}
		state[cur.y][cur.x] = stateFrozen
		if cur.t+1e-12 < prevFrozenT {
			causalityMonotone = false
		}
		prevFrozenT = cur.t

		for _, d := range dirs {
			nx, ny := cur.x+d[0], cur.y+d[1]
			if nx < 0 || nx >= w || ny < 0 || ny >= h || state[ny][nx] == stateFrozen {
				continue
			}
			tx, ty := frozenMinNeighbor(nx, ny)
			tCand := solveUpwindQuadratic(tx, ty, dx, speed[ny][nx])
			if tCand < T[ny][nx] {
				T[ny][nx] = tCand
				state[ny][nx] = stateNarrow
				heap.Push(pq, fmmNode{x: nx, y: ny, t: tCand})
			}
		}
	}

	// Verify discrete Upwind Godunov Eikonal PDE residual at all non-seed nodes
	maxRes := 0.0
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			if isSeed[y][x] {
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
			gx := math.Max((tij-tx)/dx, 0.0)
			gy := math.Max((tij-ty)/dx, 0.0)
			lhs := gx*gx + gy*gy
			rhs := 1.0 / (speed[y][x] * speed[y][x])
			res := math.Abs(lhs - rhs)
			if res > maxRes {
				maxRes = res
			}
		}
	}

	// Backtrack discrete geodesic path from (TargetX, TargetY) to nearest seed
	tx, ty := req.TargetX, req.TargetY
	if tx < 0 || tx >= w {
		tx = w - 1
	}
	if ty < 0 || ty >= h {
		ty = h - 1
	}

	var geoPath []GridPoint
	curX, curY := tx, ty
	geoMonotone := true
	for step := 0; step < w*h; step++ {
		curT := T[curY][curX]
		geoPath = append(geoPath, GridPoint{X: curX, Y: curY, T: curT})
		if isSeed[curY][curX] {
			break
		}
		bestX, bestY := curX, curY
		bestT := curT
		// Check 8-connected neighbors for steepest descent
		for dy := -1; dy <= 1; dy++ {
			for ddx := -1; ddx <= 1; ddx++ {
				if ddx == 0 && dy == 0 {
					continue
				}
				nx, ny := curX+ddx, curY+dy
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
		if bestT >= curT {
			geoMonotone = false
		}
		curX, curY = bestX, bestY
	}

	return EikonalResult{
		Width:                           w,
		Height:                          h,
		GridSpacing:                     dx,
		ArrivalTime:                     T,
		TargetArrivalTime:               T[ty][tx],
		GeodesicPath:                    geoPath,
		MaxUpwindPDEResidual:            maxRes,
		CausalityMonotonicityVerified:   causalityMonotone,
		UpwindEikonalResidualVerified:   maxRes <= 1e-9,
		GeodesicMonotoneDescentVerified: geoMonotone && len(geoPath) >= 1,
	}, nil
}
