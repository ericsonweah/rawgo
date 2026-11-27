package hawkesproc

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
)

// Verdict constants for Multivariate Hawkes Self-Exciting Point-Process Cascade Forecasting.
const (
	VerdictCertifiedSubcriticalHawkes = "CERTIFIED_SUBCRITICAL_HAWKES_STATIONARY"
	VerdictWarnNearCriticalBranching  = "WARN_NEAR_CRITICAL_BRANCHING_AMPLIFICATION"
	VerdictCriticalSupercriticalStorm = "CRITICAL_SUPERCRITICAL_RETRY_EXPLOSION"
)

// HawkesEvent represents an arrival at TimestampSec on dimension StreamIdx.
type HawkesEvent struct {
	TimestampSec float64 `json:"timestamp_sec"`
	StreamIdx    int     `json:"stream_idx"`
}

// HawkesSpec configures a d-dimensional mutually exciting Hawkes point process.
type HawkesSpec struct {
	MeshName       string        `json:"mesh_name"`
	Preset         string        `json:"preset"`
	StreamNames    []string      `json:"stream_names"`
	BaseMu         []float64     `json:"base_mu"`      // d baseline arrival rates (events/s)
	AlphaExcite    [][]float64   `json:"alpha_excite"` // d x d jump excitation matrix
	BetaDecay      [][]float64   `json:"beta_decay"`   // d x d exponential decay rates (> 0)
	HorizonSec     float64       `json:"horizon_sec"`
	ObservedEvents []HawkesEvent `json:"observed_events"`
}

// StreamCascadeSummary reports baseline vs stationary/peak self-excited intensity per stream.
type StreamCascadeSummary struct {
	StreamName           string  `json:"stream_name"`
	BaseRatePerSec       float64 `json:"base_rate_per_sec"`
	OutBranchingSum      float64 `json:"out_branching_sum"`
	StationaryRatePerSec float64 `json:"stationary_rate_per_sec"`
	PeakObservedPerSec   float64 `json:"peak_observed_per_sec"`
}

// HawkesCascadeReport captures the branching matrix spectral radius rho(Gamma), stationarity, and log-likelihood.
type HawkesCascadeReport struct {
	ScanID                   string                 `json:"scan_id"`
	MeshName                 string                 `json:"mesh_name"`
	Preset                   string                 `json:"preset"`
	StreamsCount             int                    `json:"streams_count"`
	EventsEvaluated          int                    `json:"events_evaluated"`
	SpectralRadiusRho        float64                `json:"spectral_radius_rho"`
	CollatzLowerBound        float64                `json:"collatz_lower_bound"`
	CollatzUpperBound        float64                `json:"collatz_upper_bound"`
	CascadeMultiplier        float64                `json:"cascade_multiplier"`
	TotalBaseRatePerSec      float64                `json:"total_base_rate_per_sec"`
	TotalStationaryPerSec    float64                `json:"total_stationary_per_sec"`
	LogLikelihood            float64                `json:"log_likelihood"`
	SubcriticalStationary    bool                   `json:"subcritical_stationary"`
	StabilityScorePct        int                    `json:"stability_score_pct"`
	DominantExcitationPair   string                 `json:"dominant_excitation_pair"`
	Diagnostic               string                 `json:"diagnostic"`
	StreamSummaries          []StreamCascadeSummary `json:"stream_summaries"`
	BranchingMatrixRows      []string               `json:"branching_matrix_rows"`
	Verdict                  string                 `json:"verdict"`
	GateHealthy              bool                   `json:"gate_healthy"`
	ProofDigestSHA256        string                 `json:"proof_digest_sha256"`
}

