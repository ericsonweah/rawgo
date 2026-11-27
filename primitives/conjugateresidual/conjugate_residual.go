// Package conjugateresidual implements the Stiefel-Hestenes Conjugate Residual (CR)
// short-recurrence Krylov solver for Hermitian/symmetric indefinite linear conservation
// systems A x = b, monotonically minimizing ||b - A x_k||_2 via A^2-orthogonal directions
// without squaring the condition number via normal equations A^T A.
package conjugateresidual

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"sort"
)

// ConjugateResidualSpec defines a symmetric (possibly indefinite) conservation system A x = b.
type ConjugateResidualSpec struct {
	ScannerName       string      `json:"scanner_name"`
	Preset            string      `json:"preset,omitempty"`
	StateLabels       []string    `json:"state_labels"`
	OperatorA         [][]float64 `json:"operator_a"`
	RightHandSideB    []float64   `json:"right_hand_side_b"`
	ResidualTolerance float64     `json:"residual_tolerance"`
	MaxIterations     int         `json:"max_iterations"`
	MaxConditionCap   float64     `json:"max_condition_cap"`
}

// CRStateVariableItem captures one solved conservation state, its component residual, and eigenvalue.
type CRStateVariableItem struct {
	StateIndex       int     `json:"state_index"`
	StateLabel       string  `json:"state_label"`
	SolvedValue      float64 `json:"solved_value"`
	ComponentResAbs  float64 `json:"component_res_abs"`
	EigenSpectrumVal float64 `json:"eigen_spectrum_val"`
	SpectrumPolarity string  `json:"spectrum_polarity"`
	ClampedMagPct    int     `json:"clamped_mag_pct"`
}

// ConjugateResidualReport contains the machine-checkable Stiefel-Hestenes CR convergence certificate.
type ConjugateResidualReport struct {
	ScanID                     string                `json:"scan_id"`
	ScannerName                string                `json:"scanner_name"`
	Preset                     string                `json:"preset"`
	DimensionN                 int                   `json:"dimension_n"`
	CRIterationsRun            int                   `json:"cr_iterations_run"`
	PositiveEigenCount         int                   `json:"positive_eigen_count"`
	NegativeEigenCount         int                   `json:"negative_eigen_count"`
	ZeroEigenCount             int                   `json:"zero_eigen_count"`
	RhoSignFlipsCount          int                   `json:"rho_sign_flips_count"`
	InitialResidualNorm2       float64               `json:"initial_residual_norm_2"`
	FinalResidualNorm2         float64               `json:"final_residual_norm_2"`
	RelativeResidualNorm2      float64               `json:"relative_residual_norm_2"`
	ResidualTolerance          float64               `json:"residual_tolerance"`
	SpectralCondition2         float64               `json:"spectral_condition_2"`
	NormalEqConditionSaved2    float64               `json:"normal_eq_condition_saved_2"`
	MaxConditionCap            float64               `json:"max_condition_cap"`
	AOrthogonalityLossMax      float64               `json:"a_orthogonality_loss_max"`
	ConditionUtilizationPct    float64               `json:"condition_utilization_pct"`
	ClampedConditionRingPct    int                   `json:"clamped_condition_ring_pct"`
	SymmetryVerified           bool                  `json:"symmetry_verified"`
	IndefiniteOperatorVerified bool                  `json:"indefinite_operator_verified"`
	MonotonicResidualVerified  bool                  `json:"monotonic_residual_verified"`
	AOrthogonalityVerified     bool                  `json:"a_orthogonality_verified"`
	ResidualConvergedVerified  bool                  `json:"residual_converged_verified"`
	HealthScorePct             int                   `json:"health_score_pct"`
	Diagnostic                 string                `json:"diagnostic"`
	Variables                  []CRStateVariableItem `json:"variables"`
	Verdict                    string                `json:"verdict"`
	GateCRSafe                 bool                  `json:"gate_cr_safe"`
	ProofDigestSHA256          string                `json:"proof_digest_sha256"`
}

