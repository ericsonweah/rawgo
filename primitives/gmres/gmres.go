// Package gmres implements Saad-Schultz Restarted GMRES(m) over orthonormal
// Arnoldi subspaces via Modified Gram-Schmidt re-orthogonalization and
// progressive plane Givens rotations on upper-Hessenberg least-squares
// problems, solving non-symmetric microservice request-routing and Markov
// drift systems Ax = b using only the Go standard library.
package gmres

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
)

// GMRESSpec configures a Restarted GMRES(m) Arnoldi-Givens non-symmetric solve.
type GMRESSpec struct {
	SolverName           string      `json:"solver_name"`
	Preset               string      `json:"preset"`
	ServiceNames         []string    `json:"service_names"`
	DriftMatrixA         [][]float64 `json:"drift_matrix_a"`
	InflowVectorB        []float64   `json:"inflow_vector_b"`
	KrylovSubspaceDimM   int         `json:"krylov_subspace_dim_m"`
	MaxRestarts          int         `json:"max_restarts"`
	WarnRestartThreshold int         `json:"warn_restart_threshold"`
	RelativeTolerance    float64     `json:"relative_tolerance"`
}

// GMRESServiceFlowItem summarizes one directed service node's solved steady-state flow & skew.
type GMRESServiceFlowItem struct {
	ServiceIndex        int     `json:"service_index"`
	ServiceName         string  `json:"service_name"`
	SolvedFlowRateRPS   float64 `json:"solved_flow_rate_rps"`
	AsymmetrySkewNorm   float64 `json:"asymmetry_skew_norm"`
	NodeStatus          string  `json:"node_status"`
	ClampedFlowBarPct   int     `json:"clamped_flow_bar_pct"`
}

// GMRESReport holds the Restarted GMRES(m) solution, Arnoldi orthonormality proof, and field-of-values audit.
type GMRESReport struct {
	ScanID                        string                 `json:"scan_id"`
	SolverName                    string                 `json:"solver_name"`
	Preset                        string                 `json:"preset"`
	DimensionN                    int                    `json:"dimension_n"`
	KrylovSubspaceDimM            int                    `json:"krylov_subspace_dim_m"`
	RestartCyclesUsed             int                    `json:"restart_cycles_used"`
	MaxRestartsAllowed            int                    `json:"max_restarts_allowed"`
	TotalArnoldiSteps             int                    `json:"total_arnoldi_steps"`
	GivensRotationsApplied        int                    `json:"givens_rotations_applied"`
	RelativeResidualNorm          float64                `json:"relative_residual_norm"`
	NonSymmetryRatioPct           float64                `json:"non_symmetry_ratio_pct"`
	SymmetricPartMinEigenvalue    float64                `json:"symmetric_part_min_eigenvalue"`
	MaxArnoldiOrthogonalityErr    float64                `json:"max_arnoldi_orthogonality_err"`
	PeakSolvedFlowRPS             float64                `json:"peak_solved_flow_rps"`
	RestartBudgetUtilizationPct   float64                `json:"restart_budget_utilization_pct"`
	ClampedRestartRingPct         int                    `json:"clamped_restart_ring_pct"`
	CoerciveFieldOfValuesOK       bool                   `json:"coercive_field_of_values_ok"`
	ArnoldiOrthonormalityVerified bool                   `json:"arnoldi_orthonormality_verified"`
	ResidualConvergedOK           bool                   `json:"residual_converged_ok"`
	HealthScorePct                int                    `json:"health_score_pct"`
	Diagnostic                    string                 `json:"diagnostic"`
	ServiceFlows                  []GMRESServiceFlowItem `json:"service_flows"`
	Verdict                       string                 `json:"verdict"`
	GateConverged                 bool                   `json:"gate_converged"`
	ProofDigestSHA256             string                 `json:"proof_digest_sha256"`
}

