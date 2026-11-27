// Package steinvariational implements Liu & Wang's (2016) Stein Variational Gradient
// Descent (SVGD) in Reproducing Kernel Hilbert Space (RKHS) with Kernelized Stein
// Discrepancy (KSD) certificates for multi-modal FinOps cloud risk posteriors.
package steinvariational

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
)

// PosteriorMode2D defines one Gaussian mixture component of the target FinOps risk posterior
// over x = (spot_price_multiplier, burst_demand_multiplier).
type PosteriorMode2D struct {
	ModeName string     `json:"mode_name"`
	Weight   float64    `json:"weight"`
	Mean     [2]float64 `json:"mean"`
	Sigma    [2]float64 `json:"sigma"`
}

// SteinVariationalSpec configures a deterministic SVGD particle transport run.
type SteinVariationalSpec struct {
	PosteriorName    string            `json:"posterior_name"`
	Preset           string            `json:"preset"`
	ParticlesCount   int               `json:"particles_count"`
	Iterations       int               `json:"iterations"`
	StepSize         float64           `json:"step_size"`
	BaseHourlyUSD    float64           `json:"base_hourly_usd"`
	BudgetCapP90USD  float64           `json:"budget_cap_p90_usd"`
	Modes            []PosteriorMode2D `json:"modes"`
}

// ModeCaptureItem summarizes empirical SVGD particle mass captured around each posterior mode.
type ModeCaptureItem struct {
	ModeName            string     `json:"mode_name"`
	TargetWeightPct     float64    `json:"target_weight_pct"`
	ParticleMassPct     float64    `json:"particle_mass_pct"`
	ClampedBarPct       int        `json:"clamped_bar_pct"`
	EmpiricalCentroid   [2]float64 `json:"empirical_centroid"`
}

// SteinVariationalReport contains KSD convergence, multi-modal mass capture, and P90 FinOps risk bounds.
type SteinVariationalReport struct {
	PlanID                     string            `json:"plan_id"`
	PosteriorName              string            `json:"posterior_name"`
	Preset                     string            `json:"preset"`
	ParticlesCount             int               `json:"particles_count"`
	Iterations                 int               `json:"iterations"`
	ModesCount                 int               `json:"modes_count"`
	InitialSteinDiscrepancyKSD float64           `json:"initial_stein_discrepancy_ksd"`
	FinalSteinDiscrepancyKSD   float64           `json:"final_stein_discrepancy_ksd"`
	KSDReductionPct            float64           `json:"ksd_reduction_pct"`
	MedianKernelBandwidth      float64           `json:"median_kernel_bandwidth"`
	ExpectedHourlyBurnUSD      float64           `json:"expected_hourly_burn_usd"`
	SVGDP90HourlyBurnUSD       float64           `json:"svgd_p90_hourly_burn_usd"`
	UnimodalLaplaceP90USD      float64           `json:"unimodal_laplace_p90_usd"`
	BudgetCapP90USD            float64           `json:"budget_cap_p90_usd"`
	BudgetUtilizationPct       float64           `json:"budget_utilization_pct"`
	ClampedBudgetRingPct       int               `json:"clamped_budget_ring_pct"`
	SteinDiscrepancyConverged  bool              `json:"stein_discrepancy_converged"`
	MultimodalSupportCaptured  bool              `json:"multimodal_support_captured"`
	StabilityScorePct          int               `json:"stability_score_pct"`
	Diagnostic                 string            `json:"diagnostic"`
	ModeCaptures               []ModeCaptureItem `json:"mode_captures"`
	Verdict                    string            `json:"verdict"`
	GateStable                 bool              `json:"gate_stable"`
	ProofDigestSHA256          string            `json:"proof_digest_sha256"`
}