// PresetConjugateResidualSpec returns deterministic symmetric indefinite conservation systems.
func PresetConjugateResidualSpec(preset, scannerName string) ConjugateResidualSpec {
	name := scannerName
	if name == "" {
		name = "conjugate-residual-indefinite-v50"
	}
	labels := []string{
		"ingress_flux_u0",
		"egress_flux_u1",
		"queue_pot_u2",
		"thermal_head_u3",
		"dual_bal_l4",
		"dual_cap_l5",
	}

	switch preset {
	case "ill_conditioned_indefinite_high_kappa_warn":
		// Symmetric indefinite 6x6 with weak negative mode ~ -0.092 and max mode ~ 12.50:
		// kappa_2(A) ~ 135.9 (90.6% of 150.0 cap >= 85% warn), avoiding kappa_2(A^T A) ~ 18,465!
		a := [][]float64{
			{12.5, 0.20, 0.00, 0.00, 0.00, 0.015},
			{0.20, 9.80, 0.25, 0.00, 0.00, 0.00},
			{0.00, 0.25, 7.40, 0.18, 0.00, 0.00},
			{0.00, 0.00, 0.18, 5.60, -0.20, 0.00},
			{0.00, 0.00, 0.00, -0.20, -2.80, 0.00},
			{0.015, 0.00, 0.00, 0.00, 0.00, -0.092},
		}
		return ConjugateResidualSpec{
			ScannerName:       name,
			Preset:            preset,
			StateLabels:       labels,
			OperatorA:         a,
			RightHandSideB:    []float64{3.2, -2.1, 1.9, 2.4, -1.7, 0.45},
			ResidualTolerance: 1e-10,
			MaxIterations:     24,
			MaxConditionCap:   150.0,
		}
	case "singular_nullspace_or_isotropic_breakdown_breach":
		// Rank-deficient symmetric operator (Row 5 == Row 4) with inconsistent RHS b[5] != b[4].
		a := [][]float64{
			{5.2, 0.30, 0.00, 0.00, 0.00, 0.00},
			{0.30, 6.1, 0.25, 0.00, 0.00, 0.00},
			{0.00, 0.25, 4.9, -0.20, 0.00, 0.00},
			{0.00, 0.00, -0.20, -3.5, 0.00, 0.00},
			{0.00, 0.00, 0.00, 0.00, 2.0, 2.0},
			{0.00, 0.00, 0.00, 0.00, 2.0, 2.0},
		}
		return ConjugateResidualSpec{
			ScannerName:       name,
			Preset:            preset,
			StateLabels:       labels,
			OperatorA:         a,
			RightHandSideB:    []float64{2.0, -1.5, 1.8, 2.2, 3.0, -1.0},
			ResidualTolerance: 1e-9,
			MaxIterations:     24,
			MaxConditionCap:   90.0,
		}
	default:
		if preset == "" {
			preset = "certified_cr_indefinite_conservation_converged"
		}
		a := [][]float64{
			{5.0, 0.35, 0.00, 0.00, -0.25, 0.00},
			{0.35, 6.2, 0.28, 0.00, 0.00, -0.30},
			{0.00, 0.28, 4.8, 0.22, 0.20, 0.00},
			{0.00, 0.00, 0.22, 7.1, 0.00, 0.25},
			{-0.25, 0.00, 0.20, 0.00, -3.4, 0.18},
			{0.00, -0.30, 0.00, 0.25, 0.18, -4.6},
		}
		return ConjugateResidualSpec{
			ScannerName:       name,
			Preset:            preset,
			StateLabels:       labels,
			OperatorA:         a,
			RightHandSideB:    []float64{2.4, -1.8, 3.1, 1.5, -2.2, 2.9},
			ResidualTolerance: 1e-10,
			MaxIterations:     24,
			MaxConditionCap:   90.0,
		}
	}
}

func matVec(a [][]float64, x []float64) []float64 {
	n := len(x)
	out := make([]float64, n)
	for i := 0; i < n; i++ {
		s := 0.0
		for j := 0; j < n; j++ {
			s += a[i][j] * x[j]
		}
		out[i] = s
	}
	return out
}

func dotVec(u, v []float64) float64 {
	s := 0.0
	for i := range u {
		s += u[i] * v[i]
	}
	return s
}

func norm2Vec(u []float64) float64 {
	return math.Sqrt(dotVec(u, u))
}