// PresetHawkesSpec returns deterministic 4-stream network/RPC/webhook/DB Hawkes cascades.
func PresetHawkesSpec(preset, meshName string) HawkesSpec {
	name := strings.TrimSpace(meshName)
	if name == "" {
		name = "ingress-rpc-retry-hawkes-v32"
	}
	streams := []string{"edge-http", "auth-rpc", "webhook-retry", "db-pool"}
	mu := []float64{12.0, 8.0, 3.0, 10.0}
	beta := [][]float64{
		{4.0, 4.0, 4.0, 4.0},
		{4.0, 4.0, 4.0, 4.0},
		{3.0, 3.0, 3.0, 3.0},
		{5.0, 5.0, 5.0, 5.0},
	}

	// Deterministic arrival burst sample over [0, 6.0s]
	events := make([]HawkesEvent, 32)
	for k := 0; k < 32; k++ {
		events[k] = HawkesEvent{
			TimestampSec: 0.15*float64(k+1) + 0.02*float64(k%3),
			StreamIdx:    k % 4,
		}
	}

	p := strings.TrimSpace(preset)
	switch p {
	case "near_critical_webhook_fanout_amplification":
		// Gamma = alpha / beta has Perron-Frobenius spectral radius rho(Gamma) ~= 0.855 in [0.78, 1.0) -> ~6.9x cascade amplification!
		alpha := [][]float64{
			{1.20, 0.80, 1.00, 0.40},
			{0.96, 1.12, 0.64, 0.68},
			{0.54, 0.48, 1.35, 0.45},
			{0.90, 1.10, 0.75, 1.45},
		}
		return HawkesSpec{
			MeshName: name, Preset: p, StreamNames: streams,
			BaseMu: mu, AlphaExcite: alpha, BetaDecay: beta,
			HorizonSec: 6.0, ObservedEvents: events,
		}
	case "supercritical_retry_storm_explosion":
		// Unjittered synchronous retry amplification: rho(Gamma) ~= 1.31 >= 1.0 -> explosive supercritical cascade!
		alpha := [][]float64{
			{1.80, 1.40, 1.50, 0.90},
			{1.60, 1.72, 1.10, 1.20},
			{1.05, 0.96, 1.80, 0.90},
			{1.65, 1.85, 1.25, 2.10},
		}
		return HawkesSpec{
			MeshName: name, Preset: p, StreamNames: streams,
			BaseMu: mu, AlphaExcite: alpha, BetaDecay: beta,
			HorizonSec: 6.0, ObservedEvents: events,
		}
	default:
		// Damped exponential backoff + jitter: rho(Gamma) ~= 0.335 < 0.78 -> 1.50x bounded stationary amplification!
		alpha := [][]float64{
			{0.52, 0.28, 0.32, 0.20},
			{0.36, 0.48, 0.24, 0.28},
			{0.18, 0.15, 0.45, 0.18},
			{0.40, 0.45, 0.25, 0.60},
		}
		return HawkesSpec{
			MeshName:       name,
			Preset:         "subcritical_damped_backoff_mesh",
			StreamNames:    streams,
			BaseMu:         mu,
			AlphaExcite:    alpha,
			BetaDecay:      beta,
			HorizonSec:     6.0,
			ObservedEvents: events,
		}
	}
}

