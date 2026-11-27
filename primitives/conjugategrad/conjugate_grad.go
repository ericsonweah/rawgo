// Package conjugategrad implements Hestenes-Stiefel Jacobi-Preconditioned
// Conjugate Gradient (PCG) Krylov subspace solvers for symmetric positive-definite
// microservice backpressure Laplacian systems Ax = b, with A-conjugacy checks,
// cyclic-Jacobi spectral condition number kappa(M^-1 A) analysis, and
// negative-curvature non-SPD refutation using only the Go standard library.
package conjugategrad

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
)

// ConjugateGradSpec configures a Preconditioned Conjugate Gradient Krylov pressure solve.
type ConjugateGradSpec struct {
	SolverName         string      `json:"solver_name"`
	Preset             string      `json:"preset"`
	ServiceNames       []string    `json:"service_names"`
	StiffnessMatrixA   [][]float64 `json:"stiffness_matrix_a"`
	LoadVectorB        []float64   `json:"load_vector_b"`
	ResidualTolerance  float64     `json:"residual_tolerance"`
	ConditionNumberCap float64     `json:"condition_number_cap"`
	WarnConditionFloor float64     `json:"warn_condition_floor"`
}

// KrylovServiceNodeItem summarizes one service's solved equilibrium queue potential x*_i.
type KrylovServiceNodeItem struct {
	ServiceIndex        int     `json:"service_index"`
	ServiceName         string  `json:"service_name"`
	SolvedPressureMS    float64 `json:"solved_pressure_ms"`
	PrecondDiagEntry    float64 `json:"precond_diag_entry"`
	NodeStatus          string  `json:"node_status"`
	ClampedPressurePct  int     `json:"clamped_pressure_pct"`
}

// ConjugateGradReport holds the Krylov PCG trajectory, spectral condition number, and SPD proof.
type ConjugateGradReport struct {
	ScanID                       string                  `json:"scan_id"`
	SolverName                   string                  `json:"solver_name"`
	Preset                       string                  `json:"preset"`
	DimensionN                   int                     `json:"dimension_n"`
	KrylovIterationsRun          int                     `json:"krylov_iterations_run"`
	RelativeResidualNorm         float64                 `json:"relative_residual_norm"`
	PrecondConditionKappa        float64                 `json:"precond_condition_kappa"`
	ConditionNumberCap           float64                 `json:"condition_number_cap"`
	ChebyshevContractionRho      float64                 `json:"chebyshev_contraction_rho"`
	MinRayleighCurvature         float64                 `json:"min_rayleigh_curvature"`
	MaxAConjugacyCosineErr       float64                 `json:"max_a_conjugacy_cosine_err"`
	PeakEquilibriumPressureMS    float64                 `json:"peak_equilibrium_pressure_ms"`
	ConditionUtilizationPct      float64                 `json:"condition_utilization_pct"`
	ClampedConditionRingPct      int                     `json:"clamped_condition_ring_pct"`
	SymmetricPositiveDefiniteOK  bool                    `json:"symmetric_positive_definite_ok"`
	KrylovAConjugacyVerified     bool                    `json:"krylov_a_conjugacy_verified"`
	ResidualConvergedOK          bool                    `json:"residual_converged_ok"`
	HealthScorePct               int                     `json:"health_score_pct"`
	Diagnostic                   string                  `json:"diagnostic"`
	ServicePotentials            []KrylovServiceNodeItem `json:"service_potentials"`
	Verdict                      string                  `json:"verdict"`
	GateConverged                bool                    `json:"gate_converged"`
	ProofDigestSHA256            string                  `json:"proof_digest_sha256"`
}

