// Package viterbihmm implements Andrew J. Viterbi's (1967) Log-Domain Max-Sum MAP
// Sequence Decoder paired with Rabiner's (1989) Forward-Backward (alpha, beta, gamma)
// Posterior Smoother for decoding latent infrastructure degradation regimes from noisy telemetry.
package viterbihmm

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
)

// ViterbiHMMSpec configures a discrete-time Hidden Markov Model sequence decode.
type ViterbiHMMSpec struct {
	StreamName           string      `json:"stream_name"`
	Preset               string      `json:"preset"`
	StateNames           []string    `json:"state_names"`
	SymbolNames          []string    `json:"symbol_names"`
	InitialProbs         []float64   `json:"initial_probs"`
	TransitionMatrix     [][]float64 `json:"transition_matrix"`
	EmissionMatrix       [][]float64 `json:"emission_matrix"`
	Observations         []int       `json:"observations"`
	BrownoutPosteriorCap float64     `json:"brownout_posterior_cap"`
}

// DecodedEpochItem summarizes one telemetry epoch's observation, Viterbi MAP state, and Forward-Backward smoothed posterior.
type DecodedEpochItem struct {
	EpochIndex             int     `json:"epoch_index"`
	ObservedSymbol         string  `json:"observed_symbol"`
	ViterbiState           string  `json:"viterbi_state"`
	ViterbiStateIndex      int     `json:"viterbi_state_index"`
	SmoothedMAPPosterior   float64 `json:"smoothed_map_posterior"`
	DegradationRiskProbPct float64 `json:"degradation_risk_prob_pct"`
}

// StateOccupancyItem summarizes fraction of epochs decoded into each latent state and terminal posterior gamma_T(i).
type StateOccupancyItem struct {
	StateName            string  `json:"state_name"`
	DecodedEpochs        int     `json:"decoded_epochs"`
	OccupancyPct         float64 `json:"occupancy_pct"`
	TerminalPosteriorPct float64 `json:"terminal_posterior_pct"`
}

// ViterbiHMMReport contains log-evidence, Viterbi MAP trajectory, Forward-Backward posteriors, and regime verdict.
type ViterbiHMMReport struct {
	ScanID                     string               `json:"scan_id"`
	StreamName                 string               `json:"stream_name"`
	Preset                     string               `json:"preset"`
	StatesCount                int                  `json:"states_count"`
	SymbolsCount               int                  `json:"symbols_count"`
	HorizonLengthT             int                  `json:"horizon_length_t"`
	LogObservationEvidence     float64              `json:"log_observation_evidence"`
	ViterbiMAPPathLogJoint     float64              `json:"viterbi_map_path_log_joint"`
	PosteriorPathSharePct      float64              `json:"posterior_path_share_pct"`
	RegimeTransitionsCount     int                  `json:"regime_transitions_count"`
	TerminalViterbiState       string               `json:"terminal_viterbi_state"`
	TerminalBrownoutProbPct    float64              `json:"terminal_brownout_prob_pct"`
	PeakDegradationProbPct     float64              `json:"peak_degradation_prob_pct"`
	BrownoutPosteriorCapPct    float64              `json:"brownout_posterior_cap_pct"`
	NaiveMemorylessFalseAlarms int                  `json:"naive_memoryless_false_alarms"`
	NormalizationExactVerified bool                 `json:"normalization_exact_verified"`
	MAPDominanceVerified       bool                 `json:"map_dominance_verified"`
	HealthScorePct             int                  `json:"health_score_pct"`
	Diagnostic                 string               `json:"diagnostic"`
	StateOccupancies           []StateOccupancyItem `json:"state_occupancies"`
	DecodedTimeline            []DecodedEpochItem   `json:"decoded_timeline"`
	Verdict                    string               `json:"verdict"`
	GateHealthy                bool                 `json:"gate_healthy"`
	ProofDigestSHA256          string               `json:"proof_digest_sha256"`
}

