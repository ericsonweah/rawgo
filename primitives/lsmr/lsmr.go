// Package lsmr implements Fong & Saunders' (2011, SIAM J. Sci. Comput.)
// Golub-Kahan bidiagonalization LSMR solver, which is mathematically equivalent
// to MINRES on the normal equations (A^T A + lambda^2 I) x = A^T b without
// squaring kappa(A), guaranteeing monotone decrease of ||A^T r_k - lambda^2 x_k||_2.
package lsmr

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
)

// LSMRSpec configures a Fong-Saunders Golub-Kahan LSMR tomography scan.
type LSMRSpec struct {
	ScannerName       string      `json:"scanner_name"`
	Preset            string      `json:"preset"`
	DampingLambda     float64     `json:"damping_lambda"`
	MaxIterations     int         `json:"max_iterations"`
	ResidualTolerance float64     `json:"residual_tolerance"`
	MaxCondKappaCap   float64     `json:"max_cond_kappa_cap"`
	VariableLabels    []string    `json:"variable_labels"`
	MatrixA           [][]float64 `json:"matrix_a"`
	ObservationB      []float64   `json:"observation_b"`
}

// LSMRVariableItem summarizes one reconstructed variable x_j under Fong-Saunders LSMR.
type LSMRVariableItem struct {
	VarIndex        int     `json:"var_index"`
	VarLabel        string  `json:"var_label"`
	SolvedValueX    float64 `json:"solved_value_x"`
	ColumnNorm2     float64 `json:"column_norm_2"`
	NormalGradEntry float64 `json:"normal_grad_entry"`
	MonotoneMode    string  `json:"monotone_mode"`
	ClampedSharePct int     `json:"clamped_share_pct"`
}

// LSMRReport summarizes a Fong-Saunders Golub-Kahan LSMR scan and monotone ||A^T r||_2 proof.
type LSMRReport struct {
	ScanID                  string             `json:"scan_id"`
	ScannerName             string             `json:"scanner_name"`
	Preset                  string             `json:"preset"`
	RowsM                   int                `json:"rows_m"`
	ColsN                   int                `json:"cols_n"`
	DampingLambda           float64            `json:"damping_lambda"`
	BidiagonalStepsRun      int                `json:"bidiagonal_steps_run"`
	ForwardMatVecsA         int                `json:"forward_mat_vecs_a"`
	TransposeMatVecsAT      int                `json:"transpose_mat_vecs_at"`
	InitialArNorm2          float64            `json:"initial_ar_norm_2"`
	FinalArNorm2            float64            `json:"final_ar_norm_2"`
	NormalEqRelGradNorm2    float64            `json:"normal_eq_rel_grad_norm_2"`
	ResidualTolerance       float64            `json:"residual_tolerance"`
	CondNumberKappaA        float64            `json:"cond_number_kappa_a"`
	AvoidedNormalKappaATA   float64            `json:"avoided_normal_kappa_ata"`
	MaxCondKappaCap         float64            `json:"max_cond_kappa_cap"`
	CondUtilizationPct      float64            `json:"cond_utilization_pct"`
	ClampedCondRingPct      int                `json:"clamped_cond_ring_pct"`
	MonotoneArNormVerified  bool               `json:"monotone_ar_norm_verified"`
	BidiagonalOrthoVerified bool               `json:"bidiagonal_ortho_verified"`
	NormalEqStationaryOK    bool               `json:"normal_eq_stationary_ok"`
	HealthScorePct          int                `json:"health_score_pct"`
	Diagnostic              string             `json:"diagnostic"`
	Variables               []LSMRVariableItem `json:"variables"`
	Verdict                 string             `json:"verdict"`
	GateLSMRSafe            bool               `json:"gate_lsmr_safe"`
	ProofDigestSHA256       string             `json:"proof_digest_sha256"`
}