// PresetConjugateGradSpec returns one of three canonical 6-service Krylov Laplacian presets.
func PresetConjugateGradSpec(preset, solverName string) ConjugateGradSpec {
	name := strings.TrimSpace(solverName)
	if name == "" {
		name = "pcg-krylov-backpressure-v45"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "certified_pcg_krylov_well_conditioned"
	}

	services := []string{
		"ingress_gw",
		"auth_token",
		"catalog_api",
		"checkout_wk",
		"ledger_pg",
		"audit_sink",
	}

	switch p {
	case "ill_conditioned_stiff_coupling_warn":
		// Weakly grounded 6-node path Laplacian L_path + 0.10*I:
		// exact eigenvalues of A are [0.10, 3.832], so preconditioned kappa ~ 34.0 in [20.0, 80.0].
		return ConjugateGradSpec{
			SolverName:         name,
			Preset:             p,
			ServiceNames:       services,
			ResidualTolerance:  1e-10,
			ConditionNumberCap: 80.0,
			WarnConditionFloor: 20.0,
			StiffnessMatrixA: [][]float64{
				{1.10, -1.0, 0.0, 0.0, 0.0, 0.0},
				{-1.0, 2.10, -1.0, 0.0, 0.0, 0.0},
				{0.0, -1.0, 2.10, -1.0, 0.0, 0.0},
				{0.0, 0.0, -1.0, 2.10, -1.0, 0.0},
				{0.0, 0.0, 0.0, -1.0, 2.10, -1.0},
				{0.0, 0.0, 0.0, 0.0, -1.0, 1.10},
			},
			LoadVectorB: []float64{2.4, 1.6, 2.2, 1.5, 2.0, 1.3},
		}

	case "indefinite_negative_feedback_curvature_breach":
		// Unstable retry feedback flips diagonal entry A[2][2] = -1.6 < 0 -> non-SPD negative curvature!
		return ConjugateGradSpec{
			SolverName:         name,
			Preset:             p,
			ServiceNames:       services,
			ResidualTolerance:  1e-10,
			ConditionNumberCap: 80.0,
			WarnConditionFloor: 20.0,
			StiffnessMatrixA: [][]float64{
				{4.0, -1.0, 0.0, 0.0, 0.0, 0.0},
				{-1.0, 4.0, -1.5, 0.0, 0.0, 0.0},
				{0.0, -1.5, -1.6, -1.5, 0.0, 0.0},
				{0.0, 0.0, -1.5, 4.0, -1.0, 0.0},
				{0.0, 0.0, 0.0, -1.0, 4.0, -1.0},
				{0.0, 0.0, 0.0, 0.0, -1.0, 4.0},
			},
			LoadVectorB: []float64{10.0, 12.0, 25.0, 12.0, 10.0, 8.0},
		}

	default:
		// Well-conditioned diagonally dominant SPD mesh (kappa ~ 3.3 <= 20.0 warn floor)
		return ConjugateGradSpec{
			SolverName:         name,
			Preset:             "certified_pcg_krylov_well_conditioned",
			ServiceNames:       services,
			ResidualTolerance:  1e-10,
			ConditionNumberCap: 80.0,
			WarnConditionFloor: 20.0,
			StiffnessMatrixA: [][]float64{
				{4.2, -1.2, 0.0, 0.0, 0.0, -0.4},
				{-1.2, 4.4, -1.2, 0.0, 0.0, 0.0},
				{0.0, -1.2, 4.5, -1.2, 0.0, 0.0},
				{0.0, 0.0, -1.2, 4.4, -1.2, 0.0},
				{0.0, 0.0, 0.0, -1.2, 4.6, -1.2},
				{-0.4, 0.0, 0.0, 0.0, -1.2, 4.2},
			},
			LoadVectorB: []float64{22.0, 19.0, 25.0, 21.0, 24.0, 17.0},
		}
	}
}

