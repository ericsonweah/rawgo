package mirrorprox

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
)

// Verdict constants for Nemirovski Mirror-Prox & Bregman KL-Simplex Saddle Optimization.
const (
	VerdictCertifiedMirrorProxSaddle = "CERTIFIED_MIRRORPROX_SADDLE_CONVERGED"
	VerdictWarnAsymmetricSaddleGraze = "WARN_ASYMMETRIC_BOTTLENECK_SADDLE_GRAZE"
	VerdictViolatedMinimaxSLABreach  = "VIOLATED_MINIMAX_CONGESTION_SLA_BREACH"
)

// MirrorProxSpec configures a zero-sum min-max routing congestion game min_{x in Delta_n} max_{y in Delta_m} x^T A y.
type MirrorProxSpec struct {
	MeshName         string      `json:"mesh_name"`
	Preset           string      `json:"preset"`
	Iterations       int         `json:"iterations"`
	SLALatencyCapMS  float64     `json:"sla_latency_cap_ms"`
	RouteNames       []string    `json:"route_names"`
	AdversaryModes   []string    `json:"adversary_modes"`
	PayoffMatrixMS   [][]float64 `json:"payoff_matrix_ms"` // [n_routes][m_modes] latency in ms
}

// RouteAllocationAudit records optimal ergodic probability x_i*, expected adversarial latency, and KL divergence contribution.
type RouteAllocationAudit struct {
	RouteIndex          int     `json:"route_index"`
	RouteName           string  `json:"route_name"`
	OptimalWeightPct    float64 `json:"optimal_weight_pct"`
	ExpectedLatencyMS   float64 `json:"expected_latency_ms"`
	PureWorstLatencyMS  float64 `json:"pure_worst_latency_ms"`
}

// MirrorProxReport summarizes Nemirovski extra-gradient KL-simplex convergence, saddle duality gap, and SLA certification.
type MirrorProxReport struct {
	PlanID                    string                 `json:"plan_id"`
	MeshName                  string                 `json:"mesh_name"`
	Preset                    string                 `json:"preset"`
	RoutesCount               int                    `json:"routes_count"`
	AdversaryModesCount       int                    `json:"adversary_modes_count"`
	IterationsExecuted        int                    `json:"iterations_executed"`
	StepSizeEta               float64                `json:"step_size_eta"`
	SaddleValueMS             float64                `json:"saddle_value_ms"`
	PrimalWorstCaseMS         float64                `json:"primal_worst_case_ms"`
	DualBestResponseFloorMS   float64                `json:"dual_best_response_floor_ms"`
	DualityGapMS              float64                `json:"duality_gap_ms"`
	NemirovskiBoundMS         float64                `json:"nemirovski_bound_ms"`
	NaivePureRouteWorstMS     float64                `json:"naive_pure_route_worst_ms"`
	MinimaxGainMS             float64                `json:"minimax_gain_ms"`
	SLALatencyCapMS           float64                `json:"sla_latency_cap_ms"`
	BregmanKLDivergenceNats   float64                `json:"bregman_kl_divergence_nats"`
	DominantAdversaryMode     string                 `json:"dominant_adversary_mode"`
	NemirovskiBoundSatisfied  bool                   `json:"nemirovski_bound_satisfied"`
	SimplexConservationValid  bool                   `json:"simplex_conservation_valid"`
	ResilienceScorePct        int                    `json:"resilience_score_pct"`
	Diagnostic                string                 `json:"diagnostic"`
	RouteAllocations          []RouteAllocationAudit `json:"route_allocations"`
	Verdict                   string                 `json:"verdict"`
	GateHealthy               bool                   `json:"gate_healthy"`
	ProofDigestSHA256         string                 `json:"proof_digest_sha256"`
}

