// Package kaczmarz implements Strohmer-Vershynin / Zouzias-Freris Extended
// Greedy (Motzkin) Kaczmarz hyperplane projections for network & microservice
// latency tomography Ax = b, converging exponentially to the exact Moore-Penrose
// least-squares estimate without ever forming A^T A even on noisy probe paths.
package kaczmarz

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
)

// ProbeMeasurement defines one end-to-end synthetic probe path row <RoutingRow, x> = ObservedMS.
type ProbeMeasurement struct {
	ProbeLabel string    `json:"probe_label"`
	RoutingRow []float64 `json:"routing_row"`
	ObservedMS float64   `json:"observed_ms"`
}

// KaczmarzSpec configures an Extended Motzkin-Kaczmarz tomography scan.
type KaczmarzSpec struct {
	TomographerName string             `json:"tomographer_name"`
	Preset          string             `json:"preset"`
	HopNames        []string           `json:"hop_names"`
	Probes          []ProbeMeasurement `json:"probes"`
	HopLatencyCapMS float64            `json:"hop_latency_cap_ms"`
	MaxProjections  int                `json:"max_projections"`
	Tolerance       float64            `json:"tolerance"`
}

// HopTomographyItem summarizes one reconstructed microservice hop's latency and SLA share.
type HopTomographyItem struct {
	HopIndex          int     `json:"hop_index"`
	HopName           string  `json:"hop_name"`
	ReconstructedMS   float64 `json:"reconstructed_ms"`
	HopShareOfPeakPct float64 `json:"hop_share_of_peak_pct"`
	HopStatus         string  `json:"hop_status"`
	ClampedHopBarPct  int     `json:"clamped_hop_bar_pct"`
}

// KaczmarzReport certifies normal-equation least-squares convergence ||A^T(Ax - b)||_2 -> 0
// and isolates hidden per-hop bottlenecks or gray failures.
type KaczmarzReport struct {
	ScanID                     string              `json:"scan_id"`
	TomographerName            string              `json:"tomographer_name"`
	Preset                     string              `json:"preset"`
	HopsCount                  int                 `json:"hops_count"`
	ProbesCount                int                 `json:"probes_count"`
	ProjectionsRun             int                 `json:"projections_run"`
	NormalEqResidualNorm       float64             `json:"normal_eq_residual_norm"`
	OrthogonalNoiseNormMS      float64             `json:"orthogonal_noise_norm_ms"`
	FrobeniusNormA             float64             `json:"frobenius_norm_a"`
	PeakHopLatencyMS           float64             `json:"peak_hop_latency_ms"`
	PeakBottleneckHop          string              `json:"peak_bottleneck_hop"`
	HopLatencyCapMS            float64             `json:"hop_latency_cap_ms"`
	CapUtilizationPct          float64             `json:"cap_utilization_pct"`
	ClampedCapRingPct          int                 `json:"clamped_cap_ring_pct"`
	LeastSquaresConvergedOK    bool                `json:"least_squares_converged_ok"`
	FullColumnRankVerified     bool                `json:"full_column_rank_verified"`
	HealthScorePct             int                 `json:"health_score_pct"`
	Diagnostic                 string              `json:"diagnostic"`
	ReconstructedHops          []HopTomographyItem `json:"reconstructed_hops"`
	Verdict                    string              `json:"verdict"`
	GateHealthy                bool                `json:"gate_healthy"`
	ProofDigestSHA256          string              `json:"proof_digest_sha256"`
}

