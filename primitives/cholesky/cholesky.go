package cholesky

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
)

// CholeskySpec configures Banachiewicz-Cholesky SPD L*L^T and diagonal-pivoted P*A*P^T = L*D*L^T Sylvester inertia certification.
type CholeskySpec struct {
	MatrixName      string      `json:"matrix_name"`
	Preset          string      `json:"preset"`
	HostNodeLabels  []string    `json:"host_node_labels"`
	SymmetricMatrix [][]float64 `json:"symmetric_matrix"`
	LoadVectorB     []float64   `json:"load_vector_b"`
	MaxConditionCap float64     `json:"max_condition_cap"`
	ZeroPivotTol    float64     `json:"zero_pivot_tol"`
}

// CholeskyPivotItem reports L_kk / D_k diagonal pivot and solved response for one bare-metal NUMA/RDMA node.
type CholeskyPivotItem struct {
	NodeIndex        int     `json:"node_index"`
	NodeLabel        string  `json:"node_label"`
	CholeskyDiagLkk  float64 `json:"cholesky_diag_lkk"`
	LDLPivotDk       float64 `json:"ldl_pivot_dk"`
	SolvedResponseX  float64 `json:"solved_response_x"`
	PivotSign        string  `json:"pivot_sign"` // POSITIVE, ZERO, NEGATIVE
	ClampedPivotPct  int     `json:"clamped_pivot_pct"`
}

// CholeskyReport captures Banachiewicz-Cholesky L*L^T and Sylvester inertia (n_+, n_-, n_0) certificates.
type CholeskyReport struct {
	ProofID                     string              `json:"proof_id"`
	MatrixName                  string              `json:"matrix_name"`
	Preset                      string              `json:"preset"`
	DimensionN                  int                 `json:"dimension_n"`
	InertiaPositivePlus         int                 `json:"inertia_positive_plus"`
	InertiaNegativeMinus        int                 `json:"inertia_negative_minus"`
	InertiaZeroNull             int                 `json:"inertia_zero_null"`
	BreakdownMinorIndex         int                 `json:"breakdown_minor_index"`
	MinCholeskyDiagLkk          float64             `json:"min_cholesky_diag_lkk"`
	MaxCholeskyDiagLkk          float64             `json:"max_cholesky_diag_lkk"`
	MinLDLPivotDk               float64             `json:"min_ldl_pivot_dk"`
	LogDeterminant              float64             `json:"log_determinant"`
	SpectralCondition2          float64             `json:"spectral_condition_2"`
	MaxConditionCap             float64             `json:"max_condition_cap"`
	SymmetryDefectFrob          float64             `json:"symmetry_defect_frob"`
	LLTBackwardRelErr           float64             `json:"llt_backward_rel_err"`
	LDLTBackwardRelErr          float64             `json:"ldlt_backward_rel_err"`
	LinearSolveRelResidual      float64             `json:"linear_solve_rel_residual"`
	ConditionUtilizationPct     float64             `json:"condition_utilization_pct"`
	ClampedConditionRingPct     int                 `json:"clamped_condition_ring_pct"`
	SymmetricVerified           bool                `json:"symmetric_verified"`
	StrictSPDVerified           bool                `json:"strict_spd_verified"`
	LLTReconstructionVerified   bool                `json:"llt_reconstruction_verified"`
	TriangularSolveVerified     bool                `json:"triangular_solve_verified"`
	AssuranceScorePct           int                 `json:"assurance_score_pct"`
	Diagnostic                  string              `json:"diagnostic"`
	PivotItems                  []CholeskyPivotItem `json:"pivot_items"`
	Verdict                     string              `json:"verdict"`
	GateSPDInertiaSafe          bool                `json:"gate_spd_inertia_safe"`
	ProofDigestSHA256           string              `json:"proof_digest_sha256"`
}

