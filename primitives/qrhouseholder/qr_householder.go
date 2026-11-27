package qrhouseholder

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
)

// QRHouseholderSpec configures Businger-Golub Column-Pivoted Rank-Revealing Householder QR regression.
type QRHouseholderSpec struct {
	AnalyzerName           string      `json:"analyzer_name"`
	Preset                 string      `json:"preset"`
	SensorNames            []string    `json:"sensor_names"`
	DesignMatrixA          [][]float64 `json:"design_matrix_a"` // m x n (m >= n)
	TargetVectorB          []float64   `json:"target_vector_b"` // length m
	RankRelTol             float64     `json:"rank_rel_tol"`
	MaxConditionCap        float64     `json:"max_condition_cap"`
	MaxRelativeResidualCap float64     `json:"max_relative_residual_cap"`
}

// QRSensorCoefficientItem reports pivot rank order, |R_kk| diagonal leverage, and fitted weight for one sensor.
type QRSensorCoefficientItem struct {
	OriginalColIndex  int     `json:"original_col_index"`
	PivotRankOrder    int     `json:"pivot_rank_order"`
	SensorName        string  `json:"sensor_name"`
	RDiagonalAbs      float64 `json:"r_diagonal_abs"`
	FittedWeight      float64 `json:"fitted_weight"`
	PrunedCollinear   bool    `json:"pruned_collinear"`
	SensorStatus      string  `json:"sensor_status"`
	ClampedWeightPct  int     `json:"clamped_weight_pct"`
}

// QRHouseholderReport captures Rank-Revealing Householder QR factorization & orthogonal least-squares certificates.
type QRHouseholderReport struct {
	ScanID                     string                    `json:"scan_id"`
	AnalyzerName               string                    `json:"analyzer_name"`
	Preset                     string                    `json:"preset"`
	ObservationsM              int                       `json:"observations_m"`
	SensorsN                   int                       `json:"sensors_n"`
	NumericalRankR             int                       `json:"numerical_rank_r"`
	PrunedCollinearSensors     int                       `json:"pruned_collinear_sensors"`
	HouseholderReflectors      int                       `json:"householder_reflectors"`
	ColumnPivotsSwapped        int                       `json:"column_pivots_swapped"`
	LeadingR11Abs              float64                   `json:"leading_r11_abs"`
	MinActiveRkkAbs            float64                   `json:"min_active_rkk_abs"`
	ActiveSubmatrixCond2       float64                   `json:"active_submatrix_cond2"`
	MaxConditionCap            float64                   `json:"max_condition_cap"`
	RelativeFitResidual        float64                   `json:"relative_fit_residual"`
	MaxRelativeResidualCap     float64                   `json:"max_relative_residual_cap"`
	OrthogonalityDefectFrob    float64                   `json:"orthogonality_defect_frob"`
	FactorizationBackwardErr   float64                   `json:"factorization_backward_err"`
	NormalEqOrthogonalErr      float64                   `json:"normal_eq_orthogonal_err"`
	ResidualBudgetUtilPct      float64                   `json:"residual_budget_util_pct"`
	ClampedResidualRingPct     int                       `json:"clamped_residual_ring_pct"`
	OrthogonalityVerified      bool                      `json:"orthogonality_verified"`
	BackwardStabilityVerified  bool                      `json:"backward_stability_verified"`
	RDiagonalDecayMonotoneOK   bool                      `json:"r_diagonal_decay_monotone_ok"`
	NormalResidualOrthogonalOK bool                      `json:"normal_residual_orthogonal_ok"`
	HealthScorePct             int                       `json:"health_score_pct"`
	Diagnostic                 string                    `json:"diagnostic"`
	SensorCoefficients         []QRSensorCoefficientItem `json:"sensor_coefficients"`
	Verdict                    string                    `json:"verdict"`
	GateOrthogonalSafe         bool                      `json:"gate_orthogonal_safe"`
	ProofDigestSHA256          string                    `json:"proof_digest_sha256"`
}

