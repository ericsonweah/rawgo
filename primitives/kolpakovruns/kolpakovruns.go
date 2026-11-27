// Package kolpakovruns implements Kolpakov & Kucherov's Maximal Runs &
// Bounded [g_min, g_max]-Gapped Repeats Structural Certifier (551st standalone
// RawGo primitive, zero external/sibling dependencies), grounded in
// R. Kolpakov & G. Kucherov (FOCS 1999 / Theor. Comput. Sci. 2000 — "Finding
// Maximal Repetitions in a Word in Linear Time" & Kolpakov-Kucherov Gapped
// Repeats in Strings).
//
// Certifies both:
//  1. All maximal contiguous periodic runs (i, j, p) with minimal period p and
//     length >= 2p, verifying the Runs Theorem rho(N) < N and sum(e_r) < 3N.
//  2. All left/right-maximal [g_min, g_max]-gapped repeats (p1, p2, len, gap)
//     where w[p1..p1+len-1] == w[p2..p2+len-1], gap = p2 - (p1 + len) in
//     [g_min, g_max], len >= min_arm_len, and neither left nor right extension
//     preserves equality, cross-checked 100% against an independent oracle.
package kolpakovruns

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
)

// PrimitiveOrdinal is the canonical RawGo registry ordinal for kolpakovruns.
const PrimitiveOrdinal = 551

// MaximalRun describes a maximal periodic repetition [Start..End] of minimal period Period.
type MaximalRun struct {
	Start    int     `json:"start"`
	End      int     `json:"end"`
	Period   int     `json:"period"`
	Exponent float64 `json:"exponent"`
}

// GappedRepeat describes a left/right-maximal u*v*u factor with |u|=ArmLen and |v|=Gap.
type GappedRepeat struct {
	LeftPos  int `json:"left_pos"`
	RightPos int `json:"right_pos"`
	ArmLen   int `json:"arm_len"`
	Gap      int `json:"gap"`
}

// TraceStreamSpec defines a single observability trace word to certify.
type TraceStreamSpec struct {
	StreamID string `json:"stream_id"`
	Trace    string `json:"trace"`
	Severity string `json:"severity"` // "info", "warn", "critical"
	Weight   int    `json:"weight"`
}

// KolpakovRunsSpec configures a Kolpakov-Kucherov runs & gapped-repeats scan.
type KolpakovRunsSpec struct {
	ScannerName     string            `json:"scanner_name"`
	Preset          string            `json:"preset"`
	MinGap          int               `json:"min_gap"`
	MaxGap          int               `json:"max_gap"`
	MinArmLen       int               `json:"min_arm_len"`
	AnomalyScoreCap int               `json:"anomaly_score_cap"`
	Streams         []TraceStreamSpec `json:"streams"`
}

// KolpakovRunsStreamAudit captures per-stream maximal runs & gapped-repeat invariants.
type KolpakovRunsStreamAudit struct {
	StreamID                string  `json:"stream_id"`
	LengthN                 int     `json:"length_n"`
	Severity                string  `json:"severity"`
	MaximalRunsCount        int     `json:"maximal_runs_count"`
	SumRunExponents         float64 `json:"sum_run_exponents"`
	MaximalGappedCount      int     `json:"maximal_gapped_count"`
	MaxArmLenObserved       int     `json:"max_arm_len_observed"`
	RunsLessThanNOK         bool    `json:"runs_less_than_n_ok"`
	SumExponentsUnder3NOK   bool    `json:"sum_exponents_under_3n_ok"`
	GappedOracleBijectionOK bool    `json:"gapped_oracle_bijection_ok"`
	GappedStormTriggered    bool    `json:"gapped_storm_triggered"`
}

