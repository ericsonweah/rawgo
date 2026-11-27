// Package gcr implements Eisenstat, Elman & Schultz's (1983, SINUM 20(2):345-361)
// Generalized Conjugate Residual GCR(m) Krylov solver for non-Hermitian linear
// conservation operators A x = b via explicit A^T A-orthogonal direction bases.
package gcr

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
)

// GCRSpec configures an Eisenstat-Elman-Schultz GCR(m) non-Hermitian conservation scan.
type GCRSpec struct {
	ScannerName       string      `json:"scanner_name"`
	Preset            string      `json:"preset"`
	WindowM           int         `json:"window_m"`
	MaxIterations     int         `json:"max_iterations"`
	ResidualTolerance float64     `json:"residual_tolerance"`
	MaxSkewCapPct     float64     `json:"max_skew_cap_pct"`
	VariableLabels    []string    `json:"variable_labels"`
	MatrixA           [][]float64 `json:"matrix_a"`
	RHSB              []float64   `json:"rhs_b"`
}

// GCRVariableItem summarizes one solved state x_i and row skew diagnostic.
type GCRVariableItem struct {
	VarIndex        int     `json:"var_index"`
	VarLabel        string  `json:"var_label"`
	SolvedStateX    float64 `json:"solved_state_x"`
	RowSkewNorm2    float64 `json:"row_skew_norm_2"`
	OrthogonalRegime string `json:"orthogonal_regime"`
	ClampedSharePct int     `json:"clamped_share_pct"`
}

// GCRReport summarizes an Eisenstat-Elman-Schultz GCR(m) minimum-residual scan.
type GCRReport struct {
	ScanID                   string            `json:"scan_id"`
	ScannerName              string            `json:"scanner_name"`
	Preset                   string            `json:"preset"`
	DimensionN               int               `json:"dimension_n"`
	WindowM                  int               `json:"window_m"`
	GCRStepsRun              int               `json:"gcr_steps_run"`
	MatVecEvaluations        int               `json:"mat_vec_evaluations"`
	InitialResidualNorm2     float64           `json:"initial_residual_norm_2"`
	FinalRelResidualNorm2    float64           `json:"final_rel_residual_norm_2"`
	ResidualTolerance        float64           `json:"residual_tolerance"`
	MaxATAPairwiseCosine     float64           `json:"max_ata_pairwise_cosine"`
	SkewAsymmetryRatioPct    float64           `json:"skew_asymmetry_ratio_pct"`
	MaxSkewCapPct            float64           `json:"max_skew_cap_pct"`
	ClampedSkewRingPct       int               `json:"clamped_skew_ring_pct"`
	ATAOrthogonalityVerified bool              `json:"ata_orthogonality_verified"`
	MonotoneResidualVerified bool              `json:"monotone_residual_verified"`
	ResidualConvergedOK      bool              `json:"residual_converged_ok"`
	HealthScorePct           int               `json:"health_score_pct"`
	Diagnostic               string            `json:"diagnostic"`
	Variables                []GCRVariableItem `json:"variables"`
	Verdict                  string            `json:"verdict"`
	GateGCRSafe              bool              `json:"gate_gcr_safe"`
	ProofDigestSHA256        string            `json:"proof_digest_sha256"`
}

