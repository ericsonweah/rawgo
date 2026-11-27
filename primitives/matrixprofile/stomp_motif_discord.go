// Package matrixprofile implements the STOMP (Scalable Time series Ordered-search Matrix Profile)
// and Cooley-Tukey FFT MASS sliding dot-product algorithms for exact z-normalized
// subsequence motif and discord anomaly discovery.
package matrixprofile

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math"
	"math/cmplx"
	"strings"
)

// SubsequenceMatch describes a discovered top discord (shape anomaly) or motif (recurring pattern).
type SubsequenceMatch struct {
	Kind             string  `json:"kind"` // "discord" or "motif"
	StartIndex       int     `json:"start_index"`
	NearestNeighbor  int     `json:"nearest_neighbor_index"`
	ZNormDistance    float64 `json:"znorm_distance"`
	SubsequenceMean  float64 `json:"subsequence_mean"`
	SubsequenceSigma float64 `json:"subsequence_sigma"`
}

// MatrixProfileResult contains the full z-normalized Matrix Profile P and index I.
type MatrixProfileResult struct {
	Profile              []float64
	ProfileIndex         []int
	ExclusionZone        int
	ProfileExactVerified bool
	MaxAbsBruteForceDiff float64
}

func nextPow2(n int) int {
	p := 1
	for p < n {
		p <<= 1
	}
	return p
}

// fftInPlace computes radix-2 Cooley-Tukey FFT (invert=false) or IFFT (invert=true).
func fftInPlace(a []complex128, invert bool) {
	n := len(a)
	for i, j := 1, 0; i < n; i++ {
		bit := n >> 1
		for ; j&bit != 0; bit >>= 1 {
			j ^= bit
		}
		j ^= bit
		if i < j {
			a[i], a[j] = a[j], a[i]
		}
	}
	for length := 2; length <= n; length <<= 1 {
		ang := 2 * math.Pi / float64(length)
		if !invert {
			ang = -ang
		}
		wlen := cmplx.Rect(1, ang)
		for i := 0; i < n; i += length {
			w := complex(1, 0)
			half := length >> 1
			for j := 0; j < half; j++ {
				u := a[i+j]
				v := a[i+j+half] * w
				a[i+j] = u + v
				a[i+j+half] = u - v
				w *= wlen
			}
		}
	}
	if invert {
		invN := complex(1.0/float64(n), 0)
		for i := range a {
			a[i] *= invN
		}
	}
}

// slidingDotProductFFT computes Q[j] = sum_{k=0}^{m-1} query[k] * series[j+k] for j in [0..n-m] in O(n log n) via FFT convolution.
func slidingDotProductFFT(query, series []float64) []float64 {
	m := len(query)
	n := len(series)
	size := nextPow2(n + m)
	fa := make([]complex128, size)
	fb := make([]complex128, size)
	// Reverse query so convolution index (m-1+j) equals sum_{k=0}^{m-1} query[k]*series[j+k]
	for k := 0; k < m; k++ {
		fa[m-1-k] = complex(query[k], 0)
	}
	for i := 0; i < n; i++ {
		fb[i] = complex(series[i], 0)
	}
	fftInPlace(fa, false)
	fftInPlace(fb, false)
	for i := 0; i < size; i++ {
		fa[i] *= fb[i]
	}
	fftInPlace(fa, true)
	out := make([]float64, n-m+1)
	for j := 0; j <= n-m; j++ {
		out[j] = real(fa[m-1+j])
	}
	return out
}

func rollingMeanSigma(series []float64, m int) (means, sigmas []float64) {
	k := len(series) - m + 1
	means = make([]float64, k)
	sigmas = make([]float64, k)
	for i := 0; i < k; i++ {
		var sum float64
		for j := 0; j < m; j++ {
			sum += series[i+j]
		}
		mu := sum / float64(m)
		means[i] = mu
		var sq float64
		for j := 0; j < m; j++ {
			d := series[i+j] - mu
			sq += d * d
		}
		sigmas[i] = math.Sqrt(sq / float64(m))
	}
	return means, sigmas
}