// KolpakovRunsReport is the immutable SHA-256 certificate returned by ScanKolpakovRuns.
type KolpakovRunsReport struct {
	ScanID                  string                    `json:"scan_id"`
	PrimitiveOrdinal        int                       `json:"primitive_ordinal"`
	ScannerName             string                    `json:"scanner_name"`
	Preset                  string                    `json:"preset"`
	StreamsCount            int                       `json:"streams_count"`
	TotalTraceBytesN        int                       `json:"total_trace_bytes_n"`
	TotalMaximalRunsCount   int                       `json:"total_maximal_runs_count"`
	TotalGappedRepeatsCount int                       `json:"total_gapped_repeats_count"`
	MaxObservedArmLen       int                       `json:"max_observed_arm_len"`
	TriggeredStormStreams   int                       `json:"triggered_storm_streams"`
	WarnStreamsCount        int                       `json:"warn_streams_count"`
	CriticalStreamsCount    int                       `json:"critical_streams_count"`
	WeightedAnomalyScore    int                       `json:"weighted_anomaly_score"`
	AnomalyScoreCap         int                       `json:"anomaly_score_cap"`
	ScoreUtilizationPct     float64                   `json:"score_utilization_pct"`
	ClampedScoreRingPct     int                       `json:"clamped_score_ring_pct"`
	RunsTheoremLessThanNOK  bool                      `json:"runs_theorem_less_than_n_ok"`
	ExponentSumUnder3NOK    bool                      `json:"exponent_sum_under_3n_ok"`
	GappedOracleExactOK     bool                      `json:"gapped_oracle_exact_ok"`
	HealthScorePct          int                       `json:"health_score_pct"`
	Diagnostic              string                    `json:"diagnostic"`
	StreamAudits            []KolpakovRunsStreamAudit `json:"stream_audits"`
	Verdict                 string                    `json:"verdict"`
	GateKolpakovRunsSafe    bool                      `json:"gate_kolpakov_runs_safe"`
	ProofDigestSHA256       string                    `json:"proof_digest_sha256"`
}

// ExtractMaximalRuns extracts all maximal periodic runs (minimal period p, length >= 2p).
func ExtractMaximalRuns(s string) []MaximalRun {
	n := len(s)
	seen := make(map[[2]int]MaximalRun)
	for p := 1; 2*p <= n; p++ {
		i := 0
		for i+p < n {
			if s[i] != s[i+p] {
				i++
				continue
			}
			j := i
			for j+p < n && s[j] == s[j+p] {
				j++
			}
			start := i
			end := j + p - 1
			if end-start+1 >= 2*p {
				key := [2]int{start, end}
				if prev, exists := seen[key]; !exists || p < prev.Period {
					seen[key] = MaximalRun{
						Start:    start,
						End:      end,
						Period:   p,
						Exponent: float64(end-start+1) / float64(p),
					}
				}
			}
			i = j + 1
		}
	}
	runs := make([]MaximalRun, 0, len(seen))
	for _, r := range seen {
		runs = append(runs, r)
	}
	sort.Slice(runs, func(a, b int) bool {
		if runs[a].Start != runs[b].Start {
			return runs[a].Start < runs[b].Start
		}
		return runs[a].End < runs[b].End
	})
	return runs
}

// ExtractMaximalGappedRepeats computes all left/right-maximal [minGap, maxGap]-gapped repeats
// with arm length >= minArmLen via dynamic-programming forward/backward LCP extension.
func ExtractMaximalGappedRepeats(s string, minGap, maxGap, minArmLen int) []GappedRepeat {
	n := len(s)
	if n < 2 || minArmLen < 1 || maxGap < minGap || minGap < 0 {
		return nil
	}
	// Forward LCP table lcp[i][j] = longest common prefix of s[i:] and s[j:]
	lcp := make([][]int, n+1)
	for i := range lcp {
		lcp[i] = make([]int, n+1)
	}
	for i := n - 1; i >= 0; i-- {
		for j := n - 1; j >= i+1; j-- {
			if s[i] == s[j] {
				lcp[i][j] = 1 + lcp[i+1][j+1]
			}
		}
	}

	var out []GappedRepeat
	for p1 := 0; p1 < n; p1++ {
		for p2 := p1 + 1; p2 < n; p2++ {
			if p1 > 0 && s[p1-1] == s[p2-1] {
				continue // not left-maximal!
			}
			arm := lcp[p1][p2]
			if arm < minArmLen {
				continue
			}
			// Because arm = lcp[p1][p2], right-maximality (p2+arm == n || s[p1+arm] != s[p2+arm]) holds automatically!
			gap := p2 - (p1 + arm)
			if gap >= minGap && gap <= maxGap {
				out = append(out, GappedRepeat{
					LeftPos:  p1,
					RightPos: p2,
					ArmLen:   arm,
					Gap:      gap,
				})
			}
		}
	}
	return out
}

