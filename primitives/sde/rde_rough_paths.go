package sde

import (
	"errors"
	"math"
)

// ErrInvalidRDEConfig is returned when RDE vector fields, rough-path drivers, or fractional volatility parameters are invalid.
var ErrInvalidRDEConfig = errors.New("sde: invalid rough differential equation or fractional volatility configuration")

// RDEVectorField evaluates a smooth autonomous vector field V(y) : R^m -> R^m.
type RDEVectorField func(y []float64) []float64

// RoughPathIncrement represents a single geometric rough-path step increment over [t_k, t_{k+1}],
// specified either via (DeltaX, LevyArea) or a pre-computed truncated PathSignature.
type RoughPathIncrement struct {
	DT        float64        `json:"dt"`
	DeltaX    []float64      `json:"delta_x"`
	LevyArea  [][]float64    `json:"levy_area"`
	Signature *PathSignature `json:"signature,omitempty"`
}

// RDEConfig parameterizes a controlled Rough Differential Equation (RDE):
//
//	dY_t = V_0(Y_t) dt + sum_{i=1}^d V_i(Y_t) dX_t^i,    Y_0 = y_0 in R^m,
//
// driven either by a piecewise path DriverPath (lifted via ComputePathSignature over SubIntervals
// or per segment) OR directly by an explicit geometric rough-path stream Increments.
type RDEConfig struct {
	Y0               []float64                                   `json:"y0"`
	Drift            RDEVectorField                              `json:"-"`
	Diffusions       []RDEVectorField                            `json:"-"`
	HorizonT         float64                                     `json:"horizon_t"`
	DriverPath       [][]float64                                 `json:"driver_path,omitempty"`
	SubIntervals     int                                         `json:"sub_intervals"`
	Increments       []RoughPathIncrement                        `json:"increments,omitempty"`
	DavieOrder       int                                         `json:"davie_order"`   // 2 (default) or 3
	LogODEDepth      int                                         `json:"log_ode_depth"` // 2 or 3 (default 3)
	RK4Substeps      int                                         `json:"rk4_substeps"`  // RK4 substeps on s in [0,1] per step (default 8)
	DirectionalDeriv func(fieldIdx int, y, dir []float64) []float64 `json:"-"`
}

// RDEResult summarizes the rough differential equation solution trajectory and total Levy area.
type RDEResult struct {
	Trajectory    [][]float64 `json:"trajectory"`
	TerminalState []float64   `json:"terminal_state"`
	TotalLevyArea [][]float64 `json:"total_levy_area"`
	Steps         int         `json:"steps"`
	Method        string      `json:"method"`
}

type rdeStepSig struct {
	dim int
	s1  []float64 // length dim
	s2  []float64 // length dim*dim
	s3  []float64 // length dim*dim*dim (optional when level >= 3)
}

func prepareRDESteps(cfg RDEConfig, needLevel3 bool) (fields []RDEVectorField, steps []rdeStepSig, baseDim int, totalArea [][]float64, err error) {
	m := len(cfg.Y0)
	d := len(cfg.Diffusions)
	if m < 1 || d < 1 {
		return nil, nil, 0, nil, ErrInvalidRDEConfig
	}
	for _, v := range cfg.Y0 {
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return nil, nil, 0, nil, ErrInvalidRDEConfig
		}
	}
	for _, vf := range cfg.Diffusions {
		if vf == nil {
			return nil, nil, 0, nil, ErrInvalidRDEConfig
		}
	}
	if len(cfg.DriverPath) == 0 && len(cfg.Increments) == 0 {
		return nil, nil, 0, nil, ErrInvalidRDEConfig
	}

	hasDrift := cfg.Drift != nil
	effDim := d
	fields = make([]RDEVectorField, 0, d+1)
	fields = append(fields, cfg.Diffusions...)
	if hasDrift {
		effDim = d + 1
		fields = append(fields, cfg.Drift)
	}

	maxSigLevel := 2
	if needLevel3 {
		maxSigLevel = 3
	}

	totalArea = make([][]float64, d)
	for i := 0; i < d; i++ {
		totalArea[i] = make([]float64, d)
	}
	runX := make([]float64, d)

	accumArea := func(dx []float64, area [][]float64) {
		for i := 0; i < d; i++ {
			for j := 0; j < d; j++ {
				a := 0.0
				if area != nil {
					a = area[i][j]
				}
				totalArea[i][j] += a + 0.5*(runX[i]*dx[j]-runX[j]*dx[i])
			}
		}
		for i := 0; i < d; i++ {
			runX[i] += dx[i]
		}
	}

	if len(cfg.Increments) > 0 {
		steps = make([]rdeStepSig, 0, len(cfg.Increments))
		defaultDT := 0.0
		if hasDrift && cfg.HorizonT > 0 {
			defaultDT = cfg.HorizonT / float64(len(cfg.Increments))
		}
		for _, inc := range cfg.Increments {
			if inc.Signature != nil {
				sig := *inc.Signature
				if sig.Dim != effDim || sig.MaxLevel < 2 {
					return nil, nil, 0, nil, ErrInvalidRDEConfig
				}
				st := rdeStepSig{
					dim: effDim,
					s1:  append([]float64(nil), sig.Levels[1]...),
					s2:  append([]float64(nil), sig.Levels[2]...),
				}
				if needLevel3 {
					if sig.MaxLevel >= 3 {
						st.s3 = append([]float64(nil), sig.Levels[3]...)
					} else {
						st.s3 = minimalLevel3FromS1S2(effDim, st.s1, st.s2)
					}
				}
				accumArea(st.s1[:d], sig.LevyArea)
				steps = append(steps, st)
				continue
			}

			if len(inc.DeltaX) != d {
				return nil, nil, 0, nil, ErrInvalidRDEConfig
			}
			dt := inc.DT
			if hasDrift && dt == 0 && defaultDT > 0 {
				dt = defaultDT
			}
			if dt < 0 || math.IsNaN(dt) || math.IsInf(dt, 0) {
				return nil, nil, 0, nil, ErrInvalidRDEConfig
			}

			dxEff := make([]float64, effDim)
			copy(dxEff, inc.DeltaX)
			if hasDrift {
				dxEff[d] = dt
			}

			areaEff := make([][]float64, effDim)
			for i := 0; i < effDim; i++ {
				areaEff[i] = make([]float64, effDim)
			}
			if len(inc.LevyArea) > 0 {
				if len(inc.LevyArea) != d {
					return nil, nil, 0, nil, ErrInvalidRDEConfig
				}
				for i := 0; i < d; i++ {
					if len(inc.LevyArea[i]) != d {
						return nil, nil, 0, nil, ErrInvalidRDEConfig
					}
					for j := 0; j < d; j++ {
						// Symmetrically project onto skew-symmetric part for safety
						areaEff[i][j] = 0.5 * (inc.LevyArea[i][j] - inc.LevyArea[j][i])
					}
				}
			}

			s2 := make([]float64, effDim*effDim)
			for i := 0; i < effDim; i++ {
				for j := 0; j < effDim; j++ {
					s2[i*effDim+j] = 0.5*dxEff[i]*dxEff[j] + areaEff[i][j]
				}
			}
			st := rdeStepSig{
				dim: effDim,
				s1:  dxEff,
				s2:  s2,
			}
			if needLevel3 {
				st.s3 = minimalLevel3FromDeltaAndArea(effDim, dxEff, areaEff)
			}
			accumArea(inc.DeltaX, areaEff)
			steps = append(steps, st)
		}
		return fields, steps, d, totalArea, nil
	}

	// Lift piecewise-linear DriverPath via ComputePathSignature
	if len(cfg.DriverPath) < 2 {
		return nil, nil, 0, nil, ErrInvalidRDEConfig
	}
	for _, pt := range cfg.DriverPath {
		if len(pt) != d {
			return nil, nil, 0, nil, ErrInvalidRDEConfig
		}
	}
	nSeg := len(cfg.DriverPath) - 1
	numIntervals := cfg.SubIntervals
	if numIntervals <= 0 || numIntervals > nSeg {
		numIntervals = nSeg
	}
	dtFine := 0.0
	if hasDrift && cfg.HorizonT > 0 {
		dtFine = cfg.HorizonT / float64(nSeg)
	}

	steps = make([]rdeStepSig, 0, numIntervals)
	for k := 0; k < numIntervals; k++ {
		iStart := (k * nSeg) / numIntervals
		iEnd := ((k + 1) * nSeg) / numIntervals
		if iEnd <= iStart {
			continue
		}
		subLen := iEnd - iStart + 1
		subPath := make([][]float64, subLen)
		for idx := 0; idx < subLen; idx++ {
			pt := make([]float64, effDim)
			copy(pt, cfg.DriverPath[iStart+idx])
			if hasDrift {
				pt[d] = float64(iStart+idx) * dtFine
			}
			subPath[idx] = pt
		}
		sig, errSig := ComputePathSignature(subPath, maxSigLevel)
		if errSig != nil {
			return nil, nil, 0, nil, errSig
		}
		st := rdeStepSig{
			dim: effDim,
			s1:  sig.Levels[1],
			s2:  sig.Levels[2],
		}
		if needLevel3 {
			st.s3 = sig.Levels[3]
		}
		accumArea(sig.Levels[1][:d], sig.LevyArea)
		steps = append(steps, st)
	}

	return fields, steps, d, totalArea, nil
}

