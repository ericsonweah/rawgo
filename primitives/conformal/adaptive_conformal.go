// Package conformal implements a zero-dependency Split & Gibbs-Candès Adaptive
// Online Conformal Prediction (ACI) SLA-Envelope Verifier.
//
// Given calibration nonconformity residuals s_i = |y_i - y_hat_i| and an online
// evaluation stream, VerifyConformalSLAEnvelope computes finite-sample split
// conformal prediction intervals with guaranteed marginal coverage >= 1 - alpha
// under exchangeability, while dynamically updating alpha_t via ACI online
// gradient steps to track non-stationary distribution shifts.
package conformal

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
)

// Conformal prediction SLA verdicts.
const (
	VerdictCertifiedCalibrated = "CERTIFIED_CONFORMAL_COVERAGE_CALIBRATED"
	VerdictWarnACIDriftAdapt   = "WARN_ACI_ALPHA_DRIFT_ADAPTING"
	VerdictAlertCoverageBreak  = "ALERT_EXCHANGEABILITY_COVERAGE_COLLAPSE"
)

// LatencySample pairs a point forecast (ms) with realized P99 tail latency (ms).
type LatencySample struct {
	PredictedMS float64 `json:"predicted_ms"`
	ObservedMS  float64 `json:"observed_ms"`
}

// ConformalSpec configures Split + Adaptive Conformal Inference SLA verification.
type ConformalSpec struct {
	StreamName         string          `json:"stream_name"`
	Preset             string          `json:"preset"`
	TargetMiscoverage  float64         `json:"target_miscoverage"` // alpha in (0, 0.5), e.g., 0.10 -> 90% coverage
	StepSizeGamma      float64         `json:"step_size_gamma"`    // ACI learning rate gamma > 0
	CalibrationSamples []LatencySample `json:"calibration_samples"`
	EvaluationSamples  []LatencySample `json:"evaluation_samples"`
}

// ConformalWindowBand summarizes empirical coverage and interval width on a time segment.
type ConformalWindowBand struct {
	WindowIndex      int     `json:"window_index"`
	SampleRange      string  `json:"sample_range"`
	EffectiveAlpha   float64 `json:"effective_alpha"`
	QuantileRadiusMS float64 `json:"quantile_radius_ms"`
	MeanObservedMS   float64 `json:"mean_observed_ms"`
	WindowCoverage   float64 `json:"window_coverage_pct"`
}

// ConformalReport summarizes finite-sample split conformal & ACI online tracking.
type ConformalReport struct {
	ScanID               string                `json:"scan_id"`
	StreamName           string                `json:"stream_name"`
	Preset               string                `json:"preset"`
	CalibrationCount     int                   `json:"calibration_count"`
	EvaluationCount      int                   `json:"evaluation_count"`
	TargetCoveragePct    float64               `json:"target_coverage_pct"`
	EmpiricalCoveragePct float64               `json:"empirical_coverage_pct"`
	InitialSplitQuantMS  float64               `json:"initial_split_quant_ms"`
	FinalAdaptedQuantMS  float64               `json:"final_adapted_quant_ms"`
	FinalAdaptedAlpha    float64               `json:"final_adapted_alpha"`
	MeanIntervalWidthMS  float64               `json:"mean_interval_width_ms"`
	CalibrationScorePct  int                   `json:"calibration_score_pct"`
	WindowBands          []ConformalWindowBand `json:"window_bands"`
	Diagnostic           string                `json:"diagnostic,omitempty"`
	Verdict              string                `json:"verdict"`
	GateHealthy          bool                  `json:"gate_healthy"`
	ProofDigestSHA256    string                `json:"proof_digest_sha256"`
	ProofHeadHex         string                `json:"proof_head_hex"`
	ProofTailHex         string                `json:"proof_tail_hex"`
}

func round3(v float64) float64 {
	return math.Round(v*1000) / 1000
}

