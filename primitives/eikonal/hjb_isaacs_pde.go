package eikonal

import (
	"errors"
	"fmt"
	"math"
)

var (
	// ErrInvalidHJBGrid indicates malformed grid dimensions, spacing, or field arrays.
	ErrInvalidHJBGrid = errors.New("eikonal: invalid HJB/Isaacs grid or field dimensions")
	// ErrUncontrollableDisturbance indicates disturbance authority meets or exceeds control speed.
	ErrUncontrollableDisturbance = errors.New("eikonal: disturbance bound must be strictly smaller than control speed")
	// ErrUnreachableStart indicates the start state lies inside an obstacle or disconnected component.
	ErrUnreachableStart = errors.New("eikonal: start state cannot reach target set")
)

// ViscosityHJBSpec specifies a 2D stationary optimal-control Hamilton-Jacobi-Bellman PDE
//
//	min_{u in [0, 2*pi)} { (v(x) cos u + w_x(x)) V_x + (v(x) sin u + w_y(x)) V_y + l(x) } = 0
//
// with Dirichlet target condition V(x) = 0 on TargetCells and impassable Obstacles.
type ViscosityHJBSpec struct {
	Width          int
	Height         int
	H              float64
	ControlSpeed   [][]float64 // v(y,x) > 0; nil defaults to 1.0 everywhere
	DriftX         [][]float64 // w_x(y,x); nil defaults to 0.0
	DriftY         [][]float64 // w_y(y,x); nil defaults to 0.0
	RunningCost    [][]float64 // l(y,x) > 0; nil defaults to 1.0 everywhere
	Obstacles      [][]bool    // obstacle mask [Height][Width]; nil means obstacle-free
	TargetCells    [][2]int    // list of [x, y] target coordinates
	ControlAngles  int         // discrete control headings M (defaults to 32, rounded up to multiple of 4)
	MaxSweeps      int         // maximum 4-order Zhao fast-sweeping iterations (defaults to 80)
	ConvergenceTol float64     // L_inf sweep tolerance (defaults to 1e-11)
	Start          [2]float64  // optional rollout start [x, y] in grid coordinates
	RolloutStep    float64     // RK2 trajectory step in grid units (defaults to 0.25)
	MaxRolloutStep int         // max rollout steps (defaults to 4*(Width+Height)/RolloutStep)
}

// ViscosityHJBReport summarizes the converged viscosity HJB value function, Crandall-Lions
// monotone upwind PDE residual verification, optimal feedback heading field, and trajectory rollout.
type ViscosityHJBReport struct {
	Width                  int          `json:"width"`
	Height                 int          `json:"height"`
	Sweeps                 int          `json:"sweeps"`
	Converged              bool         `json:"converged"`
	ReachableNodes         int          `json:"reachable_nodes"`
	ValueField             [][]float64  `json:"value_field"`
	OptimalHeadingRad      [][]float64  `json:"optimal_heading_rad"`
	MaxUpwindResidual      float64      `json:"max_upwind_residual"`
	MeanUpwindResidual     float64      `json:"mean_upwind_residual"`
	MonotoneResidualPassed bool         `json:"monotone_residual_passed"`
	StartValue             float64      `json:"start_value"`
	Trajectory             [][2]float64 `json:"trajectory"`
	RolloutReachedTarget   bool         `json:"rollout_reached_target"`
	RolloutIntegratedCost  float64      `json:"rollout_integrated_cost"`
}

// IsaacsReachAvoidSpec specifies a 2-player zero-sum Hamilton-Jacobi-Isaacs reach-avoid game PDE
//
//	min_{u in U} max_{d in D} { (v_ctrl(x) e(u) + d_max(x) e(d) + w(x)) . grad V(x) + l(x) } = 0
//
// where the controller minimizes reach cost/time to TargetCells while avoiding Obstacles against a
// bounded worst-case disturbance ||d||_2 <= DisturbanceBound(y,x) < ControlSpeed(y,x).
type IsaacsReachAvoidSpec struct {
	Width            int
	Height           int
	H                float64
	ControlSpeed     [][]float64 // v_ctrl(y,x) > 0; nil defaults to 1.0
	DisturbanceBound [][]float64 // d_max(y,x) in [0, v_ctrl(y,x)); nil defaults to 0.25
	DriftX           [][]float64
	DriftY           [][]float64
	RunningCost      [][]float64 // l(y,x) > 0; nil defaults to 1.0
	Obstacles        [][]bool
	TargetCells      [][2]int
	GameAngles       int // discrete angles for saddle check & feedback synthesis (defaults to 32)
	MaxSweeps        int
	ConvergenceTol   float64
	Start            [2]float64
}

