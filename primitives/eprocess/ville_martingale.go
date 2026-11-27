package eprocess

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
)

// Verdict constants for Game-Theoretic Martingale e-Process & Ville's Inequality Canary Gate.
const (
	VerdictCertifiedAnytimeSafe     = "CERTIFIED_ANYTIME_SAFE_MARTINGALE"
	VerdictWarnWealthAccumulating   = "WARN_WEALTH_ACCUMULATING_DRIFT"
	VerdictRejectedVilleThreshold   = "REJECTED_VILLE_SUPERMARTINGALE_THRESHOLD"
)

// EProcessSpec configures a Shafer-Vovk-Ramdas bounded-betting test martingale over canary telemetry.
type EProcessSpec struct {
	CanaryName      string    `json:"canary_name"`
	Preset          string    `json:"preset"`
	Alpha           float64   `json:"alpha"`             // Type-I error target, e.g. 0.05 -> Ville threshold 20.0
	NullTolerance   float64   `json:"null_tolerance"`    // Allowable normalized shift delta_0 under H0
	MaxBetFraction  float64   `json:"max_bet_fraction"`  // Predictable stake cap lambda_max in (0, 0.9]
	DiffObservations []float64 `json:"diff_observations"` // Normalized canary minus baseline differences in [-1, 1]
}

// MartingaleCheckpoint summarizes sequential wealth E_t and Ville p-value at peek checkpoints.
type MartingaleCheckpoint struct {
	PeekStep        int     `json:"peek_step"`
	PredictableBet  float64 `json:"predictable_bet"`
	ObservedShift   float64 `json:"observed_shift"`
	WealthEt        float64 `json:"wealth_et"`
	RunningMaxWealth float64 `json:"running_max_wealth"`
	AnytimePValue   float64 `json:"anytime_p_value"`
}

// EProcessReport captures the anytime-valid Ville supermartingale trajectory and optional-stopping verdict.
type EProcessReport struct {
	GateID                string                 `json:"gate_id"`
	CanaryName            string                 `json:"canary_name"`
	Preset                string                 `json:"preset"`
	Alpha                 float64                `json:"alpha"`
	VilleThreshold        float64                `json:"ville_threshold"`
	PeeksEvaluated        int                    `json:"peeks_evaluated"`
	FinalWealth           float64                `json:"final_wealth"`
	MaxWealthReached      float64                `json:"max_wealth_reached"`
	AnytimeValidPValue    float64                `json:"anytime_valid_p_value"`
	MeanPredictableBet    float64                `json:"mean_predictable_bet"`
	FirstCrossingStep     int                    `json:"first_crossing_step"`
	OptionalStoppingSafe  bool                   `json:"optional_stopping_safe"`
	SafetyScorePct        int                    `json:"safety_score_pct"`
	Diagnostic            string                 `json:"diagnostic"`
	Checkpoints           []MartingaleCheckpoint `json:"checkpoints"`
	Verdict               string                 `json:"verdict"`
	GateHealthy           bool                   `json:"gate_healthy"`
	ProofDigestSHA256     string                 `json:"proof_digest_sha256"`
}

// PresetEProcessSpec returns deterministic continuous-peeking canary telemetry streams.
func PresetEProcessSpec(preset, canaryName string) EProcessSpec {
	name := strings.TrimSpace(canaryName)
	if name == "" {
		name = "canary-p99-ville-eprocess-v31"
	}
	p := strings.TrimSpace(preset)
	switch p {
	case "accumulating_subthreshold_wealth_drift":
		// Mild positive drift (~ +0.135 above delta_0=0.02) over 36 continuous peeks:
		// Wealth E_t climbs into [5.5, 13.5] (< 20.0 Ville barrier), issuing early drift warning.
		obs := make([]float64, 36)
		pattern := [6]float64{0.21, 0.08, 0.19, -0.02, 0.22, 0.14}
		for i := range obs {
			obs[i] = pattern[i%6]
		}
		return EProcessSpec{
			CanaryName:       name,
			Preset:           p,
			Alpha:            0.05,
			NullTolerance:    0.02,
			MaxBetFraction:   0.70,
			DiffObservations: obs,
		}
	case "ville_threshold_crossed_canary_regression":
		// Sustained tail regression (~ +0.34 above delta_0=0.02) over 36 peeks:
		// Predictable Kelly-GRAPA bettor compounds E_t past 1/alpha = 20.0 rapidly!
		obs := make([]float64, 36)
		pattern := [6]float64{0.38, 0.31, 0.42, 0.26, 0.39, 0.35}
		for i := range obs {
			obs[i] = pattern[i%6]
		}
		return EProcessSpec{
			CanaryName:       name,
			Preset:           p,
			Alpha:            0.05,
			NullTolerance:    0.02,
			MaxBetFraction:   0.75,
			DiffObservations: obs,
		}
	default:
		// Null-safe stationary canary centered below tolerance delta_0=0.02 across 36 peeks:
		obs := make([]float64, 36)
		pattern := [6]float64{0.05, -0.06, 0.03, -0.04, 0.02, -0.05}
		for i := range obs {
			obs[i] = pattern[i%6]
		}
		return EProcessSpec{
			CanaryName:       name,
			Preset:           "null_safe_optional_stopping_canary",
			Alpha:            0.05,
			NullTolerance:    0.02,
			MaxBetFraction:   0.75,
			DiffObservations: obs,
		}
	}
}

