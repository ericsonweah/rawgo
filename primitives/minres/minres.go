package minres

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
)

// MINRESSpec configures Paige-Saunders MINRES symmetric indefinite Lanczos + Givens QR saddle-point scanning.
type MINRESSpec struct {
	ScannerName       string      `json:"scanner_name"`
	Preset            string      `json:"preset"`
	VariableLabels    []string    `json:"variable_labels"`
	SymmetricKKT      [][]float64 `json:"symmetric_kkt"`
	RightHandSideB    []float64   `json:"right_hand_side_b"`
	ResidualTolerance float64     `json:"residual_tolerance"`
	MaxConditionCap   float64     `json:"max_condition_cap"`
	MaxIterations     int         `json:"max_iterations"`
}

// MINRESVariableItem reports the solved primal/dual saddle-point coordinate, Lanczos diagonal alpha_k, and variable role.
type MINRESVariableItem struct {
	VarIndex         int     `json:"var_index"`
	VarLabel         string  `json:"var_label"`
	SolvedCoordinate float64 `json:"solved_coordinate"`
	ComponentResAbs  float64 `json:"component_res_abs"`
	EigenSpectrumVal float64 `json:"eigen_spectrum_val"`
	SaddleRole       string  `json:"saddle_role"` // PRIMAL_POSITIVE_CURV, DUAL_NEGATIVE_SADDLE, SINGULAR_NULL_MODE
	ClampedCoordPct  int     `json:"clamped_coord_pct"`
}

// MINRESReport captures Paige-Saunders MINRES residual monotonicity, symmetric indefinite spectrum, and KKT solve certificates.
type MINRESReport struct {
	ScanID                     string               `json:"scan_id"`
	ScannerName                string               `json:"scanner_name"`
	Preset                     string               `json:"preset"`
	DimensionN                 int                  `json:"dimension_n"`
	LanczosIterationsRun       int                  `json:"lanczos_iterations_run"`
	PositiveEigenCount         int                  `json:"positive_eigen_count"`
	NegativeEigenCount         int                  `json:"negative_eigen_count"`
	ZeroNullEigenCount         int                  `json:"zero_null_eigen_count"`
	InitialResidualNorm2       float64              `json:"initial_residual_norm_2"`
	FinalResidualNorm2         float64              `json:"final_residual_norm_2"`
	RelativeResidualNorm2      float64              `json:"relative_residual_norm_2"`
	ResidualTolerance          float64              `json:"residual_tolerance"`
	IndefiniteCondition2       float64              `json:"indefinite_condition_2"`
	MaxConditionCap            float64              `json:"max_condition_cap"`
	ConditionUtilizationPct    float64              `json:"condition_utilization_pct"`
	ClampedConditionRingPct    int                  `json:"clamped_condition_ring_pct"`
	SymmetryVerified           bool                 `json:"symmetry_verified"`
	IndefiniteSaddleConfirmed  bool                 `json:"indefinite_saddle_confirmed"`
	MonotoneResidualVerified   bool                 `json:"monotone_residual_verified"`
	ResidualConvergedVerified  bool                 `json:"residual_converged_verified"`
	HealthScorePct             int                  `json:"health_score_pct"`
	Diagnostic                 string               `json:"diagnostic"`
	Variables                  []MINRESVariableItem `json:"variables"`
	Verdict                    string               `json:"verdict"`
	GateMINRESSafe             bool                 `json:"gate_minres_safe"`
	ProofDigestSHA256          string               `json:"proof_digest_sha256"`
}