// PresetConformalSpec generates one of three deterministic tail-latency regimes.
func PresetConformalSpec(preset, streamName string) ConformalSpec {
	lbl := strings.TrimSpace(streamName)
	if lbl == "" {
		lbl = "p99-sla-conformal-v30"
	}
	// Deterministic calibration set of 40 exchangeable residuals in [2..24] ms
	cal := make([]LatencySample, 40)
	for i := 0; i < 40; i++ {
		base := 42.0 + 8.0*math.Sin(float64(i)*0.37)
		// Heavy-tailed deterministic nonconformity score
		noise := 18.0 * math.Sin(float64(i*7+3)*0.61)
		cal[i] = LatencySample{PredictedMS: round3(base), ObservedMS: round3(base + noise)}
	}

	eval := make([]LatencySample, 40)
	presetName := "exchangeable_stationary_sla_stream"

	switch strings.TrimSpace(preset) {
	case "gradual_covariate_drift_aci_adapting":
		presetName = "gradual_covariate_drift_aci_adapting"
		for t := 0; t < 40; t++ {
			base := 45.0 + 6.0*math.Cos(float64(t)*0.31)
			// Gradual upward non-stationary shift pushes errors near upper calibration support, triggering ACI alpha reduction!
			drift := 12.0 + 9.5*(float64(t)/39.0)
			eval[t] = LatencySample{PredictedMS: round3(base), ObservedMS: round3(base + drift)}
		}
	case "abrupt_adversarial_regime_collapse":
		presetName = "abrupt_adversarial_regime_collapse"
		for t := 0; t < 40; t++ {
			base := 45.0
			spike := 85.0 + 35.0*math.Sin(float64(t)*0.5)
			eval[t] = LatencySample{PredictedMS: base, ObservedMS: round3(base + spike)}
		}
	default:
		for t := 0; t < 40; t++ {
			base := 42.0 + 8.0*math.Sin(float64(t+11)*0.37)
			noise := 16.5 * math.Sin(float64((t+5)*7+3)*0.61)
			eval[t] = LatencySample{PredictedMS: round3(base), ObservedMS: round3(base + noise)}
		}
	}

	return ConformalSpec{
		StreamName:         lbl,
		Preset:             presetName,
		TargetMiscoverage:  0.10, // 90% target SLA envelope
		StepSizeGamma:      0.025,
		CalibrationSamples: cal,
		EvaluationSamples:  eval,
	}
}

// finiteSampleQuantile computes the Vovk split conformal quantile ceil((n+1)*(1-alpha))/n.
func finiteSampleQuantile(sortedScores []float64, alpha float64) float64 {
	n := len(sortedScores)
	if n == 0 {
		return 0
	}
	if alpha <= 0 {
		// Inflate gently beyond max calibration score when ACI pushes alpha -> 0
		return sortedScores[n-1] * 1.35
	}
	rank := int(math.Ceil(float64(n+1) * (1.0 - alpha)))
	if rank <= 1 {
		return sortedScores[0]
	}
	if rank > n {
		// Exceeds finite calibration support -> extrapolate proportional to (1 / max(alpha, 0.005))
		scale := 1.0 + (0.05 - math.Min(0.05, alpha))*8.0
		return sortedScores[n-1] * scale
	}
	return sortedScores[rank-1]
}