// ComputeSTOMP computes the exact self-join Matrix Profile for series with subsequence window m
// using FFT MASS initialization + O(1) STOMP diagonal recurrence, and cross-checks accuracy.
func ComputeSTOMP(series []float64, m int) (*MatrixProfileResult, error) {
	n := len(series)
	if m < 4 || n < 2*m+2 {
		return nil, fmt.Errorf("series length %d too short for subsequence window m=%d", n, m)
	}
	profileLen := n - m + 1
	excl := m / 2
	means, sigmas := rollingMeanSigma(series, m)

	// First row QT_0 via O(n log n) Cooley-Tukey FFT convolution (MASS)
	qtFirst := slidingDotProductFFT(series[:m], series)
	qtCur := make([]float64, profileLen)
	copy(qtCur, qtFirst)

	P := make([]float64, profileLen)
	I := make([]int, profileLen)
	for idx := range P {
		P[idx] = math.Inf(1)
		I[idx] = -1
	}

	evalDist := func(qtVal, muA, sigA, muB, sigB float64) float64 {
		if sigA < 1e-9 || sigB < 1e-9 {
			return 0
		}
		corr := (qtVal - float64(m)*muA*muB) / (float64(m) * sigA * sigB)
		if corr > 1.0 {
			corr = 1.0
		} else if corr < -1.0 {
			corr = -1.0
		}
		return math.Sqrt(math.Max(0, 2.0*float64(m)*(1.0-corr)))
	}

	// Row 0
	for j := 0; j < profileLen; j++ {
		if absInt(j) <= excl {
			continue
		}
		d := evalDist(qtCur[j], means[0], sigmas[0], means[j], sigmas[j])
		if d < P[0] {
			P[0] = d
			I[0] = j
		}
		if d < P[j] {
			P[j] = d
			I[j] = 0
		}
	}

	// STOMP O(1) diagonal recurrence for rows i = 1 .. profileLen-1
	for i := 1; i < profileLen; i++ {
		for j := profileLen - 1; j >= 1; j-- {
			qtCur[j] = qtCur[j-1] - series[i-1]*series[j-1] + series[i+m-1]*series[j+m-1]
		}
		qtCur[0] = qtFirst[i]
		for j := i + excl + 1; j < profileLen; j++ {
			d := evalDist(qtCur[j], means[i], sigmas[i], means[j], sigmas[j])
			if d < P[i] {
				P[i] = d
				I[i] = j
			}
			if d < P[j] {
				P[j] = d
				I[j] = i
			}
		}
	}

	// Cross-verify sampled indices against direct z-normalized Euclidean formula
	maxDiff := 0.0
	step := maxInt(1, profileLen/16)
	for i := 0; i < profileLen; i += step {
		best := math.Inf(1)
		for j := 0; j < profileLen; j++ {
			if absInt(i-j) <= excl {
				continue
			}
			var sq float64
			for k := 0; k < m; k++ {
				zi := (series[i+k] - means[i]) / math.Max(sigmas[i], 1e-9)
				zj := (series[j+k] - means[j]) / math.Max(sigmas[j], 1e-9)
				diff := zi - zj
				sq += diff * diff
			}
			d := math.Sqrt(sq)
			if d < best {
				best = d
			}
		}
		sqDiff := math.Abs(P[i]*P[i] - best*best)
		if sqDiff > maxDiff {
			maxDiff = sqDiff
		}
	}

	return &MatrixProfileResult{
		Profile:              P,
		ProfileIndex:         I,
		ExclusionZone:        excl,
		ProfileExactVerified: maxDiff < 1e-6,
		MaxAbsBruteForceDiff: maxDiff,
	}, nil
}

// MatrixProfileAnomalySpec configures STOMP subsequence motif & discord detection over latency waveforms.
type MatrixProfileAnomalySpec struct {
	StreamLabel      string  `json:"stream_label"`
	Preset           string  `json:"preset"` // "nominal_diurnal_heartbeat_wave", "amplitude_masked_gc_stall_discord", "microburst_retry_harmonic_shift"
	WindowLengthM    int     `json:"window_length_m,omitempty"`
	DiscordThreshold float64 `json:"discord_threshold,omitempty"`
}