// PresetCholeskySpec returns deterministic NUMA/RDMA stiffness & affinity Gramian presets.
func PresetCholeskySpec(preset, matrixName string) CholeskySpec {
	name := strings.TrimSpace(matrixName)
	if name == "" {
		name = "cholesky-numa-stiffness-v48"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "certified_cholesky_spd_inertia_positive"
	}

	labels := []string{
		"numa0_nvme_bus",
		"numa1_rdma_nic",
		"numa2_l3_fabric",
		"numa3_pcie_root",
		"numa4_mem_ctrl",
	}

	switch p {
	case "near_semidefinite_high_kappa_warn":
		// Weakly damped chain yields SPD (5, 0, 0) with trailing Schur pivot d_5 ~ 0.287 and kappa_2 ~ 118 in [70%..99%] of 150 cap.
		a := [][]float64{
			{10.0, -4.8, 0.0, 0.0, 0.0},
			{-4.8, 10.0, -4.8, 0.0, 0.0},
			{0.0, -4.8, 10.0, -4.8, 0.0},
			{0.0, 0.0, -4.8, 10.0, -4.8},
			{0.0, 0.0, 0.0, -4.8, 3.72},
		}
		return CholeskySpec{
			MatrixName:      name,
			Preset:          p,
			HostNodeLabels:  labels,
			SymmetricMatrix: a,
			LoadVectorB:     []float64{18.0, 12.0, 15.0, 10.0, 8.0},
			MaxConditionCap: 150.0,
			ZeroPivotTol:    1e-11,
		}

	case "indefinite_saddle_inertia_breach":
		// Negative principal minor creates indefinite Sylvester inertia (4, 1, 0): unpivoted L*L^T breaks down cleanly!
		a := [][]float64{
			{8.0, -2.0, 0.5, 0.0, 0.0},
			{-2.0, 7.0, -1.5, 0.5, 0.0},
			{0.5, -1.5, -1.2, -1.0, 0.0},
			{0.0, 0.5, -1.0, 6.5, -1.5},
			{0.0, 0.0, 0.0, -1.5, 7.5},
		}
		return CholeskySpec{
			MatrixName:      name,
			Preset:          p,
			HostNodeLabels:  labels,
			SymmetricMatrix: a,
			LoadVectorB:     []float64{14.0, 11.0, 9.0, 13.0, 10.0},
			MaxConditionCap: 150.0,
			ZeroPivotTol:    1e-11,
		}

	default:
		// Strongly diagonally dominant SPD stiffness matrix (inertia = (5, 0, 0), kappa_2 ~ 3.4 << 150).
		a := [][]float64{
			{9.0, -2.0, -0.5, 0.0, -0.5},
			{-2.0, 8.5, -1.8, -0.4, 0.0},
			{-0.5, -1.8, 9.2, -1.6, -0.5},
			{0.0, -0.4, -1.6, 8.8, -1.9},
			{-0.5, 0.0, -0.5, -1.9, 9.5},
		}
		return CholeskySpec{
			MatrixName:      name,
			Preset:          "certified_cholesky_spd_inertia_positive",
			HostNodeLabels:  labels,
			SymmetricMatrix: a,
			LoadVectorB:     []float64{24.0, 19.0, 22.0, 17.0, 21.0},
			MaxConditionCap: 150.0,
			ZeroPivotTol:    1e-11,
		}
	}
}

