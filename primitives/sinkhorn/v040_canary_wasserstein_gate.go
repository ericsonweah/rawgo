package sinkhorn

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math"
	"strings"
	"time"
)

// DefaultCanaryLatencyCentersMS defines the 8 canonical latency histogram centers in milliseconds.
var DefaultCanaryLatencyCentersMS = []float64{5, 15, 30, 60, 120, 250, 500, 1000}

// CanaryLatencyDriftSpec configures an Optimal Transport (Sinkhorn Wasserstein-1) canary latency gate.
type CanaryLatencyDriftSpec struct {
	ReleaseLabel       string    `json:"release_label"`
	Preset             string    `json:"preset,omitempty"`
	BinCentersMS       []float64 `json:"bin_centers_ms,omitempty"`
	BaselineCounts     []float64 `json:"baseline_counts,omitempty"`
	CanaryCounts       []float64 `json:"canary_counts,omitempty"`
	MaxWassersteinMS   float64   `json:"max_wasserstein_ms"`
	MaxTailShiftPct    float64   `json:"max_tail_shift_pct"`
	Epsilon            float64   `json:"epsilon"`
}

// LatencyDriftBin summarizes baseline, canary, and Wasserstein barycenter mass at one latency bin.
type LatencyDriftBin struct {
	CenterMS          float64 `json:"center_ms"`
	Label             string  `json:"label"`
	BaselinePct       float64 `json:"baseline_pct"`
	CanaryPct         float64 `json:"canary_pct"`
	BarycenterPct     float64 `json:"barycenter_pct"`
	DeltaPct          float64 `json:"delta_pct"`
	DualPotentialF    float64 `json:"dual_potential_f"`
}

// CanaryWassersteinReport reports Earth-Mover / Sinkhorn Optimal Transport latency drift metrics.
type CanaryWassersteinReport struct {
	GateID                   string            `json:"gate_id"`
	ReleaseLabel             string            `json:"release_label"`
	Preset                   string            `json:"preset"`
	Wasserstein1MS           float64           `json:"wasserstein1_ms"`
	DebiasedSinkhornMS       float64           `json:"debiased_sinkhorn_ms"`
	MaxWassersteinBudgetMS   float64           `json:"max_wasserstein_budget_ms"`
	BudgetUtilizationPct     float64           `json:"budget_utilization_pct"`
	BaselineMeanMS           float64           `json:"baseline_mean_ms"`
	CanaryMeanMS             float64           `json:"canary_mean_ms"`
	MeanDeltaMS              float64           `json:"mean_delta_ms"`
	BaselineP95MS            float64           `json:"baseline_p95_ms"`
	CanaryP95MS              float64           `json:"canary_p95_ms"`
	TailMassShiftPct         float64           `json:"tail_mass_shift_pct"`
	BimodalAnomalyDetected   bool              `json:"bimodal_anomaly_detected"`
	SinkhornIterations       int               `json:"sinkhorn_iterations"`
	KantorovichDualityGap    float64           `json:"kantorovich_duality_gap"`
	StrongDualityVerified    bool              `json:"strong_duality_verified"`
	MarginalsVerified        bool              `json:"marginals_verified"`
	Verdict                  string            `json:"verdict"` // "PROMOTE_CANARY", "WARN_DISTRIBUTION_SHIFT", "ROLLBACK_BIMODAL_DRIFT"
	GatePassed               bool              `json:"gate_passed"`
	Bins                     []LatencyDriftBin `json:"bins"`
	Summary                  string            `json:"summary"`
	EvaluatedAt              string            `json:"evaluated_at"`
}

func roundOT2(v float64) float64 {
	return math.Round(v*100.0) / 100.0
}

func roundOT4(v float64) float64 {
	return math.Round(v*10000.0) / 10000.0
}

func presetHistograms(preset string) ([]float64, []float64, string) {
	switch strings.ToLower(strings.TrimSpace(preset)) {
	case "bimodal_lock_convoy_regression":
		// Baseline centered smoothly around 30ms-60ms (mean ~47ms).
		// Canary hits 82% fast cache at 5ms-15ms, but 18% lock-convoy stalls at 500ms-1000ms:
		// Canary mean (~126ms) or naive median (5ms!) hides the severe bimodal split, while W_1 catches massive mass transport!
		return []float64{8, 22, 38, 22, 8, 2, 0.2, 0.1},
			[]float64{58, 24, 1, 1, 0.5, 1.5, 9, 5},
			"bimodal_lock_convoy_regression"

	case "moderate_warm_cache_shift":
		return []float64{10, 26, 34, 20, 7, 2, 0.8, 0.2},
			[]float64{14, 28, 30, 17, 7, 3, 0.8, 0.2},
			"moderate_warm_cache_shift"

	default: // "healthy_canary_shift"
		return []float64{15, 32, 30, 15, 5, 2, 0.8, 0.2},
			[]float64{18, 34, 28, 13, 4.5, 1.8, 0.5, 0.2},
			"healthy_canary_shift"
	}
}

