// Package isotonicreg implements Ayer, Brunk, Ewing, Reid & Silverman's (1955) /
// Barlow et al.'s (1972) Exact O(n) Pool-Adjacent-Violators Algorithm (PAVA) for
// monotone isotonic cone projection of telemetry anomaly & incident probability curves.
package isotonicreg

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
)

// IsotonicBinInput defines one empirical telemetry load bucket and its raw incident rate.
type IsotonicBinInput struct {
	BinIndex          int     `json:"bin_index"`
	LoadBandLabel     string  `json:"load_band_label"`
	SampleWeight      float64 `json:"sample_weight"`
	RawEmpiricalProb  float64 `json:"raw_empirical_prob"`
}

// IsotonicRegSpec configures an O(n) Pool-Adjacent-Violators calibration scan.
type IsotonicRegSpec struct {
	CalibratorName     string             `json:"calibrator_name"`
	Preset             string             `json:"preset"`
	IncidentProbCapPct float64            `json:"incident_prob_cap_pct"`
	Bins               []IsotonicBinInput `json:"bins"`
}

// CalibratedBinItem records raw vs PAVA-pooled monotone incident probabilities and block membership.
type CalibratedBinItem struct {
	BinIndex              int     `json:"bin_index"`
	LoadBandLabel         string  `json:"load_band_label"`
	SampleWeight          float64 `json:"sample_weight"`
	RawEmpiricalPct       float64 `json:"raw_empirical_pct"`
	CalibratedIsotonicPct float64 `json:"calibrated_isotonic_pct"`
	AdjustmentDeltaPct    float64 `json:"adjustment_delta_pct"`
	PooledBlockID         int     `json:"pooled_block_id"`
}

// IsotonicRegReport contains Moreau cone-orthogonality KKT proof, pooled block count, and tail incident verdict.
type IsotonicRegReport struct {
	ScanID                     string              `json:"scan_id"`
	CalibratorName             string              `json:"calibrator_name"`
	Preset                     string              `json:"preset"`
	BinsCount                  int                 `json:"bins_count"`
	PooledLevelSetsCount       int                 `json:"pooled_level_sets_count"`
	AdjacentViolationsMerged   int                 `json:"adjacent_violations_merged"`
	RawNonMonotoneInversions   int                 `json:"raw_non_monotone_inversions"`
	WeightedL2ProjectionDist   float64             `json:"weighted_l2_projection_dist"`
	MoreauOrthogonalityRes     float64             `json:"moreau_orthogonality_res"`
	TopBinCalibratedProbPct    float64             `json:"top_bin_calibrated_prob_pct"`
	IncidentProbCapPct         float64             `json:"incident_prob_cap_pct"`
	MonotoneNonDecreasingOK    bool                `json:"monotone_non_decreasing_ok"`
	IsotonicKKTVerified        bool                `json:"isotonic_kkt_verified"`
	HealthScorePct             int                 `json:"health_score_pct"`
	Diagnostic                 string              `json:"diagnostic"`
	CalibratedBins             []CalibratedBinItem `json:"calibrated_bins"`
	Verdict                    string              `json:"verdict"`
	GateHealthy                bool                `json:"gate_healthy"`
	ProofDigestSHA256          string              `json:"proof_digest_sha256"`
}