// PresetLSMRSpec returns one of three deterministic 10x6 Fong-Saunders LSMR tomography presets.
func PresetLSMRSpec(preset, scannerName string) LSMRSpec {
	name := strings.TrimSpace(scannerName)
	if name == "" {
		name = "lsmr-fong-saunders-v58"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "certified_lsmr_fong_saunders_monotone_optimal"
	}

	labels := []string{"ingress-edge", "jwt-authorizer", "grpc-router", "memcache-ring", "raft-journal", "cold-object"}
	xTrue := []float64{3.90, 2.75, 4.45, 2.15, 4.95, 2.60}

	buildObs := func(a [][]float64, noise float64) []float64 {
		b := make([]float64, len(a))
		for i := range a {
			s := 0.0
			for j, v := range a[i] {
				s += v * xTrue[j]
			}
			sgn := 1.0
			if i%2 == 1 {
				sgn = -1.0
			}
			b[i] = s + noise*sgn*float64((i%3)+1)
		}
		return b
	}

	switch p {
	case "collinear_damped_early_stop_near_cap_warn":
		// Near-collinear columns 4 & 5 yield kappa_2(A) ~ 76.2 vs 85.0 cap (~89.6% warn band),
		// solved with monotone ||A^T r_k - lambda^2 x_k||_2 decrease under lambda = 0.10.
		a := [][]float64{
			{2.6, 0.4, 0.2, 0.1, 1.00, 1.00},
			{0.3, 2.4, 0.3, 0.1, 0.50, 0.50},
			{0.2, 0.3, 2.2, 0.2, 0.30, 0.30},
			{0.1, 0.2, 0.3, 2.0, 0.40, 0.40},
			{0.4, 0.1, 0.2, 0.2, 1.835, 1.761},
			{0.2, 0.4, 0.1, 0.3, 1.565, 1.639},
			{1.1, 0.9, 0.2, 0.1, 0.70, 0.70},
			{0.2, 1.0, 1.1, 0.2, 0.60, 0.60},
			{0.3, 0.2, 0.9, 1.2, 0.80, 0.80},
			{0.9, 0.3, 0.4, 0.8, 1.20, 1.20},
		}
		return LSMRSpec{
			ScannerName:       name,
			Preset:            p,
			DampingLambda:     0.10,
			MaxIterations:     40,
			ResidualTolerance: 1e-9,
			MaxCondKappaCap:   85.0,
			VariableLabels:    labels,
			MatrixA:           a,
			ObservationB:      buildObs(a, 0.025),
		}

	case "rank_deficient_1step_budget_breach":
		// Duplicate collinear columns (col 4 == col 5) with lambda = 0 and 1-step iteration starvation.
		a := [][]float64{
			{2.5, 0.3, 0.2, 0.1, 1.25, 1.25},
			{0.2, 2.3, 0.3, 0.2, 0.85, 0.85},
			{0.3, 0.2, 2.1, 0.3, 0.75, 0.75},
			{0.1, 0.3, 0.2, 2.0, 1.05, 1.05},
			{0.8, 0.5, 0.4, 0.3, 1.45, 1.45},
			{0.4, 0.9, 0.5, 0.2, 1.15, 1.15},
			{0.5, 0.4, 0.8, 0.6, 0.80, 0.80},
			{0.6, 0.2, 0.4, 0.9, 0.95, 0.95},
			{0.9, 0.7, 0.3, 0.4, 1.35, 1.35},
			{0.3, 0.6, 0.9, 0.7, 0.65, 0.65},
		}
		return LSMRSpec{
			ScannerName:       name,
			Preset:            p,
			DampingLambda:     0.0,
			MaxIterations:     1,
			ResidualTolerance: 1e-8,
			MaxCondKappaCap:   85.0,
			VariableLabels:    labels,
			MatrixA:           a,
			ObservationB:      buildObs(a, 0.12),
		}

	default:
		// Well-conditioned 10x6 overdetermined tomography matrix (kappa_2(A) ~ 2.4, damped lambda = 0.05)
		a := [][]float64{
			{2.9, 0.3, 0.2, 0.1, 0.3, 0.1},
			{0.3, 2.7, 0.3, 0.2, 0.1, 0.2},
			{0.2, 0.3, 2.6, 0.3, 0.2, 0.1},
			{0.1, 0.2, 0.3, 2.5, 0.3, 0.2},
			{0.2, 0.1, 0.2, 0.3, 2.8, 0.3},
			{0.3, 0.2, 0.1, 0.2, 0.3, 2.6},
			{1.1, 1.2, 0.3, 0.2, 0.4, 0.2},
			{0.3, 1.0, 1.2, 0.4, 0.2, 0.3},
			{0.2, 0.3, 1.1, 1.2, 0.8, 0.2},
			{0.8, 0.3, 0.2, 0.4, 1.0, 1.3},
		}
		return LSMRSpec{
			ScannerName:       name,
			Preset:            "certified_lsmr_fong_saunders_monotone_optimal",
			DampingLambda:     0.05,
			MaxIterations:     36,
			ResidualTolerance: 1e-10,
			MaxCondKappaCap:   85.0,
			VariableLabels:    labels,
			MatrixA:           a,
			ObservationB:      buildObs(a, 0.03),
		}
	}
}