// PresetMirrorProxSpec returns deterministic 5x5 multi-path adversarial traffic-engineering regimes for Wave 31.
func PresetMirrorProxSpec(preset, meshName string) MirrorProxSpec {
	name := strings.TrimSpace(meshName)
	if name == "" {
		name = "anycast-multipath-kl-mirrorprox-v35"
	}
	routes := []string{
		"iad-backbone-a",
		"ewr-fiber-b",
		"ord-transit-c",
		"dfw-mpls-d",
		"atl-peering-e",
	}
	modes := []string{
		"surge-east-ixp",
		"fiber-flap-ne",
		"bgp-reroute-midwest",
		"microburst-south",
		"ddos-peering-scrub",
	}
	p := strings.TrimSpace(preset)
	switch p {
	case "high_skew_slow_duality_gap_graze":
		// Shared regional bottlenecks raise minimax equilibrium into [88%, 100%] of 45.0ms (~41.5ms)!
		return MirrorProxSpec{
			MeshName:        name,
			Preset:          p,
			Iterations:      360,
			SLALatencyCapMS: 45.0,
			RouteNames:      routes,
			AdversaryModes:  modes,
			PayoffMatrixMS: [][]float64{
				{66.0, 32.0, 36.0, 38.0, 35.0},
				{34.0, 68.0, 37.0, 36.0, 38.0},
				{37.0, 35.0, 70.0, 36.0, 37.0},
				{36.0, 38.0, 35.0, 69.0, 36.0},
				{35.0, 36.0, 38.0, 37.0, 67.0},
			},
		}
	case "jammed_cutset_minimax_sla_breach":
		// Adversarial cutset surge (column 0 & 1 simultaneous cross-corridor saturation) forces minimax value > 60ms > 45ms cap!
		return MirrorProxSpec{
			MeshName:        name,
			Preset:          p,
			Iterations:      360,
			SLALatencyCapMS: 45.0,
			RouteNames:      routes,
			AdversaryModes:  modes,
			PayoffMatrixMS: [][]float64{
				{74.0, 62.0, 48.0, 52.0, 50.0},
				{68.0, 76.0, 51.0, 49.0, 53.0},
				{65.0, 69.0, 78.0, 54.0, 51.0},
				{71.0, 64.0, 52.0, 75.0, 49.0},
				{66.0, 70.0, 50.0, 53.0, 77.0},
			},
		}
	default:
		if p == "" {
			p = "certified_kl_simplex_minimax_equilibrium"
		}
		// Disjoint path diversity: each pure path suffers ~52ms under its worst single-link surge,
		// whereas KL-simplex Mirror-Prox hedging achieves ~26.8ms <= 45.0ms SLA cap (saving >24ms vs pure routing)!
		return MirrorProxSpec{
			MeshName:        name,
			Preset:          p,
			Iterations:      360,
			SLALatencyCapMS: 45.0,
			RouteNames:      routes,
			AdversaryModes:  modes,
			PayoffMatrixMS: [][]float64{
				{52.0, 19.0, 21.0, 20.0, 22.0},
				{20.0, 54.0, 20.0, 22.0, 19.0},
				{21.0, 20.0, 51.0, 19.0, 21.0},
				{19.0, 22.0, 20.0, 53.0, 20.0},
				{22.0, 19.0, 21.0, 20.0, 52.0},
			},
		}
	}
}

// klProxStep computes z_next_i = z_i * exp(-step * grad_i) / Z with log-sum-exp numerical stability.
func klProxStep(z, grad []float64, step float64) []float64 {
	n := len(z)
	out := make([]float64, n)
	maxShift := -1e18
	shifts := make([]float64, n)
	for i := 0; i < n; i++ {
		if z[i] <= 0 {
			shifts[i] = -1e18
			continue
		}
		s := math.Log(z[i]) - step*grad[i]
		shifts[i] = s
		if s > maxShift {
			maxShift = s
		}
	}
	sum := 0.0
	for i := 0; i < n; i++ {
		if shifts[i] <= -1e17 {
			out[i] = 0
			continue
		}
		w := math.Exp(shifts[i] - maxShift)
		out[i] = w
		sum += w
	}
	if sum > 0 {
		for i := 0; i < n; i++ {
			out[i] /= sum
		}
	}
	return out
}

func matVec(A [][]float64, y []float64) []float64 {
	n := len(A)
	m := len(y)
	res := make([]float64, n)
	for i := 0; i < n; i++ {
		s := 0.0
		for j := 0; j < m; j++ {
			s += A[i][j] * y[j]
		}
		res[i] = s
	}
	return res
}

func matTVec(A [][]float64, x []float64) []float64 {
	n := len(A)
	m := len(A[0])
	res := make([]float64, m)
	for j := 0; j < m; j++ {
		s := 0.0
		for i := 0; i < n; i++ {
			s += A[i][j] * x[i]
		}
		res[j] = s
	}
	return res
}