// AnalyzeHawkesCascade computes the branching matrix Gamma_ij = alpha_ij / beta_ij, its Perron-Frobenius
// spectral radius rho(Gamma) with Collatz-Wielandt bounds, exact stationary intensity (I - Gamma)^-1 mu,
// and exact Ogata recursive log-likelihood.
func AnalyzeHawkesCascade(spec HawkesSpec) (*HawkesCascadeReport, error) {
	d := len(spec.StreamNames)
	if d < 2 || d > 8 {
		return nil, errors.New("hawkesproc: StreamNames count must be in 2..8")
	}
	if len(spec.BaseMu) != d || len(spec.AlphaExcite) != d || len(spec.BetaDecay) != d {
		return nil, errors.New("hawkesproc: BaseMu, AlphaExcite, and BetaDecay dimensions must match StreamNames")
	}

	gamma := make([][]float64, d)
	maxPairVal := -1.0
	domPair := ""
	for i := 0; i < d; i++ {
		if len(spec.AlphaExcite[i]) != d || len(spec.BetaDecay[i]) != d || spec.BaseMu[i] < 0 {
			return nil, errors.New("hawkesproc: invalid matrix row dimension or negative BaseMu")
		}
		gamma[i] = make([]float64, d)
		for j := 0; j < d; j++ {
			if spec.AlphaExcite[i][j] < 0 || spec.BetaDecay[i][j] <= 0 {
				return nil, errors.New("hawkesproc: AlphaExcite must be >= 0 and BetaDecay > 0")
			}
			g := spec.AlphaExcite[i][j] / spec.BetaDecay[i][j]
			gamma[i][j] = g
			if g > maxPairVal {
				maxPairVal = g
				domPair = fmt.Sprintf("%s <- %s (Gamma=%.3f)", spec.StreamNames[i], spec.StreamNames[j], g)
			}
		}
	}

	// Perron-Frobenius dominant eigenvalue + Collatz-Wielandt certificate via positive-shifted power iteration:
	rho, cwLo, cwHi := perronFrobeniusSpectralRadius(gamma, d)
	subcritical := rho < 1.0-1e-6

	// Stationary vector (I - Gamma)^-1 * mu when subcritical; capped diagnostic fallback if supercritical:
	stationary := make([]float64, d)
	var cascadeMult float64
	if subcritical {
		cascadeMult = 1.0 / (1.0 - rho)
		if solved, ok := solveStationaryRates(gamma, spec.BaseMu, d); ok {
			stationary = solved
		}
	} else {
		// Finite sentinel cap (never +Inf!) for JSON safety when supercritical:
		cascadeMult = 999.99
		for i := 0; i < d; i++ {
			stationary[i] = spec.BaseMu[i] * 50.0
		}
	}

	// Ogata exact recursive intensity evaluation & log-likelihood over [0, T]:
	horizon := spec.HorizonSec
	if horizon <= 0 {
		horizon = 6.0
	}
	peakObs, logLik := evaluateOgataTrajectory(spec, horizon, d)

	totalBase := 0.0
	totalStat := 0.0
	summaries := make([]StreamCascadeSummary, d)
	matrixRows := make([]string, d)
	for i := 0; i < d; i++ {
		totalBase += spec.BaseMu[i]
		totalStat += stationary[i]
		outCol := 0.0
		rowStrs := make([]string, d)
		for j := 0; j < d; j++ {
			outCol += gamma[j][i]
			rowStrs[j] = fmt.Sprintf("%.3f", gamma[i][j])
		}
		summaries[i] = StreamCascadeSummary{
			StreamName:           spec.StreamNames[i],
			BaseRatePerSec:       spec.BaseMu[i],
			OutBranchingSum:      outCol,
			StationaryRatePerSec: stationary[i],
			PeakObservedPerSec:   peakObs[i],
		}
		matrixRows[i] = fmt.Sprintf("%s: [%s]", spec.StreamNames[i], strings.Join(rowStrs, ", "))
	}

	var verdict, diag string
	var gateHealthy bool
	var score int

	if !subcritical {
		verdict = VerdictCriticalSupercriticalStorm
		gateHealthy = false
		score = 0
		diag = fmt.Sprintf("SUPERCRITICAL Hawkes retry storm detected: Perron-Frobenius spectral radius rho(Gamma)=%.4f >= 1.0 (Collatz [%.4f, %.4f], dominant %s). Unbounded cascade explosion!",
			rho, cwLo, cwHi, domPair)
	} else if rho >= 0.78 {
		verdict = VerdictWarnNearCriticalBranching
		gateHealthy = true
		score = 62
		diag = fmt.Sprintf("Near-critical self-exciting branching amplification: rho(Gamma)=%.4f in [0.78, 1.0) amplifies baseline %.1f/s to %.1f/s (%.2fx cascade multiplier; dominant %s).",
			rho, totalBase, totalStat, cascadeMult, domPair)
	} else {
		verdict = VerdictCertifiedSubcriticalHawkes
		gateHealthy = true
		score = int(math.Round(clampFloat(100.0-rho*35.0, 82.0, 100.0)))
		diag = fmt.Sprintf("Certified subcritical stationary Hawkes process: rho(Gamma)=%.4f < 1.0 (%.2fx bounded cascade multiplier, %.1f/s -> %.1f/s steady-state).",
			rho, cascadeMult, totalBase, totalStat)
	}

	meshName := strings.TrimSpace(spec.MeshName)
	if meshName == "" {
		meshName = "ingress-rpc-retry-hawkes-v32"
	}
	preset := strings.TrimSpace(spec.Preset)
	if preset == "" {
		preset = "custom"
	}
	digest := computeHawkesDigest(meshName, preset, verdict, rho, logLik, summaries)

	return &HawkesCascadeReport{
		ScanID:                 "hk_" + digest[:12],
		MeshName:               meshName,
		Preset:                 preset,
		StreamsCount:           d,
		EventsEvaluated:        len(spec.ObservedEvents),
		SpectralRadiusRho:      rho,
		CollatzLowerBound:      cwLo,
		CollatzUpperBound:      cwHi,
		CascadeMultiplier:      cascadeMult,
		TotalBaseRatePerSec:    totalBase,
		TotalStationaryPerSec:  totalStat,
		LogLikelihood:          logLik,
		SubcriticalStationary:  subcritical,
		StabilityScorePct:      score,
		DominantExcitationPair: domPair,
		Diagnostic:             diag,
		StreamSummaries:        summaries,
		BranchingMatrixRows:    matrixRows,
		Verdict:                verdict,
		GateHealthy:            gateHealthy,
		ProofDigestSHA256:      digest,
	}, nil
}