func norm2(v []float64) float64 {
	s := 0.0
	for _, x := range v {
		s += x * x
	}
	return math.Sqrt(s)
}

func dot(a, b []float64) float64 {
	s := 0.0
	for i := range a {
		s += a[i] * b[i]
	}
	return s
}

func matVec(a [][]float64, x []float64) []float64 {
	y := make([]float64, len(a))
	for i, row := range a {
		s := 0.0
		for j, v := range row {
			s += v * x[j]
		}
		y[i] = s
	}
	return y
}

func matTVec(a [][]float64, u []float64, n int) []float64 {
	y := make([]float64, n)
	for i, row := range a {
		ui := u[i]
		for j, v := range row {
			y[j] += v * ui
		}
	}
	return y
}

func symOrtho(a, b float64) (c, s, r float64) {
	if b == 0 {
		if a == 0 {
			return 1, 0, 0
		}
		if a >= 0 {
			return 1, 0, a
		}
		return -1, 0, -a
	}
	if a == 0 {
		if b >= 0 {
			return 0, 1, b
		}
		return 0, -1, -b
	}
	r = math.Hypot(a, b)
	return a / r, b / r, r
}

func spectralKappa(a [][]float64, n int) float64 {
	g := make([][]float64, n)
	for i := 0; i < n; i++ {
		g[i] = make([]float64, n)
		for j := 0; j < n; j++ {
			s := 0.0
			for r := range a {
				s += a[r][i] * a[r][j]
			}
			g[i][j] = s
		}
	}
	for sweep := 0; sweep < 40; sweep++ {
		maxOff := 0.0
		p, q := 0, 1
		for i := 0; i < n; i++ {
			for j := i + 1; j < n; j++ {
				if math.Abs(g[i][j]) > maxOff {
					maxOff = math.Abs(g[i][j])
					p, q = i, j
				}
			}
		}
		if maxOff < 1e-14 {
			break
		}
		tau := (g[q][q] - g[p][p]) / (2.0 * g[p][q])
		var t float64
		if tau >= 0 {
			t = 1.0 / (tau + math.Sqrt(1.0+tau*tau))
		} else {
			t = -1.0 / (-tau + math.Sqrt(1.0+tau*tau))
		}
		c := 1.0 / math.Sqrt(1.0+t*t)
		s := t * c
		app := g[p][p] - t*g[p][q]
		aqq := g[q][q] + t*g[p][q]
		g[p][p] = app
		g[q][q] = aqq
		g[p][q], g[q][p] = 0, 0
		for k := 0; k < n; k++ {
			if k == p || k == q {
				continue
			}
			gkp := c*g[k][p] - s*g[k][q]
			gkq := s*g[k][p] + c*g[k][q]
			g[k][p], g[p][k] = gkp, gkp
			g[k][q], g[q][k] = gkq, gkq
		}
	}
	eigMax, eigMin := 0.0, math.Inf(1)
	for i := 0; i < n; i++ {
		if g[i][i] > eigMax {
			eigMax = g[i][i]
		}
		if g[i][i] < eigMin {
			eigMin = g[i][i]
		}
	}
	if eigMin <= 1e-18 {
		return 1e9
	}
	return math.Sqrt(eigMax / eigMin)
}