// EvaluateMartingaleCanaryGate runs the Shafer-Vovk-Ramdas predictable betting martingale
// E_t = prod_{k=1..t} (1 + lambda_k * (D_k - delta_0)) and applies Ville's maximal inequality.
func EvaluateMartingaleCanaryGate(spec EProcessSpec) (*EProcessReport, error) {
	if len(spec.DiffObservations) < 4 {
		return nil, errors.New("eprocess: DiffObservations requires at least 4 sequential peeks")
	}
	alpha := spec.Alpha
	if alpha <= 0 || alpha >= 0.5 {
		alpha = 0.05
	}
	lamMax := spec.MaxBetFraction
	if lamMax <= 0 || lamMax > 0.85 {
		lamMax = 0.75
	}
	tol := clampFloat(spec.NullTolerance, -0.25, 0.25)
	villeThreshold := 1.0 / alpha

	wealth := 1.0
	maxWealth := 1.0
	firstCross := 0
	sumExcess := 0.0
	sumSqExcess := 0.0
	sumBet := 0.0

	n := len(spec.DiffObservations)
	stride := maxInt(1, n/6)
	checkpoints := make([]MartingaleCheckpoint, 0, 8)

	for i, rawObs := range spec.DiffObservations {
		step := i + 1
		d := clampFloat(rawObs, -1.0, 1.0)
		excess := d - tol

		// Strictly F_{t-1}-predictable empirical Kelly/GRAPA stake computed BEFORE seeing D_t:
		lam := 0.0
		if i > 0 {
			meanPrev := sumExcess / float64(i)
			varPrev := sumSqExcess / float64(i)
			if meanPrev > 0 {
				lam = clampFloat(meanPrev/(varPrev+0.12), 0.0, lamMax)
			}
		}
		// Ensure 1 + lam * excess > 0 for all bounded excess in [-1.25, 1.25]:
		factor := 1.0 + lam*excess
		if factor < 0.05 {
			factor = 0.05
		}
		wealth *= factor
		if wealth > maxWealth {
			maxWealth = wealth
		}
		if firstCross == 0 && wealth >= villeThreshold {
			firstCross = step
		}

		sumExcess += excess
		sumSqExcess += excess * excess
		sumBet += lam

		if step%stride == 0 || step == n || step == firstCross {
			pVal := math.Min(1.0, 1.0/maxWealth)
			checkpoints = append(checkpoints, MartingaleCheckpoint{
				PeekStep:         step,
				PredictableBet:   lam,
				ObservedShift:    excess,
				WealthEt:         wealth,
				RunningMaxWealth: maxWealth,
				AnytimePValue:    pVal,
			})
		}
	}

	anytimeP := math.Min(1.0, 1.0/maxWealth)
	meanBet := sumBet / float64(n)
	warnThreshold := math.Max(3.5, 0.20*villeThreshold)

	var verdict, diag string
	var gateHealthy bool
	var score int

	if maxWealth >= villeThreshold {
		verdict = VerdictRejectedVilleThreshold
		gateHealthy = false
		score = 0
		diag = fmt.Sprintf("Ville supermartingale threshold CROSSED at peek t=%d/%d: max wealth E*=%0.2f >= 1/alpha=%.1f (anytime p=%.4f <= %.2f). Canary halted safely under optional stopping.",
			firstCross, n, maxWealth, villeThreshold, anytimeP, alpha)
	} else if maxWealth >= warnThreshold {
		verdict = VerdictWarnWealthAccumulating
		gateHealthy = true
		score = 66
		diag = fmt.Sprintf("Sub-threshold martingale wealth drift detected across %d peeks: E*=%0.2f in [%.1f, %.1f) (anytime p=%.4f > %.2f). Continuing observation.",
			n, maxWealth, warnThreshold, villeThreshold, anytimeP, alpha)
	} else {
		verdict = VerdictCertifiedAnytimeSafe
		gateHealthy = true
		score = 98
		diag = fmt.Sprintf("Certified anytime-valid Ville supermartingale across %d continuous peeks: E*=%0.2f << 1/alpha=%.1f (anytime p=%.4f, Type-I error <= %.2f under arbitrary peeking).",
			n, maxWealth, villeThreshold, anytimeP, alpha)
	}

	name := strings.TrimSpace(spec.CanaryName)
	if name == "" {
		name = "canary-p99-ville-eprocess-v31"
	}
	preset := strings.TrimSpace(spec.Preset)
	if preset == "" {
		preset = "custom"
	}
	digest := computeEProcessDigest(name, preset, verdict, alpha, wealth, maxWealth, firstCross, n)

	return &EProcessReport{
		GateID:               "ep_" + digest[:12],
		CanaryName:           name,
		Preset:               preset,
		Alpha:                alpha,
		VilleThreshold:       villeThreshold,
		PeeksEvaluated:       n,
		FinalWealth:          wealth,
		MaxWealthReached:     maxWealth,
		AnytimeValidPValue:   anytimeP,
		MeanPredictableBet:   meanBet,
		FirstCrossingStep:    firstCross,
		OptionalStoppingSafe: true,
		SafetyScorePct:       score,
		Diagnostic:           diag,
		Checkpoints:          checkpoints,
		Verdict:              verdict,
		GateHealthy:          gateHealthy,
		ProofDigestSHA256:    digest,
	}, nil
}

func computeEProcessDigest(name, preset, verdict string, alpha, finalW, maxW float64, cross, n int) string {
	payload := fmt.Sprintf("name=%s|preset=%s|verdict=%s|alpha=%.4f|w=%.8f|max=%.8f|cross=%d|n=%d",
		name, preset, verdict, alpha, finalW, maxW, cross, n)
	sum := sha256.Sum256([]byte(payload))
	return hex.EncodeToString(sum[:])
}

func clampFloat(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