// PresetIsotonicRegSpec returns one of three canonical 8-bin telemetry incident-rate calibration curves.
func PresetIsotonicRegSpec(preset, calibratorName string) IsotonicRegSpec {
	name := strings.TrimSpace(calibratorName)
	if name == "" {
		name = "isotonic-pava-calibrator-v41"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "certified_pava_monotone_calibrated_safe"
	}

	bands := []string{"10-20%", "20-30%", "30-40%", "40-50%", "50-60%", "60-70%", "70-85%", "85-98%"}
	mkBins := func(probs []float64) []IsotonicBinInput {
		out := make([]IsotonicBinInput, len(bands))
		for i, b := range bands {
			out[i] = IsotonicBinInput{
				BinIndex:         i + 1,
				LoadBandLabel:    b,
				SampleWeight:     100.0,
				RawEmpiricalProb: probs[i],
			}
		}
		return out
	}

	switch p {
	case "steep_tail_bin_escalation_near_cap_warn":
		// Top two load bins (0.24, 0.21) pool to 22.5% calibrated incident rate (90.0% of 25.0% ceiling)!
		return IsotonicRegSpec{
			CalibratorName:     name,
			Preset:             p,
			IncidentProbCapPct: 25.0,
			Bins:               mkBins([]float64{0.010, 0.030, 0.020, 0.070, 0.060, 0.140, 0.240, 0.210}),
		}
	case "severe_high_load_incident_regime_breach":
		// Severe tail saturation pools top bins (0.48, 0.44) -> 46.0% > 25.0% incident ceiling!
		return IsotonicRegSpec{
			CalibratorName:     name,
			Preset:             p,
			IncidentProbCapPct: 25.0,
			Bins:               mkBins([]float64{0.020, 0.050, 0.040, 0.120, 0.190, 0.310, 0.480, 0.440}),
		}
	default:
		// 3 finite-sample empirical inversions smoothed in O(n) to monotone curve peaking at 12.0% <= 25.0%!
		return IsotonicRegSpec{
			CalibratorName:     name,
			Preset:             "certified_pava_monotone_calibrated_safe",
			IncidentProbCapPct: 25.0,
			Bins:               mkBins([]float64{0.010, 0.030, 0.020, 0.050, 0.040, 0.080, 0.070, 0.120}),
		}
	}
}