// ScanLSMR executes Fong & Saunders' Golub-Kahan LSMR solver and verifies monotone ||A^T r_k - lambda^2 x_k||_2 decrease.
func ScanLSMR(spec LSMRSpec) (*LSMRReport, error) {
	name := strings.TrimSpace(spec.ScannerName)
	if name == "" {
		return nil, errors.New("lsmr: scanner_name is required")
	}
	m := len(spec.MatrixA)
	if m < 2 || len(spec.ObservationB) != m {
		return nil, errors.New("lsmr: matrix_a and observation_b must have >= 2 matching rows")
	}
	n := len(spec.MatrixA[0])
	if n < 2 || len(spec.VariableLabels) != n {
		return nil, errors.New("lsmr: matrix_a columns must match variable_labels (>= 2)")
	}
	for i, row := range spec.MatrixA {
		if len(row) != n {
			return nil, fmt.Errorf("lsmr: ragged row %d", i)
		}
	}
	if spec.DampingLambda < 0 || spec.MaxIterations < 1 || spec.ResidualTolerance <= 0 || spec.MaxCondKappaCap <= 1.0 {
		return nil, errors.New("lsmr: invalid damping, iterations, tolerance, or condition cap")
	}

	frobSq := 0.0
	colNorms := make([]float64, n)
	for j := 0; j < n; j++ {
		cs := 0.0
		for i := 0; i < m; i++ {
			v := spec.MatrixA[i][j]
			cs += v * v
			frobSq += v * v
		}
		colNorms[j] = math.Sqrt(cs)
	}
	aNormF := math.Sqrt(frobSq + float64(n)*spec.DampingLambda*spec.DampingLambda)

	// Golub-Kahan initialization (Fong & Saunders Algorithm LSMR)
	u := append([]float64(nil), spec.ObservationB...)
	beta := norm2(u)
	if beta > 0 {
		for i := range u {
			u[i] /= beta
		}
	}
	v := make([]float64, n)
	fwdCount := 0
	transCount := 0
	alpha := 0.0
	if beta > 0 {
		v = matTVec(spec.MatrixA, u, n)
		transCount++
		alpha = norm2(v)
		if alpha > 0 {
			for j := range v {
				v[j] /= alpha
			}
		}
	}

	var uBasis [][]float64
	if beta > 0 {
		uBasis = append(uBasis, append([]float64(nil), u...))
	}
	var vBasis [][]float64
	if alpha > 0 {
		vBasis = append(vBasis, append([]float64(nil), v...))
	}

	// LSMR recurrences variables (exact Fong & Saunders §2.8)
	alphaBar := alpha
	zetaBar := alpha * beta
	rho := 1.0
	rhoBar := 1.0
	cBar := 1.0
	sBar := 0.0

	h := append([]float64(nil), v...)
	hBar := make([]float64, n)
	x := make([]float64, n)

	initArNorm := alpha * beta
	prevTrueArNorm := initArNorm
	monotoneArOK := true
	adjOrthoOK := true
	stepsRun := 0
	invFloor := 1e-11 * math.Max(1.0, aNormF)

	normalGradNorm := func(curX []float64) ([]float64, float64, float64) {
		ax := matVec(spec.MatrixA, curX)
		r := make([]float64, m)
		for i := 0; i < m; i++ {
			r[i] = spec.ObservationB[i] - ax[i]
		}
		atr := matTVec(spec.MatrixA, r, n)
		g := make([]float64, n)
		for j := 0; j < n; j++ {
			g[j] = atr[j] - spec.DampingLambda*spec.DampingLambda*curX[j]
		}
		rAug := math.Hypot(norm2(r), spec.DampingLambda*norm2(curX))
		return g, norm2(g), rAug
	}

	for iter := 1; iter <= spec.MaxIterations; iter++ {
		if alpha == 0 && beta == 0 {
			break
		}
		stepsRun = iter

		// 1. Continue Golub-Kahan bidiagonalization with 2-pass MGS reorthogonalization
		av := matVec(spec.MatrixA, v)
		fwdCount++
		for i := 0; i < m; i++ {
			u[i] = av[i] - alpha*u[i]
		}
		for pass := 0; pass < 2; pass++ {
			for _, ub := range uBasis {
				proj := dot(ub, u)
				for i := 0; i < m; i++ {
					u[i] -= proj * ub[i]
				}
			}
		}
		beta = norm2(u)
		if beta > invFloor {
			for i := 0; i < m; i++ {
				u[i] /= beta
			}
			for _, ub := range uBasis {
				if math.Abs(dot(ub, u)) > 1e-8 {
					adjOrthoOK = false
				}
			}
			uBasis = append(uBasis, append([]float64(nil), u...))
		} else {
			beta = 0
		}

		if beta > invFloor {
			atu := matTVec(spec.MatrixA, u, n)
			transCount++
			for j := 0; j < n; j++ {
				v[j] = atu[j] - beta*v[j]
			}
			for pass := 0; pass < 2; pass++ {
				for _, vb := range vBasis {
					proj := dot(vb, v)
					for j := 0; j < n; j++ {
						v[j] -= proj * vb[j]
					}
				}
			}
			alpha = norm2(v)
			if alpha > invFloor {
				for j := 0; j < n; j++ {
					v[j] /= alpha
				}
				for _, vb := range vBasis {
					if math.Abs(dot(vb, v)) > 1e-8 {
						adjOrthoOK = false
					}
				}
				vBasis = append(vBasis, append([]float64(nil), v...))
			} else {
				alpha = 0
			}
		} else {
			alpha = 0
		}

		// 2. Plane rotation P_hat_k to eliminate damping lambda
		cHat, sHat, alphaHat := symOrtho(alphaBar, spec.DampingLambda)

		// 3. Plane rotation P_k to eliminate beta_{k+1}
		rhoOld := rho
		c, s, rhoNew := symOrtho(alphaHat, beta)
		rho = rhoNew
		thetaNew := s * alpha
		alphaBar = c * alpha

		// 4. Plane rotation P_bar_k on normal-equation subproblem (Fong & Saunders MINRES step)
		thetaBar := sBar * rho
		rhoBarOld := rhoBar
		cBarNew, sBarNew, rhoBarNew := symOrtho(cBar*rho, thetaNew)
		cBar = cBarNew
		sBar = sBarNew
		rhoBar = rhoBarNew
		zeta := cBar * zetaBar
		zetaBar = -sBar * zetaBar

		// 5. Update hBar, x, and h
		if rho*rhoBar > 1e-18 {
			hBarScale := thetaBar * rho / (rhoOld * rhoBarOld)
			xScale := zeta / (rho * rhoBar)
			hScale := thetaNew / rho
			for j := 0; j < n; j++ {
				hBar[j] = h[j] - hBarScale*hBar[j]
				x[j] += xScale * hBar[j]
				h[j] = v[j] - hScale*h[j]
			}
		}
		_ = cHat
		_ = sHat

		// Verify monotone decrease of true ||A^T (b - A x_k) - lambda^2 x_k||_2
		_, gNorm, rAug := normalGradNorm(x)
		if gNorm > prevTrueArNorm+1e-9*math.Max(1.0, initArNorm) {
			monotoneArOK = false
		}
		prevTrueArNorm = gNorm

		relGrad := gNorm / math.Max(1e-15, aNormF*math.Max(1.0, rAug))
		if relGrad <= spec.ResidualTolerance {
			break
		}
	}

	grad, finalArNorm, rAug := normalGradNorm(x)
	relGradNorm := finalArNorm / math.Max(1e-15, aNormF*math.Max(1.0, rAug))
	stationaryOK := relGradNorm <= math.Max(spec.ResidualTolerance*10.0, 1e-7)

	kappaA := spectralKappa(spec.MatrixA, n)
	avoidedKappaATA := math.Min(1e12, kappaA*kappaA)
	condUtilPct := math.Min(150.0, kappaA*100.0/spec.MaxCondKappaCap)
	displayPct := condUtilPct
	if kappaA <= spec.MaxCondKappaCap && displayPct < 25.0 {
		displayPct = 25.0
	}
	clampedRingPct := max(0, min(100, int(math.Round(displayPct))))

	maxAbsX := 1e-9
	for _, xj := range x {
		if math.Abs(xj) > maxAbsX {
			maxAbsX = math.Abs(xj)
		}
	}

	verdict := "CERTIFIED_LSMR_MONOTONE_ARNORM_CONVERGED"
	gateSafe := true
	score := 100
	var diag string

	if !stationaryOK || !monotoneArOK || kappaA > spec.MaxCondKappaCap*1.25 {
		verdict = "VIOLATED_LSMR_RANK_DEFICIENT_OR_STAGNATION"
		gateSafe = false
		score = 24
		diag = fmt.Sprintf("LSMR rank-deficiency or budget starvation on %s: kappa(A)=%.2e (cap=%.1f), ||A^T r||=%.2e, monotone=%t.",
			name, kappaA, spec.MaxCondKappaCap, finalArNorm, monotoneArOK)
	} else if condUtilPct >= 82.0 {
		verdict = "WARN_LSMR_HIGH_KAPPA_MONOTONE_DAMPED"
		gateSafe = true
		score = 86
		diag = fmt.Sprintf("LSMR high-kappa collinear tomography on %s monotonically damped (lambda=%.2f): kappa(A)=%.1f/%.1f, rel_grad=%.2e.",
			name, spec.DampingLambda, kappaA, spec.MaxCondKappaCap, relGradNorm)
	} else {
		diag = fmt.Sprintf("Certified Fong-Saunders LSMR on %s in %d monotone steps: ||A^T r|| %.2f -> %.2e, kappa(A)=%.2f.",
			name, stepsRun, initArNorm, finalArNorm, kappaA)
	}

	vars := make([]LSMRVariableItem, n)
	for j := 0; j < n; j++ {
		mode := "MONOTONE_ARNORM_CLEAN"
		if !gateSafe {
			mode = "STARVED_RANK_DEFICIENT"
		} else if verdict == "WARN_LSMR_HIGH_KAPPA_MONOTONE_DAMPED" && j >= 4 {
			mode = "MONOTONE_TIKHONOV_PAIR"
		}
		share := max(0, min(100, int(math.Round(math.Abs(x[j])*100.0/maxAbsX))))
		vars[j] = LSMRVariableItem{
			VarIndex:        j,
			VarLabel:        spec.VariableLabels[j],
			SolvedValueX:    math.Round(x[j]*10000) / 10000,
			ColumnNorm2:     math.Round(colNorms[j]*10000) / 10000,
			NormalGradEntry: grad[j],
			MonotoneMode:    mode,
			ClampedSharePct: share,
		}
	}

	canon := fmt.Sprintf("lsmr|v1|%s|%s|%d|%d|%.4f|%d|%.6e|%.4f|%t|%t|%t|%s",
		name, spec.Preset, m, n, spec.DampingLambda, stepsRun, relGradNorm,
		kappaA, monotoneArOK, adjOrthoOK, stationaryOK, verdict)
	sum := sha256.Sum256([]byte(canon))
	digest := hex.EncodeToString(sum[:])

	return &LSMRReport{
		ScanID:                  "lmr_" + digest[:12],
		ScannerName:             name,
		Preset:                  spec.Preset,
		RowsM:                   m,
		ColsN:                   n,
		DampingLambda:           spec.DampingLambda,
		BidiagonalStepsRun:      stepsRun,
		ForwardMatVecsA:         fwdCount,
		TransposeMatVecsAT:      transCount,
		InitialArNorm2:          math.Round(initArNorm*10000) / 10000,
		FinalArNorm2:            finalArNorm,
		NormalEqRelGradNorm2:    relGradNorm,
		ResidualTolerance:       spec.ResidualTolerance,
		CondNumberKappaA:        math.Round(kappaA*100) / 100,
		AvoidedNormalKappaATA:   math.Round(avoidedKappaATA*10) / 10,
		MaxCondKappaCap:         spec.MaxCondKappaCap,
		CondUtilizationPct:      math.Round(condUtilPct*10) / 10,
		ClampedCondRingPct:      clampedRingPct,
		MonotoneArNormVerified:  monotoneArOK,
		BidiagonalOrthoVerified: adjOrthoOK,
		NormalEqStationaryOK:    stationaryOK,
		HealthScorePct:          score,
		Diagnostic:              diag,
		Variables:               vars,
		Verdict:                 verdict,
		GateLSMRSafe:            gateSafe,
		ProofDigestSHA256:       digest,
	}, nil
}