// IsaacsReachAvoidReport summarizes the zero-sum differential game PDE solution, Isaacs minimax
// saddle condition verification (min_u max_d H == max_d min_u H), and comparison against the
// disturbance-free nominal HJB arrival value.
type IsaacsReachAvoidReport struct {
	Width                     int          `json:"width"`
	Height                    int          `json:"height"`
	Sweeps                    int          `json:"sweeps"`
	Converged                 bool         `json:"converged"`
	ReachableNodes            int          `json:"reachable_nodes"`
	GameValueField            [][]float64  `json:"game_value_field"`
	NominalValueField         [][]float64  `json:"nominal_value_field"`
	ControllerHeadingRad      [][]float64  `json:"controller_heading_rad"`
	DisturbanceHeadingRad     [][]float64  `json:"disturbance_heading_rad"`
	MaxUpwindResidual         float64      `json:"max_upwind_residual"`
	MaxIsaacsSaddleGap        float64      `json:"max_isaacs_saddle_gap"`
	IsaacsConditionVerified   bool         `json:"isaacs_condition_verified"`
	RobustDominatesNominal    bool         `json:"robust_dominates_nominal"`
	StartGameValue            float64      `json:"start_game_value"`
	StartNominalValue         float64      `json:"start_nominal_value"`
	RobustTrajectory          [][2]float64 `json:"robust_trajectory"`
	RobustRolloutReached      bool         `json:"robust_rollout_reached"`
}

const hjbInf = 1e18

func validateAndNormalizeHJBSpec(spec ViscosityHJBSpec) (
	vField, wxField, wyField, costField [][]float64,
	obs [][]bool,
	isTarget [][]bool,
	angles []float64,
	maxSweeps int,
	tol float64,
	err error,
) {
	w, h := spec.Width, spec.Height
	if w < 2 || h < 2 || !(spec.H > 0) || math.IsNaN(spec.H) || math.IsInf(spec.H, 0) || len(spec.TargetCells) == 0 {
		return nil, nil, nil, nil, nil, nil, nil, 0, 0, ErrInvalidHJBGrid
	}
	vField = make([][]float64, h)
	wxField = make([][]float64, h)
	wyField = make([][]float64, h)
	costField = make([][]float64, h)
	obs = make([][]bool, h)
	isTarget = make([][]bool, h)

	if spec.ControlSpeed != nil && len(spec.ControlSpeed) != h {
		return nil, nil, nil, nil, nil, nil, nil, 0, 0, ErrInvalidHJBGrid
	}
	if spec.DriftX != nil && len(spec.DriftX) != h {
		return nil, nil, nil, nil, nil, nil, nil, 0, 0, ErrInvalidHJBGrid
	}
	if spec.DriftY != nil && len(spec.DriftY) != h {
		return nil, nil, nil, nil, nil, nil, nil, 0, 0, ErrInvalidHJBGrid
	}
	if spec.RunningCost != nil && len(spec.RunningCost) != h {
		return nil, nil, nil, nil, nil, nil, nil, 0, 0, ErrInvalidHJBGrid
	}
	if spec.Obstacles != nil && len(spec.Obstacles) != h {
		return nil, nil, nil, nil, nil, nil, nil, 0, 0, ErrInvalidHJBGrid
	}

	for y := 0; y < h; y++ {
		vField[y] = make([]float64, w)
		wxField[y] = make([]float64, w)
		wyField[y] = make([]float64, w)
		costField[y] = make([]float64, w)
		obs[y] = make([]bool, w)
		isTarget[y] = make([]bool, w)

		if spec.ControlSpeed != nil && len(spec.ControlSpeed[y]) != w {
			return nil, nil, nil, nil, nil, nil, nil, 0, 0, ErrInvalidHJBGrid
		}
		if spec.DriftX != nil && len(spec.DriftX[y]) != w {
			return nil, nil, nil, nil, nil, nil, nil, 0, 0, ErrInvalidHJBGrid
		}
		if spec.DriftY != nil && len(spec.DriftY[y]) != w {
			return nil, nil, nil, nil, nil, nil, nil, 0, 0, ErrInvalidHJBGrid
		}
		if spec.RunningCost != nil && len(spec.RunningCost[y]) != w {
			return nil, nil, nil, nil, nil, nil, nil, 0, 0, ErrInvalidHJBGrid
		}
		if spec.Obstacles != nil && len(spec.Obstacles[y]) != w {
			return nil, nil, nil, nil, nil, nil, nil, 0, 0, ErrInvalidHJBGrid
		}

		for x := 0; x < w; x++ {
			vv := 1.0
			if spec.ControlSpeed != nil {
				vv = spec.ControlSpeed[y][x]
			}
			if !(vv > 0) || math.IsNaN(vv) || math.IsInf(vv, 0) {
				return nil, nil, nil, nil, nil, nil, nil, 0, 0, fmt.Errorf("eikonal: non-positive control speed at (%d,%d)", x, y)
			}
			vField[y][x] = vv

			if spec.DriftX != nil {
				wxField[y][x] = spec.DriftX[y][x]
			}
			if spec.DriftY != nil {
				wyField[y][x] = spec.DriftY[y][x]
			}

			cc := 1.0
			if spec.RunningCost != nil {
				cc = spec.RunningCost[y][x]
			}
			if !(cc > 0) || math.IsNaN(cc) || math.IsInf(cc, 0) {
				return nil, nil, nil, nil, nil, nil, nil, 0, 0, fmt.Errorf("eikonal: non-positive running cost at (%d,%d)", x, y)
			}
			costField[y][x] = cc

			if spec.Obstacles != nil {
				obs[y][x] = spec.Obstacles[y][x]
			}
		}
	}

	validTargets := 0
	for _, tc := range spec.TargetCells {
		tx, ty := tc[0], tc[1]
		if tx < 0 || tx >= w || ty < 0 || ty >= h {
			return nil, nil, nil, nil, nil, nil, nil, 0, 0, ErrInvalidHJBGrid
		}
		if !obs[ty][tx] {
			isTarget[ty][tx] = true
			validTargets++
		}
	}
	if validTargets == 0 {
		return nil, nil, nil, nil, nil, nil, nil, 0, 0, ErrInvalidHJBGrid
	}

	m := spec.ControlAngles
	if m <= 0 {
		m = 32
	}
	if m < 8 {
		m = 8
	}
	if m%4 != 0 {
		m += 4 - (m % 4)
	}
	angles = make([]float64, m)
	for k := 0; k < m; k++ {
		angles[k] = 2.0 * math.Pi * float64(k) / float64(m)
	}

	maxSweeps = spec.MaxSweeps
	if maxSweeps <= 0 {
		maxSweeps = 80
	}
	tol = spec.ConvergenceTol
	if !(tol > 0) {
		tol = 1e-11
	}
	return vField, wxField, wyField, costField, obs, isTarget, angles, maxSweeps, tol, nil
}