func minimalLevel3FromDeltaAndArea(dim int, dx []float64, area [][]float64) []float64 {
	s3 := make([]float64, dim*dim*dim)
	for i := 0; i < dim; i++ {
		for j := 0; j < dim; j++ {
			aij := area[i][j]
			for k := 0; k < dim; k++ {
				s3[(i*dim+j)*dim+k] = (dx[i]*dx[j]*dx[k])/6.0 + 0.5*(dx[i]*area[j][k]+aij*dx[k])
			}
		}
	}
	return s3
}

func minimalLevel3FromS1S2(dim int, s1, s2 []float64) []float64 {
	area := make([][]float64, dim)
	for i := 0; i < dim; i++ {
		area[i] = make([]float64, dim)
		for j := 0; j < dim; j++ {
			area[i][j] = 0.5 * (s2[i*dim+j] - s2[j*dim+i])
		}
	}
	return minimalLevel3FromDeltaAndArea(dim, s1, area)
}

// evalDirDeriv4Pt computes (DV(y)) * dir via 4th-order Richardson-extrapolated central differences
// (exact on polynomials up to degree 4, ~1e-13 accuracy on general smooth C^inf vector fields).
func evalDirDeriv4Pt(vf RDEVectorField, y, dir []float64, hBase float64) []float64 {
	m := len(y)
	out := make([]float64, m)
	var normSq, yMax float64
	for i := 0; i < m; i++ {
		normSq += dir[i] * dir[i]
		if a := math.Abs(y[i]); a > yMax {
			yMax = a
		}
	}
	if normSq <= 1e-60 {
		return out
	}
	normDir := math.Sqrt(normSq)
	invNorm := 1.0 / normDir
	h := hBase * math.Max(1.0, yMax)

	yp1 := make([]float64, m)
	ym1 := make([]float64, m)
	yp2 := make([]float64, m)
	ym2 := make([]float64, m)
	for i := 0; i < m; i++ {
		ui := dir[i] * invNorm
		yp1[i] = y[i] + h*ui
		ym1[i] = y[i] - h*ui
		yp2[i] = y[i] + 2.0*h*ui
		ym2[i] = y[i] - 2.0*h*ui
	}
	fp1 := vf(yp1)
	fm1 := vf(ym1)
	fp2 := vf(yp2)
	fm2 := vf(ym2)
	scale := normDir / (12.0 * h)
	for i := 0; i < m; i++ {
		out[i] = scale * (8.0*(fp1[i]-fm1[i]) - (fp2[i] - fm2[i]))
	}
	return out
}

// SolveRDEDavie integrates dY_t = V_0(Y_t)dt + sum_{i=1}^d V_i(Y_t) dX_t^i using Davie's
// rough Taylor expansion (Step-2 default, Step-3 when cfg.DavieOrder == 3):
//
//	Y_{t_{k+1}} = Y_{t_k} + sum_i V_i(Y_{t_k}) S^i + sum_{i,j} (DV_j(Y_{t_k}) * V_i(Y_{t_k})) S^{i,j} [+ level 3].
func SolveRDEDavie(cfg RDEConfig) (RDEResult, error) {
	order := cfg.DavieOrder
	if order == 0 {
		order = 2
	}
	if order != 2 && order != 3 {
		return RDEResult{}, ErrInvalidRDEConfig
	}
	fields, steps, _, totalArea, err := prepareRDESteps(cfg, order == 3)
	if err != nil {
		return RDEResult{}, err
	}

	m := len(cfg.Y0)
	effDim := len(fields)
	dirDeriv := func(fIdx int, y, dir []float64) []float64 {
		if cfg.DirectionalDeriv != nil && fIdx < len(cfg.Diffusions) {
			return cfg.DirectionalDeriv(fIdx, y, dir)
		}
		return evalDirDeriv4Pt(fields[fIdx], y, dir, 2e-4)
	}

	traj := make([][]float64, len(steps)+1)
	cur := make([]float64, m)
	copy(cur, cfg.Y0)
	traj[0] = append([]float64(nil), cur...)

	vVals := make([][]float64, effDim)
	combDir := make([]float64, m)

	for stepIdx, st := range steps {
		next := make([]float64, m)
		copy(next, cur)

		for i := 0; i < effDim; i++ {
			vVals[i] = fields[i](cur)
			if len(vVals[i]) != m {
				return RDEResult{}, ErrInvalidRDEConfig
			}
			si := st.s1[i]
			if si != 0 {
				for r := 0; r < m; r++ {
					next[r] += si * vVals[i][r]
				}
			}
		}

		// Level-2 Davie term: sum_j DV_j(cur) * (sum_i S^{i,j} V_i(cur))
		for j := 0; j < effDim; j++ {
			for r := 0; r < m; r++ {
				combDir[r] = 0
			}
			nonZero := false
			for i := 0; i < effDim; i++ {
				sij := st.s2[i*effDim+j]
				if sij == 0 {
					continue
				}
				nonZero = true
				for r := 0; r < m; r++ {
					combDir[r] += sij * vVals[i][r]
				}
			}
			if nonZero {
				dv := dirDeriv(j, cur, combDir)
				for r := 0; r < m; r++ {
					next[r] += dv[r]
				}
			}
		}

		// Optional Level-3 Davie term: sum_{i,j,k} S^{i,j,k} D_{V_i}(DV_k * V_j)(cur)
		if order == 3 && len(st.s3) == effDim*effDim*effDim {
			for j := 0; j < effDim; j++ {
				for k := 0; k < effDim; k++ {
					// Aggregate direction dir_i = sum_i S^{i,j,k} V_i(cur)
					for r := 0; r < m; r++ {
						combDir[r] = 0
					}
					active := false
					for i := 0; i < effDim; i++ {
						sijk := st.s3[(i*effDim+j)*effDim+k]
						if sijk != 0 {
							active = true
							for r := 0; r < m; r++ {
								combDir[r] += sijk * vVals[i][r]
							}
						}
					}
					if !active {
						continue
					}
					jCopy, kCopy := j, k
					dvkVj := func(z []float64) []float64 {
						return dirDeriv(kCopy, z, fields[jCopy](z))
					}
					d3 := evalDirDeriv4Pt(dvkVj, cur, combDir, 2e-3)
					for r := 0; r < m; r++ {
						next[r] += d3[r]
					}
				}
			}
		}

		cur = next
		traj[stepIdx+1] = append([]float64(nil), cur...)
	}

	return RDEResult{
		Trajectory:    traj,
		TerminalState: append([]float64(nil), cur...),
		TotalLevyArea: totalArea,
		Steps:         len(steps),
		Method:        "Davie",
	}, nil
}