// SolveConjugateGradKrylov runs Jacobi-Preconditioned Conjugate Gradient and certifies SPD/Krylov invariants.
func SolveConjugateGradKrylov(spec ConjugateGradSpec) (*ConjugateGradReport, error) {
	n := len(spec.ServiceNames)
	if n < 2 {
		return nil, errors.New("conjugategrad: at least 2 services required")
	}
	if len(spec.StiffnessMatrixA) != n || len(spec.LoadVectorB) != n {
		return nil, errors.New("conjugategrad: matrix A and vector b dimensions must match ServiceNames")
	}
	tol := spec.ResidualTolerance
	if tol <= 0 {
		tol = 1e-10
	}
	condCap := spec.ConditionNumberCap
	if condCap <= 0 {
		condCap = 80.0
	}
	warnCond := spec.WarnConditionFloor
	if warnCond <= 0 || warnCond >= condCap {
		warnCond = 20.0
	}

	asymFrob := 0.0
	diagPositive := true
	invM := make([]float64, n)
	invSqrtM := make([]float64, n)

	for i := 0; i < n; i++ {
		if len(spec.StiffnessMatrixA[i]) != n {
			return nil, fmt.Errorf("conjugategrad: row %d length mismatch", i)
		}
		d := spec.StiffnessMatrixA[i][i]
		if d <= 1e-12 {
			diagPositive = false
			invM[i] = 1.0
			invSqrtM[i] = 1.0
		} else {
			invM[i] = 1.0 / d
			invSqrtM[i] = 1.0 / math.Sqrt(d)
		}
		for j := 0; j < n; j++ {
			v := spec.StiffnessMatrixA[i][j]
			if math.IsNaN(v) || math.IsInf(v, 0) {
				return nil, errors.New("conjugategrad: non-finite entry in A")
			}
			diff := v - spec.StiffnessMatrixA[j][i]
			asymFrob += diff * diff
		}
	}
	symmetricOK := math.Sqrt(asymFrob) <= 1e-8

	matVec := func(v []float64) []float64 {
		out := make([]float64, n)
		for i := 0; i < n; i++ {
			s := 0.0
			for j := 0; j < n; j++ {
				s += spec.StiffnessMatrixA[i][j] * v[j]
			}
			out[i] = s
		}
		return out
	}
	dot := func(a, b []float64) float64 {
		s := 0.0
		for i := 0; i < n; i++ {
			s += a[i] * b[i]
		}
		return s
	}
	norm2 := func(a []float64) float64 { return math.Sqrt(dot(a, a)) }

	bNorm := math.Max(1e-12, norm2(spec.LoadVectorB))
	x := make([]float64, n)
	r := append([]float64(nil), spec.LoadVectorB...)
	z := make([]float64, n)
	for i := 0; i < n; i++ {
		z[i] = invM[i] * r[i]
	}
	pDir := append([]float64(nil), z...)
	rz := dot(r, z)

	var dirs [][]float64
	var aDirs [][]float64
	minRayleigh := math.Inf(1)
	nonPosCurvature := !diagPositive || !symmetricOK
	iters := 0
	maxIter := n * 4

	for k := 0; k < maxIter; k++ {
		if norm2(r)/bNorm <= tol {
			break
		}
		pNorm2 := dot(pDir, pDir)
		if pNorm2 <= 1e-30 {
			break
		}
		q := matVec(pDir)
		pAp := dot(pDir, q)
		rayleigh := pAp / pNorm2
		if rayleigh < minRayleigh {
			minRayleigh = rayleigh
		}
		iters = k + 1
		if pAp <= 1e-12*pNorm2 {
			nonPosCurvature = true
			break
		}

		dirs = append(dirs, append([]float64(nil), pDir...))
		aDirs = append(aDirs, append([]float64(nil), q...))

		alpha := rz / pAp
		for i := 0; i < n; i++ {
			x[i] += alpha * pDir[i]
			r[i] -= alpha * q[i]
		}
		if norm2(r)/bNorm <= tol {
			break
		}
		for i := 0; i < n; i++ {
			z[i] = invM[i] * r[i]
		}
		rzNext := dot(r, z)
		if rzNext <= 1e-30 {
			nonPosCurvature = true
			break
		}
		beta := rzNext / rz
		for i := 0; i < n; i++ {
			pDir[i] = z[i] + beta*pDir[i]
		}
		rz = rzNext
	}
	if math.IsInf(minRayleigh, 1) {
		minRayleigh = 0
	}

	// Verify A-conjugacy of Krylov search directions p_i^T A p_j = 0 (i != j)
	maxConjErr := 0.0
	for i := 0; i < len(dirs); i++ {
		for j := i + 1; j < len(dirs); j++ {
			denom := norm2(dirs[i]) * norm2(aDirs[j])
			if denom > 1e-20 {
				ce := math.Abs(dot(dirs[i], aDirs[j])) / denom
				if ce > maxConjErr {
					maxConjErr = ce
				}
			}
		}
	}
	aConjOK := !nonPosCurvature && maxConjErr <= 1e-6

	// Compute exact spectrum of symmetrically preconditioned matrix S = M^{-1/2} A M^{-1/2} via cyclic Jacobi
	S := make([][]float64, n)
	for i := 0; i < n; i++ {
		S[i] = make([]float64, n)
		for j := 0; j < n; j++ {
			S[i][j] = invSqrtM[i] * (0.5 * (spec.StiffnessMatrixA[i][j] + spec.StiffnessMatrixA[j][i])) * invSqrtM[j]
		}
	}
	eigs := symmetricJacobiEigenvalues(S)
	minEig, maxEig := eigs[0], eigs[len(eigs)-1]
	spdOK := symmetricOK && diagPositive && !nonPosCurvature && minEig > 1e-9

	kappa := condCap * 1.5
	chebRho := 1.0
	if spdOK && minEig > 1e-12 {
		kappa = maxEig / minEig
		sq := math.Sqrt(kappa)
		chebRho = (sq - 1.0) / (sq + 1.0)
	}

	relRes := norm2(r) / bNorm
	resConverged := spdOK && relRes <= 1e-6

	peakPress := 0.0
	for _, xi := range x {
		if math.Abs(xi) > peakPress {
			peakPress = math.Abs(xi)
		}
	}
	nodesOut := make([]KrylovServiceNodeItem, n)
	for i := 0; i < n; i++ {
		status := "EQUILIBRIUM_OK"
		if !spdOK {
			status = "NON_SPD_UNSTABLE"
		} else if kappa >= warnCond {
			status = "STIFF_COUPLED"
		}
		barPct := 100
		if spdOK && peakPress > 1e-9 {
			barPct = clampInt(int(math.Round(100.0*math.Abs(x[i])/peakPress)), 8, 100)
		}
		nodesOut[i] = KrylovServiceNodeItem{
			ServiceIndex:       i + 1,
			ServiceName:        spec.ServiceNames[i],
			SolvedPressureMS:   roundTo(x[i], 3),
			PrecondDiagEntry:   roundTo(spec.StiffnessMatrixA[i][i], 2),
			NodeStatus:         status,
			ClampedPressurePct: barPct,
		}
	}

	utilPct := 100.0 * kappa / condCap
	if !spdOK || !resConverged {
		utilPct = 100.0
	}
	ringPct := clampInt(int(math.Round(utilPct)), 4, 100)

	var verdict, diag string
	var gateOK bool
	var score int

	switch {
	case !spdOK || !resConverged || kappa > condCap:
		verdict = "VIOLATED_NON_SPD_CURVATURE_BREACH"
		gateOK = false
		score = 14
		diag = fmt.Sprintf("Krylov PCG failed SPD/conditioning gate: min_eig=%.3f, min_Rayleigh=%.3f, kappa=%.2f/%.1f.",
			minEig, minRayleigh, kappa, condCap)
	case kappa >= warnCond:
		verdict = "WARN_CONDITION_NUMBER_ELEVATED"
		gateOK = true
		score = 78
		diag = fmt.Sprintf("Krylov PCG converged (rel_res=%.1e in %d steps), but preconditioned kappa=%.2f >= %.1f indicates stiff backpressure coupling.",
			relRes, iters, kappa, warnCond)
	default:
		verdict = "CERTIFIED_PCG_KRYLOV_CONVERGED"
		gateOK = true
		score = 99
		diag = fmt.Sprintf("Certified Hestenes-Stiefel PCG in %d Krylov steps: rel_res=%.1e, kappa=%.2f <= %.1f, Chebyshev rho=%.3f, A-conjugacy=%.1e.",
			iters, relRes, kappa, warnCond, chebRho, maxConjErr)
	}

	rep := &ConjugateGradReport{
		SolverName:                  strings.TrimSpace(spec.SolverName),
		Preset:                      strings.TrimSpace(spec.Preset),
		DimensionN:                  n,
		KrylovIterationsRun:         iters,
		RelativeResidualNorm:        relRes,
		PrecondConditionKappa:       roundTo(kappa, 3),
		ConditionNumberCap:          roundTo(condCap, 2),
		ChebyshevContractionRho:     roundTo(chebRho, 4),
		MinRayleighCurvature:        roundTo(minRayleigh, 4),
		MaxAConjugacyCosineErr:      maxConjErr,
		PeakEquilibriumPressureMS:   roundTo(peakPress, 3),
		ConditionUtilizationPct:     roundTo(utilPct, 2),
		ClampedConditionRingPct:     ringPct,
		SymmetricPositiveDefiniteOK: spdOK,
		KrylovAConjugacyVerified:    aConjOK,
		ResidualConvergedOK:         resConverged,
		HealthScorePct:              score,
		Diagnostic:                  diag,
		ServicePotentials:           nodesOut,
		Verdict:                     verdict,
		GateConverged:               gateOK,
	}
	if rep.SolverName == "" {
		rep.SolverName = "pcg-krylov-backpressure-v45"
	}

	raw, _ := json.Marshal(rep)
	sum := sha256.Sum256(raw)
	rep.ProofDigestSHA256 = hex.EncodeToString(sum[:])
	rep.ScanID = "pcg_" + rep.ProofDigestSHA256[:12]
	return rep, nil
}