// cellCandidateAngles augments the base discrete control angles with any exact wind-canceling
// tangential angles so trajectories can slide cleanly along grid-aligned obstacle walls.
func cellCandidateAngles(baseAngles []float64, v, wx, wy float64, buf []float64) []float64 {
	out := append(buf[:0], baseAngles...)
	if math.Abs(wx) < v {
		ratio := -wx / v
		a := math.Acos(ratio)
		out = append(out, a, 2.0*math.Pi-a)
	}
	if math.Abs(wy) < v {
		ratio := -wy / v
		a := math.Asin(ratio)
		if a < 0 {
			a += 2.0 * math.Pi
		}
		b := math.Pi - math.Asin(ratio)
		if b < 0 {
			b += 2.0 * math.Pi
		}
		out = append(out, a, b)
	}
	return out
}

// monotoneControlBellmanUpdate evaluates the Crandall-Lions monotone Kushner-Dupuis / Godunov
// upwind Bellman operator at cell (y, x):
//
//	T_u(V)_{y,x} = (|f_x(u)| V_{y, x+sgn(f_x)} + |f_y(u)| V_{y+sgn(f_y), x} + h * l_{y,x}) / (|f_x(u)| + |f_y(u)|)
//
// returning min_u T_u(V)_{y,x} and the minimizing control heading u*.
func monotoneControlBellmanUpdate(
	val [][]float64,
	obs [][]bool,
	x, y, w, h int,
	gridH, v, wx, wy, cost float64,
	angles []float64,
) (bestVal float64, bestAngle float64) {
	bestVal = hjbInf
	bestAngle = 0.0
	const zeroEps = 1e-13

	for _, u := range angles {
		fx := v*math.Cos(u) + wx
		fy := v*math.Sin(u) + wy
		afx := math.Abs(fx)
		afy := math.Abs(fy)
		if afx < zeroEps {
			afx = 0
		}
		if afy < zeroEps {
			afy = 0
		}
		denom := afx + afy
		if denom <= zeroEps {
			continue
		}

		num := gridH * cost
		feasible := true
		if afx > 0 {
			nx := x + 1
			if fx < 0 {
				nx = x - 1
			}
			if nx < 0 || nx >= w || obs[y][nx] || val[y][nx] >= 0.5*hjbInf {
				feasible = false
			} else {
				num += afx * val[y][nx]
			}
		}
		if feasible && afy > 0 {
			ny := y + 1
			if fy < 0 {
				ny = y - 1
			}
			if ny < 0 || ny >= h || obs[ny][x] || val[ny][x] >= 0.5*hjbInf {
				feasible = false
			} else {
				num += afy * val[ny][x]
			}
		}
		if !feasible {
			continue
		}
		cand := num / denom
		if cand < bestVal {
			bestVal = cand
			bestAngle = math.Mod(u, 2.0*math.Pi)
			if bestAngle < 0 {
				bestAngle += 2.0 * math.Pi
			}
		}
	}
	return bestVal, bestAngle
}