// SolveRDELogODE integrates dY_t = V_0(Y_t)dt + sum_{i=1}^d V_i(Y_t) dX_t^i via the Castell-Gaines /
// Lyons Lie-Algebraic Log-ODE method, computing the truncated tensor logarithm log^{(3)} S(X_{t_k, t_{k+1}})
// in the free Lie algebra (levels 1, 2 Levy area Lie brackets [V_i, V_j], and Dynkin-Hall depth-3 brackets
// [[V_i, V_j], V_k]) and integrating du/ds = L_{log S}(u(s)) on s in [0, 1] via 4th-order Runge-Kutta.
func SolveRDELogODE(cfg RDEConfig) (RDEResult, error) {
	depth := cfg.LogODEDepth
	if depth == 0 {
		depth = 3
	}
	if depth != 2 && depth != 3 {
		return RDEResult{}, ErrInvalidRDEConfig
	}
	rkSteps := cfg.RK4Substeps
	if rkSteps <= 0 {
		rkSteps = 8
	}

	fields, steps, _, totalArea, err := prepareRDESteps(cfg, depth == 3)
	if err != nil {
		return RDEResult{}, err
	}

	m := len(cfg.Y0)
	effDim := len(fields)
	dirDeriv := func(fIdx int, y, dir []float64) []float64 {
		if cfg.DirectionalDeriv != nil && fIdx < len(cfg.Diffusions) {
			return cfg.DirectionalDeriv(fIdx, y, dir)
		}
		return evalDirDeriv4Pt(fields[fIdx], y, dir, 2e-4)
	}

	// Lie bracket [V_i, V_j](y) = DV_j(y)*V_i(y) - DV_i(y)*V_j(y)
	evalBracket2 := func(i, j int, y []float64) []float64 {
		vi := fields[i](y)
		vj := fields[j](y)
		dvjVi := dirDeriv(j, y, vi)
		dviVj := dirDeriv(i, y, vj)
		out := make([]float64, m)
		for r := 0; r < m; r++ {
			out[r] = dvjVi[r] - dviVj[r]
		}
		return out
	}

	// Depth-3 Hall Lie bracket [[V_i, V_j], V_k](y) = DV_k(y)*[V_i, V_j](y) - D[V_i, V_j](y)*V_k(y)
	evalBracket3 := func(i, j, k int, y []float64) []float64 {
		bij := evalBracket2(i, j, y)
		vk := fields[k](y)
		dvkBij := dirDeriv(k, y, bij)
		iCopy, jCopy := i, j
		dbijVk := evalDirDeriv4Pt(func(z []float64) []float64 {
			return evalBracket2(iCopy, jCopy, z)
		}, y, vk, 2e-3)
		out := make([]float64, m)
		for r := 0; r < m; r++ {
			out[r] = dvkBij[r] - dbijVk[r]
		}
		return out
	}

	type pairCoeff struct {
		i, j int
		val  float64
	}
	type tripleCoeff struct {
		i, j, k int
		val     float64
	}

	traj := make([][]float64, len(steps)+1)
	cur := make([]float64, m)
	copy(cur, cfg.Y0)
	traj[0] = append([]float64(nil), cur...)

	for stepIdx, st := range steps {
		var active2 []pairCoeff
		for i := 0; i < effDim; i++ {
			for j := i + 1; j < effDim; j++ {
				aij := 0.5 * (st.s2[i*effDim+j] - st.s2[j*effDim+i])
				if math.Abs(aij) > 1e-18 {
					active2 = append(active2, pairCoeff{i: i, j: j, val: aij})
				}
			}
		}

		var active3 []tripleCoeff
		if depth == 3 && len(st.s3) == effDim*effDim*effDim {
			l3 := func(i, j, k int) float64 {
				sijk := st.s3[(i*effDim+j)*effDim+k]
				return sijk - 0.5*(st.s1[i]*st.s2[j*effDim+k]+st.s2[i*effDim+j]*st.s1[k]) +
					(st.s1[i]*st.s1[j]*st.s1[k])/3.0
			}
			for i := 0; i < effDim; i++ {
				for j := i + 1; j < effDim; j++ {
					for k := 0; k < effDim; k++ {
						h := (l3(i, j, k) - l3(j, i, k)) / 3.0
						if math.Abs(h) > 1e-18 {
							active3 = append(active3, tripleCoeff{i: i, j: j, k: k, val: h})
						}
					}
				}
			}
		}

		evalLogField := func(u []float64) []float64 {
			res := make([]float64, m)
			for i := 0; i < effDim; i++ {
				ci := st.s1[i]
				if ci == 0 {
					continue
				}
				vi := fields[i](u)
				for r := 0; r < m; r++ {
					res[r] += ci * vi[r]
				}
			}
			for _, p2 := range active2 {
				b2 := evalBracket2(p2.i, p2.j, u)
				for r := 0; r < m; r++ {
					res[r] += p2.val * b2[r]
				}
			}
			for _, p3 := range active3 {
				b3 := evalBracket3(p3.i, p3.j, p3.k, u)
				for r := 0; r < m; r++ {
					res[r] += p3.val * b3[r]
				}
			}
			return res
		}

		// Integrate du/ds = evalLogField(u) on s in [0, 1] via classical 4-stage RK4
		hRK := 1.0 / float64(rkSteps)
		u := make([]float64, m)
		copy(u, cur)
		tmp := make([]float64, m)
		for sub := 0; sub < rkSteps; sub++ {
			k1 := evalLogField(u)
			for r := 0; r < m; r++ {
				tmp[r] = u[r] + 0.5*hRK*k1[r]
			}
			k2 := evalLogField(tmp)
			for r := 0; r < m; r++ {
				tmp[r] = u[r] + 0.5*hRK*k2[r]
			}
			k3 := evalLogField(tmp)
			for r := 0; r < m; r++ {
				tmp[r] = u[r] + hRK*k3[r]
			}
			k4 := evalLogField(tmp)
			for r := 0; r < m; r++ {
				u[r] += (hRK / 6.0) * (k1[r] + 2.0*k2[r] + 2.0*k3[r] + k4[r])
			}
		}
		cur = u
		traj[stepIdx+1] = append([]float64(nil), cur...)
	}

	return RDEResult{
		Trajectory:    traj,
		TerminalState: append([]float64(nil), cur...),
		TotalLevyArea: totalArea,
		Steps:         len(steps),
		Method:        "LogODE",
	}, nil
}

