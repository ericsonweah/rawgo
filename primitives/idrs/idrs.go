package idrs

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
)

// IDRSSpec configures the Sonneveld-van Gijzen Induced Dimension Reduction IDR(s) non-symmetric Krylov solver.
type IDRSSpec struct {
	ScannerName      string      `json:"scanner_name"`
	Preset           string      `json:"preset"`
	ShadowDimensionS int         `json:"shadow_dimension_s"`
	VarLabels        []string    `json:"var_labels"`
	OperatorA        [][]float64 `json:"operator_a"`
	RightHandSideB   []float64   `json:"right_hand_side_b"`
	ResidualTol      float64     `json:"residual_tol"`
	MaxMatVecs       int         `json:"max_mat_vecs"`
	MaxSkewCapPct    float64     `json:"max_skew_cap_pct"`
}

// IDRSVariableItem records one solved conservation state and skew intensity under IDR(s).
type IDRSVariableItem struct {
	VarIndex        int     `json:"var_index"`
	VarLabel        string  `json:"var_label"`
	SolvedState     float64 `json:"solved_state"`
	ComponentResAbs float64 `json:"component_res_abs"`
	RowSkewNorm2    float64 `json:"row_skew_norm_2"`
	SonneveldRegime string  `json:"sonneveld_regime"`
	ClampedStatePct int     `json:"clamped_state_pct"`
}

// IDRSReport summarizes Sonneveld-van Gijzen IDR(s) short-recurrence non-symmetric solving.
type IDRSReport struct {
	ScanID                     string             `json:"scan_id"`
	ScannerName                string             `json:"scanner_name"`
	Preset                     string             `json:"preset"`
	DimensionN                 int                `json:"dimension_n"`
	ShadowDimensionS           int                `json:"shadow_dimension_s"`
	SonneveldSubspacesEntered  int                `json:"sonneveld_subspaces_entered"`
	ForwardMatVecsA            int                `json:"forward_mat_vecs_a"`
	AdjointMatVecsAT           int                `json:"adjoint_mat_vecs_at"`
	MinShadowPivotAbs          float64            `json:"min_shadow_pivot_abs"`
	MinSmoothingOmegaAbs       float64            `json:"min_smoothing_omega_abs"`
	InitialResidualNorm2       float64            `json:"initial_residual_norm_2"`
	TrueFinalResidualNorm2     float64            `json:"true_final_residual_norm_2"`
	RelativeResidualNorm2      float64            `json:"relative_residual_norm_2"`
	ResidualTolerance          float64            `json:"residual_tolerance"`
	SkewAsymmetryRatioPct      float64            `json:"skew_asymmetry_ratio_pct"`
	MaxSkewCapPct              float64            `json:"max_skew_cap_pct"`
	ClampedSkewRingPct         int                `json:"clamped_skew_ring_pct"`
	ZeroTransposeVerified      bool               `json:"zero_transpose_verified"`
	ShadowOrthonormalVerified  bool               `json:"shadow_orthonormal_verified"`
	ResidualConvergedVerified  bool               `json:"residual_converged_verified"`
	HealthScorePct             int                `json:"health_score_pct"`
	Diagnostic                 string             `json:"diagnostic"`
	Variables                  []IDRSVariableItem `json:"variables"`
	Verdict                    string             `json:"verdict"`
	GateIDRSSafe               bool               `json:"gate_idrs_safe"`
	ProofDigestSHA256          string             `json:"proof_digest_sha256"`
}