func histogramQuantile(centers, probs []float64, q float64) float64 {
	cum := 0.0
	for i, p := range probs {
		cum += p
		if cum >= q {
			return centers[i]
		}
	}
	return centers[len(centers)-1]
}

// EvaluateCanaryWassersteinDrift computes log-stabilized Sinkhorn Optimal Transport (W_1),
// debiased Sinkhorn divergence, Kantorovich dual potentials, and Wasserstein barycenters
// between baseline and canary latency distributions.
func EvaluateCanaryWassersteinDrift(spec CanaryLatencyDriftSpec) (*CanaryWassersteinReport, error) {
	centers := spec.BinCentersMS
	if len(centers) == 0 {
		centers = append([]float64(nil), DefaultCanaryLatencyCentersMS...)
	}
	baseCounts := spec.BaselineCounts
	canCounts := spec.CanaryCounts
	preset := strings.TrimSpace(spec.Preset)
	if len(baseCounts) != len(centers) || len(canCounts) != len(centers) {
		var resolved string
		baseCounts, canCounts, resolved = presetHistograms(preset)
		preset = resolved
		centers = append([]float64(nil), DefaultCanaryLatencyCentersMS...)
	} else if preset == "" {
		preset = "custom_histogram"
	}

	label := strings.TrimSpace(spec.ReleaseLabel)
	if label == "" {
		label = "canary-" + preset
	}
	maxBudgetMS := spec.MaxWassersteinMS
	if maxBudgetMS <= 0 {
		maxBudgetMS = 35.0
	}
	maxTailPct := spec.MaxTailShiftPct
	if maxTailPct <= 0 {
		maxTailPct = 5.0
	}
	eps := spec.Epsilon
	if eps <= 0 {
		eps = 0.012
	}

	rProb, err := normalizeSimplex(baseCounts)
	if err != nil {
		return nil, err
	}
	cProb, err := normalizeSimplex(canCounts)
	if err != nil {
		return nil, err
	}

	m := len(centers)
	maxCenter := centers[m-1]
	if maxCenter <= 0 {
		maxCenter = 1000.0
	}
	// Normalize ground metric C_{ij} = |center_i - center_j| / maxCenter in [0, 1] for optimal Sinkhorn conditioning.
	costNorm := make([][]float64, m)
	for i := 0; i < m; i++ {
		costNorm[i] = make([]float64, m)
		for j := 0; j < m; j++ {
			costNorm[i][j] = math.Abs(centers[i]-centers[j]) / maxCenter
		}
	}

	otCross, err := ComputeSinkhornTransport(TransportRequest{
		SourceMarginal: rProb,
		TargetMarginal: cProb,
		CostMatrix:     costNorm,
		Epsilon:        eps,
		MaxIterations:  600,
		Tolerance:      1e-10,
	})
	if err != nil {
		return nil, err
	}
	otBaseSelf, err := ComputeSinkhornTransport(TransportRequest{
		SourceMarginal: rProb,
		TargetMarginal: rProb,
		CostMatrix:     costNorm,
		Epsilon:        eps,
		MaxIterations:  400,
		Tolerance:      1e-10,
	})
	if err != nil {
		return nil, err
	}
	otCanSelf, err := ComputeSinkhornTransport(TransportRequest{
		SourceMarginal: cProb,
		TargetMarginal: cProb,
		CostMatrix:     costNorm,
		Epsilon:        eps,
		MaxIterations:  400,
		Tolerance:      1e-10,
	})
	if err != nil {
		return nil, err
	}

	baryRes, err := ComputeLogStabilizedBarycenter([][]float64{rProb, cProb}, []float64{0.5, 0.5}, costNorm, eps, 300, 1e-9)
	if err != nil {
		return nil, err
	}

	w1MS := otCross.SharpTransportCost * maxCenter
	debiasedNorm := otCross.EntropicPrimalObjective - 0.5*(otBaseSelf.EntropicPrimalObjective+otCanSelf.EntropicPrimalObjective)
	if debiasedNorm < 0 {
		debiasedNorm = 0
	}
	debiasedMS := debiasedNorm * maxCenter

	var baseMean, canMean float64
	// Tail mass shifted from <= 120ms in baseline into >= 250ms in canary under coupling plan P_{ij}:
	tailShift := 0.0
	fastMassCanary := 0.0
	severeTailCanary := 0.0

	bins := make([]LatencyDriftBin, m)
	for i := 0; i < m; i++ {
		baseMean += rProb[i] * centers[i]
		canMean += cProb[i] * centers[i]
		if centers[i] <= 15 {
			fastMassCanary += cProb[i]
		}
		if centers[i] >= 250 {
			severeTailCanary += cProb[i]
		}
		if centers[i] <= 120 {
			for j := 0; j < m; j++ {
				if centers[j] >= 250 {
					tailShift += otCross.CouplingPlan[i][j]
				}
			}
		}
		baryPct := 0.0
		if i < len(baryRes.Barycenter) {
			baryPct = baryRes.Barycenter[i] * 100.0
		}
		potF := 0.0
		if i < len(otCross.DualPotentialF) {
			potF = otCross.DualPotentialF[i] * maxCenter
		}
		bins[i] = LatencyDriftBin{
			CenterMS:       centers[i],
			Label:          fmt.Sprintf("%.0fms", centers[i]),
			BaselinePct:    roundOT2(rProb[i] * 100.0),
			CanaryPct:      roundOT2(cProb[i] * 100.0),
			BarycenterPct:  roundOT2(baryPct),
			DeltaPct:       roundOT2((cProb[i] - rProb[i]) * 100.0),
			DualPotentialF: roundOT2(potF),
		}
	}

	tailShiftPct := roundOT2(tailShift * 100.0)
	bimodal := fastMassCanary >= 0.50 && severeTailCanary >= 0.08 && tailShiftPct >= maxTailPct

	baseP95 := histogramQuantile(centers, rProb, 0.95)
	canP95 := histogramQuantile(centers, cProb, 0.95)
	budgetUtil := roundOT2((w1MS / maxBudgetMS) * 100.0)

	verdict := "PROMOTE_CANARY"
	gatePassed := true
	if bimodal || w1MS > maxBudgetMS || tailShiftPct > maxTailPct {
		verdict = "ROLLBACK_BIMODAL_DRIFT"
		gatePassed = false
	} else if w1MS > maxBudgetMS*0.65 || tailShiftPct > maxTailPct*0.65 {
		verdict = "WARN_DISTRIBUTION_SHIFT"
		gatePassed = true
	}

	summary := fmt.Sprintf("W1=%.2fms (budget %.1fms), tail transport=%.2f%%, bimodal=%t (%s)",
		w1MS, maxBudgetMS, tailShiftPct, bimodal, verdict)

	now := time.Now().UTC()
	idSum := sha256.Sum256([]byte(fmt.Sprintf("%s|%s|%.4f|%d", label, preset, w1MS, now.UnixNano())))
	return &CanaryWassersteinReport{
		GateID:                 "otw_" + hex.EncodeToString(idSum[:6]),
		ReleaseLabel:           label,
		Preset:                 preset,
		Wasserstein1MS:         roundOT2(w1MS),
		DebiasedSinkhornMS:     roundOT2(debiasedMS),
		MaxWassersteinBudgetMS: roundOT2(maxBudgetMS),
		BudgetUtilizationPct:   budgetUtil,
		BaselineMeanMS:         roundOT2(baseMean),
		CanaryMeanMS:           roundOT2(canMean),
		MeanDeltaMS:            roundOT2(canMean - baseMean),
		BaselineP95MS:          roundOT2(baseP95),
		CanaryP95MS:            roundOT2(canP95),
		TailMassShiftPct:       tailShiftPct,
		BimodalAnomalyDetected: bimodal,
		SinkhornIterations:     otCross.Iterations,
		KantorovichDualityGap:  roundOT4(otCross.DualityGap),
		StrongDualityVerified:  otCross.StrongDualityGapVerified,
		MarginalsVerified:      otCross.RowColMarginalsVerified,
		Verdict:                verdict,
		GatePassed:             gatePassed,
		Bins:                   bins,
		Summary:                summary,
		EvaluatedAt:            now.Format(time.RFC3339),
	}, nil
}