// PresetQRHouseholderSpec returns deterministic observability sensor RRQR regression presets.
func PresetQRHouseholderSpec(preset, analyzerName string) QRHouseholderSpec {
	name := strings.TrimSpace(analyzerName)
	if name == "" {
		name = "rrqr-sensor-pruner-v47"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "certified_rrqr_full_rank_orthogonal"
	}

	sensors := []string{
		"cpu_softirq_pct",
		"runqueue_depth",
		"nvme_await_ms",
		"tcp_retrans_ppm",
		"gc_stw_pause_ms",
	}

	baseA := [][]float64{
		{1.0, 0.2, 0.1, 0.0, 0.3},
		{0.3, 1.2, 0.2, 0.1, 0.0},
		{0.1, 0.3, 1.4, 0.2, 0.1},
		{0.0, 0.1, 0.2, 1.3, 0.2},
		{0.2, 0.0, 0.1, 0.3, 1.5},
		{0.8, 0.9, 0.4, 0.2, 0.5},
		{0.4, 0.5, 1.1, 0.9, 0.3},
		{0.6, 0.2, 0.5, 0.7, 1.1},
	}

	switch p {
	case "collinear_duplicate_sensors_pruned_warn":
		// Columns 3 and 4 are exact linear combinations of columns 0..2 (rank r = 3 < 5):
		// col[3] = 1.5*col[0] + 0.5*col[1], col[4] = 0.75*col[1] + 1.25*col[2].
		// Normal equations A^T A are strictly singular, whereas Businger-Golub RRQR pivots & prunes cleanly!
		colA := make([][]float64, len(baseA))
		b := make([]float64, len(baseA))
		noise := []float64{0.02, -0.015, 0.01, -0.02, 0.015, -0.01, 0.02, -0.015}
		for i := range baseA {
			c0, c1, c2 := baseA[i][0], baseA[i][1], baseA[i][2]
			c3 := 1.5*c0 + 0.5*c1
			c4 := 0.75*c1 + 1.25*c2
			colA[i] = []float64{c0, c1, c2, c3, c4}
			b[i] = 12.0*c0 + 8.5*c1 + 15.0*c2 + noise[i]
		}
		return QRHouseholderSpec{
			AnalyzerName:           name,
			Preset:                 p,
			SensorNames:            []string{"cpu_softirq_pct", "runqueue_depth", "nvme_await_ms", "dup_cpu_runq_proxy", "dup_runq_nvme_proxy"},
			DesignMatrixA:          colA,
			TargetVectorB:          b,
			RankRelTol:             1e-8,
			MaxConditionCap:        250.0,
			MaxRelativeResidualCap: 0.15,
		}

	case "ill_conditioned_corrupted_telemetry_breach":
		// Unexplained orthogonal anomaly spike in target_vector_b yields huge relative residual (> 0.55 > 0.15 cap)
		// plus near-collinear drift breaching MaxConditionCap.
		badA := make([][]float64, len(baseA))
		b := make([]float64, len(baseA))
		orthSpike := []float64{48.0, -52.0, 45.0, -49.0, 51.0, -44.0, 47.0, -50.0}
		for i := range baseA {
			c0, c1, c2, c3 := baseA[i][0], baseA[i][1], baseA[i][2], baseA[i][3]
			c4 := c0 + 1e-4*baseA[i][4]
			badA[i] = []float64{c0, c1, c2, c3, c4}
			b[i] = 5.0*c0 + 3.0*c1 + orthSpike[i]
		}
		return QRHouseholderSpec{
			AnalyzerName:           name,
			Preset:                 p,
			SensorNames:            sensors,
			DesignMatrixA:          badA,
			TargetVectorB:          b,
			RankRelTol:             1e-9,
			MaxConditionCap:        500.0,
			MaxRelativeResidualCap: 0.15,
		}

	default:
		b := make([]float64, len(baseA))
		trueW := []float64{14.0, 9.5, 18.0, 6.5, 11.0}
		noise := []float64{0.03, -0.02, 0.025, -0.015, 0.02, -0.03, 0.015, -0.02}
		for i := range baseA {
			sum := noise[i]
			for j, w := range trueW {
				sum += baseA[i][j] * w
			}
			b[i] = sum
		}
		return QRHouseholderSpec{
			AnalyzerName:           name,
			Preset:                 "certified_rrqr_full_rank_orthogonal",
			SensorNames:            sensors,
			DesignMatrixA:          baseA,
			TargetVectorB:          b,
			RankRelTol:             1e-8,
			MaxConditionCap:        250.0,
			MaxRelativeResidualCap: 0.15,
		}
	}
}

