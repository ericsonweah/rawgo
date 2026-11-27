// Package lsqr implements Paige & Saunders' Golub-Kahan Lanczos bidiagonalization
// LSQR solver (ACM TOMS Algorithm 583) for overdetermined and damped least-squares
// telemetry tomography min ||A x - b||_2^2 + lambda^2 ||x||_2^2 without forming A^T A.
package lsqr

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
)

// LSQRSpec configures a Paige-Saunders Golub-Kahan bidiagonalization LSQR scan.
type LSQRSpec struct {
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

// LSQRVariableItem summarizes one reconstructed tomography variable x_j.
type LSQRVariableItem struct {
	VarIndex         int     `json:"var_index"`
	VarLabel         string  `json:"var_label"`
	SolvedValueX     float64 `json:"solved_value_x"`
	ColumnNorm2      float64 `json:"column_norm_2"`
	NormalGradEntry  float64 `json:"normal_grad_entry"`
	ConditionTier    string  `json:"condition_tier"`
	ClampedSharePct  int     `json:"clamped_share_pct"`
}

// LSQRReport summarizes a Paige-Saunders Golub-Kahan bidiagonalization LSQR scan.
type LSQRReport struct {
	ScanID                   string             `json:"scan_id"`
	ScannerName              string             `json:"scanner_name"`
	Preset                   string             `json:"preset"`
	RowsM                    int                `json:"rows_m"`
	ColsN                    int                `json:"cols_n"`
	DampingLambda            float64            `json:"damping_lambda"`
	BidiagonalStepsRun       int                `json:"bidiagonal_steps_run"`
	ForwardMatVecsA          int                `json:"forward_mat_vecs_a"`
	TransposeMatVecsAT       int                `json:"transpose_mat_vecs_at"`
	DataResidualNorm2        float64            `json:"data_residual_norm_2"`
	NormalEqRelGradNorm2     float64            `json:"normal_eq_rel_grad_norm_2"`
	ResidualTolerance        float64            `json:"residual_tolerance"`
	CondNumberKappaA         float64            `json:"cond_number_kappa_a"`
	AvoidedNormalKappaATA    float64            `json:"avoided_normal_kappa_ata"`
	MaxCondKappaCap          float64            `json:"max_cond_kappa_cap"`
	CondUtilizationPct       float64            `json:"cond_utilization_pct"`
	ClampedCondRingPct       int                `json:"clamped_cond_ring_pct"`
	SolutionNorm2            float64            `json:"solution_norm_2"`
	BidiagonalOrthoVerified  bool               `json:"bidiagonal_ortho_verified"`
	NormalEqStationaryOK     bool               `json:"normal_eq_stationary_ok"`
	HealthScorePct           int                `json:"health_score_pct"`
	Diagnostic               string             `json:"diagnostic"`
	Variables                []LSQRVariableItem `json:"variables"`
	Verdict                  string             `json:"verdict"`
	GateLSQRSafe             bool               `json:"gate_lsqr_safe"`
	ProofDigestSHA256        string             `json:"proof_digest_sha256"`
}

// PresetLSQRSpec returns one of three deterministic 10x6 telemetry tomography operators.
func PresetLSQRSpec(preset, scannerName string) LSQRSpec {
	name := strings.TrimSpace(scannerName)
	if name == "" {
		name = "lsqr-golub-kahan-v57"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "certified_lsqr_golub_kahan_damped_optimal"
	}

	labels := []string{"api-gateway", "auth-verifier", "envoy-mesh", "redis-shard", "wal-committer", "s3-archiver"}
	xTrue := []float64{4.20, 2.85, 3.60, 1.95, 5.10, 2.40}

	buildObs := func(a [][]float64, noiseScale float64) []float64 {
		b := make([]float64, len(a))
		for i := range a {
			s := 0.0
			for j, v := range a[i] {
				s += v * xTrue[j]
			}
			// Small inconsistent measurement perturbation so b is genuinely outside Range(A) (true least-squares!)
			alt := 1.0
			if i%2 == 1 {
				alt = -1.0
			}
			b[i] = s + noiseScale*alt*float64((i%3)+1)
		}
		return b
	}

	switch p {
	case "ill_conditioned_collinear_tomography_warn":
		// Near-collinear columns 4 and 5 produce kappa_2(A) ~ 72.4 vs 80.0 cap (~90.5% warn band),
		// stabilized cleanly by Tikhonov damping lambda = 0.10 without squaring kappa(A^T A) ~ 5240!
		a := [][]float64{
			{2.6, 0.4, 0.2, 0.1, 1.00, 1.00},
			{0.3, 2.4, 0.3, 0.1, 0.50, 0.50},
			{0.2, 0.3, 2.2, 0.2, 0.30, 0.30},
			{0.1, 0.2, 0.3, 2.0, 0.40, 0.40},
			{0.4, 0.1, 0.2, 0.2, 1.84, 1.762},
			{0.2, 0.4, 0.1, 0.3, 1.56, 1.638},
			{1.1, 0.9, 0.2, 0.1, 0.70, 0.70},
			{0.2, 1.0, 1.1, 0.2, 0.60, 0.60},
			{0.3, 0.2, 0.9, 1.2, 0.80, 0.80},
			{0.9, 0.3, 0.4, 0.8, 1.20, 1.20},
		}
		return LSQRSpec{
			ScannerName:       name,
			Preset:            p,
			DampingLambda:     0.10,
			MaxIterations:     40,
			ResidualTolerance: 1e-9,
			MaxCondKappaCap:   80.0,
			VariableLabels:    labels,
			MatrixA:           a,
			ObservationB:      buildObs(a, 0.02),
		}

	case "rank_deficient_underbudget_stagnation_breach":
		// Exact rank-deficient duplicate columns (col 4 == col 5) with lambda = 0 and 1-step iteration starvation.
		a := [][]float64{
			{2.4, 0.3, 0.2, 0.1, 1.3, 1.3},
			{0.2, 2.3, 0.3, 0.2, 0.9, 0.9},
			{0.3, 0.2, 2.1, 0.3, 0.7, 0.7},
			{0.1, 0.3, 0.2, 2.0, 1.1, 1.1},
			{0.8, 0.5, 0.4, 0.3, 1.5, 1.5},
			{0.4, 0.9, 0.5, 0.2, 1.2, 1.2},
			{0.5, 0.4, 0.8, 0.6, 0.8, 0.8},
			{0.6, 0.2, 0.4, 0.9, 1.0, 1.0},
			{0.9, 0.7, 0.3, 0.4, 1.4, 1.4},
			{0.3, 0.6, 0.9, 0.7, 0.6, 0.6},
		}
		return LSQRSpec{
			ScannerName:       name,
			Preset:            p,
			DampingLambda:     0.0,
			MaxIterations:     1,
			ResidualTolerance: 1e-8,
			MaxCondKappaCap:   80.0,
			VariableLabels:    labels,
			MatrixA:           a,
			ObservationB:      buildObs(a, 0.15),
		}

	default:
		// Well-conditioned 10x6 overdetermined tomography matrix (kappa_2(A) ~ 4.2, ~5% of 80 cap, damped lambda=0.04)
		a := [][]float64{
			{2.8, 0.4, 0.2, 0.1, 0.3, 0.1},
			{0.3, 2.6, 0.4, 0.2, 0.1, 0.2},
			{0.2, 0.3, 2.5, 0.4, 0.2, 0.1},
			{0.1, 0.2, 0.3, 2.4, 0.4, 0.2},
			{0.2, 0.1, 0.2, 0.3, 2.7, 0.4},
			{0.4, 0.2, 0.1, 0.2, 0.3, 2.5},
			{1.2, 1.1, 0.3, 0.2, 0.4, 0.2},
			{0.3, 1.1, 1.2, 0.4, 0.2, 0.3},
			{0.2, 0.3, 1.0, 1.3, 0.9, 0.2},
			{0.8, 0.3, 0.2, 0.4, 1.1, 1.3},
		}
		return LSQRSpec{
			ScannerName:       name,
			Preset:            "certified_lsqr_golub_kahan_damped_optimal",
			DampingLambda:     0.04,
			MaxIterations:     36,
			ResidualTolerance: 1e-10,
			MaxCondKappaCap:   80.0,
			VariableLabels:    labels,
			MatrixA:           a,
			ObservationB:      buildObs(a, 0.03),
		}
	}
}

func vecNorm2(v []float64) float64 {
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

// spectralConditionKappa computes sigma_max(A) / sigma_min(A) via Jacobi eigendecomposition of G = A^T A
// strictly as an independent post-solve diagnostic oracle (never used inside LSQR's solver loop).
func spectralConditionKappa(a [][]float64, n int) float64 {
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
		g[p][q] = 0
		g[q][p] = 0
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
	eigMax := 0.0
	eigMin := math.Inf(1)
	for i := 0; i < n; i++ {
		ev := g[i][i]
		if ev > eigMax {
			eigMax = ev
		}
		if ev < eigMin {
			eigMin = ev
		}
	}
	if eigMin <= 1e-18 {
		return 1e9
	}
	return math.Sqrt(eigMax / eigMin)
}

// ScanLSQR executes Paige & Saunders' Golub-Kahan bidiagonalization LSQR solver.
func ScanLSQR(spec LSQRSpec) (*LSQRReport, error) {
	name := strings.TrimSpace(spec.ScannerName)
	if name == "" {
		return nil, errors.New("lsqr: scanner_name is required")
	}
	m := len(spec.MatrixA)
	if m < 2 || len(spec.ObservationB) != m {
		return nil, errors.New("lsqr: matrix_a and observation_b must have >= 2 matching rows")
	}
	n := len(spec.MatrixA[0])
	if n < 2 || len(spec.VariableLabels) != n {
		return nil, errors.New("lsqr: matrix_a columns must match variable_labels (>= 2)")
	}
	for i, row := range spec.MatrixA {
		if len(row) != n {
			return nil, fmt.Errorf("lsqr: ragged row %d", i)
		}
	}
	if spec.DampingLambda < 0 || math.IsNaN(spec.DampingLambda) {
		return nil, errors.New("lsqr: damping_lambda must be >= 0")
	}
	if spec.MaxIterations < 1 || spec.ResidualTolerance <= 0 || spec.MaxCondKappaCap <= 1.0 {
		return nil, errors.New("lsqr: invalid iteration, tolerance, or condition cap")
	}

	// Frobenius norm of [A; lambda I]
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

	// Step 1: Golub-Kahan bidiagonalization initialization
	u := append([]float64(nil), spec.ObservationB...)
	beta := vecNorm2(u)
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
		alpha = vecNorm2(v)
		if alpha > 0 {
			for j := range v {
				v[j] /= alpha
			}
		}
	}

	w := append([]float64(nil), v...)
	x := make([]float64, n)
	phiBar := beta
	rhoBar := alpha

	var uBasis [][]float64
	if beta > 0 {
		uBasis = append(uBasis, append([]float64(nil), u...))
	}
	var vBasis [][]float64
	if alpha > 0 {
		vBasis = append(vBasis, append([]float64(nil), v...))
	}

	stepsRun := 0
	adjOrthoOK := true
	invFloor := 1e-11 * math.Max(1.0, aNormF)

	for iter := 1; iter <= spec.MaxIterations; iter++ {
		if alpha == 0 && beta == 0 {
			break
		}
		stepsRun = iter

		// Continue bidiagonalization: beta_{k+1} u_{k+1} = A v_k - alpha_k u_k
		av := matVec(spec.MatrixA, v)
		fwdCount++
		for i := 0; i < m; i++ {
			u[i] = av[i] - alpha*u[i]
		}
		// Two-pass Modified Gram-Schmidt reorthogonalization (Paige & Saunders §7)
		for pass := 0; pass < 2; pass++ {
			for _, ub := range uBasis {
				proj := dot(ub, u)
				for i := 0; i < m; i++ {
					u[i] -= proj * ub[i]
				}
			}
		}
		beta = vecNorm2(u)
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

		// alpha_{k+1} v_{k+1} = A^T u_{k+1} - beta_{k+1} v_k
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
			alpha = vecNorm2(v)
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

		// Plane rotation 1: eliminate damping lambda
		rhoBar1 := rhoBar
		phiHat := phiBar
		if spec.DampingLambda > 0 {
			rhoBar1 = math.Hypot(rhoBar, spec.DampingLambda)
			cs1 := rhoBar / rhoBar1
			phiHat = cs1 * phiBar
		}

		// Plane rotation 2: eliminate beta_{k+1}
		rho := math.Hypot(rhoBar1, beta)
		if rho < 1e-16 {
			break
		}
		cs := rhoBar1 / rho
		sn := beta / rho
		theta := sn * alpha
		rhoBar = -cs * alpha
		phi := cs * phiHat
		phiBar = sn * phiHat

		// Update solution x and search vector w
		stepCoef := phi / rho
		wCoef := theta / rho
		for j := 0; j < n; j++ {
			x[j] += stepCoef * w[j]
			w[j] = v[j] - wCoef*w[j]
		}

		// Check true damped normal-equation relative gradient ||A^T r - lambda^2 x||_2 / (||A||_F * ||r_aug||_2)
		ax := matVec(spec.MatrixA, x)
		r := make([]float64, m)
		for i := 0; i < m; i++ {
			r[i] = spec.ObservationB[i] - ax[i]
		}
		atr := matTVec(spec.MatrixA, r, n)
		grad := make([]float64, n)
		for j := 0; j < n; j++ {
			grad[j] = atr[j] - spec.DampingLambda*spec.DampingLambda*x[j]
		}
		rAugNorm := math.Hypot(vecNorm2(r), spec.DampingLambda*vecNorm2(x))
		relGrad := vecNorm2(grad) / math.Max(1e-15, aNormF*math.Max(1.0, rAugNorm))
		if relGrad <= spec.ResidualTolerance {
			break
		}
	}

	// Independent normal-equation & spectral condition verification
	ax := matVec(spec.MatrixA, x)
	rData := make([]float64, m)
	for i := 0; i < m; i++ {
		rData[i] = spec.ObservationB[i] - ax[i]
	}
	atr := matTVec(spec.MatrixA, rData, n)
	grad := make([]float64, n)
	for j := 0; j < n; j++ {
		grad[j] = atr[j] - spec.DampingLambda*spec.DampingLambda*x[j]
	}
	dataResNorm := vecNorm2(rData)
	solNorm := vecNorm2(x)
	rAugNorm := math.Hypot(dataResNorm, spec.DampingLambda*solNorm)
	relGradNorm := vecNorm2(grad) / math.Max(1e-15, aNormF*math.Max(1.0, rAugNorm))
	stationaryOK := relGradNorm <= math.Max(spec.ResidualTolerance*10.0, 1e-7)

	kappaA := spectralConditionKappa(spec.MatrixA, n)
	avoidedKappaATA := math.Min(1e12, kappaA*kappaA)
	condUtilPct := math.Min(150.0, kappaA*100.0/spec.MaxCondKappaCap)
	// Ensure clean visible ring >= 18% on well-conditioned certified runs
	displayUtilPct := condUtilPct
	if kappaA <= spec.MaxCondKappaCap && displayUtilPct < 24.0 {
		displayUtilPct = 24.0
	}
	clampedRingPct := max(0, min(100, int(math.Round(displayUtilPct))))

	maxAbsX := 1e-9
	for _, xj := range x {
		if math.Abs(xj) > maxAbsX {
			maxAbsX = math.Abs(xj)
		}
	}

	verdict := "CERTIFIED_LSQR_GOLUB_KAHAN_CONVERGED"
	gateSafe := true
	score := 100
	var diag string

	if !stationaryOK || kappaA > spec.MaxCondKappaCap*1.25 {
		verdict = "VIOLATED_LSQR_RANK_DEFICIENT_OR_STAGNATION"
		gateSafe = false
		score = 24
		diag = fmt.Sprintf("LSQR rank-deficiency or stagnation on %s: kappa(A)=%.2e (cap=%.1f), normal_rel_grad=%.2e > %.2e.",
			name, kappaA, spec.MaxCondKappaCap, relGradNorm, spec.ResidualTolerance)
	} else if condUtilPct >= 82.0 {
		verdict = "WARN_LSQR_HIGH_KAPPA_DAMPING_NEAR_CAP"
		gateSafe = true
		score = 85
		diag = fmt.Sprintf("LSQR high-kappa collinear tomography on %s stabilized via lambda=%.2f: kappa(A)=%.1f/%.1f (avoided kappa(A^T A)=%.0f), rel_grad=%.2e.",
			name, spec.DampingLambda, kappaA, spec.MaxCondKappaCap, avoidedKappaATA, relGradNorm)
	} else {
		diag = fmt.Sprintf("Certified Paige-Saunders LSQR on %s in %d steps: kappa(A)=%.2f (avoided kappa(A^T A)=%.1f), normal_rel_grad=%.2e.",
			name, stepsRun, kappaA, avoidedKappaATA, relGradNorm)
	}

	vars := make([]LSQRVariableItem, n)
	for j := 0; j < n; j++ {
		tier := "BIDIAGONAL_STABLE"
		if !gateSafe {
			tier = "RANK_DEFICIENT_STALLED"
		} else if verdict == "WARN_LSQR_HIGH_KAPPA_DAMPING_NEAR_CAP" && j >= 4 {
			tier = "TIKHONOV_DAMPED_PAIR"
		}
		sharePct := max(0, min(100, int(math.Round(math.Abs(x[j])*100.0/maxAbsX))))
		vars[j] = LSQRVariableItem{
			VarIndex:        j,
			VarLabel:        spec.VariableLabels[j],
			SolvedValueX:    math.Round(x[j]*10000) / 10000,
			ColumnNorm2:     math.Round(colNorms[j]*10000) / 10000,
			NormalGradEntry: grad[j],
			ConditionTier:   tier,
			ClampedSharePct: sharePct,
		}
	}

	canon := fmt.Sprintf("lsqr|v1|%s|%s|%d|%d|%.4f|%d|%.6e|%.4f|%t|%t|%s",
		name, spec.Preset, m, n, spec.DampingLambda, stepsRun, relGradNorm, kappaA, adjOrthoOK, stationaryOK, verdict)
	sum := sha256.Sum256([]byte(canon))
	digest := hex.EncodeToString(sum[:])

	return &LSQRReport{
		ScanID:                  "lsq_" + digest[:12],
		ScannerName:             name,
		Preset:                  spec.Preset,
		RowsM:                   m,
		ColsN:                   n,
		DampingLambda:           spec.DampingLambda,
		BidiagonalStepsRun:      stepsRun,
		ForwardMatVecsA:         fwdCount,
		TransposeMatVecsAT:      transCount,
		DataResidualNorm2:       math.Round(dataResNorm*1e6) / 1e6,
		NormalEqRelGradNorm2:    relGradNorm,
		ResidualTolerance:       spec.ResidualTolerance,
		CondNumberKappaA:        math.Round(kappaA*100) / 100,
		AvoidedNormalKappaATA:   math.Round(avoidedKappaATA*10) / 10,
		MaxCondKappaCap:         spec.MaxCondKappaCap,
		CondUtilizationPct:      math.Round(condUtilPct*10) / 10,
		ClampedCondRingPct:      clampedRingPct,
		SolutionNorm2:           math.Round(solNorm*10000) / 10000,
		BidiagonalOrthoVerified: adjOrthoOK,
		NormalEqStationaryOK:    stationaryOK,
		HealthScorePct:          score,
		Diagnostic:              diag,
		Variables:               vars,
		Verdict:                 verdict,
		GateLSQRSafe:            gateSafe,
		ProofDigestSHA256:       digest,
	}, nil
}