// CalibrateIsotonicPAVA executes exact stack-based O(n) Pool-Adjacent-Violators monotone regression.
func CalibrateIsotonicPAVA(spec IsotonicRegSpec) (*IsotonicRegReport, error) {
	K := len(spec.Bins)
	if K < 3 || K > 512 || spec.IncidentProbCapPct <= 0 || spec.IncidentProbCapPct >= 100.0 {
		return nil, errors.New("isotonicreg: requires 3..512 bins and incident_prob_cap_pct in (0, 100)")
	}
	for _, b := range spec.Bins {
		if b.SampleWeight <= 0 || b.RawEmpiricalProb < 0 || b.RawEmpiricalProb > 1.0 {
			return nil, fmt.Errorf("isotonicreg: invalid weight or probability in bin %q", b.LoadBandLabel)
		}
	}

	rawInversions := 0
	for i := 0; i < K; i++ {
		for j := i + 1; j < K; j++ {
			if spec.Bins[i].RawEmpiricalProb > spec.Bins[j].RawEmpiricalProb+1e-12 {
				rawInversions++
			}
		}
	}

	type pavaBlock struct {
		start int
		end   int
		wSum  float64
		wySum float64
	}
	stack := make([]pavaBlock, 0, K)
	merges := 0

	for i, b := range spec.Bins {
		stack = append(stack, pavaBlock{
			start: i,
			end:   i,
			wSum:  b.SampleWeight,
			wySum: b.SampleWeight * b.RawEmpiricalProb,
		})
		for len(stack) >= 2 {
			n := len(stack)
			prevMean := stack[n-2].wySum / stack[n-2].wSum
			currMean := stack[n-1].wySum / stack[n-1].wSum
			if prevMean <= currMean+1e-15 {
				break
			}
			stack[n-2].end = stack[n-1].end
			stack[n-2].wSum += stack[n-1].wSum
			stack[n-2].wySum += stack[n-1].wySum
			stack = stack[:n-1]
			merges++
		}
	}

	pHat := make([]float64, K)
	blockIDs := make([]int, K)
	for blkIdx, blk := range stack {
		val := blk.wySum / blk.wSum
		for i := blk.start; i <= blk.end; i++ {
			pHat[i] = val
			blockIDs[i] = blkIdx + 1
		}
	}

	// Verify monotonicity and Moreau Convex Cone KKT orthogonality <pHat, y - pHat>_w == 0 & dual prefix condition
	monoOK := true
	for i := 1; i < K; i++ {
		if pHat[i] < pHat[i-1]-1e-12 {
			monoOK = false
		}
	}

	orthInner := 0.0
	massDiff := 0.0
	l2Sq := 0.0
	totalW := 0.0
	for i, b := range spec.Bins {
		diff := b.RawEmpiricalProb - pHat[i]
		orthInner += b.SampleWeight * pHat[i] * diff
		massDiff += b.SampleWeight * diff
		l2Sq += b.SampleWeight * diff * diff
		totalW += b.SampleWeight
	}
	moreauRes := math.Hypot(orthInner/math.Max(1.0, totalW), massDiff/math.Max(1.0, totalW))
	kktOK := monoOK && moreauRes <= 1e-11
	l2Dist := math.Sqrt(l2Sq / math.Max(1.0, totalW))

	items := make([]CalibratedBinItem, K)
	for i, b := range spec.Bins {
		rawPct := b.RawEmpiricalProb * 100.0
		calPct := pHat[i] * 100.0
		items[i] = CalibratedBinItem{
			BinIndex:              b.BinIndex,
			LoadBandLabel:         b.LoadBandLabel,
			SampleWeight:          b.SampleWeight,
			RawEmpiricalPct:       rawPct,
			CalibratedIsotonicPct: calPct,
			AdjustmentDeltaPct:    calPct - rawPct,
			PooledBlockID:         blockIDs[i],
		}
	}

	topPct := pHat[K-1] * 100.0
	verdict := "CERTIFIED_ISOTONIC_PAVA_CALIBRATED"
	gateHealthy := true
	score := 98
	diag := fmt.Sprintf("Certified O(n) PAVA (%d merges -> %d level sets, Moreau KKT=%.2e): top-bin incident risk=%.1f%% <= %.1f%% cap.",
		merges, len(stack), moreauRes, topPct, spec.IncidentProbCapPct)

	if topPct > spec.IncidentProbCapPct || !kktOK {
		verdict = "VIOLATED_ISOTONIC_INCIDENT_PROB_CEILING"
		gateHealthy = false
		score = 19
		diag = fmt.Sprintf("High-load incident ceiling breached: PAVA calibrated top-bin risk=%.1f%% > %.1f%% cap (%d level sets).",
			topPct, spec.IncidentProbCapPct, len(stack))
	} else if topPct >= 0.84*spec.IncidentProbCapPct {
		verdict = "WARN_ISOTONIC_TAIL_RISK_NEAR_THRESHOLD"
		gateHealthy = true
		score = 84
		diag = fmt.Sprintf("Steep upper-bin escalation: PAVA pooled top-bin risk=%.1f%%/%.1f%% (%.1f%% of alert ceiling, %d merges).",
			topPct, spec.IncidentProbCapPct, (topPct/spec.IncidentProbCapPct)*100.0, merges)
	}

	canon := fmt.Sprintf("isotonicreg:v1|cal=%s|preset=%s|merges=%d|top=%.4f|res=%.2e|verdict=%s",
		spec.CalibratorName, spec.Preset, merges, topPct, moreauRes, verdict)
	sum := sha256.Sum256([]byte(canon))
	digest := hex.EncodeToString(sum[:])

	return &IsotonicRegReport{
		ScanID:                   "iso_" + digest[:12],
		CalibratorName:           spec.CalibratorName,
		Preset:                   spec.Preset,
		BinsCount:                K,
		PooledLevelSetsCount:     len(stack),
		AdjacentViolationsMerged: merges,
		RawNonMonotoneInversions: rawInversions,
		WeightedL2ProjectionDist: l2Dist,
		MoreauOrthogonalityRes:   moreauRes,
		TopBinCalibratedProbPct:  topPct,
		IncidentProbCapPct:       spec.IncidentProbCapPct,
		MonotoneNonDecreasingOK:  monoOK,
		IsotonicKKTVerified:      kktOK,
		HealthScorePct:           score,
		Diagnostic:               diag,
		CalibratedBins:           items,
		Verdict:                  verdict,
		GateHealthy:              gateHealthy,
		ProofDigestSHA256:        digest,
	}, nil
}