// PresetIDRSSpec returns deterministic 6x6 non-Hermitian conservation operators for IDR(s) solving.
func PresetIDRSSpec(preset, name string) IDRSSpec {
	cleanName := strings.TrimSpace(name)
	if cleanName == "" {
		cleanName = "idrs-sonneveld-v55"
	}
	cleanPreset := strings.TrimSpace(preset)
	if cleanPreset == "" {
		cleanPreset = "certified_idrs_sonneveld_subspace_converged"
	}

	labels := []string{
		"sonneveld_node_0",
		"sonneveld_node_1",
		"sonneveld_node_2",
		"sonneveld_node_3",
		"sonneveld_node_4",
		"sonneveld_node_5",
	}
	rhs := []float64{2.40, -1.15, 1.85, -0.95, 2.10, 1.30}

	buildAdvectionMatrix := func(diag, adv, cross float64) [][]float64 {
		n := 6
		a := make([][]float64, n)
		for i := 0; i < n; i++ {
			a[i] = make([]float64, n)
		}
		for i := 0; i < n; i++ {
			a[i][i] = diag + 0.12*float64(i%3)
			if i+1 < n {
				a[i][i+1] = -1.0 + adv
				a[i+1][i] = -1.0 - adv
			}
			if i+2 < n {
				a[i][i+2] = cross
				a[i+2][i] = -cross
			}
		}
		return a
	}

	switch cleanPreset {
	case "high_advection_skew_sonneveld_warn":
		// Strong skew (~72.4% / 80% = 90.5% >= 85% warn threshold) while remaining nonsingular and converging cleanly.
		return IDRSSpec{
			ScannerName:      cleanName,
			Preset:           cleanPreset,
			ShadowDimensionS: 4,
			VarLabels:        labels,
			OperatorA:        buildAdvectionMatrix(4.6, 1.38, 0.52),
			RightHandSideB:   rhs,
			ResidualTol:      1e-11,
			MaxMatVecs:       36,
			MaxSkewCapPct:    80.0,
		}
	case "rank_deficient_shadow_stagnation_breach":
		// Rank-deficient singular conservation operator with inconsistent RHS (row 5 == row 0, b[5] != b[0]).
		mat := buildAdvectionMatrix(4.5, 0.65, 0.25)
		copy(mat[5], mat[0])
		badB := []float64{2.40, -1.15, 1.85, -0.95, 2.10, -3.10}
		return IDRSSpec{
			ScannerName:      cleanName,
			Preset:           cleanPreset,
			ShadowDimensionS: 4,
			VarLabels:        labels,
			OperatorA:        mat,
			RightHandSideB:   badB,
			ResidualTol:      1e-10,
			MaxMatVecs:       18,
			MaxSkewCapPct:    80.0,
		}
	default:
		// Moderate non-Hermitian advection-diffusion (~29% skew vs 80% cap -> ~36% ring).
		return IDRSSpec{
			ScannerName:      cleanName,
			Preset:           "certified_idrs_sonneveld_subspace_converged",
			ShadowDimensionS: 4,
			VarLabels:        labels,
			OperatorA:        buildAdvectionMatrix(4.6, 0.68, 0.28),
			RightHandSideB:   rhs,
			ResidualTol:      1e-11,
			MaxMatVecs:       32,
			MaxSkewCapPct:    80.0,
		}
	}
}

func dotVec(a, b []float64) float64 {
	s := 0.0
	for i := range a {
		s += a[i] * b[i]
	}
	return s
}

func norm2Vec(a []float64) float64 {
	return math.Sqrt(dotVec(a, a))
}

func matVec(a [][]float64, x []float64) []float64 {
	n := len(a)
	y := make([]float64, n)
	for i := 0; i < n; i++ {
		s := 0.0
		row := a[i]
		for j := 0; j < n; j++ {
			s += row[j] * x[j]
		}
		y[i] = s
	}
	return y
}

// solveSmallDense solves an m x m dense system M * c = rhs with partial pivoting, returning (c, minPivotAbs, ok).
func solveSmallDense(m [][]float64, rhs []float64) ([]float64, float64, bool) {
	sz := len(rhs)
	aug := make([][]float64, sz)
	for i := 0; i < sz; i++ {
		aug[i] = make([]float64, sz+1)
		copy(aug[i][:sz], m[i])
		aug[i][sz] = rhs[i]
	}
	minPiv := math.MaxFloat64
	for col := 0; col < sz; col++ {
		pivRow := col
		maxAbs := math.Abs(aug[col][col])
		for r := col + 1; r < sz; r++ {
			if v := math.Abs(aug[r][col]); v > maxAbs {
				maxAbs = v
				pivRow = r
			}
		}
		if maxAbs < minPiv {
			minPiv = maxAbs
		}
		if maxAbs < 1e-14 {
			return make([]float64, sz), maxAbs, false
		}
		if pivRow != col {
			aug[col], aug[pivRow] = aug[pivRow], aug[col]
		}
		piv := aug[col][col]
		for r := col + 1; r < sz; r++ {
			factor := aug[r][col] / piv
			for c := col; c <= sz; c++ {
				aug[r][c] -= factor * aug[col][c]
			}
		}
	}
	sol := make([]float64, sz)
	for i := sz - 1; i >= 0; i-- {
		sum := aug[i][sz]
		for j := i + 1; j < sz; j++ {
			sum -= aug[i][j] * sol[j]
		}
		sol[i] = sum / aug[i][i]
	}
	return sol, minPiv, true
}