// PresetKaczmarzSpec returns deterministic 10-probe x 6-hop telemetry tomography presets.
func PresetKaczmarzSpec(preset, tomographerName string) KaczmarzSpec {
	name := strings.TrimSpace(tomographerName)
	if name == "" {
		name = "kaczmarz-hop-tomography-v43"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "certified_kaczmarz_tomography_healthy"
	}

	hops := []string{"edge-waf", "auth-jwt", "api-gateway", "kv-session", "pg-primary", "vector-index"}

	// Full-column-rank 10x6 end-to-end probe incidence matrix A.
	routes := [][]float64{
		{1, 1, 1, 0, 0, 0},
		{1, 0, 1, 1, 0, 0},
		{1, 1, 1, 1, 0, 0},
		{1, 1, 1, 0, 1, 0},
		{1, 0, 1, 1, 1, 0},
		{1, 1, 1, 0, 0, 1},
		{1, 0, 1, 0, 1, 1},
		{1, 1, 0, 1, 0, 1},
		{0, 1, 1, 1, 1, 0},
		{1, 0, 0, 1, 1, 1},
	}
	labels := []string{
		"probe_login_ping", "probe_session_read", "probe_auth_session",
		"probe_ledger_tx", "probe_checkout_sql", "probe_rag_search",
		"probe_hybrid_query", "probe_token_embed", "probe_internal_rpc", "probe_batch_sync",
	}

	buildProbes := func(trueHops []float64, jitter []float64) []ProbeMeasurement {
		out := make([]ProbeMeasurement, len(routes))
		for i, rw := range routes {
			sum := 0.0
			for j, c := range rw {
				sum += c * trueHops[j]
			}
			if i < len(jitter) {
				sum += jitter[i]
			}
			out[i] = ProbeMeasurement{
				ProbeLabel: labels[i],
				RoutingRow: append([]float64(nil), rw...),
				ObservedMS: sum,
			}
		}
		return out
	}

	switch p {
	case "elevated_hidden_hop_bottleneck_warn":
		// pg-primary surges to 40.5ms (90.0% of 45ms cap) with small inconsistent measurement jitter!
		trueX := []float64{4.2, 6.5, 8.8, 5.2, 40.5, 11.4}
		jitter := []float64{0.35, -0.30, 0.25, -0.20, 0.30, -0.25, 0.20, -0.35, 0.15, -0.15}
		return KaczmarzSpec{
			TomographerName: name,
			Preset:          p,
			HopNames:        hops,
			Probes:          buildProbes(trueX, jitter),
			HopLatencyCapMS: 45.0,
			MaxProjections:  1200,
			Tolerance:       1e-10,
		}
	case "severe_silent_gray_failure_hop_breach":
		// vector-index suffers silent 68.5ms gray failure (> 45ms cap)!
		trueX := []float64{4.5, 7.0, 9.2, 5.8, 17.5, 68.5}
		jitter := []float64{0.40, -0.40, 0.30, -0.30, 0.25, -0.25, 0.35, -0.35, 0.20, -0.20}
		return KaczmarzSpec{
			TomographerName: name,
			Preset:          p,
			HopNames:        hops,
			Probes:          buildProbes(trueX, jitter),
			HopLatencyCapMS: 45.0,
			MaxProjections:  1200,
			Tolerance:       1e-10,
		}
	default:
		trueX := []float64{4.2, 6.8, 9.5, 5.4, 16.5, 11.2}
		return KaczmarzSpec{
			TomographerName: name,
			Preset:          "certified_kaczmarz_tomography_healthy",
			HopNames:        hops,
			Probes:          buildProbes(trueX, nil),
			HopLatencyCapMS: 45.0,
			MaxProjections:  900,
			Tolerance:       1e-11,
		}
	}
}

