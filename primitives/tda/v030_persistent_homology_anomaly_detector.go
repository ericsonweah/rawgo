package tda

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math"
	"sort"
	"strings"
)

// TopologicalAnomalySpec configures Vietoris-Rips persistent homology (H0/H1), Hopcroft-Karp
// Bottleneck distance, and Persistence Landscape L2 drift detection over 3D telemetry point clouds.
type TopologicalAnomalySpec struct {
	WindowLabel          string  `json:"window_label"`
	Preset               string  `json:"preset"` // "steady_contractible_cloud", "phase_coupled_limit_cycle_oscillation", "bimodal_cluster_bifurcation"
	MaxFiltrationRadius  float64 `json:"max_filtration_radius,omitempty"`
	H1LifetimeThreshold  float64 `json:"h1_lifetime_threshold,omitempty"`
	BottleneckThreshold  float64 `json:"bottleneck_threshold,omitempty"`
}

// PersistenceFeatureItem summarizes one prominent H0 or H1 birth-death topological feature.
type PersistenceFeatureItem struct {
	Dimension   int     `json:"dimension"`
	Birth       float64 `json:"birth"`
	Death       float64 `json:"death"`
	Persistence float64 `json:"persistence"`
	IsInfinite  bool    `json:"is_infinite"`
}

// TopologicalAnomalyReport summarizes Vietoris-Rips Betti/persistence, Bottleneck distance, and Landscape L2 drift.
type TopologicalAnomalyReport struct {
	DetectionID              string                   `json:"detection_id"`
	WindowLabel              string                   `json:"window_label"`
	Preset                   string                   `json:"preset"`
	PointCount               int                      `json:"point_count"`
	SimplexCount             int                      `json:"simplex_count"`
	BaselineMeanNorm         float64                  `json:"baseline_mean_norm"`
	CandidateMeanNorm        float64                  `json:"candidate_mean_norm"`
	MarginalThresholdMissed  bool                     `json:"marginal_threshold_missed"`
	MaxH1LoopLifetime        float64                  `json:"max_h1_loop_lifetime"`
	EntropyH0                float64                  `json:"entropy_h0"`
	EntropyH1                float64                  `json:"entropy_h1"`
	BottleneckDistanceH0     float64                  `json:"bottleneck_distance_h0"`
	BottleneckDistanceH1     float64                  `json:"bottleneck_distance_h1"`
	LandscapeL2DriftH1       float64                  `json:"landscape_l2_drift_h1"`
	Betti0AtMid              int                      `json:"betti0_at_mid"`
	Betti1AtMid              int                      `json:"betti1_at_mid"`
	StabilityScorePct        int                      `json:"stability_score_pct"`
	AnomalyDetected          bool                     `json:"anomaly_detected"`
	TopFeatures              []PersistenceFeatureItem `json:"top_features"`
	Verdict                  string                   `json:"verdict"` // "TOPOLOGY_CONTRACTIBLE_HEALTHY", "ANOMALY_H1_LIMIT_CYCLE_DETECTED", "ANOMALY_H0_REGIME_BIFURCATION"
	DigestSHA256             string                   `json:"digest_sha256"`
}

func buildBaselineContractibleCloud(n int) [][]float64 {
	pts := make([][]float64, n)
	for i := 0; i < n; i++ {
		t := float64(i) / float64(n)
		// Tight contractible ball centered at (0.50, 0.50, 0.50)
		r := 0.06 * math.Sin(float64(i*7+1))
		pts[i] = []float64{
			0.50 + r*math.Cos(2*math.Pi*t),
			0.50 + r*math.Sin(2*math.Pi*t),
			0.50 + 0.04*math.Cos(4*math.Pi*t),
		}
	}
	return pts
}

func meanCoordL2(pts [][]float64) float64 {
	if len(pts) == 0 {
		return 0
	}
	var m0, m1, m2 float64
	for _, p := range pts {
		m0 += p[0]
		m1 += p[1]
		m2 += p[2]
	}
	inv := 1.0 / float64(len(pts))
	m0 *= inv
	m1 *= inv
	m2 *= inv
	return math.Sqrt(m0*m0 + m1*m1 + m2*m2)
}