// PresetSteinVariationalSpec returns one of three canonical multi-modal FinOps risk posteriors.
func PresetSteinVariationalSpec(preset, posteriorName string) SteinVariationalSpec {
	name := strings.TrimSpace(posteriorName)
	if name == "" {
		name = "svgd-rkhs-finops-posterior-v39"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "certified_bimodal_svgd_posterior_safe"
	}

	switch p {
	case "heavy_secondary_spike_mode_graze_warn":
		// 35% weight on secondary regional spot-reprice mode (1.50x price, 1.46x demand -> P90 ~$923/hr)
		// pushes SVGD P90 right into [$885, $965] (88.5%..96.5% of $1000 cap), whereas unimodal Laplace misses the second mode!
		return SteinVariationalSpec{
			PosteriorName:   name,
			Preset:          p,
			ParticlesCount:  32,
			Iterations:      200,
			StepSize:        0.08,
			BaseHourlyUSD:   400.0,
			BudgetCapP90USD: 1000.0,
			Modes: []PosteriorMode2D{
				{ModeName: "calm_multi_az_regime", Weight: 0.65, Mean: [2]float64{1.02, 1.04}, Sigma: [2]float64{0.11, 0.11}},
				{ModeName: "regional_spot_squeeze", Weight: 0.35, Mean: [2]float64{1.50, 1.46}, Sigma: [2]float64{0.10, 0.10}},
			},
		}
	case "contagion_mode_budget_breach":
		// Dominant 55% scarcity contagion mode (1.85x price, 1.75x demand -> ~$1295/hr) drives SVGD P90 > $1000 cap!
		return SteinVariationalSpec{
			PosteriorName:   name,
			Preset:          p,
			ParticlesCount:  32,
			Iterations:      180,
			StepSize:        0.09,
			BaseHourlyUSD:   400.0,
			BudgetCapP90USD: 1000.0,
			Modes: []PosteriorMode2D{
				{ModeName: "calm_multi_az_regime", Weight: 0.45, Mean: [2]float64{1.05, 1.05}, Sigma: [2]float64{0.12, 0.12}},
				{ModeName: "multi_cloud_scarcity_wave", Weight: 0.55, Mean: [2]float64{1.85, 1.75}, Sigma: [2]float64{0.14, 0.14}},
			},
		}
	default:
		// Balanced bimodal risk posterior (72% calm + 28% moderate reprice): SVGD captures both modes cleanly with P90 <= $780 <= $1000!
		return SteinVariationalSpec{
			PosteriorName:   name,
			Preset:          "certified_bimodal_svgd_posterior_safe",
			ParticlesCount:  32,
			Iterations:      180,
			StepSize:        0.09,
			BaseHourlyUSD:   400.0,
			BudgetCapP90USD: 1000.0,
			Modes: []PosteriorMode2D{
				{ModeName: "calm_multi_az_regime", Weight: 0.72, Mean: [2]float64{0.96, 0.98}, Sigma: [2]float64{0.10, 0.10}},
				{ModeName: "az_rebalance_reprice", Weight: 0.28, Mean: [2]float64{1.36, 1.32}, Sigma: [2]float64{0.11, 0.11}},
			},
		}
	}
}