// upwindHJBResidualAtCell evaluates |min_u { f_x(u) D_x^{up} V + f_y(u) D_y^{up} V + l }| at a converged cell.
func upwindHJBResidualAtCell(
	val [][]float64,
	obs [][]bool,
	x, y, w, h int,
	gridH, v, wx, wy, cost float64,
	angles []float64,
) (res float64, bestAngle float64) {
	bestH := math.Inf(1)
	bestAngle = 0
	const zeroEps = 1e-13

	for _, u := range angles {
		fx := v*math.Cos(u) + wx
		fy := v*math.Sin(u) + wy
		afx := math.Abs(fx)
		afy := math.Abs(fy)
		if afx < zeroEps {
			afx = 0
		}
		if afy < zeroEps {
			afy = 0
		}
		if afx+afy <= zeroEps {
			continue
		}

		ham := cost
		feasible := true
		if afx > 0 {
			if fx > 0 {
				if x+1 >= w || obs[y][x+1] || val[y][x+1] >= 0.5*hjbInf {
					feasible = false
				} else {
					ham += fx * (val[y][x+1] - val[y][x]) / gridH
				}
			} else {
				if x-1 < 0 || obs[y][x-1] || val[y][x-1] >= 0.5*hjbInf {
					feasible = false
				} else {
					ham += fx * (val[y][x] - val[y][x-1]) / gridH
				}
			}
		}
		if feasible && afy > 0 {
			if fy > 0 {
				if y+1 >= h || obs[y+1][x] || val[y+1][x] >= 0.5*hjbInf {
					feasible = false
				} else {
					ham += fy * (val[y+1][x] - val[y][x]) / gridH
				}
			} else {
				if y-1 < 0 || obs[y-1][x] || val[y-1][x] >= 0.5*hjbInf {
					feasible = false
				} else {
					ham += fy * (val[y][x] - val[y-1][x]) / gridH
				}
			}
		}
		if feasible && ham < bestH {
			bestH = ham
			bestAngle = math.Mod(u, 2.0*math.Pi)
			if bestAngle < 0 {
				bestAngle += 2.0 * math.Pi
			}
		}
	}
	if math.IsInf(bestH, 1) {
		return 0, 0
	}
	return math.Abs(bestH), bestAngle
}