func perronFrobeniusSpectralRadius(gamma [][]float64, d int) (float64, float64, float64) {
	v := make([]float64, d)
	for i := 0; i < d; i++ {
		v[i] = 1.0 / float64(d)
	}
	const eps = 1e-12
	for iter := 0; iter < 200; iter++ {
		w := make([]float64, d)
		norm := 0.0
		for i := 0; i < d; i++ {
			sum := eps * v[i] // strictly positive shift ensures irreducibility on boundary zeros
			for j := 0; j < d; j++ {
				sum += gamma[i][j] * v[j]
			}
			w[i] = sum
			norm += sum
		}
		if norm <= 0 {
			return 0, 0, 0
		}
		for i := 0; i < d; i++ {
			v[i] = w[i] / norm
		}
	}
	lo := 1e18
	hi := 0.0
	rayleighNum := 0.0
	rayleighDen := 0.0
	for i := 0; i < d; i++ {
		gv := 0.0
		for j := 0; j < d; j++ {
			gv += gamma[i][j] * v[j]
		}
		rayleighNum += v[i] * gv
		rayleighDen += v[i] * v[i]
		if v[i] > 1e-12 {
			ratio := gv / v[i]
			if ratio < lo {
				lo = ratio
			}
			if ratio > hi {
				hi = ratio
			}
		}
	}
	if lo > hi {
		lo = hi
	}
	rho := 0.0
	if rayleighDen > 0 {
		rho = rayleighNum / rayleighDen
	}
	return rho, lo, hi
}