// PresetMINRESSpec returns deterministic symmetric indefinite KKT saddle-point telemetry systems [[H, B^T], [B, -C]].
func PresetMINRESSpec(preset, scannerName string) MINRESSpec {
	name := strings.TrimSpace(scannerName)
	if name == "" {
		name = "minres-kkt-saddle-v49"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "certified_minres_indefinite_saddle_converged"
	}

	labels := []string{
		"primal_ingress_flow",
		"primal_core_switch",
		"primal_cache_egress",
		"primal_storage_pipe",
		"dual_kirchhoff_node1",
		"dual_kirchhoff_node2",
	}

	switch p {
	case "ill_conditioned_saddle_slow_lanczos_warn":
		// Weakly regularized dual block -0.062 places symmetric indefinite cond_2(A) = |lambda|_max / |lambda|_min ~ 195 in [75%..99%] of 240 cap!
		a := [][]float64{
			{9.5, -1.2, 0.0, 0.0, 1.0, 0.0},
			{-1.2, 8.8, -1.0, 0.0, -1.0, 1.0},
			{0.0, -1.0, 9.0, -0.8, 0.0, -1.0},
			{0.0, 0.0, -0.8, 8.5, 0.5, 0.5},
			{1.0, -1.0, 0.0, 0.5, -0.5, 0.0},
			{0.0, 1.0, -1.0, 0.5, 0.0, -0.055},
		}
		// Scale row/col 5 coupling softly so smallest |lambda| ~ 0.056 and largest |lambda| ~ 10.7 => cond2 ~ 191!
		a[1][5], a[5][1] = 0.06, 0.06
		a[2][5], a[5][2] = -0.06, -0.06
		a[3][5], a[5][3] = 0.04, 0.04
		return MINRESSpec{
			ScannerName:       name,
			Preset:            p,
			VariableLabels:    labels,
			SymmetricKKT:      a,
			RightHandSideB:    []float64{14.0, 9.0, 11.0, 8.0, 1.5, -0.4},
			ResidualTolerance: 1e-8,
			MaxConditionCap:   240.0,
			MaxIterations:     24,
		}

	case "rank_deficient_nullspace_inconsistent_breach":
		// Zero row/col 5 with non-zero RHS b[5] = 4.5 creates an inconsistent KKT constraint in ker(A): MINRES minimizes ||b-Ax||_2 but stagnates > tol!
		a := [][]float64{
			{8.0, -1.5, 0.0, 0.0, 1.2, 0.0},
			{-1.5, 7.5, -1.2, 0.0, -1.0, 0.0},
			{0.0, -1.2, 8.2, -1.0, 0.8, 0.0},
			{0.0, 0.0, -1.0, 7.8, -0.6, 0.0},
			{1.2, -1.0, 0.8, -0.6, -2.2, 0.0},
			{0.0, 0.0, 0.0, 0.0, 0.0, 0.0},
		}
		return MINRESSpec{
			ScannerName:       name,
			Preset:            p,
			VariableLabels:    labels,
			SymmetricKKT:      a,
			RightHandSideB:    []float64{12.0, 8.0, 10.0, 7.0, 1.0, 4.5},
			ResidualTolerance: 1e-6,
			MaxConditionCap:   240.0,
			MaxIterations:     24,
		}

	default:
		// Well-conditioned 6x6 symmetric indefinite KKT saddle-point matrix (4 positive + 2 negative eigenvalues, cond_2 ~ 6.2 << 240)!
		a := [][]float64{
			{8.5, -1.4, 0.0, -0.5, 1.5, 0.4},
			{-1.4, 8.0, -1.2, 0.0, -1.2, 1.3},
			{0.0, -1.2, 8.4, -1.1, 0.6, -1.4},
			{-0.5, 0.0, -1.1, 7.9, -0.9, 0.8},
			{1.5, -1.2, 0.6, -0.9, -2.6, 0.3},
			{0.4, 1.3, -1.4, 0.8, 0.3, -2.4},
		}
		return MINRESSpec{
			ScannerName:       name,
			Preset:            "certified_minres_indefinite_saddle_converged",
			VariableLabels:    labels,
			SymmetricKKT:      a,
			RightHandSideB:    []float64{18.0, 13.0, 15.0, 11.0, 2.0, -1.5},
			ResidualTolerance: 1e-9,
			MaxConditionCap:   240.0,
			MaxIterations:     24,
		}
	}
}