// RunSteinVariationalPosterior transports deterministic RKHS particles to approximate the multi-modal posterior.
func RunSteinVariationalPosterior(spec SteinVariationalSpec) (*SteinVariationalReport, error) {
	M := spec.ParticlesCount
	K := len(spec.Modes)
	if M < 8 || M > 256 || K == 0 || K > 8 {
		return nil, errors.New("steinvariational: requires 8..256 particles and 1..8 modes")
	}
	if spec.Iterations < 20 || spec.StepSize <= 0 || spec.BaseHourlyUSD <= 0 || spec.BudgetCapP90USD <= 0 {
		return nil, errors.New("steinvariational: invalid iterations, step_size, or budget parameters")
	}

	wSum := 0.0
	for _, m := range spec.Modes {
		if m.Weight <= 0 || m.Sigma[0] <= 0.02 || m.Sigma[1] <= 0.02 {
			return nil, fmt.Errorf("steinvariational: invalid weight or sigma in mode %q", m.ModeName)
		}
		wSum += m.Weight
	}
	if math.Abs(wSum-1.0) > 1e-5 {
		return nil, fmt.Errorf("steinvariational: mode weights sum to %.6f != 1", wSum)
	}

	// Score function grad_x log p(x) for 2D Gaussian mixture
	scoreLogP := func(x [2]float64) [2]float64 {
		logTerms := make([]float64, K)
		maxLog := -1e300
		for k, m := range spec.Modes {
			z0 := (x[0] - m.Mean[0]) / m.Sigma[0]
			z1 := (x[1] - m.Mean[1]) / m.Sigma[1]
			lt := math.Log(m.Weight) - math.Log(2*math.Pi*m.Sigma[0]*m.Sigma[1]) - 0.5*(z0*z0+z1*z1)
			logTerms[k] = lt
			if lt > maxLog {
				maxLog = lt
			}
		}
		denom := 0.0
		resp := make([]float64, K)
		for k := 0; k < K; k++ {
			r := math.Exp(logTerms[k] - maxLog)
			resp[k] = r
			denom += r
		}
		var g [2]float64
		for k, m := range spec.Modes {
			rk := resp[k] / denom
			g[0] += rk * (-(x[0] - m.Mean[0]) / (m.Sigma[0] * m.Sigma[0]))
			g[1] += rk * (-(x[1] - m.Mean[1]) / (m.Sigma[1] * m.Sigma[1]))
		}
		return g
	}

	// Deterministic low-discrepancy Halton (base 2, base 3) initialization spanning the mixture bounding box
	min0, max0 := 1e9, -1e9
	min1, max1 := 1e9, -1e9
	for _, m := range spec.Modes {
		if m.Mean[0]-2*m.Sigma[0] < min0 {
			min0 = m.Mean[0] - 2*m.Sigma[0]
		}
		if m.Mean[0]+2*m.Sigma[0] > max0 {
			max0 = m.Mean[0] + 2*m.Sigma[0]
		}
		if m.Mean[1]-2*m.Sigma[1] < min1 {
			min1 = m.Mean[1] - 2*m.Sigma[1]
		}
		if m.Mean[1]+2*m.Sigma[1] > max1 {
			max1 = m.Mean[1] + 2*m.Sigma[1]
		}
	}

	initPts := make([][2]float64, M)
	pts := make([][2]float64, M)
	for i := 0; i < M; i++ {
		u0 := halton(i+1, 2)
		u1 := halton(i+1, 3)
		pt := [2]float64{
			min0 + u0*(max0-min0),
			min1 + u1*(max1-min1),
		}
		initPts[i] = pt
		pts[i] = pt
	}

	meanSigma := 0.0
	for _, m := range spec.Modes {
		meanSigma += m.Weight * 0.5 * (m.Sigma[0] + m.Sigma[1])
	}

	// AdaGrad accumulator for smooth deterministic RKHS particle transport
	gradSq := make([][2]float64, M)
	scores := make([][2]float64, M)
	phi := make([][2]float64, M)
	finalBW := 0.10

	for it := 0; it < spec.Iterations; it++ {
		for i := 0; i < M; i++ {
			scores[i] = scoreLogP(pts[i])
		}
		h := medianBandwidthSq(pts)
		finalBW = h

		for i := 0; i < M; i++ {
			var acc0, acc1 float64
			for j := 0; j < M; j++ {
				dx0 := pts[i][0] - pts[j][0]
				dx1 := pts[i][1] - pts[j][1]
				distSq := dx0*dx0 + dx1*dx1
				kij := math.Exp(-distSq / h)
				// k(x_j, x_i) * grad_{x_j} log p(x_j) + grad_{x_j} k(x_j, x_i)
				// Note: grad_{x_j} exp(-||x_i - x_j||^2 / h) = (2 / h) * (x_i - x_j) * kij!
				repFactor := (2.0 / h) * kij
				acc0 += kij*scores[j][0] + repFactor*dx0
				acc1 += kij*scores[j][1] + repFactor*dx1
			}
			phi[i][0] = acc0 / float64(M)
			phi[i][1] = acc1 / float64(M)
		}

		step := spec.StepSize
		if it > spec.Iterations/2 {
			step *= 0.5
		}
		for i := 0; i < M; i++ {
			gradSq[i][0] = 0.9*gradSq[i][0] + 0.1*phi[i][0]*phi[i][0]
			gradSq[i][1] = 0.9*gradSq[i][1] + 0.1*phi[i][1]*phi[i][1]
			pts[i][0] += step * phi[i][0] / (math.Sqrt(gradSq[i][0]) + 1e-6)
			pts[i][1] += step * phi[i][1] / (math.Sqrt(gradSq[i][1]) + 1e-6)
		}
	}

	// Evaluate scale-invariant RKHS KSD ||phi*||_{H_h} * meanSigma on common terminal kernel bandwidth finalBW
	initKSD := meanSigma * computeKernelizedSteinDiscrepancy(initPts, scoreLogP, finalBW)
	finalKSD := meanSigma * computeKernelizedSteinDiscrepancy(pts, scoreLogP, finalBW)
	ksdRedPct := 0.0
	if initKSD > 1e-9 && finalKSD < initKSD {
		ksdRedPct = ((initKSD - finalKSD) / initKSD) * 100.0
	}

	// Evaluate hourly burn = BaseHourlyUSD * x_0 * x_1 across particles
	burns := make([]float64, M)
	meanBurn := 0.0
	for i, pt := range pts {
		b := spec.BaseHourlyUSD * math.Max(0.1, pt[0]) * math.Max(0.1, pt[1])
		burns[i] = b
		meanBurn += b / float64(M)
	}
	sort.Float64s(burns)
	p90Idx := int(math.Ceil(0.90*float64(M))) - 1
	if p90Idx < 0 {
		p90Idx = 0
	}
	if p90Idx >= M {
		p90Idx = M - 1
	}
	svgdP90 := burns[p90Idx]

	// Compare against naive unimodal Laplace approximation around the dominant mode m_0
	dom := spec.Modes[0]
	for _, m := range spec.Modes[1:] {
		if m.Weight > dom.Weight {
			dom = m
		}
	}
	lapMean := spec.BaseHourlyUSD * dom.Mean[0] * dom.Mean[1]
	lapStd := spec.BaseHourlyUSD * math.Hypot(dom.Mean[1]*dom.Sigma[0], dom.Mean[0]*dom.Sigma[1])
	laplaceP90 := lapMean + 1.28155*lapStd

	// Assign each particle to nearest posterior mode (Mahalanobis distance) to verify multi-modal support capture
	modeCounts := make([]int, K)
	modeSums := make([][2]float64, K)
	for _, pt := range pts {
		bestK := 0
		bestD := 1e300
		for k, m := range spec.Modes {
			d0 := (pt[0] - m.Mean[0]) / m.Sigma[0]
			d1 := (pt[1] - m.Mean[1]) / m.Sigma[1]
			d := d0*d0 + d1*d1
			if d < bestD {
				bestD = d
				bestK = k
			}
		}
		modeCounts[bestK]++
		modeSums[bestK][0] += pt[0]
		modeSums[bestK][1] += pt[1]
	}

	multimodalOK := true
	captures := make([]ModeCaptureItem, K)
	for k, m := range spec.Modes {
		massPct := (float64(modeCounts[k]) / float64(M)) * 100.0
		var cent [2]float64
		if modeCounts[k] > 0 {
			cent[0] = modeSums[k][0] / float64(modeCounts[k])
			cent[1] = modeSums[k][1] / float64(modeCounts[k])
		} else {
			cent = m.Mean
		}
		if m.Weight >= 0.15 && modeCounts[k] < 2 {
			multimodalOK = false
		}
		captures[k] = ModeCaptureItem{
			ModeName:          m.ModeName,
			TargetWeightPct:   m.Weight * 100.0,
			ParticleMassPct:   massPct,
			ClampedBarPct:     int(math.Round(math.Max(0, math.Min(100, massPct)))),
			EmpiricalCentroid: cent,
		}
	}

	ksdOK := finalKSD < initKSD && finalKSD <= 0.35
	utilPct := (svgdP90 / spec.BudgetCapP90USD) * 100.0
	ringPct := int(math.Round(math.Max(0, math.Min(100, utilPct))))

	verdict := "CERTIFIED_SVGD_POSTERIOR_CONVERGED_SAFE"
	gateStable := true
	score := 98
	diag := fmt.Sprintf("Certified RKHS SVGD (%d particles, KSD %.3f -> %.4f, -%.1f%%): P90=$%.0f/hr <= $%.0f cap (Laplace P90=$%.0f).",
		M, initKSD, finalKSD, ksdRedPct, svgdP90, spec.BudgetCapP90USD, laplaceP90)

	if svgdP90 > spec.BudgetCapP90USD || !ksdOK || !multimodalOK {
		verdict = "VIOLATED_SVGD_POSTERIOR_BUDGET_BREACH"
		gateStable = false
		score = 19
		diag = fmt.Sprintf("Multi-modal scarcity breach: SVGD P90=$%.0f/hr EXCEEDS $%.0f cap (mean=$%.0f/hr, KSD=%.4f).",
			svgdP90, spec.BudgetCapP90USD, meanBurn, finalKSD)
	} else if utilPct >= 86.0 {
		verdict = "WARN_BIMODAL_TAIL_POSTERIOR_NEAR_CAP"
		gateStable = true
		score = 84
		diag = fmt.Sprintf("Secondary spot-squeeze mode elevates SVGD P90=$%.0f/$%.0f (%.1f%% cap vs naive unimodal Laplace $%.0f).",
			svgdP90, spec.BudgetCapP90USD, utilPct, laplaceP90)
	}

	canon := fmt.Sprintf("steinvariational:v1|post=%s|preset=%s|m=%d|ksd=%.5f|p90=%.2f|verdict=%s",
		spec.PosteriorName, spec.Preset, M, finalKSD, svgdP90, verdict)
	sum := sha256.Sum256([]byte(canon))
	digest := hex.EncodeToString(sum[:])

	return &SteinVariationalReport{
		PlanID:                     "svg_" + digest[:12],
		PosteriorName:              spec.PosteriorName,
		Preset:                     spec.Preset,
		ParticlesCount:             M,
		Iterations:                 spec.Iterations,
		ModesCount:                 K,
		InitialSteinDiscrepancyKSD: initKSD,
		FinalSteinDiscrepancyKSD:   finalKSD,
		KSDReductionPct:            ksdRedPct,
		MedianKernelBandwidth:      finalBW,
		ExpectedHourlyBurnUSD:      meanBurn,
		SVGDP90HourlyBurnUSD:       svgdP90,
		UnimodalLaplaceP90USD:      laplaceP90,
		BudgetCapP90USD:            spec.BudgetCapP90USD,
		BudgetUtilizationPct:       utilPct,
		ClampedBudgetRingPct:       ringPct,
		SteinDiscrepancyConverged:  ksdOK,
		MultimodalSupportCaptured:  multimodalOK,
		StabilityScorePct:          score,
		Diagnostic:                 diag,
		ModeCaptures:               captures,
		Verdict:                    verdict,
		GateStable:                 gateStable,
		ProofDigestSHA256:          digest,
	}, nil
}