func symmetricJacobiEigenvalues(M [][]float64) []float64 {
	n := len(M)
	A := make([][]float64, n)
	for i := 0; i < n; i++ {
		A[i] = append([]float64(nil), M[i]...)
	}
	for sweep := 0; sweep < 50; sweep++ {
		off := 0.0
		for p := 0; p < n; p++ {
			for q := p + 1; q < n; q++ {
				off += A[p][q] * A[p][q]
			}
		}
		if math.Sqrt(off) <= 1e-13 {
			break
		}
		for p := 0; p < n; p++ {
			for q := p + 1; q < n; q++ {
				apq := A[p][q]
				if math.Abs(apq) <= 1e-14 {
					continue
				}
				tau := (A[q][q] - A[p][p]) / (2.0 * apq)
				var t float64
				if tau >= 0 {
					t = 1.0 / (tau + math.Sqrt(1.0+tau*tau))
				} else {
					t = -1.0 / (-tau + math.Sqrt(1.0+tau*tau))
				}
				c := 1.0 / math.Sqrt(1.0+t*t)
				s := t * c
				app := A[p][p] - t*apq
				aqq := A[q][q] + t*apq
				A[p][p] = app
				A[q][q] = aqq
				A[p][q] = 0
				A[q][p] = 0
				for r := 0; r < n; r++ {
					if r == p || r == q {
						continue
					}
					arp, arq := A[r][p], A[r][q]
					A[r][p] = c*arp - s*arq
					A[p][r] = A[r][p]
					A[r][q] = s*arp + c*arq
					A[q][r] = A[r][q]
				}
			}
		}
	}
	eigs := make([]float64, n)
	for i := 0; i < n; i++ {
		eigs[i] = A[i][i]
	}
	for i := 0; i < n; i++ {
		for j := i + 1; j < n; j++ {
			if eigs[j] < eigs[i] {
				eigs[i], eigs[j] = eigs[j], eigs[i]
			}
		}
	}
	return eigs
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

func roundTo(v float64, places int) float64 {
	p := math.Pow10(places)
	return math.Round(v*p) / p
}