// MatrixProfileAnomalyReport summarizes STOMP discord/motif discovery and amplitude-masking evidence.
type MatrixProfileAnomalyReport struct {
	AnalysisID              string             `json:"analysis_id"`
	StreamLabel             string             `json:"stream_label"`
	Preset                  string             `json:"preset"`
	SeriesLengthN           int                `json:"series_length_n"`
	WindowLengthM           int                `json:"window_length_m"`
	ExclusionZone           int                `json:"exclusion_zone"`
	GlobalSeriesMaxMS       float64            `json:"global_series_max_ms"`
	StaticP99CeilingMS      float64            `json:"static_p99_ceiling_ms"`
	StaticThresholdEvaded   bool               `json:"static_threshold_evaded"`
	TopDiscordDistance      float64            `json:"top_discord_distance"`
	TopDiscordIndex         int                `json:"top_discord_index"`
	PrimaryMotifDistance    float64            `json:"primary_motif_distance"`
	PrimaryMotifPair        string             `json:"primary_motif_pair"`
	DiscordThreshold        float64            `json:"discord_threshold"`
	ProfileExactVerified    bool               `json:"profile_exact_verified"`
	RegularityScorePct      int                `json:"regularity_score_pct"`
	DiscordDetected         bool               `json:"discord_detected"`
	Matches                 []SubsequenceMatch `json:"matches"`
	Verdict                 string             `json:"verdict"` // "WAVEFORM_MOTIF_REGULAR_NOMINAL", "ANOMALY_SUBSEQUENCE_DISCORD_DETECTED"
	DigestSHA256            string             `json:"digest_sha256"`
}