// ============================================================================
// Wong-Zakai / Lyons Pure-Levy-Area Geometric Limit Theorem Verification
// ============================================================================

// PureLevyAreaConvergenceReport certifies Lyons' Universal Limit Theorem and Wong-Zakai pure-area
// Lie-bracket convergence on both the step-2 Heisenberg group (R^3) and a nonlinear non-nilpotent
// rotation/shear system (R^2).
type PureLevyAreaConvergenceReport struct {
	HeisenbergExactY3           float64   `json:"heisenberg_exact_y3"`
	HeisenbergNaiveEulerY3      float64   `json:"heisenberg_naive_euler_y3"`
	HeisenbergNaiveEulerErr     float64   `json:"heisenberg_naive_euler_err"`
	HeisenbergPureAreaDavieErr  float64   `json:"heisenberg_pure_area_davie_err"`
	HeisenbergPureAreaLogODEErr float64   `json:"heisenberg_pure_area_log_ode_err"`
	HeisenbergOscLevyArea       float64   `json:"heisenberg_osc_levy_area"`
	HeisenbergOscDavieErr       float64   `json:"heisenberg_osc_davie_err"`
	HeisenbergOscLogODEErr      float64   `json:"heisenberg_osc_log_ode_err"`
	NonlinearExactTerminal      []float64 `json:"nonlinear_exact_terminal"`
	NonlinearNaiveEulerErr      float64   `json:"nonlinear_naive_euler_err"`
	NonlinearPureAreaLogODEErr  float64   `json:"nonlinear_pure_area_log_ode_err"`
	NonlinearPureAreaDavieErr   float64   `json:"nonlinear_pure_area_davie_err"`
	NonlinearOscErrorsByN       []float64 `json:"nonlinear_osc_errors_by_n"`
	NonlinearOscConverging      bool      `json:"nonlinear_osc_converging"`
	Certified                   bool      `json:"certified"`
}

