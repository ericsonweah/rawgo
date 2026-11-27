package levinson

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
)

// LevinsonSpec configures O(p^2) Levinson-Durbin Toeplitz Yule-Walker AR(p) & Schur reflection stability analysis.
type LevinsonSpec struct {
	ScannerName          string    `json:"scanner_name"`
	Preset               string    `json:"preset"`
	AutocovarianceLags   []float64 `json:"autocovariance_lags"` // [r_0, r_1, ..., r_p]
	MaxReflectionAbsCap  float64   `json:"max_reflection_abs_cap"`
}

// LevinsonOrderStageItem reports PARCOR reflection k_m, AR coefficient a_m, and prediction variance E_m at order m.
type LevinsonOrderStageItem struct {
	OrderM               int     `json:"order_m"`
	LagLabel             string  `json:"lag_label"`
	ReflectionPARCOR     float64 `json:"reflection_parcor"`
	ReflectionAbs        float64 `json:"reflection_abs"`
	FinalARCoeff         float64 `json:"final_ar_coeff"`
	PredictionVarianceEm float64 `json:"prediction_variance_em"`
	StageStatus          string  `json:"stage_status"`
	ClampedReflectionPct int     `json:"clamped_reflection_pct"`
}

// LevinsonReport captures Levinson-Durbin Toeplitz Yule-Walker & Schur unit-disk stability certificates.
type LevinsonReport struct {
	ScanID                         string                   `json:"scan_id"`
	ScannerName                    string                   `json:"scanner_name"`
	Preset                         string                   `json:"preset"`
	ModelOrderP                    int                      `json:"model_order_p"`
	ZeroLagVarianceR0              float64                  `json:"zero_lag_variance_r0"`
	TerminalPredictionVarianceEp   float64                  `json:"terminal_prediction_variance_ep"`
	VarianceReductionPct           float64                  `json:"variance_reduction_pct"`
	MaxReflectionAbs               float64                  `json:"max_reflection_abs"`
	MaxReflectionAbsCap            float64                  `json:"max_reflection_abs_cap"`
	MinSchurUnitDiskMargin         float64                  `json:"min_schur_unit_disk_margin"`
	YuleWalkerRelativeResidual     float64                  `json:"yule_walker_relative_residual"`
	ReflectionCapUtilizationPct    float64                  `json:"reflection_cap_utilization_pct"`
	ClampedReflectionRingPct       int                      `json:"clamped_reflection_ring_pct"`
	ToeplitzPositiveDefiniteOK     bool                     `json:"toeplitz_positive_definite_ok"`
	SchurMinimumPhaseVerified      bool                     `json:"schur_minimum_phase_verified"`
	VarianceDecayMonotoneVerified  bool                     `json:"variance_decay_monotone_verified"`
	YuleWalkerSolvedVerified       bool                     `json:"yule_walker_solved_verified"`
	HealthScorePct                 int                      `json:"health_score_pct"`
	Diagnostic                     string                   `json:"diagnostic"`
	OrderStages                    []LevinsonOrderStageItem `json:"order_stages"`
	Verdict                        string                   `json:"verdict"`
	GateSchurStable                bool                     `json:"gate_schur_stable"`
	ProofDigestSHA256              string                   `json:"proof_digest_sha256"`
}

// PresetLevinsonSpec returns deterministic observability Toeplitz autocovariance presets.
func PresetLevinsonSpec(preset, scannerName string) LevinsonSpec {
	name := strings.TrimSpace(scannerName)
	if name == "" {
		name = "levinson-toeplitz-ar-v48"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "certified_levinson_schur_minimum_phase"
	}

	switch p {
	case "near_unit_circle_persistent_ring_warn":
		// High persistence r_k = 100 * 0.88^k + damped oscillation places |k_1| = 0.88 in (0.80, 0.93] warn band!
		return LevinsonSpec{
			ScannerName:         name,
			Preset:              p,
			AutocovarianceLags:  []float64{100.0, 88.0, 75.5, 63.8, 53.2, 44.0, 36.1},
			MaxReflectionAbsCap: 0.93,
		}

	case "non_pd_toeplitz_schur_unstable_breach":
		// Invalid / non-positive-definite autocovariance sequence violating Bochner/Schur (|k_2| > 1 => E_2 < 0).
		return LevinsonSpec{
			ScannerName:         name,
			Preset:              p,
			AutocovarianceLags:  []float64{100.0, 82.0, 20.0, 85.0, 15.0, 80.0, 10.0},
			MaxReflectionAbsCap: 0.92,
		}

	default:
		// True causal stationary damped AR(2)/AR(6) telemetry autocovariance: |k_m| <= 0.65 << 0.92, fast variance reduction!
		return LevinsonSpec{
			ScannerName:         name,
			Preset:              "certified_levinson_schur_minimum_phase",
			AutocovarianceLags:  []float64{100.0, 62.0, 28.0, 7.5, -2.4, -5.1, -3.8},
			MaxReflectionAbsCap: 0.92,
		}
	}
}