func jacobiSymmetricEigenvalues(a [][]float64) []float64 {
	n := len(a)
	m := make([][]float64, n)
	for i := 0; i < n; i++ {
		m[i] = make([]float64, n)
		copy(m[i], a[i])
	}
	for sweep := 0; sweep < 80; sweep++ {
		maxOff := 0.0
		p, q := 0, 1
		for i := 0; i < n; i++ {
			for j := i + 1; j < n; j++ {
				if math.Abs(m[i][j]) > maxOff {
					maxOff = math.Abs(m[i][j])
					p, q = i, j
				}
			}
		}
		if maxOff < 1e-13 {
			break
		}
		tau := (m[q][q] - m[p][p]) / (2.0 * m[p][q])
		var t float64
		if tau >= 0 {
			t = 1.0 / (tau + math.Sqrt(1.0+tau*tau))
		} else {
			t = -1.0 / (-tau + math.Sqrt(1.0+tau*tau))
		}
		c := 1.0 / math.Sqrt(1.0+t*t)
		s := t * c
		app := m[p][p]
		aqq := m[q][q]
		apq := m[p][q]
		m[p][p] = app - t*apq
		m[q][q] = aqq + t*apq
		m[p][q] = 0
		m[q][p] = 0
		for k := 0; k < n; k++ {
			if k != p && k != q {
				akp := m[k][p]
				akq := m[k][q]
				m[k][p] = c*akp - s*akq
				m[p][k] = m[k][p]
				m[k][q] = s*akp + c*akq
				m[q][k] = m[k][q]
			}
		}
	}
	eigs := make([]float64, n)
	for i := 0; i < n; i++ {
		eigs[i] = m[i][i]
	}
	sort.Float64s(eigs)
	return eigs
}