// VerifyPureLevyAreaRDEConvergence proves empirically and algebraically that:
//  1. On the Heisenberg group R^3 (V_1(y) = (1, 0, -y_2/2), V_2(y) = (0, 1, y_1/2), [V_1, V_2] = (0, 0, 1)),
//     naive Euler using only Delta X = 0 predicts zero vertical displacement (error = pi), whereas both
//     SolveRDEDavie and SolveRDELogODE achieve < 1e-12 error on the pure-area rough path (Delta X = 0, A^{1,2} = pi)
//     and < 1e-4 error on the oscillating zero-net-displacement loops X^{(n)}_t = n^{-1/2}(cos(2 pi n t)-1, sin(2 pi n t)).
//  2. On the nonlinear non-nilpotent rotation/shear pair on R^2 (V_1(y) = (1, 0), V_2(y) = (-y_1 y_2, y_1^2 / 2),
//     where [V_1, V_2](y) = (-y_2, y_1) with infinitely many non-zero higher Lie brackets), SolveRDELogODE
//     recovers the exact Lie-flow terminal state (-1, 0) = (cos pi, sin pi) from y_0 = (1, 0) to < 1e-12
//     under pure Levy area A^{1,2} = pi, and converges monotonically as n -> inf on X^{(n)}_t while naive Euler fails O(1).
func VerifyPureLevyAreaRDEConvergence() (PureLevyAreaConvergenceReport, error) {
	// 1. Heisenberg Group on R^3: [V_1, V_2](y) = (0, 0, 1)
	heisV1 := func(y []float64) []float64 { return []float64{1.0, 0.0, -0.5 * y[1]} }
	heisV2 := func(y []float64) []float64 { return []float64{0.0, 1.0, 0.5 * y[0]} }
	heisY0 := []float64{0.0, 0.0, 0.0}

	pureAreaSingle := []RoughPathIncrement{
		{
			DeltaX:   []float64{0.0, 0.0},
			LevyArea: [][]float64{{0.0, math.Pi}, {-math.Pi, 0.0}},
		},
	}

	// Naive 1-step Euler using only DeltaX = (0, 0)
	naiveHeisY3 := heisY0[2] + heisV1(heisY0)[2]*0.0 + heisV2(heisY0)[2]*0.0
	naiveHeisErr := math.Abs(naiveHeisY3 - math.Pi)

	resHeisPureDavie, err := SolveRDEDavie(RDEConfig{
		Y0:         heisY0,
		Diffusions: []RDEVectorField{heisV1, heisV2},
		Increments: pureAreaSingle,
	})
	if err != nil {
		return PureLevyAreaConvergenceReport{}, err
	}
	resHeisPureLog, err := SolveRDELogODE(RDEConfig{
		Y0:         heisY0,
		Diffusions: []RDEVectorField{heisV1, heisV2},
		Increments: pureAreaSingle,
	})
	if err != nil {
		return PureLevyAreaConvergenceReport{}, err
	}
	errHeisPureDavie := math.Abs(resHeisPureDavie.TerminalState[2] - math.Pi)
	errHeisPureLog := math.Abs(resHeisPureLog.TerminalState[2] - math.Pi)

	// Oscillating zero-net-displacement path X^{(n)}_t = (1/sqrt(n)) * (cos(2 pi n t) - 1, sin(2 pi n t))
	buildOscPath := func(nLoops, ptsPerLoop int) [][]float64 {
		totalSteps := nLoops * ptsPerLoop
		invSqrtN := 1.0 / math.Sqrt(float64(nLoops))
		p := make([][]float64, totalSteps+1)
		for k := 0; k <= totalSteps; k++ {
			ang := 2.0 * math.Pi * float64(k) / float64(ptsPerLoop)
			p[k] = []float64{
				invSqrtN * (math.Cos(ang) - 1.0),
				invSqrtN * math.Sin(ang),
			}
		}
		// Pin exact periodic loop closure at t = 1
		p[totalSteps][0] = 0.0
		p[totalSteps][1] = 0.0
		return p
	}

	const nOscHeis = 16
	const ptsPerLoopHeis = 600 // polygon inscribed area error = pi * 2*pi^2 / (3 * 600^2) ~= 5.73e-5 < 1e-4
	oscPathHeis := buildOscPath(nOscHeis, ptsPerLoopHeis)

	resHeisOscDavie, err := SolveRDEDavie(RDEConfig{
		Y0:           heisY0,
		Diffusions:   []RDEVectorField{heisV1, heisV2},
		DriverPath:   oscPathHeis,
		SubIntervals: nOscHeis, // Each coarse interval has DeltaX == (0, 0) and pure Levy area pi/nOscHeis!
	})
	if err != nil {
		return PureLevyAreaConvergenceReport{}, err
	}
	resHeisOscLog, err := SolveRDELogODE(RDEConfig{
		Y0:           heisY0,
		Diffusions:   []RDEVectorField{heisV1, heisV2},
		DriverPath:   oscPathHeis,
		SubIntervals: nOscHeis,
	})
	if err != nil {
		return PureLevyAreaConvergenceReport{}, err
	}
	errHeisOscDavie := math.Abs(resHeisOscDavie.TerminalState[2] - math.Pi)
	errHeisOscLog := math.Abs(resHeisOscLog.TerminalState[2] - math.Pi)

	// 2. Nonlinear Non-Nilpotent Rotation/Shear Pair on R^2:
	// V_1(y) = (1, 0), V_2(y) = (-y_1 y_2, 0.5 y_1^2) => [V_1, V_2](y) = (-y_2, y_1) (rotation!).
	// Driven from y_0 = (1, 0) by pure Levy area A^{1,2} = pi => exact terminal state (cos pi, sin pi) = (-1, 0).
	nlV1 := func(y []float64) []float64 { return []float64{1.0, 0.0} }
	nlV2 := func(y []float64) []float64 { return []float64{-y[0] * y[1], 0.5 * y[0] * y[0]} }
	nlY0 := []float64{1.0, 0.0}
	nlExact := []float64{-1.0, 0.0}

	// Naive Euler predicts y_0 = (1, 0), L2 error == 2.0!
	naiveNLErr := math.Hypot(nlY0[0]-nlExact[0], nlY0[1]-nlExact[1])

	const pureStepsLog = 32
	pureStreamLog := make([]RoughPathIncrement, pureStepsLog)
	dA := math.Pi / float64(pureStepsLog)
	for k := 0; k < pureStepsLog; k++ {
		pureStreamLog[k] = RoughPathIncrement{
			DeltaX:   []float64{0.0, 0.0},
			LevyArea: [][]float64{{0.0, dA}, {-dA, 0.0}},
		}
	}
	resNLPureLog, err := SolveRDELogODE(RDEConfig{
		Y0:          nlY0,
		Diffusions:  []RDEVectorField{nlV1, nlV2},
		Increments:  pureStreamLog,
		RK4Substeps: 48,
	})
	if err != nil {
		return PureLevyAreaConvergenceReport{}, err
	}
	errNLPureLog := math.Hypot(resNLPureLog.TerminalState[0]-nlExact[0], resNLPureLog.TerminalState[1]-nlExact[1])

	// Also check fine pure-area stream with Davie (converges at O(1/K) on pure-area flow)
	const pureStepsDavie = 2048
	pureStreamDavie := make([]RoughPathIncrement, pureStepsDavie)
	dADavie := math.Pi / float64(pureStepsDavie)
	for k := 0; k < pureStepsDavie; k++ {
		pureStreamDavie[k] = RoughPathIncrement{
			DeltaX:   []float64{0.0, 0.0},
			LevyArea: [][]float64{{0.0, dADavie}, {-dADavie, 0.0}},
		}
	}
	resNLPureDavie, err := SolveRDEDavie(RDEConfig{
		Y0:         nlY0,
		Diffusions: []RDEVectorField{nlV1, nlV2},
		Increments: pureStreamDavie,
	})
	if err != nil {
		return PureLevyAreaConvergenceReport{}, err
	}
	errNLPureDavie := math.Hypot(resNLPureDavie.TerminalState[0]-nlExact[0], resNLPureDavie.TerminalState[1]-nlExact[1])

	// Verify Wong-Zakai convergence on X^{(n)}_t as n grows: n = 16 -> 64 -> 256 (error ~ O(n^{-1/2}))
	nSeq := []int{16, 64, 256}
	oscErrs := make([]float64, len(nSeq))
	for idx, nVal := range nSeq {
		oscP := buildOscPath(nVal, 64)
		resOsc, errOsc := SolveRDELogODE(RDEConfig{
			Y0:           nlY0,
			Diffusions:   []RDEVectorField{nlV1, nlV2},
			DriverPath:   oscP,
			SubIntervals: 4 * nVal,
			RK4Substeps:  4,
		})
		if errOsc != nil {
			return PureLevyAreaConvergenceReport{}, errOsc
		}
		oscErrs[idx] = math.Hypot(resOsc.TerminalState[0]-nlExact[0], resOsc.TerminalState[1]-nlExact[1])
	}
	nlConverging := oscErrs[2] < oscErrs[1] && oscErrs[1] < oscErrs[0] && oscErrs[2] < 0.25

	certified := naiveHeisErr > 3.14 &&
		errHeisPureDavie < 1e-12 &&
		errHeisPureLog < 1e-12 &&
		errHeisOscDavie < 1e-4 &&
		errHeisOscLog < 1e-4 &&
		naiveNLErr > 1.99 &&
		errNLPureLog < 1e-12 &&
		nlConverging

	return PureLevyAreaConvergenceReport{
		HeisenbergExactY3:           math.Pi,
		HeisenbergNaiveEulerY3:      naiveHeisY3,
		HeisenbergNaiveEulerErr:     naiveHeisErr,
		HeisenbergPureAreaDavieErr:  errHeisPureDavie,
		HeisenbergPureAreaLogODEErr: errHeisPureLog,
		HeisenbergOscLevyArea:       resHeisOscLog.TotalLevyArea[0][1],
		HeisenbergOscDavieErr:       errHeisOscDavie,
		HeisenbergOscLogODEErr:      errHeisOscLog,
		NonlinearExactTerminal:      nlExact,
		NonlinearNaiveEulerErr:      naiveNLErr,
		NonlinearPureAreaLogODEErr:  errNLPureLog,
		NonlinearPureAreaDavieErr:   errNLPureDavie,
		NonlinearOscErrorsByN:       oscErrs,
		NonlinearOscConverging:      nlConverging,
		Certified:                   certified,
	}, nil
}

// ============================================================================
// Exact Cholesky Fractional Brownian Motion & Bayer-Friz-Gatheral Rough Bergomi
// ============================================================================

// FractionalBMResult summarizes simulated Fractional Brownian Motion paths B^H_t and variogram diagnostics.
type FractionalBMResult struct {
	Hurst                     float64     `json:"hurst"`
	Horizon                   float64     `json:"horizon"`
	Times                     []float64   `json:"times"`
	Paths                     [][]float64 `json:"paths"`
	TerminalVarianceEmpirical float64     `json:"terminal_variance_empirical"`
	TerminalVarianceExact     float64     `json:"terminal_variance_exact"`
	StepVariogramEmpirical    float64     `json:"step_variogram_empirical"`
	StepVariogramExact        float64     `json:"step_variogram_exact"`
	Lag2VariogramEmpirical    float64     `json:"lag2_variogram_empirical"`
	Lag2VariogramExact        float64     `json:"lag2_variogram_exact"`
	EmpiricalHurstExponent    float64     `json:"empirical_hurst_exponent"`
}