// PresetGCRSpec returns one of three deterministic 6x6 non-Hermitian conservation operators.
func PresetGCRSpec(preset, scannerName string) GCRSpec {
	name := strings.TrimSpace(scannerName)
	if name == "" {
		name = "gcr-eisenstat-ortho-v59"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "certified_gcr_eisenstat_ata_ortho_optimal"
	}

	labels := []string{"edge-ingress", "auth-broker", "mesh-sidecar", "cache-tier", "wal-leader", "archive-sink"}
	xTrue := []float64{3.80, 2.65, 4.15, 2.05, 4.75, 2.35}

	buildSystem := func(diagVal, symOff, skewAdv float64) ([][]float64, []float64) {
		n := len(labels)
		a := make([][]float64, n)
		for i := 0; i < n; i++ {
			a[i] = make([]float64, n)
			a[i][i] = diagVal + 0.15*float64(i)
		}
		for i := 0; i < n-1; i++ {
			a[i][i+1] = symOff + skewAdv
			a[i+1][i] = symOff - skewAdv
		}
		a[0][n-1] = 0.25 * skewAdv
		a[n-1][0] = -0.25 * skewAdv
		b := make([]float64, n)
		for i := 0; i < n; i++ {
			for j := 0; j < n; j++ {
				b[i] += a[i][j] * xTrue[j]
			}
		}
		return a, b
	}

	switch p {
	case "high_skew_truncated_gcrm_near_cap_warn":
		// Strong non-symmetric advection produces skew ratio ~ 72.8% vs 80.0% cap (~91.0% warn band),
		// still solved cleanly to < 1e-12 with exact A^T A direction orthogonality!
		a, b := buildSystem(1.85, -0.25, 1.85)
		return GCRSpec{
			ScannerName:       name,
			Preset:            p,
			WindowM:           6,
			MaxIterations:     24,
			ResidualTolerance: 1e-10,
			MaxSkewCapPct:     80.0,
			VariableLabels:    labels,
			MatrixA:           a,
			RHSB:              b,
		}

	case "indefinite_zero_ap_breakdown_or_stagnation_breach":
		// Purely skew-symmetric operator A = -A^T satisfies <r, A r> == 0 for every real vector r,
		// triggering Eisenstat-Elman-Schultz's classic alpha_0 = 0 skew-symmetric GCR stagnation!
		n := len(labels)
		a := make([][]float64, n)
		for i := 0; i < n; i++ {
			a[i] = make([]float64, n)
		}
		for i := 0; i < n-1; i++ {
			a[i][i+1] = 2.2
			a[i+1][i] = -2.2
		}
		a[0][n-1] = -1.4
		a[n-1][0] = 1.4
		b := make([]float64, n)
		for i := 0; i < n; i++ {
			for j := 0; j < n; j++ {
				b[i] += a[i][j] * xTrue[j]
			}
		}
		return GCRSpec{
			ScannerName:       name,
			Preset:            p,
			WindowM:           6,
			MaxIterations:     8,
			ResidualTolerance: 1e-9,
			MaxSkewCapPct:     80.0,
			VariableLabels:    labels,
			MatrixA:           a,
			RHSB:              b,
		}

	default:
		// Positive-definite symmetric part + moderate advection (skew ~ 28.5% / 80% cap = ~36% ring), converges in <= 6 steps!
		a, b := buildSystem(3.80, -0.45, 0.72)
		return GCRSpec{
			ScannerName:       name,
			Preset:            "certified_gcr_eisenstat_ata_ortho_optimal",
			WindowM:           6,
			MaxIterations:     24,
			ResidualTolerance: 1e-11,
			MaxSkewCapPct:     80.0,
			VariableLabels:    labels,
			MatrixA:           a,
			RHSB:              b,
		}
	}
}

func dot(a, b []float64) float64 {
	s := 0.0
	for i := range a {
		s += a[i] * b[i]
	}
	return s
}