// PresetViterbiHMMSpec returns one of three canonical 4-state telemetry HMM regimes.
func PresetViterbiHMMSpec(preset, streamName string) ViterbiHMMSpec {
	name := strings.TrimSpace(streamName)
	if name == "" {
		name = "viterbi-latent-regime-hmm-v39"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "certified_nominal_transient_jitter_filtered"
	}

	states := []string{"S0_NOMINAL", "S1_GC_THRASH", "S2_IO_SATURATION", "S3_CASCADING_BROWNOUT"}
	symbols := []string{"E0_CLEAN", "E1_LATENCY_JITTER", "E2_QUEUE_STALL", "E3_TIMEOUT_BURST"}

	initP := []float64{0.92, 0.05, 0.02, 0.01}
	trans := [][]float64{
		{0.88, 0.09, 0.02, 0.01},
		{0.18, 0.64, 0.15, 0.03},
		{0.06, 0.14, 0.62, 0.18},
		{0.02, 0.05, 0.15, 0.78},
	}
	emit := [][]float64{
		{0.84, 0.13, 0.025, 0.005},
		{0.20, 0.58, 0.18, 0.04},
		{0.05, 0.22, 0.56, 0.17},
		{0.01, 0.06, 0.25, 0.68},
	}

	switch p {
	case "incipient_gc_io_precursor_drift_warn":
		// Sustained jitter + queue stalls shift Viterbi from S0_NOMINAL -> S1_GC_THRASH -> S2_IO_SATURATION
		// while terminal brownout probability gamma_T(S3) remains < 35% cap!
		return ViterbiHMMSpec{
			StreamName:           name,
			Preset:               p,
			StateNames:           states,
			SymbolNames:          symbols,
			InitialProbs:         initP,
			TransitionMatrix:     trans,
			EmissionMatrix:       emit,
			Observations:         []int{0, 0, 0, 1, 0, 1, 1, 1, 2, 1, 1, 2, 2, 1, 2, 2},
			BrownoutPosteriorCap: 0.35,
		}
	case "hidden_cascading_brownout_regime_breach":
		// Escalating stalls -> timeout bursts transition latent state into S3_CASCADING_BROWNOUT (gamma_T(S3) > 85%)!
		return ViterbiHMMSpec{
			StreamName:           name,
			Preset:               p,
			StateNames:           states,
			SymbolNames:          symbols,
			InitialProbs:         initP,
			TransitionMatrix:     trans,
			EmissionMatrix:       emit,
			Observations:         []int{0, 0, 1, 1, 2, 2, 2, 3, 2, 3, 3, 3, 3, 2, 3, 3},
			BrownoutPosteriorCap: 0.35,
		}
	default:
		// Nominal operation with 3 isolated single-epoch jitter spikes (at t=3, 8, 13):
		// Naive threshold alerts 3 times, whereas Viterbi + Forward-Backward filters transient noise (all 16 epochs S0_NOMINAL)!
		return ViterbiHMMSpec{
			StreamName:           name,
			Preset:               "certified_nominal_transient_jitter_filtered",
			StateNames:           states,
			SymbolNames:          symbols,
			InitialProbs:         initP,
			TransitionMatrix:     trans,
			EmissionMatrix:       emit,
			Observations:         []int{0, 0, 0, 1, 0, 0, 0, 0, 1, 0, 0, 0, 0, 1, 0, 0},
			BrownoutPosteriorCap: 0.35,
		}
	}
}