// PresetGMRESSpec returns one of three canonical non-symmetric GMRES(m) drift presets.
func PresetGMRESSpec(preset, solverName string) GMRESSpec {
	name := strings.TrimSpace(solverName)
	if name == "" {
		name = "gmres-arnoldi-drift-v46"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "certified_gmres_arnoldi_non_symmetric"
	}

	services := []string{
		"edge_ingress_gw",
		"authn_token_svc",
		"checkout_router",
		"inventory_reserve",
		"ledger_journal",
		"async_webhook_fan",
	}

	switch p {
	case "convective_skew_multi_restart_warn":
		// Strongly convective directed 6-service feedback ring solved with narrow Krylov window m=2:
		// requires multiple outer restart cycles (>=3) while remaining coercive (sym part min eig > 0).
		return GMRESSpec{
			SolverName:           name,
			Preset:               p,
			ServiceNames:         services,
			KrylovSubspaceDimM:   2,
			MaxRestarts:          14,
			WarnRestartThreshold: 2,
			RelativeTolerance:    1e-8,
			DriftMatrixA: [][]float64{
				{3.2, -1.5, 0.2, 0.0, 0.0, 0.9},
				{0.8, 3.4, -1.6, 0.1, 0.0, 0.0},
				{0.0, 0.7, 3.1, -1.5, 0.2, 0.0},
				{0.0, 0.0, 0.8, 3.3, -1.6, 0.1},
				{0.1, 0.0, 0.0, 0.7, 3.2, -1.5},
				{-1.3, 0.2, 0.0, 0.0, 0.8, 3.4},
			},
			InflowVectorB: []float64{180.0, 95.0, 140.0, 110.0, 85.0, 65.0},
		}

	case "stagnated_indefinite_arnoldi_breach":
		// Non-coercive supercritical retry-storm coupling: symmetric part (A + A^T)/2 has negative
		// eigenvalues and narrow GMRES(1) stagnates far above tolerance.
		return GMRESSpec{
			SolverName:           name,
			Preset:               p,
			ServiceNames:         services,
			KrylovSubspaceDimM:   1,
			MaxRestarts:          3,
			WarnRestartThreshold: 2,
			RelativeTolerance:    1e-8,
			DriftMatrixA: [][]float64{
				{0.35, -2.40, 0.50, 0.00, 0.00, 1.90},
				{2.30, 0.30, -2.20, 0.40, 0.00, 0.00},
				{-0.40, 2.25, 0.35, -2.10, 0.30, 0.00},
				{0.00, -0.30, 2.15, 0.30, -2.25, 0.40},
				{0.30, 0.00, -0.25, 2.20, 0.35, -2.30},
				{-2.10, 0.35, 0.00, -0.30, 2.35, 0.30},
			},
			InflowVectorB: []float64{210.0, 130.0, 165.0, 140.0, 115.0, 95.0},
		}

	default:
		return GMRESSpec{
			SolverName:           name,
			Preset:               "certified_gmres_arnoldi_non_symmetric",
			ServiceNames:         services,
			KrylovSubspaceDimM:   6,
			MaxRestarts:          6,
			WarnRestartThreshold: 2,
			RelativeTolerance:    1e-10,
			DriftMatrixA: [][]float64{
				{4.5, -1.2, -0.6, 0.0, 0.0, 0.2},
				{0.3, 4.2, -1.1, -0.4, 0.0, 0.0},
				{0.0, 0.2, 4.0, -1.3, -0.5, 0.0},
				{0.0, 0.0, 0.3, 4.4, -1.0, -0.4},
				{0.1, 0.0, 0.0, 0.2, 4.3, -1.2},
				{-0.4, 0.1, 0.0, 0.0, 0.3, 4.6},
			},
			InflowVectorB: []float64{220.0, 115.0, 150.0, 125.0, 90.0, 70.0},
		}
	}
}