// DetectMetricPhaseShiftTDA computes Vietoris-Rips persistent homology up to H1 on normalized
// 3D (latency, queue_depth, retry_rate) point clouds and compares against the healthy contractible baseline.
func DetectMetricPhaseShiftTDA(spec TopologicalAnomalySpec) (*TopologicalAnomalyReport, error) {
	label := strings.TrimSpace(spec.WindowLabel)
	if label == "" {
		label = "joint-latency-queue-retry-3d"
	}
	preset := strings.ToLower(strings.TrimSpace(spec.Preset))
	if preset == "" {
		preset = "steady_contractible_cloud"
	}

	maxRadius := spec.MaxFiltrationRadius
	if maxRadius <= 0 {
		maxRadius = 1.15
	}
	h1Thresh := spec.H1LifetimeThreshold
	if h1Thresh <= 0 {
		h1Thresh = 0.22
	}
	botThresh := spec.BottleneckThreshold
	if botThresh <= 0 {
		botThresh = 0.20
	}

	const nPts = 20
	baseCloud := buildBaselineContractibleCloud(nPts)
	candCloud := make([][]float64, nPts)

	switch preset {
	case "steady_contractible_cloud":
		for i := 0; i < nPts; i++ {
			t := float64(i) / float64(nPts)
			r := 0.07 * math.Cos(float64(i*5+2))
			candCloud[i] = []float64{
				0.50 + r*math.Sin(2*math.Pi*t),
				0.50 + r*math.Cos(2*math.Pi*t),
				0.50 + 0.04*math.Sin(4*math.Pi*t),
			}
		}
	case "phase_coupled_limit_cycle_oscillation":
		// Toroidal/circular limit cycle centered at the EXACT SAME marginal mean (0.50, 0.50, 0.50)!
		// Per-series mean alerts miss it completely, while Vietoris-Rips H1 catches the persistent 1-cycle!
		for i := 0; i < nPts; i++ {
			theta := (2.0 * math.Pi * float64(i)) / float64(nPts)
			candCloud[i] = []float64{
				0.50 + 0.42*math.Cos(theta),
				0.50 + 0.42*math.Sin(theta),
				0.50 + 0.12*math.Sin(2*theta),
			}
		}
	case "bimodal_cluster_bifurcation":
		// Two widely separated clusters centered at (0.15, 0.15, 0.15) and (0.85, 0.85, 0.85) — again mean = (0.50, 0.50, 0.50)!
		for i := 0; i < nPts; i++ {
			jitter := 0.03 * math.Sin(float64(i*3+1))
			if i < nPts/2 {
				candCloud[i] = []float64{0.15 + jitter, 0.15 - jitter, 0.15 + jitter}
			} else {
				candCloud[i] = []float64{0.85 + jitter, 0.85 - jitter, 0.85 + jitter}
			}
		}
	default:
		return nil, fmt.Errorf("tda: unsupported topological anomaly preset %q", preset)
	}

	baseHom, err := ComputePersistentHomology(baseCloud, 1, maxRadius)
	if err != nil {
		return nil, err
	}
	candHom, err := ComputePersistentHomology(candCloud, 1, maxRadius)
	if err != nil {
		return nil, err
	}

	dBotH0 := ExactBottleneckDistance(baseHom.Intervals, candHom.Intervals, 0, maxRadius)
	dBotH1 := ExactBottleneckDistance(baseHom.Intervals, candHom.Intervals, 1, maxRadius)

	landBase := ComputePersistenceLandscape(baseHom.Intervals, 1, 2, 32, 0.0, maxRadius)
	landCand := ComputePersistenceLandscape(candHom.Intervals, 1, 2, 32, 0.0, maxRadius)
	landL2, _ := LandscapeL2DistanceAndInnerProduct(landBase, landCand)

	baseMean := meanCoordL2(baseCloud)
	candMean := meanCoordL2(candCloud)
	marginalMissed := math.Abs(candMean-baseMean) < 0.05

	var features []PersistenceFeatureItem
	for _, iv := range candHom.Intervals {
		if iv.Persistence >= 0.04 || iv.IsInfinite {
			features = append(features, PersistenceFeatureItem{
				Dimension:   iv.Dimension,
				Birth:       iv.Birth,
				Death:       iv.Death,
				Persistence: iv.Persistence,
				IsInfinite:  iv.IsInfinite,
			})
		}
	}
	sort.Slice(features, func(i, j int) bool {
		if features[i].IsInfinite != features[j].IsInfinite {
			return !features[i].IsInfinite
		}
		if features[i].Dimension != features[j].Dimension {
			return features[i].Dimension > features[j].Dimension
		}
		return features[i].Persistence > features[j].Persistence
	})
	if len(features) > 6 {
		features = features[:6]
	}

	b0, b1 := 1, 0
	if len(candHom.BettiAtMid) > 0 {
		b0 = candHom.BettiAtMid[0]
	}
	if len(candHom.BettiAtMid) > 1 {
		b1 = candHom.BettiAtMid[1]
	}

	verdict := "TOPOLOGY_CONTRACTIBLE_HEALTHY"
	anomaly := false
	score := 100
	if candHom.MaxH1Lifetime >= h1Thresh || dBotH1 >= botThresh {
		verdict = "ANOMALY_H1_LIMIT_CYCLE_DETECTED"
		anomaly = true
		score = maxIntTDA(12, 100-int((candHom.MaxH1Lifetime/maxRadius)*140.0))
	} else if dBotH0 >= 0.35 || b0 >= 2 {
		verdict = "ANOMALY_H0_REGIME_BIFURCATION"
		anomaly = true
		score = 28
	}

	digestIn := fmt.Sprintf("%s|%s|%.4f|%.4f|%.4f|%s",
		label, preset, candHom.MaxH1Lifetime, dBotH0, dBotH1, verdict)
	sum := sha256.Sum256([]byte(digestIn))
	digestHex := hex.EncodeToString(sum[:])

	return &TopologicalAnomalyReport{
		DetectionID:             "tda_" + digestHex[:12],
		WindowLabel:             label,
		Preset:                  preset,
		PointCount:              nPts,
		SimplexCount:            candHom.NumSimplices,
		BaselineMeanNorm:        baseMean,
		CandidateMeanNorm:       candMean,
		MarginalThresholdMissed: anomaly && marginalMissed,
		MaxH1LoopLifetime:       candHom.MaxH1Lifetime,
		EntropyH0:               candHom.EntropyH0,
		EntropyH1:               candHom.EntropyH1,
		BottleneckDistanceH0:    dBotH0,
		BottleneckDistanceH1:    dBotH1,
		LandscapeL2DriftH1:      landL2,
		Betti0AtMid:             b0,
		Betti1AtMid:             b1,
		StabilityScorePct:       score,
		AnomalyDetected:         anomaly,
		TopFeatures:             features,
		Verdict:                 verdict,
		DigestSHA256:            digestHex,
	}, nil
}

func maxIntTDA(a, b int) int {
	if a > b {
		return a
	}
	return b
}