// SolveMirrorProxSaddle executes Nemirovski's Bregman KL extra-gradient Mirror-Prox on Delta_n x Delta_m.
func SolveMirrorProxSaddle(spec MirrorProxSpec) (*MirrorProxReport, error) {
	n := len(spec.RouteNames)
	m := len(spec.AdversaryModes)
	if n < 2 || m < 2 {
		return nil, errors.New("mirrorprox: at least 2 routes and 2 adversary modes required")
	}
	if len(spec.PayoffMatrixMS) != n {
		return nil, errors.New("mirrorprox: payoff_matrix_ms row count mismatch")
	}
	T := spec.Iterations
	if T < 10 || T > 20000 {
		T = 360
	}
	if spec.SLALatencyCapMS <= 0 {
		return nil, errors.New("mirrorprox: sla_latency_cap_ms must be positive")
	}

	// Operator Lipschitz constant L = max_{i,j} |A_{ij}| (centering A around midpoint halves effective range while preserving exact game!).
	minEntry, maxEntry := math.Inf(1), math.Inf(-1)
	naivePureBest := math.Inf(1)
	pureWorstPerRoute := make([]float64, n)
	for i := 0; i < n; i++ {
		if len(spec.PayoffMatrixMS[i]) != m {
			return nil, errors.New("mirrorprox: payoff_matrix_ms column count mismatch")
		}
		rowWorst := math.Inf(-1)
		for j := 0; j < m; j++ {
			v := spec.PayoffMatrixMS[i][j]
			if v < minEntry {
				minEntry = v
			}
			if v > maxEntry {
				maxEntry = v
			}
			if v > rowWorst {
				rowWorst = v
			}
		}
		pureWorstPerRoute[i] = rowWorst
		if rowWorst < naivePureBest {
			naivePureBest = rowWorst
		}
	}

	// Center payoff matrix A_tilde = A - mid so ||A_tilde||_max = (maxEntry - minEntry)/2, tightening step size eta = 1 / (sqrt(2) * L)!
	mid := 0.5 * (maxEntry + minEntry)
	aTilde := make([][]float64, n)
	L := 0.0
	for i := 0; i < n; i++ {
		aTilde[i] = make([]float64, m)
		for j := 0; j < m; j++ {
			c := spec.PayoffMatrixMS[i][j] - mid
			aTilde[i][j] = c
			if math.Abs(c) > L {
				L = math.Abs(c)
			}
		}
	}
	if L < 1e-6 {
		L = 1.0
	}
	eta := 1.0 / (math.Sqrt2 * L)

	// Uniform entropy-minimizing center x_1 = (1/n,...,1/n), y_1 = (1/m,...,1/m)
	x := make([]float64, n)
	y := make([]float64, m)
	xAvg := make([]float64, n)
	yAvg := make([]float64, m)
	for i := 0; i < n; i++ {
		x[i] = 1.0 / float64(n)
	}
	for j := 0; j < m; j++ {
		y[j] = 1.0 / float64(m)
	}

	for t := 0; t < T; t++ {
		// 1. Predictor step from (x_t, y_t):
		gx := matVec(aTilde, y)
		gy := matTVec(aTilde, x)
		negGy := make([]float64, m)
		for j := 0; j < m; j++ {
			negGy[j] = -gy[j]
		}
		xHat := klProxStep(x, gx, eta)
		yHat := klProxStep(y, negGy, eta)

		// Accumulate ergodic average over midpoint iterates (xHat_t, yHat_t) per Nemirovski Theorem 3.2!
		for i := 0; i < n; i++ {
			xAvg[i] += xHat[i] / float64(T)
		}
		for j := 0; j < m; j++ {
			yAvg[j] += yHat[j] / float64(T)
		}

		// 2. Corrector step anchored at (x_t, y_t) using operator at (xHat_t, yHat_t):
		gxHat := matVec(aTilde, yHat)
		gyHat := matTVec(aTilde, xHat)
		negGyHat := make([]float64, m)
		for j := 0; j < m; j++ {
			negGyHat[j] = -gyHat[j]
		}
		x = klProxStep(x, gxHat, eta)
		y = klProxStep(y, negGyHat, eta)
	}

	// Evaluate exact primal worst-case max_j (A^T xAvg)_j and dual floor min_i (A yAvg)_i on original matrix A:
	colPayoffs := matTVec(spec.PayoffMatrixMS, xAvg)
	rowPayoffs := matVec(spec.PayoffMatrixMS, yAvg)

	primalWorst := math.Inf(-1)
	domModeIdx := 0
	for j := 0; j < m; j++ {
		if colPayoffs[j] > primalWorst {
			primalWorst = colPayoffs[j]
			domModeIdx = j
		}
	}
	dualFloor := math.Inf(1)
	for i := 0; i < n; i++ {
		if rowPayoffs[i] < dualFloor {
			dualFloor = rowPayoffs[i]
		}
	}
	saddleVal := 0.0
	for i := 0; i < n; i++ {
		saddleVal += xAvg[i] * rowPayoffs[i]
	}

	dualityGap := math.Max(0.0, primalWorst-dualFloor)
	nemirovskiBound := (math.Log(float64(n)) + math.Log(float64(m))) / (eta * float64(T))
	boundOK := dualityGap <= nemirovskiBound+1e-9

	sumX, sumY := 0.0, 0.0
	klDiv := 0.0
	unifX := 1.0 / float64(n)
	allocs := make([]RouteAllocationAudit, n)
	for i := 0; i < n; i++ {
		sumX += xAvg[i]
		if xAvg[i] > 1e-15 {
			klDiv += xAvg[i] * math.Log(xAvg[i]/unifX)
		}
		allocs[i] = RouteAllocationAudit{
			RouteIndex:         i,
			RouteName:          spec.RouteNames[i],
			OptimalWeightPct:   xAvg[i] * 100.0,
			ExpectedLatencyMS:  rowPayoffs[i],
			PureWorstLatencyMS: pureWorstPerRoute[i],
		}
	}
	for j := 0; j < m; j++ {
		sumY += yAvg[j]
	}
	simplexValid := math.Abs(sumX-1.0) <= 1e-9 && math.Abs(sumY-1.0) <= 1e-9
	minimaxGain := math.Max(0.0, naivePureBest-primalWorst)

	utilRatio := primalWorst / spec.SLALatencyCapMS
	verdict := VerdictCertifiedMirrorProxSaddle
	gateHealthy := true
	score := 96
	diag := fmt.Sprintf("Certified KL Mirror-Prox minimax equilibrium: worst-case=%.2fms <= %.1fms cap (gap=%.4fms <= %.3fms bound, saved %.2fms vs single-path).",
		primalWorst, spec.SLALatencyCapMS, dualityGap, nemirovskiBound, minimaxGain)

	if primalWorst > spec.SLALatencyCapMS+1e-9 || !boundOK || !simplexValid {
		verdict = VerdictViolatedMinimaxSLABreach
		gateHealthy = false
		score = int(math.Max(0, math.Round(100.0*(1.0-(utilRatio-1.0)*1.4))))
		diag = fmt.Sprintf("Mirror-Prox minimax routing BREACHED SLA cap: adversarial mode %s forces %.2fms > %.1fms cap.",
			spec.AdversaryModes[domModeIdx], primalWorst, spec.SLALatencyCapMS)
	} else if utilRatio >= 0.88 {
		verdict = VerdictWarnAsymmetricSaddleGraze
		gateHealthy = true
		score = 74
		diag = fmt.Sprintf("Asymmetric bottleneck saddle grazes SLA ceiling: worst-case=%.2fms in [88%%, 100%%] of %.1fms cap (saved %.2fms vs pure routing).",
			primalWorst, spec.SLALatencyCapMS, minimaxGain)
	}

	canon := fmt.Sprintf("mirrorprox|%s|%s|%.6f|%.6f|%.6f|%s",
		spec.MeshName, spec.Preset, primalWorst, dualFloor, dualityGap, verdict)
	sum := sha256.Sum256([]byte(canon))
	digest := hex.EncodeToString(sum[:])

	return &MirrorProxReport{
		PlanID:                   "mpx_" + digest[:12],
		MeshName:                 spec.MeshName,
		Preset:                   spec.Preset,
		RoutesCount:              n,
		AdversaryModesCount:      m,
		IterationsExecuted:       T,
		StepSizeEta:              eta,
		SaddleValueMS:            saddleVal,
		PrimalWorstCaseMS:        primalWorst,
		DualBestResponseFloorMS:  dualFloor,
		DualityGapMS:             dualityGap,
		NemirovskiBoundMS:        nemirovskiBound,
		NaivePureRouteWorstMS:    naivePureBest,
		MinimaxGainMS:            minimaxGain,
		SLALatencyCapMS:          spec.SLALatencyCapMS,
		BregmanKLDivergenceNats:  klDiv,
		DominantAdversaryMode:    spec.AdversaryModes[domModeIdx],
		NemirovskiBoundSatisfied: boundOK,
		SimplexConservationValid: simplexValid,
		ResilienceScorePct:       score,
		Diagnostic:               diag,
		RouteAllocations:         allocs,
		Verdict:                  verdict,
		GateHealthy:              gateHealthy,
		ProofDigestSHA256:        digest,
	}, nil
}