// SimulateFractionalBrownianMotion simulates exact Gaussian Fractional Brownian Motion paths B^H_t
// on t_k = k * (horizon / steps) for any Hurst exponent H in [0.05, 0.95] via exact Cholesky
// decomposition of the Mandelbrot-Van Ness covariance kernel R_H(s, t) = 0.5 * (s^{2H} + t^{2H} - |t - s|^{2H}).
func SimulateFractionalBrownianMotion(hurst, horizon float64, steps, numPaths int, seed uint64) (FractionalBMResult, error) {
	if hurst < 0.05 || hurst > 0.95 || horizon <= 0 || steps < 2 || numPaths < 1 ||
		math.IsNaN(hurst) || math.IsNaN(horizon) {
		return FractionalBMResult{}, ErrInvalidRDEConfig
	}
	dt := horizon / float64(steps)
	twoH := 2.0 * hurst

	times := make([]float64, steps+1)
	powT := make([]float64, steps+1)
	for k := 1; k <= steps; k++ {
		t := float64(k) * dt
		times[k] = t
		powT[k] = math.Pow(t, twoH)
	}

	// Exact Cholesky factorization of R_H(t_i, t_j) for i, j = 1..steps
	lChol := make([]float64, steps*steps)
	for i := 0; i < steps; i++ {
		rowI := i * steps
		for j := 0; j <= i; j++ {
			var cov float64
			if i == j {
				cov = powT[i+1]
			} else {
				cov = 0.5 * (powT[i+1] + powT[j+1] - powT[i-j])
			}
			sum := cov
			rowJ := j * steps
			for k := 0; k < j; k++ {
				sum -= lChol[rowI+k] * lChol[rowJ+k]
			}
			if i == j {
				if sum <= 0 {
					return FractionalBMResult{}, ErrInvalidRDEConfig
				}
				lChol[rowI+i] = math.Sqrt(sum)
			} else {
				lChol[rowI+j] = sum / lChol[rowJ+j]
			}
		}
	}

	rng := NewBoxMullerPRNG(seed)
	paths := make([][]float64, numPaths)
	z := make([]float64, steps)

	var sumTermSq, sumVar1, sumVar2 float64
	var cntVar1, cntVar2 int

	for p := 0; p < numPaths; p++ {
		for k := 0; k < steps; k++ {
			z[k] = rng.NextNormal()
		}
		path := make([]float64, steps+1)
		for i := 0; i < steps; i++ {
			var acc float64
			rowI := i * steps
			for j := 0; j <= i; j++ {
				acc += lChol[rowI+j] * z[j]
			}
			path[i+1] = acc
		}
		paths[p] = path
		sumTermSq += path[steps] * path[steps]

		for k := 0; k < steps; k++ {
			d1 := path[k+1] - path[k]
			sumVar1 += d1 * d1
			cntVar1++
		}
		for k := 0; k+2 <= steps; k++ {
			d2 := path[k+2] - path[k]
			sumVar2 += d2 * d2
			cntVar2++
		}
	}

	termVarEmp := sumTermSq / float64(numPaths)
	v1Emp := sumVar1 / float64(cntVar1)
	v2Emp := sumVar2 / float64(cntVar2)
	empH := 0.5 * math.Log2(math.Max(v2Emp, 1e-30)/math.Max(v1Emp, 1e-30))

	return FractionalBMResult{
		Hurst:                     hurst,
		Horizon:                   horizon,
		Times:                     times,
		Paths:                     paths,
		TerminalVarianceEmpirical: termVarEmp,
		TerminalVarianceExact:     math.Pow(horizon, twoH),
		StepVariogramEmpirical:    v1Emp,
		StepVariogramExact:        math.Pow(dt, twoH),
		Lag2VariogramEmpirical:    v2Emp,
		Lag2VariogramExact:        math.Pow(2.0*dt, twoH),
		EmpiricalHurstExponent:    empH,
	}, nil
}

// RoughBergomiParams specifies Bayer, Friz & Gatheral's (2016) Rough Bergomi (rBergomi) model:
//
//	dS_t / S_t = r dt + sqrt(V_t) (rho dW_t + sqrt(1 - rho^2) dW_t^perp),
//	V_t = V0 * exp(Eta * W_tilde^H_t - 0.5 * Eta^2 * t^{2H}),
//	W_tilde^H_t = sqrt(2H) * int_0^t (t - s)^{H - 1/2} dW_s,    H in [0.05, 0.95].
type RoughBergomiParams struct {
	Spot     float64 `json:"spot"`
	Strike   float64 `json:"strike"`
	Rate     float64 `json:"rate"`
	Maturity float64 `json:"maturity"`
	V0       float64 `json:"v0"`    // flat initial forward variance xi_0(t) = V0 > 0
	Eta      float64 `json:"eta"`   // vol-of-vol > 0
	Rho      float64 `json:"rho"`   // spot-vol correlation in (-1, 1)
	Hurst    float64 `json:"hurst"` // Hurst roughness parameter H in [0.05, 0.95] (typical ~0.14)
}

// RoughBergomiResult reports variance-reduced rBergomi European option prices, Black-Scholes implied
// volatility, and Common-Random-Numbers short-dated ATM implied-volatility skew d(sigma_imp)/dk|_{k=0}.
type RoughBergomiResult struct {
	CallPrice           float64 `json:"call_price"`
	PutPrice            float64 `json:"put_price"`
	StandardError       float64 `json:"standard_error"`
	ImpliedVol          float64 `json:"implied_vol"`
	ATMImpliedVol       float64 `json:"atm_implied_vol"`
	ATMSkew             float64 `json:"atm_skew"`
	ForwardVarianceMean float64 `json:"forward_variance_mean"`
	MartingaleSpotMean  float64 `json:"martingale_spot_mean"`
	Paths               int     `json:"paths"`
	Steps               int     `json:"steps"`
}

// 16-point Gauss-Legendre nodes and weights on [-1, 1] for exact Volterra kernel covariance integration.
var gl16Nodes = [16]float64{
	-0.9894009349916499, -0.9445750230732326, -0.8656312023878318, -0.7554044083550030,
	-0.6178762444026438, -0.4580167776572274, -0.2816035507792589, -0.0950125098376374,
	0.0950125098376374, 0.2816035507792589, 0.4580167776572274, 0.6178762444026438,
	0.7554044083550030, 0.8656312023878318, 0.9445750230732326, 0.9894009349916499,
}

var gl16Weights = [16]float64{
	0.0271524594117541, 0.0622535239386479, 0.0951585116824928, 0.1246289712555339,
	0.1495959888165767, 0.1691565193950025, 0.1826034150449236, 0.1894506104550685,
	0.1894506104550685, 0.1826034150449236, 0.1691565193950025, 0.1495959888165767,
	0.1246289712555339, 0.0951585116824928, 0.0622535239386479, 0.0271524594117541,
}