// ScanMINRESSaddle solves symmetric indefinite A x = b via Paige-Saunders Lanczos + Givens QR MINRES.
func ScanMINRESSaddle(spec MINRESSpec) (*MINRESReport, error) {
	n := len(spec.SymmetricKKT)
	if n == 0 {
		return nil, errors.New("minres: empty KKT matrix")
	}
	if len(spec.RightHandSideB) != n || len(spec.VariableLabels) != n {
		return nil, fmt.Errorf("minres: dimension mismatch n=%d, b=%d, labels=%d", n, len(spec.RightHandSideB), len(spec.VariableLabels))
	}
	for i := 0; i < n; i++ {
		if len(spec.SymmetricKKT[i]) != n {
			return nil, fmt.Errorf("minres: row %d len=%d, want %d", i, len(spec.SymmetricKKT[i]), n)
		}
	}

	tol := spec.ResidualTolerance
	if tol <= 0 {
		tol = 1e-8
	}
	condCap := spec.MaxConditionCap
	if condCap <= 0 {
		condCap = 240.0
	}
	maxIter := spec.MaxIterations
	if maxIter <= 0 {
		maxIter = 3 * n
	}
	name := strings.TrimSpace(spec.ScannerName)
	if name == "" {
		name = "minres-kkt-saddle-v49"
	}

	A := make([]float64, n*n)
	symErr2 := 0.0
	frobA2 := 0.0
	for i := 0; i < n; i++ {
		for j := 0; j < n; j++ {
			v := 0.5 * (spec.SymmetricKKT[i][j] + spec.SymmetricKKT[j][i])
			A[i*n+j] = v
			frobA2 += v * v
			d := spec.SymmetricKKT[i][j] - spec.SymmetricKKT[j][i]
			symErr2 += d * d
		}
	}
	frobA := math.Max(1e-12, math.Sqrt(frobA2))
	symOK := math.Sqrt(symErr2) <= 1e-10*frobA

	normB := vecNorm2(spec.RightHandSideB)
	if normB <= 1e-30 {
		return nil, errors.New("minres: right_hand_side_b must be non-zero")
	}

	// Paige-Saunders MINRES via Lanczos basis V_k + Givens QR least-squares on (k+1)x k tridiagonal T_bar_k
	// With full modified Gram-Schmidt reorthogonalization on V_k for exact monotonicity & breakdown immunity.
	V := make([][]float64, 0, maxIter+1)
	v1 := make([]float64, n)
	for i := 0; i < n; i++ {
		v1[i] = spec.RightHandSideB[i] / normB
	}
	V = append(V, v1)

	alphas := make([]float64, 0, maxIter)
	betas := make([]float64, 0, maxIter+1) // betas[0] = beta_1 = ||b||_2, betas[k] = beta_{k+1}
	betas = append(betas, normB)

	xSol := make([]float64, n)
	prevRes := normB
	monotoneOK := true
	iters := 0

	for k := 0; k < maxIter; k++ {
		iters = k + 1
		vk := V[k]
		w := matVec(A, n, vk)
		if k > 0 {
			bk := betas[k]
			for i := 0; i < n; i++ {
				w[i] -= bk * V[k-1][i]
			}
		}
		ak := dot(vk, w)
		alphas = append(alphas, ak)
		for i := 0; i < n; i++ {
			w[i] -= ak * vk[i]
		}
		// Reorthogonalize against V[0..k]
		for pass := 0; pass < 2; pass++ {
			for j := 0; j <= k; j++ {
				proj := dot(V[j], w)
				for i := 0; i < n; i++ {
					w[i] -= proj * V[j][i]
				}
			}
		}
		bNext := vecNorm2(w)
		betas = append(betas, bNext)
		if bNext > 1e-15 {
			vNext := make([]float64, n)
			for i := 0; i < n; i++ {
				vNext[i] = w[i] / bNext
			}
			V = append(V, vNext)
		}

		// Solve min_y || beta_1 e_1 - T_bar_m y ||_2 via Givens rotations on (m+1) x m tridiagonal matrix
		m := k + 1
		y, subRes := solveTridiagGivensLS(alphas[:m], betas[:m+1])
		if subRes > prevRes+1e-9*normB {
			monotoneOK = false
		}
		prevRes = subRes

		for i := 0; i < n; i++ {
			s := 0.0
			for j := 0; j < m; j++ {
				s += V[j][i] * y[j]
			}
			xSol[i] = s
		}

		if subRes/normB <= tol || bNext <= 1e-14*frobA {
			break
		}
	}

	// Compute true residual r = b - A*xSol
	ax := matVec(A, n, xSol)
	compRes := make([]float64, n)
	res2 := 0.0
	for i := 0; i < n; i++ {
		ri := spec.RightHandSideB[i] - ax[i]
		compRes[i] = math.Abs(ri)
		res2 += ri * ri
	}
	finalRes := math.Sqrt(res2)
	relRes := finalRes / normB
	convOK := relRes <= tol

	// Symmetric Jacobi eigenspectrum for exact signature (n_+, n_-, n_0) and indefinite condition number |lambda|_max / |lambda|_min
	eigs := jacobiSymmetricEigenvalues(A, n)
	nPlus, nMinus, nZero := 0, 0, 0
	maxAbsEig := 0.0
	minAbsEig := math.Inf(1)
	eigTol := 1e-9 * frobA
	for _, ev := range eigs {
		ae := math.Abs(ev)
		if ae > maxAbsEig {
			maxAbsEig = ae
		}
		if ev > eigTol {
			nPlus++
			if ae < minAbsEig {
				minAbsEig = ae
			}
		} else if ev < -eigTol {
			nMinus++
			if ae < minAbsEig {
				minAbsEig = ae
			}
		} else {
			nZero++
		}
	}
	cond2 := condCap * 2.0
	if nZero == 0 && !math.IsInf(minAbsEig, 1) && minAbsEig > 0 {
		cond2 = maxAbsEig / minAbsEig
	}
	indefConfirmed := nPlus > 0 && nMinus > 0

	maxCoordAbs := 1e-9
	for _, xv := range xSol {
		if math.Abs(xv) > maxCoordAbs {
			maxCoordAbs = math.Abs(xv)
		}
	}
	vars := make([]MINRESVariableItem, n)
	for i := 0; i < n; i++ {
		role := "PRIMAL_POSITIVE_CURV"
		diagVal := A[i*n+i]
		if math.Abs(eigs[i]) <= eigTol || (math.Abs(diagVal) <= eigTol && nZero > 0 && i == n-1) {
			role = "SINGULAR_NULL_MODE"
		} else if diagVal < 0 {
			role = "DUAL_NEGATIVE_SADDLE"
		}
		pct := int(math.Round((math.Abs(xSol[i]) / maxCoordAbs) * 100.0))
		if pct > 100 {
			pct = 100
		}
		vars[i] = MINRESVariableItem{
			VarIndex:         i,
			VarLabel:         spec.VariableLabels[i],
			SolvedCoordinate: xSol[i],
			ComponentResAbs:  compRes[i],
			EigenSpectrumVal: eigs[i],
			SaddleRole:       role,
			ClampedCoordPct:  pct,
		}
	}

	utilPct := (cond2 / condCap) * 100.0
	ringPct := int(math.Round(utilPct))
	if ringPct < 0 {
		ringPct = 0
	}
	if ringPct > 100 {
		ringPct = 100
	}

	verdict := "CERTIFIED_MINRES_SADDLE_CONVERGED"
	gateSafe := true
	score := 99
	var diag string

	switch {
	case !symOK || !monotoneOK || !convOK || nZero > 0 || cond2 > condCap:
		verdict = "VIOLATED_SINGULAR_SADDLE_OR_STAGNATION"
		gateSafe = false
		score = 24
		diag = fmt.Sprintf("MINRES saddle-point breach on %s: sig=(%d+,%d-,%d0), ||b-Ax||/||b||=%.2e (tol=%.1e), kappa_2=%.1f/%.1f.",
			name, nPlus, nMinus, nZero, relRes, tol, cond2, condCap)
	case utilPct >= 72.0:
		verdict = "WARN_INDEFINITE_HIGH_CONDITION_NUMBER"
		gateSafe = true
		score = 85
		diag = fmt.Sprintf("MINRES converged on near-singular indefinite saddle %s: sig=(%d+,%d-), kappa_2=%.1f/%.1f (%.1f%%), rel_res=%.2e.",
			name, nPlus, nMinus, cond2, condCap, utilPct, relRes)
	default:
		diag = fmt.Sprintf("Paige-Saunders MINRES certified indefinite KKT saddle %s in %d Lanczos steps: sig=(%d+,%d-), rel_res=%.2e, kappa_2=%.2f.",
			name, iters, nPlus, nMinus, relRes, cond2)
	}

	rep := &MINRESReport{
		ScannerName:               name,
		Preset:                    spec.Preset,
		DimensionN:                n,
		LanczosIterationsRun:      iters,
		PositiveEigenCount:        nPlus,
		NegativeEigenCount:        nMinus,
		ZeroNullEigenCount:        nZero,
		InitialResidualNorm2:      normB,
		FinalResidualNorm2:        finalRes,
		RelativeResidualNorm2:     relRes,
		ResidualTolerance:         tol,
		IndefiniteCondition2:      cond2,
		MaxConditionCap:           condCap,
		ConditionUtilizationPct:   utilPct,
		ClampedConditionRingPct:   ringPct,
		SymmetryVerified:          symOK,
		IndefiniteSaddleConfirmed: indefConfirmed,
		MonotoneResidualVerified:  monotoneOK,
		ResidualConvergedVerified: convOK,
		HealthScorePct:            score,
		Diagnostic:                diag,
		Variables:                 vars,
		Verdict:                   verdict,
		GateMINRESSafe:            gateSafe,
	}
	rep.ProofDigestSHA256 = computeMINRESDigest(rep)
	rep.ScanID = "mnr_" + rep.ProofDigestSHA256[:12]
	return rep, nil
}