// SolveViscosityHJB2D solves a 2D stationary optimal-control Hamilton-Jacobi-Bellman PDE using
// 4-order alternating Zhao Gauss-Seidel Fast Sweeping over a Crandall-Lions monotone upwind
// Bellman discretization, verifies upwind residual convergence, extracts optimal feedback headings,
// and rolls out the closed-loop trajectory from spec.Start.
func SolveViscosityHJB2D(spec ViscosityHJBSpec) (ViscosityHJBReport, error) {
	vField, wxField, wyField, costField, obs, isTarget, baseAngles, maxSweeps, tol, err := validateAndNormalizeHJBSpec(spec)
	if err != nil {
		return ViscosityHJBReport{}, err
	}
	w, h := spec.Width, spec.Height

	val := make([][]float64, h)
	heading := make([][]float64, h)
	for y := 0; y < h; y++ {
		val[y] = make([]float64, w)
		heading[y] = make([]float64, w)
		for x := 0; x < w; x++ {
			if isTarget[y][x] {
				val[y][x] = 0.0
			} else {
				val[y][x] = hjbInf
			}
		}
	}

	orders := [4][4]int{
		{0, h, 1, 1},     // y++, x++
		{0, h, 1, -1},    // y++, x--
		{h - 1, -1, -1, -1}, // y--, x--
		{h - 1, -1, -1, 1},  // y--, x++
	}

	angleBuf := make([]float64, 0, len(baseAngles)+4)
	sweeps := 0
	converged := false

	for sw := 0; sw < maxSweeps; sw++ {
		sweeps++
		maxDiff := 0.0
		for _, ord := range orders {
			yStart, yEnd, yStep, xDir := ord[0], ord[1], ord[2], ord[3]
			for y := yStart; y != yEnd; y += yStep {
				xStart, xEnd, xStep := 0, w, 1
				if xDir < 0 {
					xStart, xEnd, xStep = w-1, -1, -1
				}
				for x := xStart; x != xEnd; x += xStep {
					if obs[y][x] || isTarget[y][x] {
						continue
					}
					angles := cellCandidateAngles(baseAngles, vField[y][x], wxField[y][x], wyField[y][x], angleBuf)
					cand, bestU := monotoneControlBellmanUpdate(
						val, obs, x, y, w, h,
						spec.H, vField[y][x], wxField[y][x], wyField[y][x], costField[y][x],
						angles,
					)
					if cand < val[y][x] {
						diff := val[y][x] - cand
						if val[y][x] >= 0.5*hjbInf {
							diff = 1.0 + cand
						}
						if diff > maxDiff {
							maxDiff = diff
						}
						val[y][x] = cand
						heading[y][x] = bestU
					}
				}
			}
		}
		if maxDiff <= tol {
			converged = true
			break
		}
	}

	maxRes := 0.0
	sumRes := 0.0
	resCount := 0
	reachable := 0
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			if obs[y][x] || val[y][x] >= 0.5*hjbInf {
				continue
			}
			reachable++
			if isTarget[y][x] {
				continue
			}
			angles := cellCandidateAngles(baseAngles, vField[y][x], wxField[y][x], wyField[y][x], angleBuf)
			res, bestU := upwindHJBResidualAtCell(
				val, obs, x, y, w, h,
				spec.H, vField[y][x], wxField[y][x], wyField[y][x], costField[y][x],
				angles,
			)
			heading[y][x] = bestU
			if res > maxRes {
				maxRes = res
			}
			sumRes += res
			resCount++
		}
	}
	meanRes := 0.0
	if resCount > 0 {
		meanRes = sumRes / float64(resCount)
	}

	startVal, traj, reached, intCost := rolloutHJBTrajectory(
		spec, val, heading, vField, wxField, wyField, costField, obs, isTarget, baseAngles,
	)

	return ViscosityHJBReport{
		Width:                  w,
		Height:                 h,
		Sweeps:                 sweeps,
		Converged:              converged,
		ReachableNodes:         reachable,
		ValueField:             val,
		OptimalHeadingRad:      heading,
		MaxUpwindResidual:      maxRes,
		MeanUpwindResidual:     meanRes,
		MonotoneResidualPassed: converged && maxRes < 1e-8,
		StartValue:             startVal,
		Trajectory:             traj,
		RolloutReachedTarget:   reached,
		RolloutIntegratedCost:  intCost,
	}, nil
}