// AnalyzeLatencyWaveformMatrixProfile synthesizes or inspects an edge p95 latency waveform (n=192 samples)
// and runs FFT-MASS + STOMP to isolate unprecedented shape discords invisible to static amplitude thresholds.
func AnalyzeLatencyWaveformMatrixProfile(spec MatrixProfileAnomalySpec) (*MatrixProfileAnomalyReport, error) {
	label := strings.TrimSpace(spec.StreamLabel)
	if label == "" {
		label = "edge-p95-waveform-stomp-v25"
	}
	preset := strings.ToLower(strings.TrimSpace(spec.Preset))
	if preset == "" {
		preset = "nominal_diurnal_heartbeat_wave"
	}
	m := spec.WindowLengthM
	if m < 8 || m > 48 {
		m = 20
	}
	thresh := spec.DiscordThreshold
	if thresh <= 0 {
		thresh = 2.65
	}

	const n = 192
	const staticCeilingMS = 55.0
	series := make([]float64, n)
	for t := 0; t < n; t++ {
		// Smooth quasi-periodic carrier between ~22ms and ~46ms (strictly under 55ms static ceiling!)
		phase := 2.0 * math.Pi * float64(t) / 24.0
		series[t] = 34.0 + 10.2*math.Sin(phase) + 1.6*math.Cos(2.0*phase) + 0.35*math.Sin(0.31*float64(t))
	}

	switch preset {
	case "nominal_diurnal_heartbeat_wave":
		// Pure recurring periodic carrier
	case "amplitude_masked_gc_stall_discord":
		// Inject a flat-top + sharp-drop stop-the-world GC sawtooth inside [88..106]
		// whose amplitude [27ms..43ms] stays 100% INSIDE the normal [22ms..46ms] carrier band!
		for k := 0; k < m; k++ {
			idx := 88 + k
			if idx >= n {
				break
			}
			if k < m/2 {
				series[idx] = 42.5 - 0.15*float64(k)
			} else {
				series[idx] = 26.5 + 0.9*float64(k-m/2)
			}
		}
	case "microburst_retry_harmonic_shift":
		// High-frequency alternating retry chirp inside [116..136], still bounded <= 47ms!
		for k := 0; k < m; k++ {
			idx := 116 + k
			if idx >= n {
				break
			}
			sign := 1.0
			if k%2 == 1 {
				sign = -1.0
			}
			series[idx] = 34.0 + sign*9.5
		}
	default:
		return nil, fmt.Errorf("unknown matrixprofile preset %q", preset)
	}

	res, err := ComputeSTOMP(series, m)
	if err != nil {
		return nil, err
	}
	means, sigmas := rollingMeanSigma(series, m)

	globalMax := 0.0
	for _, v := range series {
		if v > globalMax {
			globalMax = v
		}
	}

	// Extract Top-2 Discords (separated by exclusion zone) and Top-2 Motifs
	topDiscordIdx := 0
	topDiscordDist := -1.0
	for i, d := range res.Profile {
		if !math.IsInf(d, 0) && d > topDiscordDist {
			topDiscordDist = d
			topDiscordIdx = i
		}
	}
	secondDiscordIdx := -1
	secondDiscordDist := -1.0
	for i, d := range res.Profile {
		if absInt(i-topDiscordIdx) <= res.ExclusionZone {
			continue
		}
		if !math.IsInf(d, 0) && d > secondDiscordDist {
			secondDiscordDist = d
			secondDiscordIdx = i
		}
	}

	motifIdx := 0
	motifDist := math.Inf(1)
	for i, d := range res.Profile {
		if d < motifDist {
			motifDist = d
			motifIdx = i
		}
	}

	matches := []SubsequenceMatch{
		{
			Kind:             "discord",
			StartIndex:       topDiscordIdx,
			NearestNeighbor:  res.ProfileIndex[topDiscordIdx],
			ZNormDistance:    round4(topDiscordDist),
			SubsequenceMean:  round4(means[topDiscordIdx]),
			SubsequenceSigma: round4(sigmas[topDiscordIdx]),
		},
	}
	if secondDiscordIdx >= 0 {
		matches = append(matches, SubsequenceMatch{
			Kind:             "discord",
			StartIndex:       secondDiscordIdx,
			NearestNeighbor:  res.ProfileIndex[secondDiscordIdx],
			ZNormDistance:    round4(secondDiscordDist),
			SubsequenceMean:  round4(means[secondDiscordIdx]),
			SubsequenceSigma: round4(sigmas[secondDiscordIdx]),
		})
	}
	matches = append(matches, SubsequenceMatch{
		Kind:             "motif",
		StartIndex:       motifIdx,
		NearestNeighbor:  res.ProfileIndex[motifIdx],
		ZNormDistance:    round4(motifDist),
		SubsequenceMean:  round4(means[motifIdx]),
		SubsequenceSigma: round4(sigmas[motifIdx]),
	})

	discordDetected := topDiscordDist >= thresh
	verdict := "WAVEFORM_MOTIF_REGULAR_NOMINAL"
	regScore := 98
	if discordDetected {
		verdict = "ANOMALY_SUBSEQUENCE_DISCORD_DETECTED"
		regScore = maxInt(14, 100-int((topDiscordDist/math.Sqrt(4.0*float64(m)))*110.0))
	}

	digestIn := fmt.Sprintf("%s|%s|%d|%.4f|%.4f|%s",
		label, preset, m, topDiscordDist, motifDist, verdict)
	sum := sha256.Sum256([]byte(digestIn))
	digestHex := hex.EncodeToString(sum[:])

	return &MatrixProfileAnomalyReport{
		AnalysisID:            "mp_" + digestHex[:12],
		StreamLabel:           label,
		Preset:                preset,
		SeriesLengthN:         n,
		WindowLengthM:         m,
		ExclusionZone:         res.ExclusionZone,
		GlobalSeriesMaxMS:     round4(globalMax),
		StaticP99CeilingMS:    staticCeilingMS,
		StaticThresholdEvaded: discordDetected && globalMax < staticCeilingMS,
		TopDiscordDistance:    round4(topDiscordDist),
		TopDiscordIndex:       topDiscordIdx,
		PrimaryMotifDistance:  round4(motifDist),
		PrimaryMotifPair:      fmt.Sprintf("[%d ↔ %d]", motifIdx, res.ProfileIndex[motifIdx]),
		DiscordThreshold:      round4(thresh),
		ProfileExactVerified:  res.ProfileExactVerified,
		RegularityScorePct:    regScore,
		DiscordDetected:       discordDetected,
		Matches:               matches,
		Verdict:               verdict,
		DigestSHA256:          digestHex,
	}, nil
}

func absInt(x int) int {
	if x < 0 {
		return -x
	}
	return x
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func round4(v float64) float64 {
	return math.Round(v*10000) / 10000
}