func solveTridiagGivensLS(alphas, betas []float64) ([]float64, float64) {
	m := len(alphas)
	R := make([][]float64, m+1)
	for i := 0; i <= m; i++ {
		R[i] = make([]float64, m)
	}
	for j := 0; j < m; j++ {
		if j > 0 {
			R[j-1][j] = betas[j]
		}
		R[j][j] = alphas[j]
		R[j+1][j] = betas[j+1]
	}
	g := make([]float64, m+1)
	g[0] = betas[0]

	for j := 0; j < m; j++ {
		a, b := R[j][j], R[j+1][j]
		r := math.Hypot(a, b)
		if r <= 1e-30 {
			continue
		}
		c, s := a/r, b/r
		for col := j; col < m; col++ {
			top := c*R[j][col] + s*R[j+1][col]
			bot := -s*R[j][col] + c*R[j+1][col]
			R[j][col] = top
			R[j+1][col] = bot
		}
		gt := c*g[j] + s*g[j+1]
		gb := -s*g[j] + c*g[j+1]
		g[j] = gt
		g[j+1] = gb
	}

	y := make([]float64, m)
	for i := m - 1; i >= 0; i-- {
		sum := g[i]
		for col := i + 1; col < m; col++ {
			sum -= R[i][col] * y[col]
		}
		if math.Abs(R[i][i]) > 1e-14 {
			y[i] = sum / R[i][i]
		}
	}
	return y, math.Abs(g[m])
}