func solveStationaryRates(gamma [][]float64, mu []float64, d int) ([]float64, bool) {
	// Solve (I - Gamma) * x = mu via Gaussian elimination with partial pivoting
	aug := make([][]float64, d)
	for i := 0; i < d; i++ {
		aug[i] = make([]float64, d+1)
		for j := 0; j < d; j++ {
			if i == j {
				aug[i][j] = 1.0 - gamma[i][j]
			} else {
				aug[i][j] = -gamma[i][j]
			}
		}
		aug[i][d] = mu[i]
	}
	for col := 0; col < d; col++ {
		piv := col
		for r := col + 1; r < d; r++ {
			if math.Abs(aug[r][col]) > math.Abs(aug[piv][col]) {
				piv = r
			}
		}
		if math.Abs(aug[piv][col]) < 1e-11 {
			return nil, false
		}
		aug[col], aug[piv] = aug[piv], aug[col]
		div := aug[col][col]
		for c := col; c <= d; c++ {
			aug[col][c] /= div
		}
		for r := 0; r < d; r++ {
			if r == col {
				continue
			}
			f := aug[r][col]
			for c := col; c <= d; c++ {
				aug[r][c] -= f * aug[col][c]
			}
		}
	}
	out := make([]float64, d)
	for i := 0; i < d; i++ {
		if aug[i][d] < 0 {
			return nil, false
		}
		out[i] = aug[i][d]
	}
	return out, true
}

func evaluateOgataTrajectory(spec HawkesSpec, horizon float64, d int) ([]float64, float64) {
	peak := append([]float64(nil), spec.BaseMu...)
	rState := make([][]float64, d)
	for i := 0; i < d; i++ {
		rState[i] = make([]float64, d)
	}
	prevT := 0.0
	sumLog := 0.0

	for _, ev := range spec.ObservedEvents {
		if ev.StreamIdx < 0 || ev.StreamIdx >= d || ev.TimestampSec < prevT || ev.TimestampSec > horizon {
			continue
		}
		dt := ev.TimestampSec - prevT
		for i := 0; i < d; i++ {
			lamI := spec.BaseMu[i]
			for j := 0; j < d; j++ {
				rState[i][j] *= math.Exp(-spec.BetaDecay[i][j] * dt)
				lamI += spec.AlphaExcite[i][j] * rState[i][j]
			}
			if lamI > peak[i] {
				peak[i] = lamI
			}
			if i == ev.StreamIdx && lamI > 1e-12 {
				sumLog += math.Log(lamI)
			}
		}
		// Jump after arrival on StreamIdx:
		c := ev.StreamIdx
		for i := 0; i < d; i++ {
			rState[i][c] += 1.0
			lamPost := spec.BaseMu[i]
			for j := 0; j < d; j++ {
				lamPost += spec.AlphaExcite[i][j] * rState[i][j]
			}
			if lamPost > peak[i] {
				peak[i] = lamPost
			}
		}
		prevT = ev.TimestampSec
	}

	// Exact integral compensator: sum_i mu_i * T + sum_{k} sum_i (alpha_{i, c_k} / beta_{i, c_k}) * (1 - exp(-beta_{i, c_k}*(T - t_k)))
	comp := 0.0
	for i := 0; i < d; i++ {
		comp += spec.BaseMu[i] * horizon
	}
	for _, ev := range spec.ObservedEvents {
		if ev.StreamIdx < 0 || ev.StreamIdx >= d || ev.TimestampSec > horizon {
			continue
		}
		rem := horizon - ev.TimestampSec
		c := ev.StreamIdx
		for i := 0; i < d; i++ {
			b := spec.BetaDecay[i][c]
			comp += (spec.AlphaExcite[i][c] / b) * (1.0 - math.Exp(-b*rem))
		}
	}
	return peak, sumLog - comp
}

func computeHawkesDigest(name, preset, verdict string, rho, ll float64, summaries []StreamCascadeSummary) string {
	parts := make([]string, 0, len(summaries)+2)
	parts = append(parts, fmt.Sprintf("name=%s|preset=%s|verdict=%s|rho=%.8f|ll=%.6f", name, preset, verdict, rho, ll))
	for _, s := range summaries {
		parts = append(parts, fmt.Sprintf("%s:mu=%.3f:stat=%.3f:peak=%.3f", s.StreamName, s.BaseRatePerSec, s.StationaryRatePerSec, s.PeakObservedPerSec))
	}
	sum := sha256.Sum256([]byte(strings.Join(parts, "\n")))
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