func computeKernelizedSteinDiscrepancy(pts [][2]float64, scoreFn func([2]float64) [2]float64, h float64) float64 {
	M := len(pts)
	scores := make([][2]float64, M)
	for i := 0; i < M; i++ {
		scores[i] = scoreFn(pts[i])
	}
	if h <= 1e-6 {
		h = 0.10
	}
	uSum := 0.0
	for i := 0; i < M; i++ {
		for j := 0; j < M; j++ {
			dx0 := pts[i][0] - pts[j][0]
			dx1 := pts[i][1] - pts[j][1]
			r2 := dx0*dx0 + dx1*dx1
			kij := math.Exp(-r2 / h)
			// Stein kernel u_p(x, y) for RBF k(x, y) = exp(-||x-y||^2 / h) in d=2 dimensions:
			// u_p(x, y) = s(x)^T s(y) k + s(x)^T grad_y k + s(y)^T grad_x k + tr(grad_x grad_y k)
			// where grad_x k = -(2/h)(x-y)k, grad_y k = (2/h)(x-y)k, tr(grad_x grad_y k) = (2*d/h - 4*r2/h^2)*k
			dotS := scores[i][0]*scores[j][0] + scores[i][1]*scores[j][1]
			siDx := scores[i][0]*dx0 + scores[i][1]*dx1
			sjDx := scores[j][0]*dx0 + scores[j][1]*dx1
			term1 := dotS * kij
			term2 := (2.0 / h) * (siDx - sjDx) * kij
			term3 := (4.0/h - 4.0*r2/(h*h)) * kij
			uSum += term1 + term2 + term3
		}
	}
	return math.Sqrt(math.Max(0, uSum/float64(M*M)))
}

func medianBandwidthSq(pts [][2]float64) float64 {
	M := len(pts)
	dists := make([]float64, 0, M*(M-1)/2)
	for i := 0; i < M; i++ {
		for j := i + 1; j < M; j++ {
			d0 := pts[i][0] - pts[j][0]
			d1 := pts[i][1] - pts[j][1]
			dists = append(dists, d0*d0+d1*d1)
		}
	}
	if len(dists) == 0 {
		return 0.25
	}
	sort.Float64s(dists)
	med := dists[len(dists)/2]
	h := med / math.Max(1.0, math.Log(float64(M)+1.0))
	if h < 0.03 {
		h = 0.03
	}
	return h
}

func halton(index, base int) float64 {
	f := 1.0
	r := 0.0
	i := index
	for i > 0 {
		f /= float64(base)
		r += f * float64(i%base)
		i /= base
	}
	return r
}