// ScanLevinsonToeplitz solves the p x p Toeplitz Yule-Walker system in O(p^2) via Durbin's recursion and audits Schur stability.
func ScanLevinsonToeplitz(spec LevinsonSpec) (*LevinsonReport, error) {
	if len(spec.AutocovarianceLags) < 2 {
		return nil, errors.New("levinson: need at least [r_0, r_1] autocovariance lags")
	}
	r := spec.AutocovarianceLags
	if r[0] <= 0 {
		return nil, fmt.Errorf("levinson: r_0 must be strictly positive, got %v", r[0])
	}
	p := len(r) - 1
	capK := spec.MaxReflectionAbsCap
	if capK <= 0 || capK >= 1.0 {
		capK = 0.92
	}
	name := strings.TrimSpace(spec.ScannerName)
	if name == "" {
		name = "levinson-toeplitz-ar-v48"
	}

	aCur := make([]float64, p+1)
	aPrev := make([]float64, p+1)
	refl := make([]float64, p+1)
	varE := make([]float64, p+1)
	varE[0] = r[0]

	pdOK := true
	schurOK := true
	monotoneOK := true
	maxAbsK := 0.0
	breakdownM := -1

	for m := 1; m <= p; m++ {
		if varE[m-1] <= 1e-14 {
			pdOK = false
			schurOK = false
			breakdownM = m
			break
		}
		num := r[m]
		for j := 1; j < m; j++ {
			num += aPrev[j] * r[m-j]
		}
		km := -num / varE[m-1]
		refl[m] = km
		if math.Abs(km) > maxAbsK {
			maxAbsK = math.Abs(km)
		}
		if math.Abs(km) >= 1.0-1e-12 {
			pdOK = false
			schurOK = false
			if breakdownM < 0 {
				breakdownM = m
			}
		}

		aCur[m] = km
		for j := 1; j < m; j++ {
			aCur[j] = aPrev[j] + km*aPrev[m-j]
		}
		em := varE[m-1] * (1.0 - km*km)
		varE[m] = em
		if em > varE[m-1]+1e-12 {
			monotoneOK = false
		}
		if em <= 0 {
			pdOK = false
			schurOK = false
			if breakdownM < 0 {
				breakdownM = m
			}
			for rest := m + 1; rest <= p; rest++ {
				varE[rest] = em
			}
			copy(aPrev, aCur)
			break
		}
		copy(aPrev, aCur)
	}

	// Verify Yule-Walker Toeplitz residual ||T_p * a + r_{1..p}||_2 / ||r_{1..p}||_2 when PD
	ywRelRes := 1.0
	ywOK := false
	if pdOK {
		res2 := 0.0
		rhs2 := 0.0
		for i := 1; i <= p; i++ {
			lhs := 0.0
			for j := 1; j <= p; j++ {
				diff := i - j
				if diff < 0 {
					diff = -diff
				}
				lhs += r[diff] * aCur[j]
			}
			errVal := lhs + r[i]
			res2 += errVal * errVal
			rhs2 += r[i] * r[i]
		}
		ywRelRes = math.Sqrt(res2) / math.Max(1e-12, math.Sqrt(rhs2))
		ywOK = ywRelRes <= 1e-11
	}

	termEp := varE[p]
	varRedPct := 0.0
	if pdOK && r[0] > 0 {
		varRedPct = (1.0 - termEp/r[0]) * 100.0
		if varRedPct < 0 {
			varRedPct = 0
		}
	}
	minMargin := 1.0 - maxAbsK

	stages := make([]LevinsonOrderStageItem, p)
	for m := 1; m <= p; m++ {
		absK := math.Abs(refl[m])
		st := "SCHUR_CAUSAL_STABLE"
		if !pdOK && breakdownM > 0 && m >= breakdownM {
			st = "SCHUR_DISK_VIOLATION"
		} else if absK > 0.80 {
			st = "NEAR_UNIT_CIRCLE"
		}
		pct := int(math.Round(math.Min(100.0, absK*100.0)))
		stages[m-1] = LevinsonOrderStageItem{
			OrderM:               m,
			LagLabel:             fmt.Sprintf("AR(%d) lag_%d", m, m),
			ReflectionPARCOR:     refl[m],
			ReflectionAbs:        absK,
			FinalARCoeff:         aCur[m],
			PredictionVarianceEm: varE[m],
			StageStatus:          st,
			ClampedReflectionPct: pct,
		}
	}

	utilPct := (maxAbsK / capK) * 100.0
	ringPct := int(math.Round(utilPct))
	if ringPct < 0 {
		ringPct = 0
	}
	if ringPct > 100 {
		ringPct = 100
	}

	verdict := "CERTIFIED_LEVINSON_SCHUR_MINIMUM_PHASE"
	gateSafe := true
	score := 99
	var diag string

	switch {
	case !pdOK || !schurOK || !ywOK || maxAbsK > capK:
		verdict = "VIOLATED_NON_POSITIVE_TOEPLITZ_OR_UNSTABLE"
		gateSafe = false
		score = 24
		diag = fmt.Sprintf("Schur unit-circle or Toeplitz PD breach on %s at order m=%d: max |k_m|=%.4f (cap=%.2f), E_p=%.2f.",
			name, breakdownM, maxAbsK, capK, termEp)
	case maxAbsK > 0.80:
		verdict = "WARN_REFLECTION_POLE_NEAR_UNIT_CIRCLE"
		gateSafe = true
		score = 85
		diag = fmt.Sprintf("Levinson-Durbin AR(%d) stable but persistent near unit circle on %s: max |k_m|=%.4f/%.2f, margin=%.4f.",
			p, name, maxAbsK, capK, minMargin)
	default:
		diag = fmt.Sprintf("Certified O(p^2) Levinson-Durbin AR(%d) on %s: max |k_m|=%.4f < 1, variance reduced %.1f%%, YW res=%.1e.",
			p, name, maxAbsK, varRedPct, ywRelRes)
	}

	rep := &LevinsonReport{
		ScannerName:                   name,
		Preset:                        spec.Preset,
		ModelOrderP:                   p,
		ZeroLagVarianceR0:             r[0],
		TerminalPredictionVarianceEp:  termEp,
		VarianceReductionPct:          varRedPct,
		MaxReflectionAbs:              maxAbsK,
		MaxReflectionAbsCap:           capK,
		MinSchurUnitDiskMargin:        minMargin,
		YuleWalkerRelativeResidual:    ywRelRes,
		ReflectionCapUtilizationPct:   utilPct,
		ClampedReflectionRingPct:      ringPct,
		ToeplitzPositiveDefiniteOK:    pdOK,
		SchurMinimumPhaseVerified:     schurOK,
		VarianceDecayMonotoneVerified: monotoneOK,
		YuleWalkerSolvedVerified:      ywOK,
		HealthScorePct:                score,
		Diagnostic:                    diag,
		OrderStages:                   stages,
		Verdict:                       verdict,
		GateSchurStable:               gateSafe,
	}
	rep.ProofDigestSHA256 = computeLevinsonDigest(rep)
	rep.ScanID = "lev_" + rep.ProofDigestSHA256[:12]
	return rep, nil
}

func computeLevinsonDigest(r *LevinsonReport) string {
	var b strings.Builder
	fmt.Fprintf(&b, "name=%s|preset=%s|verdict=%s|p=%d|r0=%.8f|ep=%.8f|maxk=%.8f|yw=%.4e|",
		r.ScannerName, r.Preset, r.Verdict, r.ModelOrderP, r.ZeroLagVarianceR0, r.TerminalPredictionVarianceEp,
		r.MaxReflectionAbs, r.YuleWalkerRelativeResidual)
	for _, st := range r.OrderStages {
		fmt.Fprintf(&b, "%d:%.8f:%.8f|", st.OrderM, st.ReflectionPARCOR, st.FinalARCoeff)
	}
	sum := sha256.Sum256([]byte(b.String()))
	return hex.EncodeToString(sum[:])
}