// SolveGMRESArnoldi executes Jacobi-preconditioned Restarted GMRES(m) with Modified Gram-Schmidt + Givens rotations.
func SolveGMRESArnoldi(spec GMRESSpec) (*GMRESReport, error) {
	n := len(spec.DriftMatrixA)
	if n < 2 {
		return nil, errors.New("gmres: dimension n must be >= 2")
	}
	if len(spec.InflowVectorB) != n {
		return nil, fmt.Errorf("gmres: inflow_vector_b length %d != %d", len(spec.InflowVectorB), n)
	}
	for i := 0; i < n; i++ {
		if len(spec.DriftMatrixA[i]) != n {
			return nil, fmt.Errorf("gmres: row %d length %d != %d", i, len(spec.DriftMatrixA[i]), n)
		}
		for j := 0; j < n; j++ {
			v := spec.DriftMatrixA[i][j]
			if math.IsNaN(v) || math.IsInf(v, 0) {
				return nil, errors.New("gmres: non-finite entry in drift_matrix_a")
			}
		}
		if math.IsNaN(spec.InflowVectorB[i]) || math.IsInf(spec.InflowVectorB[i], 0) {
			return nil, errors.New("gmres: non-finite entry in inflow_vector_b")
		}
	}

	names := make([]string, n)
	for i := 0; i < n; i++ {
		if i < len(spec.ServiceNames) && strings.TrimSpace(spec.ServiceNames[i]) != "" {
			names[i] = strings.TrimSpace(spec.ServiceNames[i])
		} else {
			names[i] = fmt.Sprintf("svc_%02d", i+1)
		}
	}

	m := spec.KrylovSubspaceDimM
	if m <= 0 {
		m = n
	}
	if m > n {
		m = n
	}
	maxRestarts := spec.MaxRestarts
	if maxRestarts <= 0 {
		maxRestarts = 6
	}
	warnRestarts := spec.WarnRestartThreshold
	if warnRestarts <= 0 {
		warnRestarts = 2
	}
	tol := spec.RelativeTolerance
	if tol <= 0 {
		tol = 1e-9
	}

	// Non-symmetry ratio ||A - A^T||_F / ||A||_F and symmetric part S = (A + A^T)/2
	frobA2 := 0.0
	frobSkew2 := 0.0
	symPart := make([][]float64, n)
	rowSkew := make([]float64, n)
	invDiag := make([]float64, n)
	singularDiag := false

	for i := 0; i < n; i++ {
		symPart[i] = make([]float64, n)
		d := math.Abs(spec.DriftMatrixA[i][i])
		if d < 1e-12 {
			singularDiag = true
			invDiag[i] = 1.0
		} else {
			invDiag[i] = 1.0 / d
		}
		rs2 := 0.0
		for j := 0; j < n; j++ {
			aij := spec.DriftMatrixA[i][j]
			aji := spec.DriftMatrixA[j][i]
			frobA2 += aij * aij
			diff := aij - aji
			frobSkew2 += diff * diff
			rs2 += diff * diff
			symPart[i][j] = 0.5 * (aij + aji)
		}
		rowSkew[i] = math.Sqrt(rs2)
	}

	nonSymPct := 0.0
	if frobA2 > 1e-24 {
		nonSymPct = 100.0 * math.Sqrt(frobSkew2/frobA2)
	}
	symMinEig := cyclicJacobiMinEigenvalue(symPart)
	coerciveOK := !singularDiag && symMinEig > 1e-6

	applyPrecondA := func(v []float64) []float64 {
		out := make([]float64, n)
		for i := 0; i < n; i++ {
			sum := 0.0
			row := spec.DriftMatrixA[i]
			for j := 0; j < n; j++ {
				sum += row[j] * v[j]
			}
			out[i] = invDiag[i] * sum
		}
		return out
	}

	bNorm := vecNorm2(spec.InflowVectorB)
	if bNorm < 1e-15 {
		bNorm = 1.0
	}
	bTilde := make([]float64, n)
	for i := 0; i < n; i++ {
		bTilde[i] = invDiag[i] * spec.InflowVectorB[i]
	}
	bTildeNorm := vecNorm2(bTilde)
	if bTildeNorm < 1e-15 {
		bTildeNorm = 1.0
	}

	x := make([]float64, n)
	cyclesUsed := 0
	arnoldiSteps := 0
	givensCount := 0
	maxOrthoErr := 0.0

	for cycle := 1; cycle <= maxRestarts; cycle++ {
		// r = M^-1 (b - A x)
		r := make([]float64, n)
		for i := 0; i < n; i++ {
			ax := 0.0
			for j := 0; j < n; j++ {
				ax += spec.DriftMatrixA[i][j] * x[j]
			}
			r[i] = invDiag[i] * (spec.InflowVectorB[i] - ax)
		}
		beta := vecNorm2(r)
		if beta/bTildeNorm <= tol {
			break
		}
		cyclesUsed = cycle

		V := make([][]float64, m+1)
		V[0] = scaleVec(r, 1.0/beta)

		H := make([][]float64, m+1)
		for i := 0; i <= m; i++ {
			H[i] = make([]float64, m)
		}
		cs := make([]float64, m)
		sn := make([]float64, m)
		g := make([]float64, m+1)
		g[0] = beta

		kSteps := 0
		for j := 0; j < m; j++ {
			arnoldiSteps++
			kSteps = j + 1
			w := applyPrecondA(V[j])

			// Two-pass Modified Gram-Schmidt for machine-precision Arnoldi orthonormality
			for pass := 0; pass < 2; pass++ {
				for i := 0; i <= j; i++ {
					hij := dotVec(V[i], w)
					H[i][j] += hij
					for idx := 0; idx < n; idx++ {
						w[idx] -= hij * V[i][idx]
					}
				}
			}
			hNext := vecNorm2(w)
			H[j+1][j] = hNext
			if hNext > 1e-14 {
				V[j+1] = scaleVec(w, 1.0/hNext)
			} else {
				V[j+1] = make([]float64, n)
			}

			// Apply prior Givens rotations to H[0..j][j]
			for i := 0; i < j; i++ {
				tmp := cs[i]*H[i][j] + sn[i]*H[i+1][j]
				H[i+1][j] = -sn[i]*H[i][j] + cs[i]*H[i+1][j]
				H[i][j] = tmp
			}

			// Form j-th plane Givens rotation zeroing H[j+1][j]
			hyp := math.Hypot(H[j][j], H[j+1][j])
			if hyp < 1e-15 {
				cs[j] = 1.0
				sn[j] = 0.0
			} else {
				cs[j] = H[j][j] / hyp
				sn[j] = H[j+1][j] / hyp
			}
			givensCount++
			H[j][j] = cs[j]*H[j][j] + sn[j]*H[j+1][j]
			H[j+1][j] = 0.0

			g[j+1] = -sn[j] * g[j]
			g[j] = cs[j] * g[j]

			if math.Abs(g[j+1])/bTildeNorm <= tol || hNext <= 1e-14 {
				break
			}
		}

		// Audit ||V_k^T V_k - I_k||_F
		orthoErr2 := 0.0
		for a := 0; a < kSteps; a++ {
			for b := 0; b < kSteps; b++ {
				ip := dotVec(V[a], V[b])
				want := 0.0
				if a == b {
					want = 1.0
				}
				d := ip - want
				orthoErr2 += d * d
			}
		}
		orthoErr := math.Sqrt(orthoErr2)
		if orthoErr > maxOrthoErr {
			maxOrthoErr = orthoErr
		}

		// Solve upper-triangular R_k y = g[0:kSteps]
		y := make([]float64, kSteps)
		for i := kSteps - 1; i >= 0; i-- {
			rhs := g[i]
			for col := i + 1; col < kSteps; col++ {
				rhs -= H[i][col] * y[col]
			}
			if math.Abs(H[i][i]) > 1e-15 {
				y[i] = rhs / H[i][i]
			}
		}
		for j := 0; j < kSteps; j++ {
			for idx := 0; idx < n; idx++ {
				x[idx] += V[j][idx] * y[j]
			}
		}

		// Check true unpreconditioned relative residual
		trueRes := computeTrueResidualNorm(spec.DriftMatrixA, x, spec.InflowVectorB) / bNorm
		if trueRes <= tol*10.0 && math.Abs(g[kSteps])/bTildeNorm <= tol {
			break
		}
	}

	relRes := computeTrueResidualNorm(spec.DriftMatrixA, x, spec.InflowVectorB) / bNorm
	orthoOK := maxOrthoErr <= 1e-10
	convOK := !singularDiag && relRes <= math.Max(tol*10.0, 1e-7)

	peakFlow := 0.0
	for i := 0; i < n; i++ {
		af := math.Abs(x[i])
		if af > peakFlow {
			peakFlow = af
		}
	}
	if peakFlow < 1e-9 {
		peakFlow = 1.0
	}

	utilPct := 100.0 * float64(cyclesUsed) / float64(maxRestarts)
	if !convOK || !coerciveOK {
		utilPct = 100.0
	}
	ringPct := clampInt(int(math.Round(utilPct)), 8, 100)

	var verdict, diag string
	var gateOK bool
	var score int

	switch {
	case !convOK || !coerciveOK || !orthoOK:
		verdict = "VIOLATED_ARNOLDI_STAGNATION_OR_SINGULAR"
		gateOK = false
		score = 16
		diag = fmt.Sprintf("GMRES(%d) stagnated or non-coercive drift: rel_res=%.2e (tol=%.1e), sym_min_eig=%.3f, cycles=%d/%d.",
			m, relRes, tol, symMinEig, cyclesUsed, maxRestarts)
	case cyclesUsed >= warnRestarts:
		verdict = "WARN_RESTART_CYCLES_ELEVATED"
		gateOK = true
		score = 82
		diag = fmt.Sprintf("GMRES(%d) converged (rel_res=%.2e, non-sym=%.1f%%), but required %d/%d outer restart cycles (%d Arnoldi steps).",
			m, relRes, nonSymPct, cyclesUsed, maxRestarts, arnoldiSteps)
	default:
		verdict = "CERTIFIED_GMRES_ARNOLDI_CONVERGED"
		gateOK = true
		score = 99
		diag = fmt.Sprintf("Certified GMRES(%d) Arnoldi-Givens convergence in %d cycle (%d steps, %d Givens): rel_res=%.2e, ||V^TV-I||_F=%.1e, non-sym=%.1f%%.",
			m, cyclesUsed, arnoldiSteps, givensCount, relRes, maxOrthoErr, nonSymPct)
	}

	flows := make([]GMRESServiceFlowItem, n)
	for i := 0; i < n; i++ {
		st := "ARNOLDI_EQUILIBRIUM"
		switch verdict {
		case "WARN_RESTART_CYCLES_ELEVATED":
			if rowSkew[i] > 1.8 {
				st = "CONVECTIVE_RESTART"
			}
		case "VIOLATED_ARNOLDI_STAGNATION_OR_SINGULAR":
			st = "DRIFT_STAGNATED"
		}
		barPct := clampInt(int(math.Round(100.0*math.Abs(x[i])/peakFlow)), 8, 100)
		flows[i] = GMRESServiceFlowItem{
			ServiceIndex:      i + 1,
			ServiceName:       names[i],
			SolvedFlowRateRPS: roundTo(x[i], 4),
			AsymmetrySkewNorm: roundTo(rowSkew[i], 4),
			NodeStatus:        st,
			ClampedFlowBarPct: barPct,
		}
	}

	rep := &GMRESReport{
		SolverName:                    strings.TrimSpace(spec.SolverName),
		Preset:                        strings.TrimSpace(spec.Preset),
		DimensionN:                    n,
		KrylovSubspaceDimM:            m,
		RestartCyclesUsed:             cyclesUsed,
		MaxRestartsAllowed:            maxRestarts,
		TotalArnoldiSteps:             arnoldiSteps,
		GivensRotationsApplied:        givensCount,
		RelativeResidualNorm:          relRes,
		NonSymmetryRatioPct:           roundTo(nonSymPct, 2),
		SymmetricPartMinEigenvalue:    roundTo(symMinEig, 4),
		MaxArnoldiOrthogonalityErr:    maxOrthoErr,
		PeakSolvedFlowRPS:             roundTo(peakFlow, 3),
		RestartBudgetUtilizationPct:   roundTo(utilPct, 2),
		ClampedRestartRingPct:         ringPct,
		CoerciveFieldOfValuesOK:       coerciveOK,
		ArnoldiOrthonormalityVerified: orthoOK,
		ResidualConvergedOK:           convOK,
		HealthScorePct:                score,
		Diagnostic:                    diag,
		ServiceFlows:                  flows,
		Verdict:                       verdict,
		GateConverged:                 gateOK,
	}
	if rep.SolverName == "" {
		rep.SolverName = "gmres-arnoldi-drift-v46"
	}

	raw, _ := json.Marshal(rep)
	sum := sha256.Sum256(raw)
	rep.ProofDigestSHA256 = hex.EncodeToString(sum[:])
	rep.ScanID = "gmr_" + rep.ProofDigestSHA256[:12]
	return rep, nil
}