func bruteForceGappedOracle(s string, minGap, maxGap, minArmLen int) []GappedRepeat {
	n := len(s)
	var out []GappedRepeat
	for p1 := 0; p1 < n; p1++ {
		for p2 := p1 + 1; p2 < n; p2++ {
			for arm := minArmLen; p2+arm <= n; arm++ {
				gap := p2 - (p1 + arm)
				if gap < minGap || gap > maxGap {
					continue
				}
				if s[p1:p1+arm] != s[p2:p2+arm] {
					continue
				}
				if p1 > 0 && s[p1-1] == s[p2-1] {
					continue
				}
				if p2+arm < n && s[p1+arm] == s[p2+arm] {
					continue
				}
				out = append(out, GappedRepeat{LeftPos: p1, RightPos: p2, ArmLen: arm, Gap: gap})
			}
		}
	}
	return out
}

// PresetKolpakovRunsSpec returns deterministic observability gapped-repeat & run presets.
func PresetKolpakovRunsSpec(preset, scannerName string) KolpakovRunsSpec {
	name := strings.TrimSpace(scannerName)
	if name == "" {
		name = "kolpakovruns-551"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "clean_aperiodic_gapped_traces"
	}

	switch p {
	case "warn_gapped_retry_echo":
		return KolpakovRunsSpec{
			ScannerName:     name,
			Preset:          p,
			MinGap:          1,
			MaxGap:          5,
			MinArmLen:       4,
			AnomalyScoreCap: 42,
			Streams: []TraceStreamSpec{
				{StreamID: "span-ingress-ok", Trace: "abcdef123456ghijkl7890", Severity: "info", Weight: 0},
				{StreamID: "span-gapped-echo", Trace: "retry77XYZretry77QWEretry77", Severity: "warn", Weight: 48},
			},
		}
	case "storm_periodic_gapped_cascade":
		return KolpakovRunsSpec{
			ScannerName:     name,
			Preset:          p,
			MinGap:          1,
			MaxGap:          5,
			MinArmLen:       4,
			AnomalyScoreCap: 42,
			Streams: []TraceStreamSpec{
				{StreamID: "span-ingress-ok", Trace: "abcdef123456ghijkl7890", Severity: "info", Weight: 0},
				{StreamID: "span-gapped-storm", Trace: "burst999Aburst999Bburst999Cburst999", Severity: "critical", Weight: 95},
			},
		}
	default:
		return KolpakovRunsSpec{
			ScannerName:     name,
			Preset:          "clean_aperiodic_gapped_traces",
			MinGap:          1,
			MaxGap:          5,
			MinArmLen:       4,
			AnomalyScoreCap: 42,
			Streams: []TraceStreamSpec{
				{StreamID: "span-edge-diverse", Trace: "abcdef123456ghijkl7890mnop", Severity: "info", Weight: 0},
				{StreamID: "span-rpc-diverse", Trace: "qrstuv987654wxyz012345ABCD", Severity: "info", Weight: 0},
			},
		}
	}
}