// volterraRLAutoCov computes Cov(W_tilde^H_u, W_tilde^H_v) for 0 < u <= v to ~1e-15 precision
// via the singularity-free polynomial change of variables 1 - x = tau^{10} integrated by 4-panel GL16.
func volterraRLAutoCov(u, v, hurst float64) float64 {
	if u <= 0 || v <= 0 {
		return 0
	}
	if u > v {
		u, v = v, u
	}
	if math.Abs(u-v) <= 1e-15*v {
		return math.Pow(u, 2.0*hurst)
	}
	if math.Abs(hurst-0.5) <= 1e-14 {
		return u
	}
	gamma := u / v
	oneMinusG := 1.0 - gamma
	expTau := 10.0*hurst + 4.0
	expKer := hurst - 0.5

	const panels = 4
	var integral float64
	for p := 0; p < panels; p++ {
		a := float64(p) / float64(panels)
		b := float64(p+1) / float64(panels)
		mid := 0.5 * (a + b)
		half := 0.5 * (b - a)
		for q := 0; q < 16; q++ {
			tau := mid + half*gl16Nodes[q]
			tau2 := tau * tau
			tau4 := tau2 * tau2
			tau10 := tau4 * tau4 * tau2
			baseKer := math.Max(1e-300, oneMinusG+gamma*tau10)
			val := math.Pow(tau, expTau) * math.Pow(baseKer, expKer)
			integral += half * gl16Weights[q] * val
		}
	}
	return math.Pow(u, hurst+0.5) * math.Pow(v, hurst-0.5) * (20.0 * hurst * integral)
}

// ImpliedVolatilityCall inverts the Black-Scholes Call pricing formula to recover implied volatility sigma > 0
// to < 1e-13 accuracy via bracketed Vega-safeguarded Newton-Halley iteration.
func ImpliedVolatilityCall(callPrice, spot, strike, rate, maturity float64) (float64, error) {
	if spot <= 0 || strike <= 0 || maturity <= 0 || math.IsNaN(callPrice) {
		return 0, ErrInvalidRDEConfig
	}
	discK := strike * math.Exp(-rate*maturity)
	intrinsic := math.Max(0, spot-discK)
	if callPrice <= intrinsic+1e-14 {
		if callPrice < intrinsic-1e-10 {
			return 0, ErrInvalidRDEConfig
		}
		return 0, nil
	}
	if callPrice >= spot-1e-12 {
		return 0, ErrInvalidRDEConfig
	}

	sqrtT := math.Sqrt(maturity)
	logFK := math.Log(spot / discK)
	sigma := math.Sqrt(2.0*math.Abs(logFK)/maturity + 0.04)
	lo, hi := 1e-6, 8.0
	for {
		bsHi, err := BlackScholesAnalytical(spot, strike, rate, hi, maturity)
		if err == nil && bsHi.CallPrice >= callPrice {
			break
		}
		hi *= 2.0
		if hi > 128.0 {
			return 0, ErrInvalidRDEConfig
		}
	}
	if sigma <= lo || sigma >= hi {
		sigma = 0.5 * (lo + hi)
	}

	for it := 0; it < 64; it++ {
		bs, err := BlackScholesAnalytical(spot, strike, rate, sigma, maturity)
		if err != nil {
			sigma = 0.5 * (lo + hi)
			continue
		}
		diff := bs.CallPrice - callPrice
		if math.Abs(diff) <= 1e-14*math.Max(1.0, spot) {
			return sigma, nil
		}
		if diff > 0 {
			hi = sigma
		} else {
			lo = sigma
		}
		if bs.Vega > 1e-14*spot*sqrtT {
			cand := sigma - diff/bs.Vega
			if cand > lo && cand < hi {
				sigma = cand
				continue
			}
		}
		sigma = 0.5 * (lo + hi)
		if hi-lo <= 1e-14*sigma {
			break
		}
	}
	return sigma, nil
}