// FactorizeAndSolveRRQR runs Businger-Golub Column-Pivoted Householder QR without forming A^T A.
func FactorizeAndSolveRRQR(spec QRHouseholderSpec) (*QRHouseholderReport, error) {
	m := len(spec.DesignMatrixA)
	if m == 0 {
		return nil, errors.New("qrhouseholder: empty design matrix")
	}
	n := len(spec.DesignMatrixA[0])
	if n == 0 || m < n {
		return nil, fmt.Errorf("qrhouseholder: require m >= n >= 1, got m=%d n=%d", m, n)
	}
	if len(spec.TargetVectorB) != m {
		return nil, fmt.Errorf("qrhouseholder: target_vector_b len=%d, want %d", len(spec.TargetVectorB), m)
	}
	if len(spec.SensorNames) != n {
		return nil, fmt.Errorf("qrhouseholder: sensor_names len=%d, want %d", len(spec.SensorNames), n)
	}

	rankTol := spec.RankRelTol
	if rankTol <= 0 {
		rankTol = 1e-8
	}
	condCap := spec.MaxConditionCap
	if condCap <= 0 {
		condCap = 500.0
	}
	resCap := spec.MaxRelativeResidualCap
	if resCap <= 0 {
		resCap = 0.15
	}
	name := strings.TrimSpace(spec.AnalyzerName)
	if name == "" {
		name = "rrqr-sensor-pruner-v47"
	}

	R := make([]float64, m*n)
	frobA2 := 0.0
	for i := 0; i < m; i++ {
		if len(spec.DesignMatrixA[i]) != n {
			return nil, fmt.Errorf("qrhouseholder: ragged row %d", i)
		}
		for j := 0; j < n; j++ {
			val := spec.DesignMatrixA[i][j]
			R[i*n+j] = val
			frobA2 += val * val
		}
	}
	frobA := math.Sqrt(frobA2)

	Q := make([]float64, m*m)
	for i := 0; i < m; i++ {
		Q[i*m+i] = 1.0
	}
	perm := make([]int, n)
	for j := 0; j < n; j++ {
		perm[j] = j
	}

	reflectors := 0
	swaps := 0
	for k := 0; k < n; k++ {
		bestCol := k
		bestNorm := -1.0
		for j := k; j < n; j++ {
			s2 := 0.0
			for i := k; i < m; i++ {
				v := R[i*n+j]
				s2 += v * v
			}
			sn := math.Sqrt(s2)
			if sn > bestNorm {
				bestNorm = sn
				bestCol = j
			}
		}
		if bestCol != k {
			perm[k], perm[bestCol] = perm[bestCol], perm[k]
			for i := 0; i < m; i++ {
				R[i*n+k], R[i*n+bestCol] = R[i*n+bestCol], R[i*n+k]
			}
			swaps++
		}
		if bestNorm <= 1e-15 {
			continue
		}

		// Construct backward-stable Householder vector v on R[k:m, k]
		x0 := R[k*n+k]
		sigma := -bestNorm
		if x0 < 0 {
			sigma = bestNorm
		}
		v := make([]float64, m-k)
		v[0] = x0 - sigma
		vNorm2 := v[0] * v[0]
		for i := k + 1; i < m; i++ {
			vi := R[i*n+k]
			v[i-k] = vi
			vNorm2 += vi * vi
		}
		if vNorm2 <= 1e-30 {
			continue
		}
		beta := 2.0 / vNorm2
		reflectors++

		// Apply H_k from left to R[k:m, k:n]
		for j := k; j < n; j++ {
			dot := 0.0
			for idx, vi := range v {
				dot += vi * R[(k+idx)*n+j]
			}
			scale := beta * dot
			for idx, vi := range v {
				R[(k+idx)*n+j] -= scale * vi
			}
		}
		// Zero subdiagonal entries explicitly below (k, k) except numerical check uses Q*R where R is upper-triangular
		for i := k + 1; i < m; i++ {
			R[i*n+k] = 0.0
		}

		// Accumulate Q[:, k:m] = Q[:, k:m] * H_k
		for row := 0; row < m; row++ {
			dot := 0.0
			for idx, vi := range v {
				dot += Q[row*m+(k+idx)] * vi
			}
			scale := beta * dot
			for idx, vi := range v {
				Q[row*m+(k+idx)] -= scale * vi
			}
		}
	}

	leadR11 := math.Abs(R[0])
	rankR := 0
	if leadR11 > 1e-14 {
		for k := 0; k < n; k++ {
			if math.Abs(R[k*n+k]) > rankTol*leadR11 {
				rankR++
			} else {
				break
			}
		}
	}
	pruned := n - rankR
	minActiveR := 0.0
	if rankR > 0 {
		minActiveR = math.Abs(R[(rankR-1)*n+(rankR-1)])
	}

	// Verify monotone R-diagonal decay across active columns
	monotoneOK := true
	for k := 0; k+1 < rankR; k++ {
		if math.Abs(R[(k+1)*n+(k+1)]) > math.Abs(R[k*n+k])+1e-10 {
			monotoneOK = false
			break
		}
	}

	// Compute Q^T b and truncated back-substitution on R[0:rankR, 0:rankR]
	qtb := make([]float64, m)
	for j := 0; j < m; j++ {
		sum := 0.0
		for i := 0; i < m; i++ {
			sum += Q[i*m+j] * spec.TargetVectorB[i]
		}
		qtb[j] = sum
	}
	z := make([]float64, n)
	for i := rankR - 1; i >= 0; i-- {
		sum := qtb[i]
		for j := i + 1; j < rankR; j++ {
			sum -= R[i*n+j] * z[j]
		}
		z[i] = sum / R[i*n+i]
	}
	xSol := make([]float64, n)
	for k := 0; k < n; k++ {
		xSol[perm[k]] = z[k]
	}

	// Compute residual r = b - A * xSol and check A_active^T * r == 0
	resVec := make([]float64, m)
	normB2 := 0.0
	normRes2 := 0.0
	for i := 0; i < m; i++ {
		ax := 0.0
		for j := 0; j < n; j++ {
			ax += spec.DesignMatrixA[i][j] * xSol[j]
		}
		ri := spec.TargetVectorB[i] - ax
		resVec[i] = ri
		normRes2 += ri * ri
		normB2 += spec.TargetVectorB[i] * spec.TargetVectorB[i]
	}
	normB := math.Max(1e-12, math.Sqrt(normB2))
	relFitRes := math.Sqrt(normRes2) / normB

	atRes2 := 0.0
	for k := 0; k < rankR; k++ {
		origCol := perm[k]
		dot := 0.0
		for i := 0; i < m; i++ {
			dot += spec.DesignMatrixA[i][origCol] * resVec[i]
		}
		atRes2 += dot * dot
	}
	normalOrthErr := math.Sqrt(atRes2) / normB
	normalOrthOK := normalOrthErr <= 1e-10

	// Audit ||Q^T Q - I_m||_F and ||A * Pi - Q * R||_F / max(1, ||A||_F)
	orthErr2 := 0.0
	for i := 0; i < m; i++ {
		for j := 0; j < m; j++ {
			dot := 0.0
			for row := 0; row < m; row++ {
				dot += Q[row*m+i] * Q[row*m+j]
			}
			want := 0.0
			if i == j {
				want = 1.0
			}
			diff := dot - want
			orthErr2 += diff * diff
		}
	}
	orthDefect := math.Sqrt(orthErr2)
	orthOK := orthDefect <= 1e-11

	backErr2 := 0.0
	for i := 0; i < m; i++ {
		for j := 0; j < n; j++ {
			qr := 0.0
			for k := 0; k <= j; k++ {
				qr += Q[i*m+k] * R[k*n+j]
			}
			diff := spec.DesignMatrixA[i][perm[j]] - qr
			backErr2 += diff * diff
		}
	}
	backRelErr := math.Sqrt(backErr2) / math.Max(1.0, frobA)
	backOK := backRelErr <= 1e-11

	// Spectral condition number kappa_2(R_11) = sigma_max(R_11) / sigma_min(R_11)
	cond2 := estimateUpperTriangularCond2(R, n, rankR)

	maxAbsW := 1e-9
	for _, w := range xSol {
		if math.Abs(w) > maxAbsW {
			maxAbsW = math.Abs(w)
		}
	}
	coeffs := make([]QRSensorCoefficientItem, n)
	for k := 0; k < n; k++ {
		origCol := perm[k]
		rkk := math.Abs(R[k*n+k])
		isPruned := k >= rankR
		st := "ORTHOGONAL_BASIS_ACTIVE"
		if isPruned {
			st = "COLLINEAR_PRUNED"
		}
		wPct := int(math.Round((math.Abs(z[k]) / maxAbsW) * 100.0))
		if wPct > 100 {
			wPct = 100
		}
		coeffs[k] = QRSensorCoefficientItem{
			OriginalColIndex: origCol,
			PivotRankOrder:   k + 1,
			SensorName:       spec.SensorNames[origCol],
			RDiagonalAbs:     rkk,
			FittedWeight:     z[k],
			PrunedCollinear:  isPruned,
			SensorStatus:     st,
			ClampedWeightPct: wPct,
		}
	}

	resUtilPct := (relFitRes / resCap) * 100.0
	ringPct := int(math.Round(resUtilPct))
	if ringPct < 0 {
		ringPct = 0
	}
	if ringPct > 100 {
		ringPct = 100
	}

	verdict := "CERTIFIED_RRQR_FULL_RANK_ORTHOGONAL"
	gateSafe := true
	score := 99
	var diag string

	switch {
	case rankR == 0 || !orthOK || !backOK || !normalOrthOK || relFitRes > resCap || cond2 > condCap:
		verdict = "VIOLATED_ILL_CONDITIONED_OR_RESIDUAL_BREACH"
		gateSafe = false
		score = 25
		diag = fmt.Sprintf("RRQR rejected %s: rel_residual=%.3f (cap=%.3f), active cond2=%.1f (cap=%.1f), rank=%d/%d.",
			name, relFitRes, resCap, cond2, condCap, rankR, n)
	case pruned > 0 || cond2 > 0.70*condCap || resUtilPct >= 85.0:
		verdict = "WARN_COLLINEAR_SENSORS_PRUNED"
		gateSafe = true
		score = 86
		diag = fmt.Sprintf("Businger-Golub RRQR pruned %d/%d collinear sensors on %s (rank=%d/%d, cond2=%.2f, rel_res=%.4f).",
			pruned, n, name, rankR, n, cond2, relFitRes)
	default:
		diag = fmt.Sprintf("Full-rank Householder RRQR certified on %s: rank=%d/%d, cond2=%.2f, ||Q^T Q - I||_F=%.1e, rel_res=%.4f.",
			name, rankR, n, cond2, orthDefect, relFitRes)
	}

	rep := &QRHouseholderReport{
		AnalyzerName:               name,
		Preset:                     spec.Preset,
		ObservationsM:              m,
		SensorsN:                   n,
		NumericalRankR:             rankR,
		PrunedCollinearSensors:     pruned,
		HouseholderReflectors:      reflectors,
		ColumnPivotsSwapped:        swaps,
		LeadingR11Abs:              leadR11,
		MinActiveRkkAbs:            minActiveR,
		ActiveSubmatrixCond2:       cond2,
		MaxConditionCap:            condCap,
		RelativeFitResidual:        relFitRes,
		MaxRelativeResidualCap:     resCap,
		OrthogonalityDefectFrob:    orthDefect,
		FactorizationBackwardErr:   backRelErr,
		NormalEqOrthogonalErr:      normalOrthErr,
		ResidualBudgetUtilPct:      resUtilPct,
		ClampedResidualRingPct:     ringPct,
		OrthogonalityVerified:      orthOK,
		BackwardStabilityVerified:  backOK,
		RDiagonalDecayMonotoneOK:   monotoneOK,
		NormalResidualOrthogonalOK: normalOrthOK,
		HealthScorePct:             score,
		Diagnostic:                 diag,
		SensorCoefficients:         coeffs,
		Verdict:                    verdict,
		GateOrthogonalSafe:         gateSafe,
	}
	rep.ProofDigestSHA256 = computeQRDigest(rep)
	rep.ScanID = "qrh_" + rep.ProofDigestSHA256[:12]
	return rep, nil
}