// CertifyCholeskyInertia runs Banachiewicz-Cholesky L*L^T and Bunch-Kaufman/pivoted L*D*L^T Sylvester inertia analysis.
func CertifyCholeskyInertia(spec CholeskySpec) (*CholeskyReport, error) {
	n := len(spec.SymmetricMatrix)
	if n == 0 {
		return nil, errors.New("cholesky: empty matrix")
	}
	if len(spec.LoadVectorB) != n {
		return nil, fmt.Errorf("cholesky: load_vector_b len=%d, want %d", len(spec.LoadVectorB), n)
	}
	if len(spec.HostNodeLabels) != n {
		return nil, fmt.Errorf("cholesky: host_node_labels len=%d, want %d", len(spec.HostNodeLabels), n)
	}
	for i := 0; i < n; i++ {
		if len(spec.SymmetricMatrix[i]) != n {
			return nil, fmt.Errorf("cholesky: row %d len=%d, want %d", i, len(spec.SymmetricMatrix[i]), n)
		}
	}

	condCap := spec.MaxConditionCap
	if condCap <= 0 {
		condCap = 150.0
	}
	zeroTol := spec.ZeroPivotTol
	if zeroTol <= 0 {
		zeroTol = 1e-11
	}
	name := strings.TrimSpace(spec.MatrixName)
	if name == "" {
		name = "cholesky-numa-stiffness-v48"
	}

	A := make([]float64, n*n)
	symErr2 := 0.0
	frobA2 := 0.0
	for i := 0; i < n; i++ {
		for j := 0; j < n; j++ {
			v := 0.5 * (spec.SymmetricMatrix[i][j] + spec.SymmetricMatrix[j][i])
			A[i*n+j] = v
			frobA2 += v * v
			diff := spec.SymmetricMatrix[i][j] - spec.SymmetricMatrix[j][i]
			symErr2 += diff * diff
		}
	}
	frobA := math.Max(1e-12, math.Sqrt(frobA2))
	symDefect := math.Sqrt(symErr2)
	symOK := symDefect <= 1e-10*frobA

	// 1. Symmetric Bunch-Kaufman (1x1 / 2x2 block) P*A*P^T = L*D*L^T for exact Sylvester inertia (n_+, n_-, n_0)
	nPlus, nMinus, nZero, minDiagD, ldltBackErr := computeSymmetricInertiaLDLT(A, n, frobA, zeroTol)

	// 2. Unpivoted Banachiewicz-Cholesky A = L * L^T
	L := make([]float64, n*n)
	spdOK := true
	breakdownIdx := -1
	minLkk := math.Inf(1)
	maxLkk := 0.0
	logDet := 0.0

	for i := 0; i < n; i++ {
		for j := 0; j <= i; j++ {
			sum := A[i*n+j]
			for k := 0; k < j; k++ {
				sum -= L[i*n+k] * L[j*n+k]
			}
			if i == j {
				if sum <= zeroTol {
					spdOK = false
					if breakdownIdx < 0 {
						breakdownIdx = i + 1
					}
					break
				}
				lkk := math.Sqrt(sum)
				L[i*n+i] = lkk
				if lkk < minLkk {
					minLkk = lkk
				}
				if lkk > maxLkk {
					maxLkk = lkk
				}
				logDet += 2.0 * math.Log(lkk)
			} else {
				L[i*n+j] = sum / L[j*n+j]
			}
		}
		if !spdOK {
			break
		}
	}
	if !spdOK {
		minLkk = 0
		logDet = math.NaN()
	}

	lltBackErr := 0.0
	lltOK := false
	solveRelRes := 1.0
	solveOK := false
	cond2 := math.Inf(1)
	xSol := make([]float64, n)

	if spdOK && nPlus == n && nMinus == 0 && nZero == 0 {
		// Verify ||A - L*L^T||_F / ||A||_F
		err2 := 0.0
		for i := 0; i < n; i++ {
			for j := 0; j < n; j++ {
				limit := i
				if j < limit {
					limit = j
				}
				llt := 0.0
				for k := 0; k <= limit; k++ {
					llt += L[i*n+k] * L[j*n+k]
				}
				d := A[i*n+j] - llt
				err2 += d * d
			}
		}
		lltBackErr = math.Sqrt(err2) / frobA
		lltOK = lltBackErr <= 1e-11

		// Solve L * y = b, L^T * x = y
		xSol = solveCholeskyLLT(L, n, spec.LoadVectorB)
		normB2 := 0.0
		res2 := 0.0
		for i := 0; i < n; i++ {
			ax := 0.0
			for j := 0; j < n; j++ {
				ax += A[i*n+j] * xSol[j]
			}
			r := ax - spec.LoadVectorB[i]
			res2 += r * r
			normB2 += spec.LoadVectorB[i] * spec.LoadVectorB[i]
		}
		solveRelRes = math.Sqrt(res2) / math.Max(1e-12, math.Sqrt(normB2))
		solveOK = solveRelRes <= 1e-11

		// Estimate exact spectral condition number kappa_2(A) = lambda_max(A) / lambda_min(A)
		cond2 = estimateSPDCond2(A, L, n)
	} else {
		logDet = 0
		cond2 = condCap * 2.0
	}

	maxRef := math.Max(1e-9, maxLkk)
	pivots := make([]CholeskyPivotItem, n)
	for i := 0; i < n; i++ {
		lkk := L[i*n+i]
		dk := A[i*n+i]
		if spdOK {
			dk = lkk * lkk
		}
		sign := "POSITIVE"
		if !spdOK && i+1 >= breakdownIdx && breakdownIdx > 0 {
			if A[i*n+i] < -zeroTol {
				sign = "NEGATIVE"
			} else if i+1 == breakdownIdx {
				sign = "NEGATIVE"
			}
		}
		pct := 0
		if spdOK {
			pct = int(math.Round((lkk / maxRef) * 100.0))
			if pct > 100 {
				pct = 100
			}
		}
		pivots[i] = CholeskyPivotItem{
			NodeIndex:       i,
			NodeLabel:       spec.HostNodeLabels[i],
			CholeskyDiagLkk: lkk,
			LDLPivotDk:      dk,
			SolvedResponseX: xSol[i],
			PivotSign:       sign,
			ClampedPivotPct: pct,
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

	verdict := "CERTIFIED_CHOLESKY_SPD_INERTIA_POSITIVE"
	gateSafe := true
	score := 99
	var diag string

	switch {
	case !symOK || !spdOK || !lltOK || !solveOK || nMinus > 0 || nZero > 0 || cond2 > condCap:
		verdict = "VIOLATED_INDEFINITE_SYLVESTER_INERTIA"
		gateSafe = false
		score = 24
		diag = fmt.Sprintf("Sylvester inertia (%d+, %d-, %d0) rejected %s: minor breakdown=%d, kappa_2=%.2f (cap=%.1f).",
			nPlus, nMinus, nZero, name, breakdownIdx, cond2, condCap)
	case utilPct >= 70.0:
		verdict = "WARN_NEAR_SEMIDEFINITE_HIGH_KAPPA"
		gateSafe = true
		score = 84
		diag = fmt.Sprintf("SPD inertia (%d+, 0-, 00) certified near cone boundary on %s: kappa_2=%.2f/%.1f (%.1f%%), min L_kk=%.4f.",
			nPlus, name, cond2, condCap, utilPct, minLkk)
	default:
		diag = fmt.Sprintf("Banachiewicz-Cholesky L*L^T certified on %s: inertia=(%d+, 0-, 00), kappa_2=%.2f, ||A-LL^T||/||A||=%.1e.",
			name, nPlus, cond2, lltBackErr)
	}

	rep := &CholeskyReport{
		MatrixName:                name,
		Preset:                    spec.Preset,
		DimensionN:                n,
		InertiaPositivePlus:       nPlus,
		InertiaNegativeMinus:      nMinus,
		InertiaZeroNull:           nZero,
		BreakdownMinorIndex:       breakdownIdx,
		MinCholeskyDiagLkk:        minLkk,
		MaxCholeskyDiagLkk:        maxLkk,
		MinLDLPivotDk:             minDiagD,
		LogDeterminant:            logDet,
		SpectralCondition2:        cond2,
		MaxConditionCap:           condCap,
		SymmetryDefectFrob:        symDefect,
		LLTBackwardRelErr:         lltBackErr,
		LDLTBackwardRelErr:        ldltBackErr,
		LinearSolveRelResidual:    solveRelRes,
		ConditionUtilizationPct:   utilPct,
		ClampedConditionRingPct:   ringPct,
		SymmetricVerified:         symOK,
		StrictSPDVerified:         spdOK && nPlus == n,
		LLTReconstructionVerified: lltOK,
		TriangularSolveVerified:   solveOK,
		AssuranceScorePct:         score,
		Diagnostic:                diag,
		PivotItems:                pivots,
		Verdict:                   verdict,
		GateSPDInertiaSafe:        gateSafe,
	}
	rep.ProofDigestSHA256 = computeCholeskyDigest(rep)
	rep.ProofID = "chl_" + rep.ProofDigestSHA256[:12]
	return rep, nil
}

func solveCholeskyLLT(L []float64, n int, b []float64) []float64 {
	y := make([]float64, n)
	for i := 0; i < n; i++ {
		s := b[i]
		for k := 0; k < i; k++ {
			s -= L[i*n+k] * y[k]
		}
		y[i] = s / L[i*n+i]
	}
	x := make([]float64, n)
	for i := n - 1; i >= 0; i-- {
		s := y[i]
		for k := i + 1; k < n; k++ {
			s -= L[k*n+i] * x[k]
		}
		x[i] = s / L[i*n+i]
	}
	return x
}

func estimateSPDCond2(A, L []float64, n int) float64 {
	if n <= 1 {
		return 1.0
	}
	u := make([]float64, n)
	for i := 0; i < n; i++ {
		u[i] = 1.0 / math.Sqrt(float64(n))
	}
	w := make([]float64, n)
	lamMax := 1.0
	for step := 0; step < 40; step++ {
		nm2 := 0.0
		for i := 0; i < n; i++ {
			s := 0.0
			for j := 0; j < n; j++ {
				s += A[i*n+j] * u[j]
			}
			w[i] = s
			nm2 += s * s
		}
		nm := math.Sqrt(nm2)
		if nm <= 1e-30 {
			break
		}
		lamMax = nm
		for i := 0; i < n; i++ {
			u[i] = w[i] / nm
		}
	}

	for i := 0; i < n; i++ {
		u[i] = 1.0 / math.Sqrt(float64(n))
	}
	invMax := 1.0
	for step := 0; step < 40; step++ {
		z := solveCholeskyLLT(L, n, u)
		nm2 := 0.0
		for _, v := range z {
			nm2 += v * v
		}
		nm := math.Sqrt(nm2)
		if nm <= 1e-30 {
			break
		}
		invMax = nm
		for i := 0; i < n; i++ {
			u[i] = z[i] / nm
		}
	}
	return lamMax * invMax
}

// computeSymmetricInertiaLDLT computes exact Sylvester inertia (n_+, n_-, n_0) via Bunch-Kaufman 1x1 / 2x2 symmetric pivoting.
func computeSymmetricInertiaLDLT(A []float64, n int, frobA, zeroTol float64) (nPlus, nMinus, nZero int, minD, relErr float64) {
	W := make([]float64, n*n)
	copy(W, A)
	L := make([]float64, n*n)
	D := make([]float64, n*n)
	perm := make([]int, n)
	for i := 0; i < n; i++ {
		perm[i] = i
		L[i*n+i] = 1.0
	}

	alphaBK := (1.0 + math.Sqrt(17.0)) / 8.0
	minD = math.Inf(1)

	swapSymmetric := func(k, p int) {
		if k == p {
			return
		}
		perm[k], perm[p] = perm[p], perm[k]
		for j := 0; j < n; j++ {
			W[k*n+j], W[p*n+j] = W[p*n+j], W[k*n+j]
		}
		for i := 0; i < n; i++ {
			W[i*n+k], W[i*n+p] = W[i*n+p], W[i*n+k]
		}
		for j := 0; j < k; j++ {
			L[k*n+j], L[p*n+j] = L[p*n+j], L[k*n+j]
		}
	}

	k := 0
	for k < n {
		// Find largest diagonal and off-diagonal in active trailing submatrix k..n-1
		bestDiagIdx := k
		bestDiagAbs := math.Abs(W[k*n+k])
		for i := k + 1; i < n; i++ {
			if v := math.Abs(W[i*n+i]); v > bestDiagAbs {
				bestDiagAbs = v
				bestDiagIdx = i
			}
		}
		bestOffR, bestOffC := k, k
		bestOffAbs := 0.0
		for i := k + 1; i < n; i++ {
			for j := k; j < i; j++ {
				if v := math.Abs(W[i*n+j]); v > bestOffAbs {
					bestOffAbs = v
					bestOffR = i
					bestOffC = j
				}
			}
		}

		if math.Max(bestDiagAbs, bestOffAbs) <= zeroTol {
			nZero += n - k
			minD = math.Min(minD, 0)
			break
		}

		use1x1 := bestDiagAbs >= alphaBK*bestOffAbs || k == n-1
		if use1x1 {
			swapSymmetric(k, bestDiagIdx)
			dk := W[k*n+k]
			D[k*n+k] = dk
			if dk > zeroTol {
				nPlus++
			} else if dk < -zeroTol {
				nMinus++
			} else {
				nZero++
			}
			if dk < minD {
				minD = dk
			}
			for i := k + 1; i < n; i++ {
				lik := W[i*n+k] / dk
				L[i*n+k] = lik
			}
			for i := k + 1; i < n; i++ {
				for j := k + 1; j <= i; j++ {
					W[i*n+j] -= L[i*n+k] * dk * L[j*n+k]
					W[j*n+i] = W[i*n+j]
				}
			}
			k++
		} else {
			// 2x2 symmetric block pivot on (bestOffC, bestOffR)
			swapSymmetric(k, bestOffC)
			targetR := bestOffR
			if targetR == k {
				targetR = bestOffC
			}
			swapSymmetric(k+1, targetR)

			d11 := W[k*n+k]
			d21 := W[(k+1)*n+k]
			d22 := W[(k+1)*n+(k+1)]
			D[k*n+k] = d11
			D[k*n+(k+1)] = d21
			D[(k+1)*n+k] = d21
			D[(k+1)*n+(k+1)] = d22

			// Eigenvalues of 2x2 symmetric block [[d11, d21], [d21, d22]]
			tr := d11 + d22
			det := d11*d22 - d21*d21
			disc := math.Sqrt(math.Max(0, tr*tr-4.0*det))
			e1 := 0.5 * (tr - disc)
			e2 := 0.5 * (tr + disc)
			for _, ev := range []float64{e1, e2} {
				if ev > zeroTol {
					nPlus++
				} else if ev < -zeroTol {
					nMinus++
				} else {
					nZero++
				}
				if ev < minD {
					minD = ev
				}
			}

			// Inverse of 2x2 block for Schur complement update
			inv11 := d22 / det
			inv12 := -d21 / det
			inv22 := d11 / det
			for i := k + 2; i < n; i++ {
				w1 := W[i*n+k]
				w2 := W[i*n+(k+1)]
				L[i*n+k] = w1*inv11 + w2*inv12
				L[i*n+(k+1)] = w1*inv12 + w2*inv22
			}
			for i := k + 2; i < n; i++ {
				for j := k + 2; j <= i; j++ {
					li1, li2 := L[i*n+k], L[i*n+(k+1)]
					lj1, lj2 := L[j*n+k], L[j*n+(k+1)]
					upd := li1*(d11*lj1+d21*lj2) + li2*(d21*lj1+d22*lj2)
					W[i*n+j] -= upd
					W[j*n+i] = W[i*n+j]
				}
			}
			k += 2
		}
	}

	// Verify ||P*A*P^T - L*D*L^T||_F / ||A||_F
	ld := make([]float64, n*n)
	for i := 0; i < n; i++ {
		for j := 0; j < n; j++ {
			s := 0.0
			for q := 0; q < n; q++ {
				s += L[i*n+q] * D[q*n+j]
			}
			ld[i*n+j] = s
		}
	}
	err2 := 0.0
	for i := 0; i < n; i++ {
		for j := 0; j < n; j++ {
			s := 0.0
			for q := 0; q < n; q++ {
				s += ld[i*n+q] * L[j*n+q]
			}
			diff := A[perm[i]*n+perm[j]] - s
			err2 += diff * diff
		}
	}
	relErr = math.Sqrt(err2) / frobA
	if math.IsInf(minD, 1) {
		minD = 0
	}
	return nPlus, nMinus, nZero, minD, relErr
}

func computeCholeskyDigest(r *CholeskyReport) string {
	var b strings.Builder
	fmt.Fprintf(&b, "name=%s|preset=%s|verdict=%s|n=%d|in=%d:%d:%d|cond=%.8f|llt=%.4e|ldlt=%.4e|",
		r.MatrixName, r.Preset, r.Verdict, r.DimensionN, r.InertiaPositivePlus, r.InertiaNegativeMinus, r.InertiaZeroNull,
		r.SpectralCondition2, r.LLTBackwardRelErr, r.LDLTBackwardRelErr)
	for _, p := range r.PivotItems {
		fmt.Fprintf(&b, "%s:%.8f:%.8f|", p.NodeLabel, p.CholeskyDiagLkk, p.SolvedResponseX)
	}
	sum := sha256.Sum256([]byte(b.String()))
	return hex.EncodeToString(sum[:])
}