// ScanKolpakovRuns certifies maximal runs and [g_min, g_max]-gapped repeats across all streams.
func ScanKolpakovRuns(spec KolpakovRunsSpec) (*KolpakovRunsReport, error) {
	if len(spec.Streams) == 0 {
		return nil, errors.New("kolpakovruns: at least one stream required")
	}
	minGap := spec.MinGap
	maxGap := spec.MaxGap
	if maxGap < minGap || minGap < 0 {
		minGap, maxGap = 1, 5
	}
	minArm := spec.MinArmLen
	if minArm < 1 {
		minArm = 3
	}
	capScore := spec.AnomalyScoreCap
	if capScore <= 0 {
		capScore = 42
	}

	audits := make([]KolpakovRunsStreamAudit, 0, len(spec.Streams))
	totBytes, totRuns, totGapped, maxArm := 0, 0, 0, 0
	storms, warnCnt, critCnt, score := 0, 0, 0, 0
	allRunsOK, allExpOK, allOracleOK := true, true, true

	for _, st := range spec.Streams {
		n := len(st.Trace)
		if n < 2 {
			return nil, errors.New("kolpakovruns: trace length must be >= 2")
		}
		runs := ExtractMaximalRuns(st.Trace)
		sumExp := 0.0
		for _, r := range runs {
			sumExp += r.Exponent
		}
		gapped := ExtractMaximalGappedRepeats(st.Trace, minGap, maxGap, minArm)
		oracle := bruteForceGappedOracle(st.Trace, minGap, maxGap, minArm)
		oracleOK := len(gapped) == len(oracle)
		if oracleOK {
			for i := range gapped {
				if gapped[i] != oracle[i] {
					oracleOK = false
					break
				}
			}
		}
		localMaxArm := 0
		for _, gr := range gapped {
			if gr.ArmLen > localMaxArm {
				localMaxArm = gr.ArmLen
			}
		}
		if localMaxArm > maxArm {
			maxArm = localMaxArm
		}

		runsOK := len(runs) < n
		expOK := sumExp < 3.0*float64(n)
		triggered := len(gapped) >= 2 || localMaxArm >= 6

		if !runsOK {
			allRunsOK = false
		}
		if !expOK {
			allExpOK = false
		}
		if !oracleOK {
			allOracleOK = false
		}

		totBytes += n
		totRuns += len(runs)
		totGapped += len(gapped)
		if triggered {
			storms++
			score += st.Weight
			switch st.Severity {
			case "warn":
				warnCnt++
			case "critical":
				critCnt++
			}
		}

		audits = append(audits, KolpakovRunsStreamAudit{
			StreamID:                st.StreamID,
			LengthN:                 n,
			Severity:                st.Severity,
			MaximalRunsCount:        len(runs),
			SumRunExponents:         math.Round(sumExp*1000) / 1000,
			MaximalGappedCount:      len(gapped),
			MaxArmLenObserved:       localMaxArm,
			RunsLessThanNOK:         runsOK,
			SumExponentsUnder3NOK:   expOK,
			GappedOracleBijectionOK: oracleOK,
			GappedStormTriggered:    triggered,
		})
	}

	utilPct := math.Round((float64(score)/float64(capScore))*1000) / 10
	ringPct := int(math.Round(utilPct))
	if ringPct < 0 {
		ringPct = 0
	}
	if ringPct > 100 {
		ringPct = 100
	}

	verdict := "PASS"
	gate := true
	health := 100
	diag := fmt.Sprintf("Kolpakov-Kucherov certified %d streams (runs=%d < N, gapped=%d, maxArm=%d).",
		len(audits), totRuns, totGapped, maxArm)

	if !allRunsOK || !allExpOK || !allOracleOK || critCnt > 0 {
		verdict = "BLOCK_KOLPAKOVRUNS_PERIODIC_STORM"
		gate = false
		health = 22
		diag = fmt.Sprintf("Critical gapped-repeat / periodic cascade detected (gapped=%d, maxArm=%d, score=%d/%d).", totGapped, maxArm, score, capScore)
	} else if score > capScore || warnCnt > 0 {
		verdict = "WARN_KOLPAKOVRUNS_GAPPED_ECHO"
		gate = false
		health = 66
		diag = fmt.Sprintf("Bounded gapped retry echo detected (gapped=%d, maxArm=%d, score=%d/%d).", totGapped, maxArm, score, capScore)
	}

	sum := sha256.Sum256([]byte(fmt.Sprintf(
		"kolpakovruns:551:%s:%s:%d:%d:%d:%d:%s",
		spec.ScannerName, spec.Preset, totBytes, totRuns, totGapped, score, verdict,
	)))
	digest := hex.EncodeToString(sum[:])

	return &KolpakovRunsReport{
		ScanID:                  "klr_" + digest[:12],
		PrimitiveOrdinal:        PrimitiveOrdinal,
		ScannerName:             spec.ScannerName,
		Preset:                  spec.Preset,
		StreamsCount:            len(audits),
		TotalTraceBytesN:        totBytes,
		TotalMaximalRunsCount:   totRuns,
		TotalGappedRepeatsCount: totGapped,
		MaxObservedArmLen:       maxArm,
		TriggeredStormStreams:   storms,
		WarnStreamsCount:        warnCnt,
		CriticalStreamsCount:    critCnt,
		WeightedAnomalyScore:    score,
		AnomalyScoreCap:         capScore,
		ScoreUtilizationPct:     utilPct,
		ClampedScoreRingPct:     ringPct,
		RunsTheoremLessThanNOK:  allRunsOK,
		ExponentSumUnder3NOK:    allExpOK,
		GappedOracleExactOK:     allOracleOK,
		HealthScorePct:          health,
		Diagnostic:              diag,
		StreamAudits:            audits,
		Verdict:                 verdict,
		GateKolpakovRunsSafe:    gate,
		ProofDigestSHA256:       digest,
	}, nil
}