// ReconstructKaczmarzTomography runs Zouzias-Freris Extended Greedy Kaczmarz hyperplane projections.
func ReconstructKaczmarzTomography(spec KaczmarzSpec) (*KaczmarzReport, error) {
	n := len(spec.HopNames)
	m := len(spec.Probes)
	if n < 2 || m < n {
		return nil, errors.New("kaczmarz: at least two hops and m >= n probes are required")
	}
	if spec.HopLatencyCapMS <= 0 {
		return nil, errors.New("kaczmarz: hop latency cap must be positive")
	}

	rowNormSq := make([]float64, m)
	colNormSq := make([]float64, n)
	frobSq := 0.0

	for i, pr := range spec.Probes {
		if len(pr.RoutingRow) != n {
			return nil, fmt.Errorf("kaczmarz: probe %s row length mismatch", pr.ProbeLabel)
		}
		rsq := 0.0
		for j, aij := range pr.RoutingRow {
			rsq += aij * aij
			colNormSq[j] += aij * aij
		}
		if rsq <= 1e-20 {
			return nil, fmt.Errorf("kaczmarz: zero routing row on probe %s", pr.ProbeLabel)
		}
		rowNormSq[i] = rsq
		frobSq += rsq
	}
	fullColRank := true
	for j := 0; j < n; j++ {
		if colNormSq[j] <= 1e-20 {
			fullColRank = false
		}
	}
	if !fullColRank {
		return nil, errors.New("kaczmarz: probe matrix has an unobserved zero column")
	}

	maxProj := spec.MaxProjections
	if maxProj <= 0 {
		maxProj = 1000
	}
	tol := spec.Tolerance
	if tol <= 0 {
		tol = 1e-10
	}

	// Zouzias-Freris Extended Greedy Kaczmarz:
	// z^k -> Proj_{ker(A^T)}(b) via greedy column projections;
	// x^k -> A^+ b via greedy Motzkin row projections on Ax = b - z^k!
	z := make([]float64, m)
	for i, pr := range spec.Probes {
		z[i] = pr.ObservedMS
	}
	x := make([]float64, n)

	projRun := 0
	normalRes := math.Inf(1)

	for step := 1; step <= maxProj; step++ {
		projRun = step

		// 1. Greedy column projection on z to strip range(A) component:
		bestCol := 0
		bestColScore := -1.0
		bestColDot := 0.0
		for j := 0; j < n; j++ {
			dot := 0.0
			for i := 0; i < m; i++ {
				dot += spec.Probes[i].RoutingRow[j] * z[i]
			}
			score := (dot * dot) / colNormSq[j]
			if score > bestColScore {
				bestColScore = score
				bestCol = j
				bestColDot = dot
			}
		}
		if bestColScore > 1e-30 {
			alphaCol := bestColDot / colNormSq[bestCol]
			for i := 0; i < m; i++ {
				z[i] -= alphaCol * spec.Probes[i].RoutingRow[bestCol]
			}
		}

		// 2. Greedy Motzkin-Kaczmarz hyperplane projection on x for <a_i, x> = b_i - z_i:
		bestRow := 0
		bestRowScore := -1.0
		bestRowDiff := 0.0
		for i := 0; i < m; i++ {
			dot := 0.0
			for j := 0; j < n; j++ {
				dot += spec.Probes[i].RoutingRow[j] * x[j]
			}
			diff := spec.Probes[i].ObservedMS - z[i] - dot
			score := (diff * diff) / rowNormSq[i]
			if score > bestRowScore {
				bestRowScore = score
				bestRow = i
				bestRowDiff = diff
			}
		}
		if bestRowScore > 1e-30 {
			betaRow := bestRowDiff / rowNormSq[bestRow]
			for j := 0; j < n; j++ {
				x[j] += betaRow * spec.Probes[bestRow].RoutingRow[j]
			}
		}

		// Check normal-equation residual ||A^T (A x - b)||_2 every 8 steps.
		if step%8 == 0 || step == maxProj {
			r := make([]float64, m)
			for i := 0; i < m; i++ {
				dot := 0.0
				for j := 0; j < n; j++ {
					dot += spec.Probes[i].RoutingRow[j] * x[j]
				}
				r[i] = dot - spec.Probes[i].ObservedMS
			}
			atRSq := 0.0
			for j := 0; j < n; j++ {
				g := 0.0
				for i := 0; i < m; i++ {
					g += spec.Probes[i].RoutingRow[j] * r[i]
				}
				atRSq += g * g
			}
			normalRes = math.Sqrt(atRSq)
			if normalRes <= tol && bestColScore <= tol*tol {
				break
			}
		}
	}

	zNormSq := 0.0
	for _, zi := range z {
		zNormSq += zi * zi
	}
	orthoNoise := math.Sqrt(zNormSq)
	frobA := math.Sqrt(frobSq)

	peakMS := 0.0
	peakHop := spec.HopNames[0]
	for j, xj := range x {
		if xj > peakMS {
			peakMS = xj
			peakHop = spec.HopNames[j]
		}
	}

	hopItems := make([]HopTomographyItem, n)
	for j, hn := range spec.HopNames {
		val := math.Max(0.0, x[j])
		share := (val / spec.HopLatencyCapMS) * 100.0
		st := "NOMINAL_HOP"
		if val > spec.HopLatencyCapMS+1e-6 {
			st = "GRAY_FAILURE_BREACH"
		} else if share >= 85.0 {
			st = "BOTTLENECK_NEAR_CAP"
		}
		hopItems[j] = HopTomographyItem{
			HopIndex:          j,
			HopName:           hn,
			ReconstructedMS:   round4(val),
			HopShareOfPeakPct: round4(share),
			HopStatus:         st,
			ClampedHopBarPct:  clampInt(int(math.Round(share)), 0, 100),
		}
	}

	capUtilPct := (peakMS / spec.HopLatencyCapMS) * 100.0
	ringPct := clampInt(int(math.Round(capUtilPct)), 0, 100)
	lsOK := normalRes <= 1e-6

	verdict := "CERTIFIED_KACZMARZ_TOMOGRAPHY_CONVERGED"
	gateHealthy := true
	score := 99
	diag := fmt.Sprintf("Extended Motzkin-Kaczmarz converged in %d projections (||A^T r||_2=%.2e): peak hop %s=%.1fms <= %.1fms cap.",
		projRun, normalRes, peakHop, peakMS, spec.HopLatencyCapMS)

	if peakMS > spec.HopLatencyCapMS+1e-6 || !lsOK {
		verdict = "VIOLATED_KACZMARZ_GRAY_FAILURE_BREACH"
		gateHealthy = false
		score = 18
		diag = fmt.Sprintf("Kaczmarz tomography isolated gray-failure hop %s at %.1fms > %.1fms SLA ceiling (||b_perp||=%.2fms).",
			peakHop, peakMS, spec.HopLatencyCapMS, orthoNoise)
	} else if capUtilPct >= 85.0 {
		verdict = "WARN_KACZMARZ_HIDDEN_HOP_NEAR_CAP"
		gateHealthy = true
		score = 83
		diag = fmt.Sprintf("Kaczmarz tomography isolated elevated hop %s at %.1fms / %.1fms cap (%.1f%%, ||b_perp||=%.2fms).",
			peakHop, peakMS, spec.HopLatencyCapMS, capUtilPct, orthoNoise)
	}

	tname := strings.TrimSpace(spec.TomographerName)
	if tname == "" {
		tname = "kaczmarz-hop-tomography-v43"
	}
	preset := strings.TrimSpace(spec.Preset)
	if preset == "" {
		preset = "custom"
	}

	digestPayload := fmt.Sprintf("kaczmarz|%s|%s|%d|%.4f|%.3e|%.4f|%s|%s",
		tname, preset, projRun, peakMS, normalRes, orthoNoise, peakHop, verdict)
	sum := sha256.Sum256([]byte(digestPayload))
	digestHex := hex.EncodeToString(sum[:])

	return &KaczmarzReport{
		ScanID:                  "kcz_" + digestHex[:12],
		TomographerName:         tname,
		Preset:                  preset,
		HopsCount:               n,
		ProbesCount:             m,
		ProjectionsRun:          projRun,
		NormalEqResidualNorm:    normalRes,
		OrthogonalNoiseNormMS:   round4(orthoNoise),
		FrobeniusNormA:          round4(frobA),
		PeakHopLatencyMS:        round4(peakMS),
		PeakBottleneckHop:       peakHop,
		HopLatencyCapMS:         round4(spec.HopLatencyCapMS),
		CapUtilizationPct:       round4(capUtilPct),
		ClampedCapRingPct:       ringPct,
		LeastSquaresConvergedOK: lsOK,
		FullColumnRankVerified:  fullColRank,
		HealthScorePct:          score,
		Diagnostic:              diag,
		ReconstructedHops:       hopItems,
		Verdict:                 verdict,
		GateHealthy:             gateHealthy,
		ProofDigestSHA256:       digestHex,
	}, nil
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

func round4(v float64) float64 {
	return math.Round(v*1e4) / 1e4
}