// ScanConjugateResidual executes Stiefel-Hestenes Conjugate Residual (CR) on A x = b
// and certifies monotonic 2-norm residual descent and A^2-search-direction orthogonality.
func ScanConjugateResidual(spec ConjugateResidualSpec) (*ConjugateResidualReport, error) {
	n := len(spec.OperatorA)
	if n == 0 || len(spec.RightHandSideB) != n || len(spec.StateLabels) != n {
		return nil, errors.New("conjugateresidual: operator_a, right_hand_side_b, and state_labels must have matching non-zero dimension")
	}
	symOK := true
	for i := 0; i < n; i++ {
		if len(spec.OperatorA[i]) != n {
			return nil, fmt.Errorf("conjugateresidual: row %d length (%d) != %d", i, len(spec.OperatorA[i]), n)
		}
		for j := i + 1; j < n; j++ {
			if math.Abs(spec.OperatorA[i][j]-spec.OperatorA[j][i]) > 1e-9 {
				symOK = false
			}
		}
	}
	tol := spec.ResidualTolerance
	if tol <= 0 {
		tol = 1e-10
	}
	maxIter := spec.MaxIterations
	if maxIter <= 0 {
		maxIter = 4 * n
	}
	capCond := spec.MaxConditionCap
	if capCond <= 0 {
		capCond = 100.0
	}

	bNorm := norm2Vec(spec.RightHandSideB)
	if bNorm <= 1e-15 {
		return nil, errors.New("conjugateresidual: right_hand_side_b must be non-zero")
	}

	x := make([]float64, n)
	r := make([]float64, n)
	copy(r, spec.RightHandSideB)
	p := make([]float64, n)
	copy(p, r)
	q := matVec(spec.OperatorA, p) // q_k = A p_k
	s := make([]float64, n)
	copy(s, q) // s_0 = A r_0 = A p_0
	rho := dotVec(r, s)

	prevResNorm := norm2Vec(r)
	initResNorm := prevResNorm
	monotonicOK := true
	rhoFlips := 0
	prevRhoSign := 0
	if rho > 1e-15 {
		prevRhoSign = 1
	} else if rho < -1e-15 {
		prevRhoSign = -1
	}

	qBasis := make([][]float64, 0, maxIter)
	itersRun := 0
	breakdown := false

	for k := 0; k < maxIter; k++ {
		curRes := norm2Vec(r)
		if curRes/bNorm <= tol {
			break
		}
		qNorm2 := dotVec(q, q)
		if qNorm2 <= 1e-24 || math.Abs(rho) <= 1e-24 {
			breakdown = true
			break
		}
		qUnit := make([]float64, n)
		qNorm := math.Sqrt(qNorm2)
		for i := 0; i < n; i++ {
			qUnit[i] = q[i] / qNorm
		}
		qBasis = append(qBasis, qUnit)

		alpha := rho / qNorm2
		for i := 0; i < n; i++ {
			x[i] += alpha * p[i]
			r[i] -= alpha * q[i]
		}
		itersRun++

		nextRes := norm2Vec(r)
		if nextRes > prevResNorm+1e-11 {
			monotonicOK = false
		}
		prevResNorm = nextRes
		if nextRes/bNorm <= tol {
			break
		}

		s = matVec(spec.OperatorA, r)
		rhoNext := dotVec(r, s)
		curSign := 0
		if rhoNext > 1e-15 {
			curSign = 1
		} else if rhoNext < -1e-15 {
			curSign = -1
		}
		if prevRhoSign != 0 && curSign != 0 && curSign != prevRhoSign {
			rhoFlips++
		}
		if curSign != 0 {
			prevRhoSign = curSign
		}
		if math.Abs(rho) <= 1e-24 {
			breakdown = true
			break
		}
		beta := rhoNext / rho
		for i := 0; i < n; i++ {
			p[i] = r[i] + beta*p[i]
			q[i] = s[i] + beta*q[i]
		}
		rho = rhoNext
	}

	// True residual r_true = b - A x
	ax := matVec(spec.OperatorA, x)
	trueResVec := make([]float64, n)
	for i := 0; i < n; i++ {
		trueResVec[i] = spec.RightHandSideB[i] - ax[i]
	}
	finalRes := norm2Vec(trueResVec)
	relRes := finalRes / bNorm
	convergedOK := relRes <= tol && symOK

	// Measure A^2-orthogonality loss max_{i<j} |<q_i, q_j>| / (||q_i|| ||q_j||)
	maxOrthoLoss := 0.0
	for i := 0; i < len(qBasis); i++ {
		for j := i + 1; j < len(qBasis); j++ {
			loss := math.Abs(dotVec(qBasis[i], qBasis[j]))
			if loss > maxOrthoLoss {
				maxOrthoLoss = loss
			}
		}
	}
	aOrthoOK := maxOrthoLoss <= 1e-6

	eigs := jacobiSymmetricEigenvalues(spec.OperatorA)
	posCnt, negCnt, zeroCnt := 0, 0, 0
	maxAbsEig := 0.0
	minAbsNonZeroEig := math.Inf(1)
	for _, ev := range eigs {
		ab := math.Abs(ev)
		if ab <= 1e-8 {
			zeroCnt++
		} else {
			if ev > 0 {
				posCnt++
			} else {
				negCnt++
			}
			if ab > maxAbsEig {
				maxAbsEig = ab
			}
			if ab < minAbsNonZeroEig {
				minAbsNonZeroEig = ab
			}
		}
	}
	cond2 := 1.0
	if zeroCnt > 0 || math.IsInf(minAbsNonZeroEig, 1) || minAbsNonZeroEig <= 0 {
		cond2 = capCond * 10.0
	} else {
		cond2 = maxAbsEig / minAbsNonZeroEig
	}
	normalEqCond2 := cond2 * cond2
	indefiniteOK := posCnt > 0 && negCnt > 0

	maxStateAbs := 1e-9
	for _, v := range x {
		if math.Abs(v) > maxStateAbs {
			maxStateAbs = math.Abs(v)
		}
	}
	vars := make([]CRStateVariableItem, n)
	for i := 0; i < n; i++ {
		pol := "POSITIVE_PRIMAL"
		if math.Abs(eigs[i]) <= 1e-8 {
			pol = "SINGULAR_NULL"
		} else if eigs[i] < 0 {
			pol = "NEGATIVE_INDEFINITE"
		}
		vars[i] = CRStateVariableItem{
			StateIndex:       i,
			StateLabel:       spec.StateLabels[i],
			SolvedValue:      x[i],
			ComponentResAbs:  math.Abs(trueResVec[i]),
			EigenSpectrumVal: eigs[i],
			SpectrumPolarity: pol,
			ClampedMagPct:    max(4, min(100, int(math.Round((math.Abs(x[i])/maxStateAbs)*100.0)))),
		}
	}

	condUtilPct := (cond2 / capCond) * 100.0
	ringPct := max(0, min(100, int(math.Round(condUtilPct))))

	verdict := "CERTIFIED_CONJUGATE_RESIDUAL_MONOTONIC_CONVERGED"
	gateSafe := true
	score := 99
	diag := fmt.Sprintf("Stiefel-Hestenes CR converged in %d/%d steps: rel_res=%.2e <= %.1e, signature=(%d+/%d-/%d0), kappa_2(A)=%.2f (avoided normal-eq kappa^2=%.1f), max A-ortho loss=%.2e.",
		itersRun, maxIter, relRes, tol, posCnt, negCnt, zeroCnt, cond2, normalEqCond2, maxOrthoLoss)

	if !symOK || zeroCnt > 0 || !convergedOK || !monotonicOK || cond2 > capCond {
		verdict = "VIOLATED_SINGULAR_KERNEL_OR_CR_BREAKDOWN"
		gateSafe = false
		score = 19
		ringPct = 100
		diag = fmt.Sprintf("Conjugate Residual breakdown/breach: zero_eigs=%d, breakdown=%v, rel_res=%.2e (tol %.1e), kappa_2=%.2f vs cap %.1f.",
			zeroCnt, breakdown, relRes, tol, cond2, capCond)
	} else if condUtilPct >= 85.0 || maxOrthoLoss > 1e-4 {
		verdict = "WARN_INDEFINITE_HIGH_KAPPA_OR_NEAR_ISOTROPIC"
		gateSafe = true
		score = 84
		diag = fmt.Sprintf("Conjugate Residual converged with high indefinite conditioning warning: kappa_2(A)=%.2f/%.1f (%.1f%%, normal-eq kappa^2=%.0f avoided), rel_res=%.2e.",
			cond2, capCond, condUtilPct, normalEqCond2, relRes)
	}

	name := spec.ScannerName
	if name == "" {
		name = "conjugate-residual-indefinite"
	}
	preset := spec.Preset
	if preset == "" {
		preset = "custom"
	}

	canon := fmt.Sprintf("conjugateresidual|%s|%s|%d|%d|%d|%d|%d|%.3e|%.4f|%s",
		name, preset, n, itersRun, posCnt, negCnt, zeroCnt, relRes, cond2, verdict)
	sum := sha256.Sum256([]byte(canon))
	digest := hex.EncodeToString(sum[:])

	return &ConjugateResidualReport{
		ScanID:                     "cjr_" + digest[:12],
		ScannerName:                name,
		Preset:                     preset,
		DimensionN:                 n,
		CRIterationsRun:            itersRun,
		PositiveEigenCount:         posCnt,
		NegativeEigenCount:         negCnt,
		ZeroEigenCount:             zeroCnt,
		RhoSignFlipsCount:          rhoFlips,
		InitialResidualNorm2:       initResNorm,
		FinalResidualNorm2:         finalRes,
		RelativeResidualNorm2:      relRes,
		ResidualTolerance:          tol,
		SpectralCondition2:         cond2,
		NormalEqConditionSaved2:    normalEqCond2,
		MaxConditionCap:            capCond,
		AOrthogonalityLossMax:      maxOrthoLoss,
		ConditionUtilizationPct:    condUtilPct,
		ClampedConditionRingPct:    ringPct,
		SymmetryVerified:           symOK,
		IndefiniteOperatorVerified: indefiniteOK,
		MonotonicResidualVerified:  monotonicOK,
		AOrthogonalityVerified:     aOrthoOK,
		ResidualConvergedVerified:  convergedOK,
		HealthScorePct:             score,
		Diagnostic:                 diag,
		Variables:                  vars,
		Verdict:                    verdict,
		GateCRSafe:                 gateSafe,
		ProofDigestSHA256:          digest,
	}, nil
}