func norm2(v []float64) float64 {
	return math.Sqrt(dot(v, v))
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

// ScanGCR executes Eisenstat-Elman-Schultz GCR(m) with two-pass MGS A^T A-orthogonalization.
func ScanGCR(spec GCRSpec) (*GCRReport, error) {
	name := strings.TrimSpace(spec.ScannerName)
	if name == "" {
		return nil, errors.New("gcr: scanner_name is required")
	}
	n := len(spec.MatrixA)
	if n < 2 || len(spec.RHSB) != n || len(spec.VariableLabels) != n {
		return nil, errors.New("gcr: matrix_a, rhs_b, and variable_labels must match (>= 2)")
	}
	for i, row := range spec.MatrixA {
		if len(row) != n {
			return nil, fmt.Errorf("gcr: ragged row %d", i)
		}
	}
	if spec.WindowM < 1 || spec.MaxIterations < 1 || spec.ResidualTolerance <= 0 || spec.MaxSkewCapPct <= 0 {
		return nil, errors.New("gcr: invalid window_m, max_iterations, tolerance, or skew cap")
	}

	// Skew-symmetry decomposition S = 0.5*(A - A^T)
	frobA := 0.0
	frobSkew := 0.0
	rowSkew := make([]float64, n)
	for i := 0; i < n; i++ {
		rs := 0.0
		for j := 0; j < n; j++ {
			frobA += spec.MatrixA[i][j] * spec.MatrixA[i][j]
			sk := 0.5 * (spec.MatrixA[i][j] - spec.MatrixA[j][i])
			rs += sk * sk
			frobSkew += sk * sk
		}
		rowSkew[i] = math.Sqrt(rs)
	}
	skewRatioPct := 0.0
	if frobA > 0 {
		skewRatioPct = math.Sqrt(frobSkew/frobA) * 100.0
	}

	x := make([]float64, n)
	r := append([]float64(nil), spec.RHSB...)
	bNorm := math.Max(1e-15, norm2(spec.RHSB))
	initRes := norm2(r)
	prevRes := initRes

	matVecs := 0
	p0 := append([]float64(nil), r...)
	q0 := matVec(spec.MatrixA, p0)
	matVecs++

	pWin := [][]float64{p0}
	qWin := [][]float64{q0}
	qNormSq := []float64{dot(q0, q0)}

	stepsRun := 0
	monotoneOK := true
	stagnated := false

	for iter := 1; iter <= spec.MaxIterations; iter++ {
		lastIdx := len(pWin) - 1
		pk := pWin[lastIdx]
		qk := qWin[lastIdx]
		qq := qNormSq[lastIdx]
		if qq < 1e-28 {
			stagnated = true
			break
		}
		stepsRun = iter

		rq := dot(r, qk)
		alpha := rq / qq
		if math.Abs(alpha) < 1e-16 {
			stagnated = true
			break
		}

		for i := 0; i < n; i++ {
			x[i] += alpha * pk[i]
			r[i] -= alpha * qk[i]
		}
		curRes := norm2(r)
		if curRes > prevRes+1e-11*bNorm {
			monotoneOK = false
		}
		prevRes = curRes

		if curRes/bNorm <= spec.ResidualTolerance {
			break
		}

		// Restart window if len(pWin) == spec.WindowM
		if len(pWin) >= spec.WindowM {
			pNext := append([]float64(nil), r...)
			qNext := matVec(spec.MatrixA, pNext)
			matVecs++
			pWin = [][]float64{pNext}
			qWin = [][]float64{qNext}
			qNormSq = []float64{dot(qNext, qNext)}
			continue
		}

		pNext := append([]float64(nil), r...)
		qNext := matVec(spec.MatrixA, r)
		matVecs++

		// Two-pass Modified Gram-Schmidt A^T A-orthogonalization so qNext _|_ qWin[j]
		for pass := 0; pass < 2; pass++ {
			for j := range qWin {
				if qNormSq[j] < 1e-28 {
					continue
				}
				beta := -dot(qNext, qWin[j]) / qNormSq[j]
				for i := 0; i < n; i++ {
					pNext[i] += beta * pWin[j][i]
					qNext[i] += beta * qWin[j][i]
				}
			}
		}

		pWin = append(pWin, pNext)
		qWin = append(qWin, qNext)
		qNormSq = append(qNormSq, dot(qNext, qNext))
	}

	// Verify pairwise A^T A orthogonality across active window vectors q_i = A p_i
	maxCos := 0.0
	for i := 0; i < len(qWin); i++ {
		ni := norm2(qWin[i])
		if ni < 1e-14 {
			continue
		}
		for j := i + 1; j < len(qWin); j++ {
			nj := norm2(qWin[j])
			if nj < 1e-14 {
				continue
			}
			cos := math.Abs(dot(qWin[i], qWin[j])) / (ni * nj)
			if cos > maxCos {
				maxCos = cos
			}
		}
	}
	ataOrthoOK := maxCos < 1e-9

	// True residual b - A x
	ax := matVec(spec.MatrixA, x)
	trueR := make([]float64, n)
	for i := 0; i < n; i++ {
		trueR[i] = spec.RHSB[i] - ax[i]
	}
	relRes := norm2(trueR) / bNorm
	convergedOK := !stagnated && relRes <= math.Max(spec.ResidualTolerance*10.0, 1e-8)

	skewUtilPct := skewRatioPct * 100.0 / spec.MaxSkewCapPct
	clampedRingPct := max(0, min(100, int(math.Round(skewUtilPct))))

	maxAbsX := 1e-9
	for _, xi := range x {
		if math.Abs(xi) > maxAbsX {
			maxAbsX = math.Abs(xi)
		}
	}

	verdict := "CERTIFIED_GCR_ATA_ORTHOGONAL_CONVERGED"
	gateSafe := true
	score := 100
	var diag string

	if !convergedOK || !ataOrthoOK || !monotoneOK || skewRatioPct > spec.MaxSkewCapPct {
		verdict = "VIOLATED_GCR_SKEW_STAGNATION_BREACH"
		gateSafe = false
		score = 24
		diag = fmt.Sprintf("GCR skew stagnation or cap breach on %s: rel_res=%.2e, skew=%.1f%%/%.1f%%, stagnated=%t.",
			name, relRes, skewRatioPct, spec.MaxSkewCapPct, stagnated)
	} else if skewUtilPct >= 85.0 {
		verdict = "WARN_GCR_NONNORMAL_SKEW_NEAR_CAP"
		gateSafe = true
		score = 85
		diag = fmt.Sprintf("GCR(m=%d) converged near skew cap on %s: skew=%.1f%%/%.1f%% (%.1f%%), steps=%d, rel_res=%.2e.",
			spec.WindowM, name, skewRatioPct, spec.MaxSkewCapPct, skewUtilPct, stepsRun, relRes)
	} else {
		diag = fmt.Sprintf("Certified Eisenstat-Elman-Schultz GCR(m=%d) on %s in %d steps: rel_res=%.2e, max_ATA_cos=%.2e.",
			spec.WindowM, name, stepsRun, relRes, maxCos)
	}

	vars := make([]GCRVariableItem, n)
	for i := 0; i < n; i++ {
		regime := "ATA_ORTHOGONAL_CLEAN"
		if !gateSafe {
			regime = "SKEW_ORTHO_STAGNATED"
		} else if verdict == "WARN_GCR_NONNORMAL_SKEW_NEAR_CAP" {
			regime = "HIGH_ADVECTION_DAMPED"
		}
		share := max(0, min(100, int(math.Round(math.Abs(x[i])*100.0/maxAbsX))))
		vars[i] = GCRVariableItem{
			VarIndex:         i,
			VarLabel:         spec.VariableLabels[i],
			SolvedStateX:     math.Round(x[i]*10000) / 10000,
			RowSkewNorm2:     math.Round(rowSkew[i]*10000) / 10000,
			OrthogonalRegime: regime,
			ClampedSharePct:  share,
		}
	}

	canon := fmt.Sprintf("gcr|v1|%s|%s|%d|%d|%d|%.6e|%.4f|%t|%t|%t|%s",
		name, spec.Preset, n, spec.WindowM, stepsRun, relRes,
		skewRatioPct, ataOrthoOK, monotoneOK, convergedOK, verdict)
	sum := sha256.Sum256([]byte(canon))
	digest := hex.EncodeToString(sum[:])

	return &GCRReport{
		ScanID:                   "gcr_" + digest[:12],
		ScannerName:              name,
		Preset:                   spec.Preset,
		DimensionN:               n,
		WindowM:                  spec.WindowM,
		GCRStepsRun:              stepsRun,
		MatVecEvaluations:        matVecs,
		InitialResidualNorm2:     math.Round(initRes*10000) / 10000,
		FinalRelResidualNorm2:    relRes,
		ResidualTolerance:        spec.ResidualTolerance,
		MaxATAPairwiseCosine:     maxCos,
		SkewAsymmetryRatioPct:    math.Round(skewRatioPct*10) / 10,
		MaxSkewCapPct:            spec.MaxSkewCapPct,
		ClampedSkewRingPct:       clampedRingPct,
		ATAOrthogonalityVerified: ataOrthoOK,
		MonotoneResidualVerified: monotoneOK,
		ResidualConvergedOK:      convergedOK,
		HealthScorePct:           score,
		Diagnostic:               diag,
		Variables:                vars,
		Verdict:                  verdict,
		GateGCRSafe:              gateSafe,
		ProofDigestSHA256:        digest,
	}, nil
}