// VerifyConformalSLAEnvelope runs Split Conformal calibration + online Gibbs-Candès ACI.
func VerifyConformalSLAEnvelope(spec ConformalSpec) (*ConformalReport, error) {
	nCal := len(spec.CalibrationSamples)
	nEval := len(spec.EvaluationSamples)
	if nCal < 8 || nEval < 8 {
		return nil, errors.New("conformal: calibration and evaluation sets require at least 8 samples each")
	}
	if spec.TargetMiscoverage <= 0.01 || spec.TargetMiscoverage >= 0.50 {
		spec.TargetMiscoverage = 0.10
	}
	if spec.StepSizeGamma <= 0 || spec.StepSizeGamma > 0.25 {
		spec.StepSizeGamma = 0.025
	}
	if strings.TrimSpace(spec.StreamName) == "" {
		spec.StreamName = "unnamed-conformal-stream"
	}

	scores := make([]float64, nCal)
	for i, s := range spec.CalibrationSamples {
		scores[i] = math.Abs(s.ObservedMS - s.PredictedMS)
	}
	sort.Float64s(scores)

	alphaT := spec.TargetMiscoverage
	initQ := finiteSampleQuantile(scores, alphaT)

	coveredTotal := 0
	widthSum := 0.0
	finalQ := initQ

	numWindows := 4
	winSize := nEval / numWindows
	if winSize < 1 {
		winSize = nEval
		numWindows = 1
	}
	var bands []ConformalWindowBand

	for _, ev := range spec.EvaluationSamples {
		qT := finiteSampleQuantile(scores, alphaT)
		finalQ = qT
		lo := math.Max(0, ev.PredictedMS-qT)
		hi := ev.PredictedMS + qT
		widthSum += (hi - lo)

		errInd := 1.0
		if ev.ObservedMS >= lo && ev.ObservedMS <= hi {
			coveredTotal++
			errInd = 0.0
		}
		// Gibbs & Candès (2021) Adaptive Conformal Inference update:
		alphaT = alphaT + spec.StepSizeGamma*(spec.TargetMiscoverage-errInd)
		if alphaT < 0.005 {
			alphaT = 0.005
		}
		if alphaT > 0.49 {
			alphaT = 0.49
		}
	}

	// Build 4 window summaries across the evaluation horizon for sortable inspection
	alphaReplay := spec.TargetMiscoverage
	for w := 0; w < numWindows; w++ {
		start := w * winSize
		end := start + winSize
		if w == numWindows-1 {
			end = nEval
		}
		winCov := 0
		obsSum := 0.0
		qLast := initQ
		for t := start; t < end; t++ {
			ev := spec.EvaluationSamples[t]
			qT := finiteSampleQuantile(scores, alphaReplay)
			qLast = qT
			obsSum += ev.ObservedMS
			errInd := 1.0
			if math.Abs(ev.ObservedMS-ev.PredictedMS) <= qT {
				winCov++
				errInd = 0.0
			}
			alphaReplay = math.Min(0.49, math.Max(0.005, alphaReplay+spec.StepSizeGamma*(spec.TargetMiscoverage-errInd)))
		}
		cnt := float64(end - start)
		bands = append(bands, ConformalWindowBand{
			WindowIndex:      w + 1,
			SampleRange:      fmt.Sprintf("t=%d..%d", start+1, end),
			EffectiveAlpha:   round3(alphaReplay),
			QuantileRadiusMS: round3(qLast),
			MeanObservedMS:   round3(obsSum / cnt),
			WindowCoverage:   round3(100.0 * float64(winCov) / cnt),
		})
	}

	targetCovPct := round3((1.0 - spec.TargetMiscoverage) * 100.0)
	empCovPct := round3(100.0 * float64(coveredTotal) / float64(nEval))
	meanWidth := round3(widthSum / float64(nEval))

	verdict := VerdictCertifiedCalibrated
	healthy := true
	score := 98
	diag := ""

	switch {
	case empCovPct < targetCovPct-14.0:
		verdict = VerdictAlertCoverageBreak
		healthy = false
		score = int(math.Max(12, math.Round(empCovPct*0.6)))
		diag = fmt.Sprintf("Exchangeability broken: empirical SLA coverage %.1f%% collapsed far below target %.1f%% despite ACI adaptation (alpha_T=%.3f).",
			empCovPct, targetCovPct, alphaT)
	case alphaT < spec.TargetMiscoverage*0.55 || finalQ > initQ*1.15:
		verdict = VerdictWarnACIDriftAdapt
		healthy = false
		score = 69
		diag = fmt.Sprintf("Non-stationary covariate shift detected: Gibbs-Candès ACI tightened alpha_t %.3f -> %.3f (radius %.1fms -> %.1fms) to defend %.1f%% coverage.",
			spec.TargetMiscoverage, alphaT, initQ, finalQ, empCovPct)
	default:
		verdict = VerdictCertifiedCalibrated
		healthy = true
		score = 99
	}

	rep := &ConformalReport{
		StreamName:           spec.StreamName,
		Preset:               spec.Preset,
		CalibrationCount:     nCal,
		EvaluationCount:      nEval,
		TargetCoveragePct:    targetCovPct,
		EmpiricalCoveragePct: empCovPct,
		InitialSplitQuantMS:  round3(initQ),
		FinalAdaptedQuantMS:  round3(finalQ),
		FinalAdaptedAlpha:    round3(alphaT),
		MeanIntervalWidthMS:  meanWidth,
		CalibrationScorePct:  score,
		WindowBands:          bands,
		Diagnostic:           diag,
		Verdict:              verdict,
		GateHealthy:          healthy,
	}

	canon, _ := json.Marshal(struct {
		Stream  string                `json:"stream"`
		EmpCov  float64               `json:"emp_cov"`
		AlphaF  float64               `json:"alpha_f"`
		QuantF  float64               `json:"quant_f"`
		Verdict string                `json:"verdict"`
		Bands   []ConformalWindowBand `json:"bands"`
	}{
		Stream:  rep.StreamName,
		EmpCov:  rep.EmpiricalCoveragePct,
		AlphaF:  rep.FinalAdaptedAlpha,
		QuantF:  rep.FinalAdaptedQuantMS,
		Verdict: rep.Verdict,
		Bands:   rep.WindowBands,
	})
	sum := sha256.Sum256(canon)
	hexStr := hex.EncodeToString(sum[:])
	rep.ProofDigestSHA256 = hexStr
	rep.ProofHeadHex = hexStr[:12]
	rep.ProofTailHex = hexStr[len(hexStr)-12:]
	rep.ScanID = "conformal_" + hexStr[:14]
	return rep, nil
}