func cyclicJacobiMinEigenvalue(sym [][]float64) float64 {
	n := len(sym)
	a := make([][]float64, n)
	for i := 0; i < n; i++ {
		a[i] = make([]float64, n)
		copy(a[i], sym[i])
	}
	for sweep := 0; sweep < 45; sweep++ {
		off := 0.0
		for p := 0; p < n; p++ {
			for q := p + 1; q < n; q++ {
				off += a[p][q] * a[p][q]
			}
		}
		if math.Sqrt(off) < 1e-13 {
			break
		}
		for p := 0; p < n; p++ {
			for q := p + 1; q < n; q++ {
				apq := a[p][q]
				if math.Abs(apq) < 1e-15 {
					continue
				}
				tau := (a[q][q] - a[p][p]) / (2.0 * apq)
				var t float64
				if tau >= 0 {
					t = 1.0 / (tau + math.Sqrt(1.0+tau*tau))
				} else {
					t = -1.0 / (-tau + math.Sqrt(1.0+tau*tau))
				}
				c := 1.0 / math.Sqrt(1.0+t*t)
				s := t * c
				app := a[p][p]
				aqq := a[q][q]
				a[p][p] = app - t*apq
				a[q][q] = aqq + t*apq
				a[p][q] = 0
				a[q][p] = 0
				for r := 0; r < n; r++ {
					if r == p || r == q {
						continue
					}
					arp := a[r][p]
					arq := a[r][q]
					a[r][p] = c*arp - s*arq
					a[p][r] = a[r][p]
					a[r][q] = s*arp + c*arq
					a[q][r] = a[r][q]
				}
			}
		}
	}
	minEig := a[0][0]
	for i := 1; i < n; i++ {
		if a[i][i] < minEig {
			minEig = a[i][i]
		}
	}
	return minEig
}

func computeTrueResidualNorm(a [][]float64, x, b []float64) float64 {
	n := len(b)
	sum2 := 0.0
	for i := 0; i < n; i++ {
		ax := 0.0
		for j := 0; j < n; j++ {
			ax += a[i][j] * x[j]
		}
		d := b[i] - ax
		sum2 += d * d
	}
	return math.Sqrt(sum2)
}

func dotVec(a, b []float64) float64 {
	s := 0.0
	for i := range a {
		s += a[i] * b[i]
	}
	return s
}

func vecNorm2(v []float64) float64 {
	return math.Sqrt(dotVec(v, v))
}

func scaleVec(v []float64, alpha float64) []float64 {
	out := make([]float64, len(v))
	for i := range v {
		out[i] = v[i] * alpha
	}
	return out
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