// DecodeViterbiHMM executes exact log-domain Viterbi MAP decoding and Forward-Backward posterior smoothing.
func DecodeViterbiHMM(spec ViterbiHMMSpec) (*ViterbiHMMReport, error) {
	N := len(spec.StateNames)
	M := len(spec.SymbolNames)
	T := len(spec.Observations)
	if N < 2 || N > 16 || M < 2 || M > 32 || T < 3 || T > 512 {
		return nil, errors.New("viterbihmm: invalid state, symbol, or observation horizon dimensions")
	}
	if len(spec.InitialProbs) != N || len(spec.TransitionMatrix) != N || len(spec.EmissionMatrix) != N {
		return nil, errors.New("viterbihmm: matrix dimensions do not match state_names")
	}
	if spec.BrownoutPosteriorCap <= 0 || spec.BrownoutPosteriorCap >= 1.0 {
		return nil, errors.New("viterbihmm: brownout_posterior_cap must be in (0, 1)")
	}

	logPi := make([]float64, N)
	piSum := 0.0
	for i, v := range spec.InitialProbs {
		if v < 0 {
			return nil, errors.New("viterbihmm: negative initial probability")
		}
		piSum += v
		logPi[i] = safeLog(v)
	}
	if math.Abs(piSum-1.0) > 1e-5 {
		return nil, errors.New("viterbihmm: initial_probs must sum to 1")
	}

	logA := make([][]float64, N)
	logB := make([][]float64, N)
	for i := 0; i < N; i++ {
		if len(spec.TransitionMatrix[i]) != N || len(spec.EmissionMatrix[i]) != M {
			return nil, errors.New("viterbihmm: invalid row width in transition or emission matrix")
		}
		logA[i] = make([]float64, N)
		aSum := 0.0
		for j, v := range spec.TransitionMatrix[i] {
			if v < 0 {
				return nil, errors.New("viterbihmm: negative transition probability")
			}
			aSum += v
			logA[i][j] = safeLog(v)
		}
		if math.Abs(aSum-1.0) > 1e-5 {
			return nil, fmt.Errorf("viterbihmm: transition row %d sums to %.6f != 1", i, aSum)
		}

		logB[i] = make([]float64, M)
		bSum := 0.0
		for k, v := range spec.EmissionMatrix[i] {
			if v < 0 {
				return nil, errors.New("viterbihmm: negative emission probability")
			}
			bSum += v
			logB[i][k] = safeLog(v)
		}
		if math.Abs(bSum-1.0) > 1e-5 {
			return nil, fmt.Errorf("viterbihmm: emission row %d sums to %.6f != 1", i, bSum)
		}
	}

	for _, o := range spec.Observations {
		if o < 0 || o >= M {
			return nil, fmt.Errorf("viterbihmm: observation %d out of range [0, %d)", o, M)
		}
	}

	// 1. Forward pass in log-space: alpha[t][j] = log P(O_{0..t}, q_t = j)
	alpha := make([][]float64, T)
	for t := 0; t < T; t++ {
		alpha[t] = make([]float64, N)
	}
	for i := 0; i < N; i++ {
		alpha[0][i] = logPi[i] + logB[i][spec.Observations[0]]
	}
	buf := make([]float64, N)
	for t := 1; t < T; t++ {
		ot := spec.Observations[t]
		for j := 0; j < N; j++ {
			for i := 0; i < N; i++ {
				buf[i] = alpha[t-1][i] + logA[i][j]
			}
			alpha[t][j] = logB[j][ot] + logSumExp(buf)
		}
	}
	logEvidence := logSumExp(alpha[T-1])

	// 2. Backward pass in log-space: beta[t][i] = log P(O_{t+1..T-1} | q_t = i)
	beta := make([][]float64, T)
	for t := 0; t < T; t++ {
		beta[t] = make([]float64, N)
	}
	for t := T - 2; t >= 0; t-- {
		ot1 := spec.Observations[t+1]
		for i := 0; i < N; i++ {
			for j := 0; j < N; j++ {
				buf[j] = logA[i][j] + logB[j][ot1] + beta[t+1][j]
			}
			beta[t][i] = logSumExp(buf)
		}
	}

	// 3. Smoothed posteriors gamma[t][i] = exp(alpha[t][i] + beta[t][i] - logEvidence)
	gamma := make([][]float64, T)
	normOK := true
	for t := 0; t < T; t++ {
		gamma[t] = make([]float64, N)
		s := 0.0
		for i := 0; i < N; i++ {
			g := math.Exp(alpha[t][i] + beta[t][i] - logEvidence)
			gamma[t][i] = g
			s += g
		}
		if math.Abs(s-1.0) > 1e-5 {
			normOK = false
		}
	}

	// 4. Viterbi Max-Sum dynamic programming + backpointer trace
	delta := make([][]float64, T)
	psi := make([][]int, T)
	for t := 0; t < T; t++ {
		delta[t] = make([]float64, N)
		psi[t] = make([]int, N)
	}
	for i := 0; i < N; i++ {
		delta[0][i] = logPi[i] + logB[i][spec.Observations[0]]
	}
	for t := 1; t < T; t++ {
		ot := spec.Observations[t]
		for j := 0; j < N; j++ {
			bestPrev := 0
			bestScore := delta[t-1][0] + logA[0][j]
			for i := 1; i < N; i++ {
				cand := delta[t-1][i] + logA[i][j]
				if cand > bestScore {
					bestScore = cand
					bestPrev = i
				}
			}
			delta[t][j] = bestScore + logB[j][ot]
			psi[t][j] = bestPrev
		}
	}

	path := make([]int, T)
	bestTerm := 0
	bestLogJoint := delta[T-1][0]
	for i := 1; i < N; i++ {
		if delta[T-1][i] > bestLogJoint {
			bestLogJoint = delta[T-1][i]
			bestTerm = i
		}
	}
	path[T-1] = bestTerm
	for t := T - 2; t >= 0; t-- {
		path[t] = psi[t+1][path[t+1]]
	}

	// Verify MAP joint probability <= total observation evidence
	mapDomOK := bestLogJoint <= logEvidence+1e-6
	pathSharePct := math.Min(100.0, math.Exp(bestLogJoint-logEvidence)*100.0)

	counts := make([]int, N)
	transitions := 0
	naiveFalseAlarms := 0
	peakDegPct := 0.0
	timeline := make([]DecodedEpochItem, T)

	for t := 0; t < T; t++ {
		st := path[t]
		counts[st]++
		if t > 0 && path[t] != path[t-1] {
			transitions++
		}
		if spec.Observations[t] > 0 && st == 0 {
			naiveFalseAlarms++
		}
		// Degradation risk = sum_{i >= N-2} gamma[t][i] (IO saturation + Brownout)
		degProb := 0.0
		for i := maxInt(1, N-2); i < N; i++ {
			degProb += gamma[t][i]
		}
		degPct := degProb * 100.0
		if degPct > peakDegPct {
			peakDegPct = degPct
		}
		timeline[t] = DecodedEpochItem{
			EpochIndex:             t,
			ObservedSymbol:         spec.SymbolNames[spec.Observations[t]],
			ViterbiState:           spec.StateNames[st],
			ViterbiStateIndex:      st,
			SmoothedMAPPosterior:   gamma[t][st] * 100.0,
			DegradationRiskProbPct: degPct,
		}
	}

	occ := make([]StateOccupancyItem, N)
	for i := 0; i < N; i++ {
		occ[i] = StateOccupancyItem{
			StateName:            spec.StateNames[i],
			DecodedEpochs:        counts[i],
			OccupancyPct:         (float64(counts[i]) / float64(T)) * 100.0,
			TerminalPosteriorPct: gamma[T-1][i] * 100.0,
		}
	}

	termState := spec.StateNames[path[T-1]]
	termBrownoutPct := gamma[T-1][N-1] * 100.0
	capPct := spec.BrownoutPosteriorCap * 100.0

	verdict := "CERTIFIED_VITERBI_REGIME_NOMINAL"
	gateHealthy := true
	score := 98
	diag := fmt.Sprintf("Certified Viterbi MAP nominal (%d/%d epochs in %s, filtered %d transient jitter spikes): gamma_T(brownout)=%.2f%% <= %.1f%%.",
		counts[0], T, spec.StateNames[0], naiveFalseAlarms, termBrownoutPct, capPct)

	if path[T-1] == N-1 || termBrownoutPct > capPct || !normOK || !mapDomOK {
		verdict = "VIOLATED_VITERBI_CASCADING_BROWNOUT"
		gateHealthy = false
		score = 19
		diag = fmt.Sprintf("Latent brownout decoded: terminal Viterbi=%s, smoothed gamma_T(brownout)=%.1f%% > %.1f%% cap (log P(O)=%.2f).",
			termState, termBrownoutPct, capPct, logEvidence)
	} else if counts[0] < T || peakDegPct >= 25.0 {
		verdict = "WARN_LATENT_DEGRADATION_PRECURSOR_SHIFT"
		gateHealthy = true
		score = 84
		diag = fmt.Sprintf("Latent precursor drift (%d regime shifts -> %s): peak degradation posterior=%.1f%%, gamma_T(brownout)=%.1f%% <= %.1f%%.",
			transitions, termState, peakDegPct, termBrownoutPct, capPct)
	}

	canon := fmt.Sprintf("viterbihmm:v1|str=%s|preset=%s|ev=%.4f|vit=%.4f|term=%s|br=%.4f|verdict=%s",
		spec.StreamName, spec.Preset, logEvidence, bestLogJoint, termState, termBrownoutPct, verdict)
	sum := sha256.Sum256([]byte(canon))
	digest := hex.EncodeToString(sum[:])

	return &ViterbiHMMReport{
		ScanID:                     "vhm_" + digest[:12],
		StreamName:                 spec.StreamName,
		Preset:                     spec.Preset,
		StatesCount:                N,
		SymbolsCount:               M,
		HorizonLengthT:             T,
		LogObservationEvidence:     logEvidence,
		ViterbiMAPPathLogJoint:     bestLogJoint,
		PosteriorPathSharePct:      pathSharePct,
		RegimeTransitionsCount:     transitions,
		TerminalViterbiState:       termState,
		TerminalBrownoutProbPct:    termBrownoutPct,
		PeakDegradationProbPct:     peakDegPct,
		BrownoutPosteriorCapPct:    capPct,
		NaiveMemorylessFalseAlarms: naiveFalseAlarms,
		NormalizationExactVerified: normOK,
		MAPDominanceVerified:       mapDomOK,
		HealthScorePct:             score,
		Diagnostic:                 diag,
		StateOccupancies:           occ,
		DecodedTimeline:            timeline,
		Verdict:                    verdict,
		GateHealthy:                gateHealthy,
		ProofDigestSHA256:          digest,
	}, nil
}

func safeLog(x float64) float64 {
	if x <= 1e-300 {
		return -700.0
	}
	return math.Log(x)
}

func logSumExp(vals []float64) float64 {
	maxV := vals[0]
	for _, v := range vals[1:] {
		if v > maxV {
			maxV = v
		}
	}
	s := 0.0
	for _, v := range vals {
		s += math.Exp(v - maxV)
	}
	return maxV + math.Log(s)
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