func jacobiSymmetricEigenvalues(A []float64, n int) []float64 {
	W := make([]float64, n*n)
	copy(W, A)
	for sweep := 0; sweep < 60; sweep++ {
		maxOff := 0.0
		p, q := 0, 1
		for i := 0; i < n; i++ {
			for j := i + 1; j < n; j++ {
				if v := math.Abs(W[i*n+j]); v > maxOff {
					maxOff = v
					p, q = i, j
				}
			}
		}
		if maxOff <= 1e-14 {
			break
		}
		app := W[p*n+p]
		aqq := W[q*n+q]
		apq := W[p*n+q]
		tau := (aqq - app) / (2.0 * apq)
		var t float64
		if tau >= 0 {
			t = 1.0 / (tau + math.Hypot(1.0, tau))
		} else {
			t = -1.0 / (-tau + math.Hypot(1.0, tau))
		}
		c := 1.0 / math.Hypot(1.0, t)
		s := t * c
		for k := 0; k < n; k++ {
			if k == p || k == q {
				continue
			}
			wkp := W[k*n+p]
			wkq := W[k*n+q]
			W[k*n+p] = c*wkp - s*wkq
			W[p*n+k] = W[k*n+p]
			W[k*n+q] = s*wkp + c*wkq
			W[q*n+k] = W[k*n+q]
		}
		W[p*n+p] = app - t*apq
		W[q*n+q] = aqq + t*apq
		W[p*n+q] = 0
		W[q*n+p] = 0
	}
	out := make([]float64, n)
	for i := 0; i < n; i++ {
		out[i] = W[i*n+i]
	}
	return out
}

func matVec(A []float64, n int, x []float64) []float64 {
	out := make([]float64, n)
	for i := 0; i < n; i++ {
		s := 0.0
		for j := 0; j < n; j++ {
			s += A[i*n+j] * x[j]
		}
		out[i] = s
	}
	return out
}

func dot(a, b []float64) float64 {
	s := 0.0
	for i := range a {
		s += a[i] * b[i]
	}
	return s
}

func vecNorm2(v []float64) float64 {
	return math.Sqrt(dot(v, v))
}

func computeMINRESDigest(r *MINRESReport) string {
	var b strings.Builder
	fmt.Fprintf(&b, "name=%s|preset=%s|verdict=%s|iters=%d|sig=%d:%d:%d|rel=%.4e|cond=%.6f|",
		r.ScannerName, r.Preset, r.Verdict, r.LanczosIterationsRun,
		r.PositiveEigenCount, r.NegativeEigenCount, r.ZeroNullEigenCount, r.RelativeResidualNorm2, r.IndefiniteCondition2)
	for _, v := range r.Variables {
		fmt.Fprintf(&b, "%s:%.8f:%.4e|", v.VarLabel, v.SolvedCoordinate, v.ComponentResAbs)
	}
	sum := sha256.Sum256([]byte(b.String()))
	return hex.EncodeToString(sum[:])
}