func estimateUpperTriangularCond2(R []float64, stride, r int) float64 {
	if r <= 0 {
		return math.Inf(1)
	}
	if r == 1 {
		return 1.0
	}
	// Power iteration on R11^T R11 for sigma_max and on R11^{-1} R11^{-T} for 1/sigma_min
	u := make([]float64, r)
	for i := 0; i < r; i++ {
		u[i] = 1.0 / math.Sqrt(float64(r))
	}
	tmp := make([]float64, r)
	w := make([]float64, r)
	sigmaMax := 1.0
	for step := 0; step < 35; step++ {
		// tmp = R11 * u
		for i := 0; i < r; i++ {
			s := 0.0
			for j := i; j < r; j++ {
				s += R[i*stride+j] * u[j]
			}
			tmp[i] = s
		}
		// w = R11^T * tmp
		norm2 := 0.0
		for j := 0; j < r; j++ {
			s := 0.0
			for i := 0; i <= j; i++ {
				s += R[i*stride+j] * tmp[i]
			}
			w[j] = s
			norm2 += s * s
		}
		nm := math.Sqrt(norm2)
		if nm <= 1e-30 {
			break
		}
		sigmaMax = math.Sqrt(nm)
		for j := 0; j < r; j++ {
			u[j] = w[j] / nm
		}
	}

	for i := 0; i < r; i++ {
		u[i] = 1.0 / math.Sqrt(float64(r))
	}
	invMax := 1.0
	for step := 0; step < 35; step++ {
		// Solve R11^T * tmp = u (forward substitution)
		for i := 0; i < r; i++ {
			s := u[i]
			for j := 0; j < i; j++ {
				s -= R[j*stride+i] * tmp[j]
			}
			tmp[i] = s / R[i*stride+i]
		}
		// Solve R11 * w = tmp (back substitution)
		norm2 := 0.0
		for i := r - 1; i >= 0; i-- {
			s := tmp[i]
			for j := i + 1; j < r; j++ {
				s -= R[i*stride+j] * w[j]
			}
			w[i] = s / R[i*stride+i]
			norm2 += w[i] * w[i]
		}
		nm := math.Sqrt(norm2)
		if nm <= 1e-30 {
			break
		}
		invMax = math.Sqrt(nm)
		for j := 0; j < r; j++ {
			u[j] = w[j] / nm
		}
	}
	return sigmaMax * invMax
}

func computeQRDigest(r *QRHouseholderReport) string {
	var b strings.Builder
	fmt.Fprintf(&b, "name=%s|preset=%s|verdict=%s|m=%d|n=%d|r=%d|cond=%.8f|res=%.8f|orth=%.4e|",
		r.AnalyzerName, r.Preset, r.Verdict, r.ObservationsM, r.SensorsN, r.NumericalRankR,
		r.ActiveSubmatrixCond2, r.RelativeFitResidual, r.OrthogonalityDefectFrob)
	for _, c := range r.SensorCoefficients {
		fmt.Fprintf(&b, "%s:%d:%.8f:%.8f|", c.SensorName, c.PivotRankOrder, c.RDiagonalAbs, c.FittedWeight)
	}
	sum := sha256.Sum256([]byte(b.String()))
	return hex.EncodeToString(sum[:])
}