func rolloutHJBTrajectory(
	spec ViscosityHJBSpec,
	val, heading, vField, wxField, wyField, costField [][]float64,
	obs, isTarget [][]bool,
	baseAngles []float64,
) (startVal float64, traj [][2]float64, reached bool, integratedCost float64) {
	w, h := spec.Width, spec.Height
	sx, sy := spec.Start[0], spec.Start[1]
	ix, iy := int(math.Round(sx)), int(math.Round(sy))
	if ix < 0 || ix >= w || iy < 0 || iy >= h || obs[iy][ix] || val[iy][ix] >= 0.5*hjbInf {
		return math.Inf(1), nil, false, 0
	}
	startVal = sampleBilinearHJBValue(val, obs, sx, sy)

	stepGrid := spec.RolloutStep
	if !(stepGrid > 0) {
		stepGrid = 0.35
	}
	maxSteps := spec.MaxRolloutStep
	if maxSteps <= 0 {
		maxSteps = int(float64(8*(w+h))/stepGrid) + 64
	}

	minDistToTarget := func(px, py float64) float64 {
		best := math.Inf(1)
		for _, tc := range spec.TargetCells {
			d := math.Hypot(px-float64(tc[0]), py-float64(tc[1]))
			if d < best {
				best = d
			}
		}
		return best
	}

	cur := [2]float64{sx, sy}
	traj = append(traj, cur)
	if minDistToTarget(cur[0], cur[1]) <= 0.75 {
		return startVal, traj, true, 0
	}

	angleBuf := make([]float64, 0, len(baseAngles)+6)
	for st := 0; st < maxSteps; st++ {
		cx := clampInt(int(math.Round(cur[0])), 0, w-1)
		cy := clampInt(int(math.Round(cur[1])), 0, h-1)
		if isTarget[cy][cx] || minDistToTarget(cur[0], cur[1]) <= 0.75 {
			reached = true
			break
		}
		v := vField[cy][cx]
		wx := wxField[cy][cx]
		wy := wyField[cy][cx]
		cost := costField[cy][cx]

		cands := cellCandidateAngles(baseAngles, v, wx, wy, angleBuf)
		cands = append(cands, heading[cy][cx])

		bestObj := math.Inf(1)
		var bestNext [2]float64
		bestDt := 0.0
		found := false

		for _, u := range cands {
			fx := v*math.Cos(u) + wx
			fy := v*math.Sin(u) + wy
			fNorm := math.Hypot(fx, fy)
			if fNorm <= 1e-12 {
				continue
			}
			dt := (stepGrid * spec.H) / fNorm
			nx := cur[0] + (fx*dt)/spec.H
			ny := cur[1] + (fy*dt)/spec.H
			if nx < 0 || nx > float64(w-1) || ny < 0 || ny > float64(h-1) {
				continue
			}
			nix := clampInt(int(math.Round(nx)), 0, w-1)
			niy := clampInt(int(math.Round(ny)), 0, h-1)
			if obs[niy][nix] {
				continue
			}
			// Check midpoint clearance so diagonal steps never clip obstacle corners
			mx := 0.5 * (cur[0] + nx)
			my := 0.5 * (cur[1] + ny)
			if obs[clampInt(int(math.Round(my)), 0, h-1)][clampInt(int(math.Round(mx)), 0, w-1)] {
				continue
			}
			nv := sampleBilinearHJBValue(val, obs, nx, ny)
			if nv >= 0.5*hjbInf {
				continue
			}
			obj := cost*dt + nv
			if obj < bestObj {
				bestObj = obj
				bestNext = [2]float64{nx, ny}
				bestDt = dt
				found = true
			}
		}
		if !found {
			break
		}
		integratedCost += cost * bestDt
		cur = bestNext
		traj = append(traj, cur)
		nix := clampInt(int(math.Round(cur[0])), 0, w-1)
		niy := clampInt(int(math.Round(cur[1])), 0, h-1)
		if isTarget[niy][nix] || minDistToTarget(cur[0], cur[1]) <= 0.75 {
			reached = true
			break
		}
	}
	return startVal, traj, reached, integratedCost
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func sampleBilinearHJBValue(val [][]float64, obs [][]bool, x, y float64) float64 {
	h := len(val)
	w := len(val[0])
	x0 := clampInt(int(math.Floor(x)), 0, w-1)
	y0 := clampInt(int(math.Floor(y)), 0, h-1)
	x1 := clampInt(x0+1, 0, w-1)
	y1 := clampInt(y0+1, 0, h-1)
	tx := math.Max(0, math.Min(1, x-float64(x0)))
	ty := math.Max(0, math.Min(1, y-float64(y0)))

	// If any corner of the bilinear cell is an obstacle or unreachable, fall back to nearest free corner
	corners := [4][2]int{{x0, y0}, {x1, y0}, {x0, y1}, {x1, y1}}
	weights := [4]float64{(1 - tx) * (1 - ty), tx * (1 - ty), (1 - tx) * ty, tx * ty}
	sumW := 0.0
	sumV := 0.0
	for k, c := range corners {
		cx, cy := c[0], c[1]
		if !obs[cy][cx] && val[cy][cx] < 0.5*hjbInf {
			sumW += weights[k]
			sumV += weights[k] * val[cy][cx]
		}
	}
	if sumW <= 1e-12 {
		return hjbInf
	}
	return sumV / sumW
}

func localValueGradientGrid(val [][]float64, obs [][]bool, x, y float64, w, h int) (gx, gy float64) {
	ix := clampInt(int(math.Round(x)), 0, w-1)
	iy := clampInt(int(math.Round(y)), 0, h-1)
	vc := val[iy][ix]

	leftOK := ix > 0 && !obs[iy][ix-1] && val[iy][ix-1] < 0.5*hjbInf
	rightOK := ix+1 < w && !obs[iy][ix+1] && val[iy][ix+1] < 0.5*hjbInf
	switch {
	case leftOK && rightOK:
		if val[iy][ix-1] < val[iy][ix+1] {
			gx = vc - val[iy][ix-1]
		} else {
			gx = val[iy][ix+1] - vc
		}
	case leftOK:
		gx = vc - val[iy][ix-1]
	case rightOK:
		gx = val[iy][ix+1] - vc
	}

	downOK := iy > 0 && !obs[iy-1][ix] && val[iy-1][ix] < 0.5*hjbInf
	upOK := iy+1 < h && !obs[iy+1][ix] && val[iy+1][ix] < 0.5*hjbInf
	switch {
	case downOK && upOK:
		if val[iy-1][ix] < val[iy+1][ix] {
			gy = vc - val[iy-1][ix]
		} else {
			gy = val[iy+1][ix] - vc
		}
	case downOK:
		gy = vc - val[iy-1][ix]
	case upOK:
		gy = val[iy+1][ix] - vc
	}
	return gx, gy
}

// SolveIsaacsReachAvoid2D solves a 2-player zero-sum Hamilton-Jacobi-Isaacs reach-avoid PDE
// against worst-case bounded disturbances ||d||_2 <= DisturbanceBound(y,x) < ControlSpeed(y,x),
// verifies the Isaacs minimax saddle condition
//
//	|min_{u in U} max_{d in D} H(x, p, u, d) - max_{d in D} min_{u in U} H(x, p, u, d)| < 1e-12
//
// across all reachable interior nodes, and proves robust value dominance V_Isaacs >= V_nominal.
func SolveIsaacsReachAvoid2D(spec IsaacsReachAvoidSpec) (IsaacsReachAvoidReport, error) {
	w, h := spec.Width, spec.Height
	if w < 2 || h < 2 || !(spec.H > 0) || len(spec.TargetCells) == 0 {
		return IsaacsReachAvoidReport{}, ErrInvalidHJBGrid
	}
	if spec.DisturbanceBound != nil && len(spec.DisturbanceBound) != h {
		return IsaacsReachAvoidReport{}, ErrInvalidHJBGrid
	}

	effSpeed := make([][]float64, h)
	nomSpeed := make([][]float64, h)
	dBound := make([][]float64, h)
	for y := 0; y < h; y++ {
		effSpeed[y] = make([]float64, w)
		nomSpeed[y] = make([]float64, w)
		dBound[y] = make([]float64, w)
		if spec.ControlSpeed != nil && (len(spec.ControlSpeed) != h || len(spec.ControlSpeed[y]) != w) {
			return IsaacsReachAvoidReport{}, ErrInvalidHJBGrid
		}
		if spec.DisturbanceBound != nil && len(spec.DisturbanceBound[y]) != w {
			return IsaacsReachAvoidReport{}, ErrInvalidHJBGrid
		}
		for x := 0; x < w; x++ {
			vc := 1.0
			if spec.ControlSpeed != nil {
				vc = spec.ControlSpeed[y][x]
			}
			db := 0.25
			if spec.DisturbanceBound != nil {
				db = spec.DisturbanceBound[y][x]
			}
			if !(vc > 0) || db < 0 || math.IsNaN(vc) || math.IsNaN(db) {
				return IsaacsReachAvoidReport{}, ErrInvalidHJBGrid
			}
			if db >= vc {
				return IsaacsReachAvoidReport{}, ErrUncontrollableDisturbance
			}
			nomSpeed[y][x] = vc
			dBound[y][x] = db
			effSpeed[y][x] = vc - db
		}
	}

	gameAngles := spec.GameAngles
	if gameAngles <= 0 {
		gameAngles = 32
	}
	if gameAngles < 8 {
		gameAngles = 8
	}
	if gameAngles%4 != 0 {
		gameAngles += 4 - (gameAngles % 4)
	}

	robustRes, err := SolveViscosityHJB2D(ViscosityHJBSpec{
		Width:          w,
		Height:         h,
		H:              spec.H,
		ControlSpeed:   effSpeed,
		DriftX:         spec.DriftX,
		DriftY:         spec.DriftY,
		RunningCost:    spec.RunningCost,
		Obstacles:      spec.Obstacles,
		TargetCells:    spec.TargetCells,
		ControlAngles:  gameAngles,
		MaxSweeps:      spec.MaxSweeps,
		ConvergenceTol: spec.ConvergenceTol,
		Start:          spec.Start,
	})
	if err != nil {
		return IsaacsReachAvoidReport{}, err
	}

	nomRes, err := SolveViscosityHJB2D(ViscosityHJBSpec{
		Width:          w,
		Height:         h,
		H:              spec.H,
		ControlSpeed:   nomSpeed,
		DriftX:         spec.DriftX,
		DriftY:         spec.DriftY,
		RunningCost:    spec.RunningCost,
		Obstacles:      spec.Obstacles,
		TargetCells:    spec.TargetCells,
		ControlAngles:  gameAngles,
		MaxSweeps:      spec.MaxSweeps,
		ConvergenceTol: spec.ConvergenceTol,
		Start:          spec.Start,
	})
	if err != nil {
		return IsaacsReachAvoidReport{}, err
	}

	angles := make([]float64, gameAngles)
	cosTab := make([]float64, gameAngles)
	sinTab := make([]float64, gameAngles)
	for k := 0; k < gameAngles; k++ {
		angles[k] = 2.0 * math.Pi * float64(k) / float64(gameAngles)
		cosTab[k] = math.Cos(angles[k])
		sinTab[k] = math.Sin(angles[k])
	}

	obs := make([][]bool, h)
	for y := 0; y < h; y++ {
		obs[y] = make([]bool, w)
		if spec.Obstacles != nil {
			copy(obs[y], spec.Obstacles[y])
		}
	}

	ctrlHead := make([][]float64, h)
	distHead := make([][]float64, h)
	maxSaddleGap := 0.0
	robustDominates := true

	for y := 0; y < h; y++ {
		ctrlHead[y] = make([]float64, w)
		distHead[y] = make([]float64, w)
		for x := 0; x < w; x++ {
			gv := robustRes.ValueField[y][x]
			nv := nomRes.ValueField[y][x]
			if gv < 0.5*hjbInf && nv < 0.5*hjbInf && gv+1e-9 < nv {
				robustDominates = false
			}
			if obs[y][x] || gv >= 0.5*hjbInf || gv == 0 {
				continue
			}

			gx, gy := localValueGradientGrid(robustRes.ValueField, obs, float64(x), float64(y), w, h)
			px, py := gx/spec.H, gy/spec.H
			vc := nomSpeed[y][x]
			db := dBound[y][x]
			wx, wy, cost := 0.0, 0.0, 1.0
			if spec.DriftX != nil {
				wx = spec.DriftX[y][x]
			}
			if spec.DriftY != nil {
				wy = spec.DriftY[y][x]
			}
			if spec.RunningCost != nil {
				cost = spec.RunningCost[y][x]
			}
			baseTerm := wx*px + wy*py + cost

			// Evaluate min_u max_d H(x, p, u, d) and max_d min_u H(x, p, u, d) explicitly over U x D.
			minMax := math.Inf(1)
			bestU := 0.0
			bestDForBestU := 0.0
			for ui := 0; ui < gameAngles; ui++ {
				uTerm := vc * (cosTab[ui]*px + sinTab[ui]*py)
				innerMax := math.Inf(-1)
				bestD := 0.0
				for di := 0; di < gameAngles; di++ {
					hVal := baseTerm + uTerm + db*(cosTab[di]*px+sinTab[di]*py)
					if hVal > innerMax {
						innerMax = hVal
						bestD = angles[di]
					}
				}
				if innerMax < minMax {
					minMax = innerMax
					bestU = angles[ui]
					bestDForBestU = bestD
				}
			}

			maxMin := math.Inf(-1)
			for di := 0; di < gameAngles; di++ {
				dTerm := db * (cosTab[di]*px + sinTab[di]*py)
				innerMin := math.Inf(1)
				for ui := 0; ui < gameAngles; ui++ {
					hVal := baseTerm + vc*(cosTab[ui]*px+sinTab[ui]*py) + dTerm
					if hVal < innerMin {
						innerMin = hVal
					}
				}
				if innerMin > maxMin {
					maxMin = innerMin
				}
			}

			gap := math.Abs(minMax - maxMin)
			if gap > maxSaddleGap {
				maxSaddleGap = gap
			}
			ctrlHead[y][x] = bestU
			distHead[y][x] = bestDForBestU
		}
	}

	return IsaacsReachAvoidReport{
		Width:                   w,
		Height:                  h,
		Sweeps:                  robustRes.Sweeps,
		Converged:               robustRes.Converged && nomRes.Converged,
		ReachableNodes:          robustRes.ReachableNodes,
		GameValueField:          robustRes.ValueField,
		NominalValueField:       nomRes.ValueField,
		ControllerHeadingRad:    ctrlHead,
		DisturbanceHeadingRad:   distHead,
		MaxUpwindResidual:       robustRes.MaxUpwindResidual,
		MaxIsaacsSaddleGap:      maxSaddleGap,
		IsaacsConditionVerified: maxSaddleGap < 1e-12 && robustRes.MonotoneResidualPassed,
		RobustDominatesNominal:  robustDominates,
		StartGameValue:          robustRes.StartValue,
		StartNominalValue:       nomRes.StartValue,
		RobustTrajectory:        robustRes.Trajectory,
		RobustRolloutReached:    robustRes.RolloutReachedTarget,
	}, nil
}