// PriceRoughBergomiCall prices European Call and Put options under the Bayer-Friz-Gatheral (2016)
// Rough Bergomi model using exact Block-Schur Cholesky simulation of (Delta W, W_tilde^H),
// Antithetic Variates (+Z, -Z), Romano-Touzi (1997) conditional Black-Scholes integration over W^perp,
// and an unbiased predictable martingale control variate preserving exact pathwise Put-Call parity.
func PriceRoughBergomiCall(p RoughBergomiParams, steps, numPairs int, seed uint64) (RoughBergomiResult, error) {
	if p.Spot <= 0 || p.Strike <= 0 || p.Maturity <= 0 || p.V0 <= 0 || p.Eta <= 0 ||
		p.Rho <= -1.0 || p.Rho >= 1.0 || p.Hurst < 0.05 || p.Hurst > 0.95 ||
		steps < 2 || numPairs < 1 {
		return RoughBergomiResult{}, ErrInvalidRDEConfig
	}

	dt := p.Maturity / float64(steps)
	sqrtDT := math.Sqrt(dt)
	nVol := steps - 1 // W_tilde^H needed at t_1, ..., t_{steps-1} (since V_0 at t_0 = 0 is deterministic)

	// Cross-projection matrix A (nVol x steps): W_hat^H_{t_k} = sum_{i=0}^{k-1} A[k-1, i] Z1[i]
	projA := make([]float64, nVol*steps)
	pref := math.Sqrt(2.0*p.Hurst) / ((p.Hurst + 0.5) * sqrtDT)
	expCross := p.Hurst + 0.5
	times := make([]float64, steps)
	varDrift := make([]float64, steps)
	for k := 1; k < steps; k++ {
		tk := float64(k) * dt
		times[k] = tk
		varDrift[k] = 0.5 * p.Eta * p.Eta * math.Pow(tk, 2.0*p.Hurst)
		for i := 0; i < k; i++ {
			rem := math.Max(0, float64(k-i)*dt)
			var nextTerm float64
			if i+1 < k {
				nextTerm = math.Pow(math.Max(0, float64(k-i-1)*dt), expCross)
			}
			projA[(k-1)*steps+i] = pref * (math.Pow(rem, expCross) - nextTerm)
		}
	}

	// Schur-complement covariance S (nVol x nVol) of residual W_tilde^H - W_hat^H
	// S == 0 identically when H == 0.5 (handled seamlessly without singularity!)
	lSchur := make([]float64, nVol*nVol)
	isPureMarkov := math.Abs(p.Hurst-0.5) <= 1e-13
	if !isPureMarkov {
		schur := make([]float64, nVol*nVol)
		for j := 1; j <= nVol; j++ {
			for k := 1; k <= j; k++ {
				covJK := volterraRLAutoCov(times[k], times[j], p.Hurst)
				var dotProj float64
				for i := 0; i < k; i++ {
					dotProj += projA[(j-1)*steps+i] * projA[(k-1)*steps+i]
				}
				val := covJK - dotProj
				schur[(j-1)*nVol+(k-1)] = val
				schur[(k-1)*nVol+(j-1)] = val
			}
		}
		for i := 0; i < nVol; i++ {
			rowI := i * nVol
			for j := 0; j <= i; j++ {
				sum := schur[rowI+j]
				rowJ := j * nVol
				for k := 0; k < j; k++ {
					sum -= lSchur[rowI+k] * lSchur[rowJ+k]
				}
				if i == j {
					if sum > 1e-15 {
						lSchur[rowI+i] = math.Sqrt(sum)
					}
				} else if lSchur[rowJ+j] > 1e-15 {
					lSchur[rowI+j] = sum / lSchur[rowJ+j]
				}
			}
		}
	}

	// Deterministic unbiased Black-Scholes Delta control-variate weights for target strike & ATM skew strikes
	baseVol := math.Sqrt(p.V0)
	fwd0 := p.Spot * math.Exp(p.Rate*p.Maturity)
	const dkSkew = 0.01
	kATM := fwd0
	kMinus := fwd0 * math.Exp(-dkSkew)
	kPlus := fwd0 * math.Exp(+dkSkew)

	bsRef, _ := BlackScholesAnalytical(p.Spot, p.Strike, p.Rate, baseVol, p.Maturity)
	bsATMRef, _ := BlackScholesAnalytical(p.Spot, kATM, p.Rate, baseVol, p.Maturity)
	bsMinRef, _ := BlackScholesAnalytical(p.Spot, kMinus, p.Rate, baseVol, p.Maturity)
	bsPlsRef, _ := BlackScholesAnalytical(p.Spot, kPlus, p.Rate, baseVol, p.Maturity)

	betaCall := bsRef.CallDelta
	betaPut := bsRef.PutDelta // == betaCall - 1, preserving exact pathwise Put-Call Parity!
	betaATM := bsATMRef.CallDelta
	betaMin := bsMinRef.CallDelta
	betaPls := bsPlsRef.CallDelta

	oneMinusRhoSq := 1.0 - p.Rho*p.Rho
	discStrike := p.Strike * math.Exp(-p.Rate*p.Maturity)
	discATM := kATM * math.Exp(-p.Rate*p.Maturity)
	discMin := kMinus * math.Exp(-p.Rate*p.Maturity)
	discPls := kPlus * math.Exp(-p.Rate*p.Maturity)
	sqrtMat := math.Sqrt(p.Maturity)

	evalBSFastCall := func(sCond, kStrike, discK, sigSqrtT float64) float64 {
		if sigSqrtT <= 1e-15 {
			return math.Max(0, sCond-discK)
		}
		d1 := (math.Log(sCond/discK) + 0.5*sigSqrtT*sigSqrtT) / sigSqrtT
		d2 := d1 - sigSqrtT
		return sCond*normCDF(d1) - discK*normCDF(d2)
	}

	rng := NewBoxMullerPRNG(seed)
	z1 := make([]float64, steps)
	z2 := make([]float64, nVol)

	evalOnePath := func(sign float64) (callCV, putCV, atmCV, minCV, plsCV, qNorm, sCond float64) {
		qInt := p.V0 * dt
		iPar := math.Sqrt(p.V0) * (sign * z1[0] * sqrtDT)

		for k := 1; k < steps; k++ {
			rowA := (k - 1) * steps
			var wTilde float64
			for i := 0; i < k; i++ {
				wTilde += projA[rowA+i] * (sign * z1[i])
			}
			if !isPureMarkov {
				rowS := (k - 1) * nVol
				for j := 0; j < k; j++ {
					wTilde += lSchur[rowS+j] * (sign * z2[j])
				}
			}
			vk := p.V0 * math.Exp(p.Eta*wTilde-varDrift[k])
			qInt += vk * dt
			iPar += math.Sqrt(vk) * (sign * z1[k] * sqrtDT)
		}

		sCond = p.Spot * math.Exp(p.Rho*iPar-0.5*p.Rho*p.Rho*qInt)
		sigSqrtT := math.Sqrt(oneMinusRhoSq * qInt)
		martDiff := sCond - p.Spot

		rawCall := evalBSFastCall(sCond, p.Strike, discStrike, sigSqrtT)
		rawPut := rawCall - sCond + discStrike

		callCV = rawCall - betaCall*martDiff
		putCV = rawPut - betaPut*martDiff
		atmCV = evalBSFastCall(sCond, kATM, discATM, sigSqrtT) - betaATM*martDiff
		minCV = evalBSFastCall(sCond, kMinus, discMin, sigSqrtT) - betaMin*martDiff
		plsCV = evalBSFastCall(sCond, kPlus, discPls, sigSqrtT) - betaPls*martDiff
		qNorm = qInt / p.Maturity
		return
	}

	var sumCall, sumCallSq, sumPut float64
	var sumATM, sumMin, sumPls float64
	var sumQ, sumSCond float64
	_ = sqrtMat

	for pair := 0; pair < numPairs; pair++ {
		for i := 0; i < steps; i++ {
			z1[i] = rng.NextNormal()
		}
		if !isPureMarkov {
			for j := 0; j < nVol; j++ {
				z2[j] = rng.NextNormal()
			}
		}
		cP, pP, aP, mP, plP, qP, sP := evalOnePath(+1.0)
		cM, pM, aM, mM, plM, qM, sM := evalOnePath(-1.0)

		pairCall := 0.5 * (cP + cM)
		sumCall += pairCall
		sumCallSq += pairCall * pairCall
		sumPut += 0.5 * (pP + pM)
		sumATM += 0.5 * (aP + aM)
		sumMin += 0.5 * (mP + mM)
		sumPls += 0.5 * (plP + plM)
		sumQ += 0.5 * (qP + qM)
		sumSCond += 0.5 * (sP + sM)
	}

	nf := float64(numPairs)
	meanCall := sumCall / nf
	meanPut := sumPut / nf
	variance := math.Max(0, sumCallSq/nf-meanCall*meanCall)
	stdErr := math.Sqrt(variance / nf)

	impVol, _ := ImpliedVolatilityCall(meanCall, p.Spot, p.Strike, p.Rate, p.Maturity)
	atmIV, _ := ImpliedVolatilityCall(sumATM/nf, p.Spot, kATM, p.Rate, p.Maturity)
	minIV, errMin := ImpliedVolatilityCall(sumMin/nf, p.Spot, kMinus, p.Rate, p.Maturity)
	plsIV, errPls := ImpliedVolatilityCall(sumPls/nf, p.Spot, kPlus, p.Rate, p.Maturity)
	var atmSkew float64
	if errMin == nil && errPls == nil && minIV > 0 && plsIV > 0 {
		atmSkew = (plsIV - minIV) / (2.0 * dkSkew)
	}

	return RoughBergomiResult{
		CallPrice:           meanCall,
		PutPrice:            meanPut,
		StandardError:       stdErr,
		ImpliedVol:          impVol,
		ATMImpliedVol:       atmIV,
		ATMSkew:             atmSkew,
		ForwardVarianceMean: sumQ / nf,
		MartingaleSpotMean:  sumSCond / nf,
		Paths:               2 * numPairs,
		Steps:               steps,
	}, nil
}