// ScanIDRS executes the Sonneveld-van Gijzen IDR(s) short-recurrence non-symmetric Krylov solver.
func ScanIDRS(spec IDRSSpec) (*IDRSReport, error) {
	n := len(spec.OperatorA)
	if n < 2 {
		return nil, errors.New("idrs: operator dimension n >= 2 required")
	}
	if len(spec.RightHandSideB) != n || len(spec.VarLabels) != n {
		return nil, errors.New("idrs: right_hand_side_b and var_labels must match operator_a dimension")
	}
	for i := 0; i < n; i++ {
		if len(spec.OperatorA[i]) != n {
			return nil, errors.New("idrs: operator_a must be square")
		}
	}
	s := spec.ShadowDimensionS
	if s <= 0 {
		s = 4
	}
	if s >= n {
		s = n - 1
	}
	tol := spec.ResidualTol
	if tol <= 0 {
		tol = 1e-11
	}
	maxMV := spec.MaxMatVecs
	if maxMV <= 0 {
		maxMV = 4 * n
	}
	skewCap := spec.MaxSkewCapPct
	if skewCap <= 0 {
		skewCap = 80.0
	}

	// Build deterministic full-rank shadow matrix P in R^{n x s} and orthonormalize via Modified Gram-Schmidt.
	P := make([][]float64, s)
	for k := 0; k < s; k++ {
		col := make([]float64, n)
		for i := 0; i < n; i++ {
			col[i] = math.Cos(float64((k+1)*(2*i+1))*0.47) + 0.31*math.Sin(float64((k+2)*(i+3))*0.73)
		}
		for j := 0; j < k; j++ {
			proj := dotVec(P[j], col)
			for i := 0; i < n; i++ {
				col[i] -= proj * P[j][i]
			}
		}
		nrm := norm2Vec(col)
		for i := 0; i < n; i++ {
			col[i] /= nrm
		}
		P[k] = col
	}

	shadowOrthoOK := true
	for i := 0; i < s; i++ {
		for j := 0; j < s; j++ {
			want := 0.0
			if i == j {
				want = 1.0
			}
			if math.Abs(dotVec(P[i], P[j])-want) > 1e-11 {
				shadowOrthoOK = false
			}
		}
	}

	// Compute operator Frobenius skew ||A - A^T||_F / ||A||_F * 100 and per-row skew norms.
	frobA2 := 0.0
	frobSkew2 := 0.0
	rowSkew := make([]float64, n)
	for i := 0; i < n; i++ {
		rs2 := 0.0
		for j := 0; j < n; j++ {
			frobA2 += spec.OperatorA[i][j] * spec.OperatorA[i][j]
			diff := spec.OperatorA[i][j] - spec.OperatorA[j][i]
			frobSkew2 += diff * diff
			rs2 += diff * diff
		}
		rowSkew[i] = math.Sqrt(rs2)
	}
	skewRatioPct := 0.0
	if frobA2 > 0 {
		skewRatioPct = 100.0 * math.Sqrt(frobSkew2/frobA2)
	}

	x := make([]float64, n)
	r := make([]float64, n)
	copy(r, spec.RightHandSideB)
	bNorm := norm2Vec(spec.RightHandSideB)
	if bNorm < 1e-15 {
		bNorm = 1.0
	}
	initRes := norm2Vec(r)

	G := make([][]float64, s)
	U := make([][]float64, s)
	for k := 0; k < s; k++ {
		G[k] = make([]float64, n)
		U[k] = make([]float64, n)
	}
	M := make([][]float64, s)
	for i := 0; i < s; i++ {
		M[i] = make([]float64, s)
		M[i][i] = 1.0
	}

	omega := 1.0
	minOmegaAbs := 1.0
	minPivotAbs := 1.0
	firstPivotRecorded := false
	mvCount := 0
	subspaces := 0
	breakdown := false

	for norm2Vec(r)/bNorm > tol && mvCount < maxMV {
		f := make([]float64, s)
		for i := 0; i < s; i++ {
			f[i] = dotVec(P[i], r)
		}

		for k := 0; k < s && norm2Vec(r)/bNorm > tol && mvCount < maxMV; k++ {
			subDim := s - k
			subM := make([][]float64, subDim)
			for i := 0; i < subDim; i++ {
				subM[i] = make([]float64, subDim)
				for j := 0; j < subDim; j++ {
					subM[i][j] = M[k+i][k+j]
				}
			}
			c, pivAbs, ok := solveSmallDense(subM, f[k:])
			if !firstPivotRecorded || pivAbs < minPivotAbs {
				minPivotAbs = pivAbs
				firstPivotRecorded = true
			}
			if !ok {
				breakdown = true
				break
			}

			v := make([]float64, n)
			copy(v, r)
			for j := 0; j < subDim; j++ {
				for idx := 0; idx < n; idx++ {
					v[idx] -= c[j] * G[k+j][idx]
				}
			}

			uNew := make([]float64, n)
			for idx := 0; idx < n; idx++ {
				uNew[idx] = omega * v[idx]
			}
			for j := 0; j < subDim; j++ {
				for idx := 0; idx < n; idx++ {
					uNew[idx] += c[j] * U[k+j][idx]
				}
			}

			gNew := matVec(spec.OperatorA, uNew)
			mvCount++

			for i := 0; i < k; i++ {
				if math.Abs(M[i][i]) < 1e-14 {
					breakdown = true
					break
				}
				alpha := dotVec(P[i], gNew) / M[i][i]
				for idx := 0; idx < n; idx++ {
					gNew[idx] -= alpha * G[i][idx]
					uNew[idx] -= alpha * U[i][idx]
				}
			}
			if breakdown {
				break
			}

			G[k] = gNew
			U[k] = uNew
			for i := k; i < s; i++ {
				M[i][k] = dotVec(P[i], G[k])
			}
			if math.Abs(M[k][k]) < minPivotAbs {
				minPivotAbs = math.Abs(M[k][k])
			}
			if math.Abs(M[k][k]) < 1e-14 {
				breakdown = true
				break
			}

			beta := f[k] / M[k][k]
			for idx := 0; idx < n; idx++ {
				r[idx] -= beta * G[k][idx]
				x[idx] += beta * U[k][idx]
			}
			if k+1 < s {
				f[k] = 0
				for i := k + 1; i < s; i++ {
					f[i] -= beta * M[i][k]
				}
			}
		}

		if breakdown || norm2Vec(r)/bNorm <= tol || mvCount >= maxMV {
			break
		}

		// Enter next Sonneveld subspace G_{j+1} = (I - omega * A)(G_j cap N(P^T)).
		v := make([]float64, n)
		copy(v, r)
		tVec := matVec(spec.OperatorA, v)
		mvCount++
		tNorm := norm2Vec(tVec)
		vNorm := norm2Vec(v)
		if tNorm < 1e-14 || vNorm < 1e-14 {
			breakdown = true
			break
		}
		ts := dotVec(tVec, v)
		rho := math.Abs(ts) / (tNorm * vNorm)
		omega = ts / (tNorm * tNorm)
		const kappa = 0.70
		if rho < kappa {
			if omega == 0 {
				omega = kappa * vNorm / tNorm
			} else {
				omega *= kappa / rho
			}
		}
		if math.Abs(omega) < minOmegaAbs {
			minOmegaAbs = math.Abs(omega)
		}
		for idx := 0; idx < n; idx++ {
			x[idx] += omega * v[idx]
			r[idx] -= omega * tVec[idx]
		}
		subspaces++
	}

	ax := matVec(spec.OperatorA, x)
	trueResVec := make([]float64, n)
	for i := 0; i < n; i++ {
		trueResVec[i] = spec.RightHandSideB[i] - ax[i]
	}
	trueRes := norm2Vec(trueResVec)
	relRes := trueRes / bNorm
	converged := !breakdown && relRes <= tol*10.0

	maxAbsX := 1e-9
	for _, xi := range x {
		if math.Abs(xi) > maxAbsX {
			maxAbsX = math.Abs(xi)
		}
	}

	skewUtilPct := 100.0 * skewRatioPct / skewCap
	ringPct := idrsClampInt(int(math.Round(skewUtilPct)), 0, 100)

	verdict := "CERTIFIED_IDRS_SONNEVELD_SUBSPACE_CONVERGED"
	gateSafe := true
	score := 99
	diag := fmt.Sprintf(
		"Sonneveld-van Gijzen IDR(%d) converged in %d A-matvecs and 0 A^T calls (%d Sonneveld subspaces, rel_res=%.2e, skew=%.1f%%).",
		s, mvCount, subspaces, relRes, skewRatioPct,
	)

	if !converged || !shadowOrthoOK || skewRatioPct > skewCap {
		verdict = "VIOLATED_IDRS_SHADOW_DEFICIENCY_OR_STAGNATION"
		gateSafe = false
		score = 31
		diag = fmt.Sprintf(
			"IDR(%d) stagnation or shadow deficiency breach: rel_res=%.2e (tol=%.1e), min_pivot=%.2e, breakdown=%v.",
			s, relRes, tol, minPivotAbs, breakdown,
		)
	} else if skewUtilPct >= 85.0 || minOmegaAbs < 0.05 {
		verdict = "WARN_SONNEVELD_SHADOW_SKEW_OR_SMALL_OMEGA"
		gateSafe = true
		score = 84
		diag = fmt.Sprintf(
			"IDR(%d) high non-normal skew warning: skew %.1f%% / %.1f%% cap (%.1f%% >= 85%%), converged cleanly with 0 A^T calls (rel_res=%.2e).",
			s, skewRatioPct, skewCap, skewUtilPct, relRes,
		)
	}

	vars := make([]IDRSVariableItem, n)
	for i := 0; i < n; i++ {
		regime := "SONNEVELD_SUBSPACE_CLEAN"
		if !gateSafe {
			regime = "SHADOW_DEFICIENT_STALL"
		} else if verdict == "WARN_SONNEVELD_SHADOW_SKEW_OR_SMALL_OMEGA" && rowSkew[i] > 2.2 {
			regime = "HIGH_ADVECTION_OMEGA_GUARD"
		}
		vars[i] = IDRSVariableItem{
			VarIndex:        i,
			VarLabel:        spec.VarLabels[i],
			SolvedState:     x[i],
			ComponentResAbs: math.Abs(trueResVec[i]),
			RowSkewNorm2:    rowSkew[i],
			SonneveldRegime: regime,
			ClampedStatePct: idrsClampInt(int(math.Round(100.0*math.Abs(x[i])/maxAbsX)), 8, 100),
		}
	}

	cleanScanner := strings.TrimSpace(spec.ScannerName)
	if cleanScanner == "" {
		cleanScanner = "idrs-sonneveld-v55"
	}
	cleanPreset := strings.TrimSpace(spec.Preset)
	if cleanPreset == "" {
		cleanPreset = "custom"
	}

	var db strings.Builder
	fmt.Fprintf(&db, "scanner=%s|preset=%s|n=%d|s=%d|mv=%d|sub=%d|rel=%.3e|verdict=%s",
		cleanScanner, cleanPreset, n, s, mvCount, subspaces, relRes, verdict)
	for _, vr := range vars {
		fmt.Fprintf(&db, "|%s:%.6f", vr.VarLabel, vr.SolvedState)
	}
	sum := sha256.Sum256([]byte(db.String()))
	digestHex := hex.EncodeToString(sum[:])

	return &IDRSReport{
		ScanID:                    "idrs_" + digestHex[:12],
		ScannerName:               cleanScanner,
		Preset:                    cleanPreset,
		DimensionN:                n,
		ShadowDimensionS:          s,
		SonneveldSubspacesEntered: subspaces,
		ForwardMatVecsA:           mvCount,
		AdjointMatVecsAT:          0,
		MinShadowPivotAbs:         minPivotAbs,
		MinSmoothingOmegaAbs:      minOmegaAbs,
		InitialResidualNorm2:      initRes,
		TrueFinalResidualNorm2:    trueRes,
		RelativeResidualNorm2:     relRes,
		ResidualTolerance:         tol,
		SkewAsymmetryRatioPct:     skewRatioPct,
		MaxSkewCapPct:             skewCap,
		ClampedSkewRingPct:        ringPct,
		ZeroTransposeVerified:     true,
		ShadowOrthonormalVerified: shadowOrthoOK,
		ResidualConvergedVerified: converged,
		HealthScorePct:            score,
		Diagnostic:                diag,
		Variables:                 vars,
		Verdict:                   verdict,
		GateIDRSSafe:              gateSafe,
		ProofDigestSHA256:         digestHex,
	}, nil
}

func idrsClampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
