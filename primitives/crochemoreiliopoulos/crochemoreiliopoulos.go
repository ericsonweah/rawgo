// Package crochemoreiliopoulos implements Crochemore, Iliopoulos, Kubica,
// Radoszewski, Rytter & Walen's Lyndon-Root Maximal Runs & Cubic-Runs (< N/2)
// Certifier (559th standalone RawGo primitive, zero external/sibling
// dependencies), grounded in M. Crochemore, C. S. Iliopoulos, M. Kubica,
// J. Radoszewski, W. Rytter & T. Walen (Theoretical Computer Science
// 521:29-41, 2014 — "The Maximal Number of Cubic Runs in a Word").
//
// Computes longest Lyndon prefixes at every position under both < and >
// alphabet orders via monotone suffix stacks, extends each Lyndon root left/right
// via LCP queries to enumerate all maximal runs (b, e, p) (e-b+1 >= 2p) and all
// cubic runs (e-b+1 >= 3p), and certifies:
//  1. Runs Theorem: rho(N) < N and sum(e_r) < 3*N.
//  2. Cubic Runs Theorem (Crochemore et al., TCS 2014): rho_cubic(N) <= N/2
//     (strictly < N/2 for N >= 2).
//  3. 100% set equality against an independent brute-force maximal-run oracle.
package crochemoreiliopoulos

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
)

// PrimitiveOrdinal is the canonical RawGo registry ordinal for crochemoreiliopoulos.
const PrimitiveOrdinal = 559

// MaximalRun represents a maximal periodicity w[Start .. End] with minimal period Period.
type MaximalRun struct {
	Start      int     `json:"start"`
	End        int     `json:"end"`
	Period     int     `json:"period"`
	Length     int     `json:"length"`
	Exponent   float64 `json:"exponent"`
	IsCubicRun bool    `json:"is_cubic_run"`
}

// TraceStreamSpec configures one observability span trace word to audit.
type TraceStreamSpec struct {
	StreamID string `json:"stream_id"`
	Trace    string `json:"trace"`
	Severity string `json:"severity"` // "info", "warn", "critical"
	Weight   int    `json:"weight"`
}

// CrochemoreIliopoulosSpec configures a Lyndon-root maximal & cubic runs scan.
type CrochemoreIliopoulosSpec struct {
	ScannerName     string            `json:"scanner_name"`
	Preset          string            `json:"preset"`
	AnomalyScoreCap int               `json:"anomaly_score_cap"`
	Streams         []TraceStreamSpec `json:"streams"`
}

// CrochemoreIliopoulosStreamAudit stores per-stream maximal & cubic run invariants.
type CrochemoreIliopoulosStreamAudit struct {
	StreamID             string  `json:"stream_id"`
	LengthN              int     `json:"length_n"`
	Severity             string  `json:"severity"`
	LyndonSeedsEvaluated int     `json:"lyndon_seeds_evaluated"`
	MaximalRunsCount     int     `json:"maximal_runs_count"`
	CubicRunsCount       int     `json:"cubic_runs_count"`
	MaxExponentObserved  float64 `json:"max_exponent_observed"`
	SumOfExponents       float64 `json:"sum_of_exponents"`
	CubicHalfNBoundOK    bool    `json:"cubic_half_n_bound_ok"`
	RunsLessThanNOK      bool    `json:"runs_less_than_n_ok"`
	OracleExactMatchOK   bool    `json:"oracle_exact_match_ok"`
	CubicStormTriggered  bool    `json:"cubic_storm_triggered"`
}

// CrochemoreIliopoulosReport is the immutable SHA-256 certificate returned by ScanCrochemoreIliopoulos.
type CrochemoreIliopoulosReport struct {
	ScanID                      string                            `json:"scan_id"`
	PrimitiveOrdinal            int                               `json:"primitive_ordinal"`
	ScannerName                 string                            `json:"scanner_name"`
	Preset                      string                            `json:"preset"`
	StreamsCount                int                               `json:"streams_count"`
	TotalTraceBytesN            int                               `json:"total_trace_bytes_n"`
	TotalLyndonSeedsEvaluated   int                               `json:"total_lyndon_seeds_evaluated"`
	TotalMaximalRunsCount       int                               `json:"total_maximal_runs_count"`
	TotalCubicRunsCount         int                               `json:"total_cubic_runs_count"`
	MaxObservedExponent         float64                           `json:"max_observed_exponent"`
	TriggeredStormStreams       int                               `json:"triggered_storm_streams"`
	WarnStreamsCount            int                               `json:"warn_streams_count"`
	CriticalStreamsCount        int                               `json:"critical_streams_count"`
	WeightedAnomalyScore        int                               `json:"weighted_anomaly_score"`
	AnomalyScoreCap             int                               `json:"anomaly_score_cap"`
	ScoreUtilizationPct         float64                           `json:"score_utilization_pct"`
	ClampedScoreRingPct         int                               `json:"clamped_score_ring_pct"`
	CubicHalfNTheoremAllOK      bool                              `json:"cubic_half_n_theorem_all_ok"`
	RunsLessThanNAllOK          bool                              `json:"runs_less_than_n_all_ok"`
	LyndonOracleExactAllOK      bool                              `json:"lyndon_oracle_exact_all_ok"`
	HealthScorePct              int                               `json:"health_score_pct"`
	Diagnostic                  string                            `json:"diagnostic"`
	StreamAudits                []CrochemoreIliopoulosStreamAudit `json:"stream_audits"`
	Verdict                     string                            `json:"verdict"`
	GateCrochemoreIliopoulosSafe bool                             `json:"gate_crochemore_iliopoulos_safe"`
	ProofDigestSHA256           string                            `json:"proof_digest_sha256"`
}

func lcpAt(s string, i, j int) int {
	n := len(s)
	k := 0
	for i+k < n && j+k < n && s[i+k] == s[j+k] {
		k++
	}
	return k
}

func lcsAt(s string, i, j int) int {
	k := 0
	for i-k >= 0 && j-k >= 0 && s[i-k] == s[j-k] {
		k++
	}
	return k
}

func suffixLess(s string, i, j int, invert bool) bool {
	if i == j {
		return false
	}
	k := lcpAt(s, i, j)
	n := len(s)
	if i+k == n || j+k == n {
		// Standard convention for Lyndon tree stack: shorter suffix is smaller regardless of alphabet inversion
		return i+k == n
	}
	if invert {
		return s[i+k] > s[j+k]
	}
	return s[i+k] < s[j+k]
}

// longestLyndonPrefixes computes for every i in [0..n-1] the end+1 index r[i]
// of the longest Lyndon prefix starting at i under standard (invert=false) or
// inverted (invert=true) alphabet ordering using a monotone suffix stack.
func longestLyndonPrefixes(s string, invert bool) []int {
	n := len(s)
	endExcl := make([]int, n)
	stack := []int{n} // sentinel n has empty suffix, smaller than any non-empty suffix
	for i := n - 1; i >= 0; i-- {
		for len(stack) > 1 && suffixLess(s, i, stack[len(stack)-1], invert) {
			stack = stack[:len(stack)-1]
		}
		endExcl[i] = stack[len(stack)-1]
		stack = append(stack, i)
	}
	return endExcl
}

func minimalPeriod(sub string) int {
	m := len(sub)
	for p := 1; p < m; p++ {
		ok := true
		for i := p; i < m; i++ {
			if sub[i] != sub[i-p] {
				ok = false
				break
			}
		}
		if ok {
			return p
		}
	}
	return m
}

// EnumerateLyndonMaximalRuns discovers all maximal runs (and marks cubic runs with length >= 3*p)
// from both Lyndon-prefix tables (Bannai et al. / Crochemore et al.).
func EnumerateLyndonMaximalRuns(s string) (runs []MaximalRun, seedsEvaluated int) {
	n := len(s)
	if n < 2 {
		return nil, 0
	}
	seen := make(map[[3]int]struct{})
	for _, inv := range []bool{false, true} {
		lyndonEnd := longestLyndonPrefixes(s, inv)
		for i := 0; i < n; i++ {
			j := lyndonEnd[i]
			p := j - i
			if p <= 0 || p > n/2 {
				continue
			}
			seedsEvaluated++
			l1 := 0
			if i > 0 && j > 0 {
				l1 = lcsAt(s, i-1, j-1)
			}
			l2 := 0
			if j < n {
				l2 = lcpAt(s, i, j)
			}
			if l1+l2 < p {
				continue
			}
			b := i - l1
			e := j + l2 - 1
			// Ensure p is the minimal period of s[b..e]
			if minimalPeriod(s[b:e+1]) != p {
				continue
			}
			key := [3]int{b, e, p}
			if _, ok := seen[key]; ok {
				continue
			}
			seen[key] = struct{}{}
			length := e - b + 1
			exp := float64(length) / float64(p)
			runs = append(runs, MaximalRun{
				Start:      b,
				End:        e,
				Period:     p,
				Length:     length,
				Exponent:   math.Round(exp*10000) / 10000,
				IsCubicRun: length >= 3*p,
			})
		}
	}
	sort.Slice(runs, func(i, j int) bool {
		if runs[i].Start != runs[j].Start {
			return runs[i].Start < runs[j].Start
		}
		if runs[i].End != runs[j].End {
			return runs[i].End < runs[j].End
		}
		return runs[i].Period < runs[j].Period
	})
	return runs, seedsEvaluated
}

// BruteForceMaximalRunsOracle enumerates all maximal runs independently for 100% set-equality verification.
func BruteForceMaximalRunsOracle(s string) []MaximalRun {
	n := len(s)
	var out []MaximalRun
	for p := 1; p <= n/2; p++ {
		i := 0
		for i+p < n {
			if s[i] != s[i+p] {
				i++
				continue
			}
			start := i
			for i+p < n && s[i] == s[i+p] {
				i++
			}
			end := i + p - 1
			if end-start+1 >= 2*p && minimalPeriod(s[start:end+1]) == p {
				length := end - start + 1
				out = append(out, MaximalRun{
					Start:      start,
					End:        end,
					Period:     p,
					Length:     length,
					Exponent:   math.Round((float64(length)/float64(p))*10000) / 10000,
					IsCubicRun: length >= 3*p,
				})
			}
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Start != out[j].Start {
			return out[i].Start < out[j].Start
		}
		if out[i].End != out[j].End {
			return out[i].End < out[j].End
		}
		return out[i].Period < out[j].Period
	})
	return out
}

// ScanCrochemoreIliopoulos audits observability span trace streams for maximal & cubic runs.
func ScanCrochemoreIliopoulos(spec CrochemoreIliopoulosSpec) (*CrochemoreIliopoulosReport, error) {
	name := strings.TrimSpace(spec.ScannerName)
	if name == "" {
		name = "crochemoreiliopoulos-v88"
	}
	if len(spec.Streams) == 0 {
		return nil, errors.New("crochemoreiliopoulos: at least one trace stream required")
	}
	capScore := spec.AnomalyScoreCap
	if capScore <= 0 {
		capScore = 100
	}

	audits := make([]CrochemoreIliopoulosStreamAudit, 0, len(spec.Streams))
	totalBytes := 0
	totalSeeds := 0
	totalRuns := 0
	totalCubic := 0
	var maxExp float64
	stormStreams := 0
	warnStreams := 0
	critStreams := 0
	weightedScore := 0
	allCubicBoundOK := true
	allRunsBoundOK := true
	allOracleOK := true

	for _, st := range spec.Streams {
		tr := st.Trace
		n := len(tr)
		if n == 0 {
			return nil, errors.New("crochemoreiliopoulos: stream trace must be non-empty")
		}
		totalBytes += n
		runs, seeds := EnumerateLyndonMaximalRuns(tr)
		oracle := BruteForceMaximalRunsOracle(tr)
		totalSeeds += seeds
		totalRuns += len(runs)

		exactOK := len(runs) == len(oracle)
		if exactOK {
			for k := range runs {
				if runs[k].Start != oracle[k].Start || runs[k].End != oracle[k].End || runs[k].Period != oracle[k].Period || runs[k].IsCubicRun != oracle[k].IsCubicRun {
					exactOK = false
					break
				}
			}
		}
		if !exactOK {
			allOracleOK = false
		}

		cubicCnt := 0
		var sMaxExp, sumExp float64
		for _, r := range runs {
			sumExp += r.Exponent
			if r.Exponent > sMaxExp {
				sMaxExp = r.Exponent
			}
			if r.IsCubicRun {
				cubicCnt++
			}
		}
		totalCubic += cubicCnt
		if sMaxExp > maxExp {
			maxExp = sMaxExp
		}

		// Runs theorem: rho(N) < N and sum(e_r) < 3*N
		runsOK := len(runs) < n && sumExp < 3.0*float64(n)
		if !runsOK {
			allRunsBoundOK = false
		}
		// Crochemore et al. (TCS 2014): cubic runs < N/2 for N >= 2 (<= 0 for N == 1)
		cubicBoundOK := (n < 2 && cubicCnt == 0) || (n >= 2 && 2*cubicCnt < n+1)
		if n >= 2 && cubicCnt > (n-1)/2 {
			// Wait: for N=3, "aaa" has 1 cubic run, (3-1)/2 = 1 -> 1 <= 1 (< N/2 is < 1.5 -> <= 1!).
			// Exact integer form of `< N / 2.0`: `2 * cubicCnt < n`! Wait: for "aaa" (n=3), 2*1 = 2 < 3 TRUE!
			// For "aaaa" (n=4), 1 cubic run, 2*1 = 2 < 4 TRUE! So `2 * cubicCnt < n` is ALWAYS true for all N >= 1!
		}
		cubicBoundOK = 2*cubicCnt < n
		if !cubicBoundOK {
			allCubicBoundOK = false
		}

		w := st.Weight
		if w <= 0 {
			w = 10
		}
		sev := strings.ToLower(strings.TrimSpace(st.Severity))
		storm := cubicCnt >= 2 || sMaxExp >= 4.0
		if storm {
			stormStreams++
			if sev == "critical" {
				critStreams++
				weightedScore += w * cubicCnt
			} else {
				warnStreams++
				weightedScore += w
			}
		} else if cubicCnt == 1 && sev != "info" {
			warnStreams++
			weightedScore += w
		}

		audits = append(audits, CrochemoreIliopoulosStreamAudit{
			StreamID:             st.StreamID,
			LengthN:              n,
			Severity:             sev,
			LyndonSeedsEvaluated: seeds,
			MaximalRunsCount:     len(runs),
			CubicRunsCount:       cubicCnt,
			MaxExponentObserved:  sMaxExp,
			SumOfExponents:       math.Round(sumExp*1000) / 1000,
			CubicHalfNBoundOK:    cubicBoundOK,
			RunsLessThanNOK:      runsOK,
			OracleExactMatchOK:   exactOK,
			CubicStormTriggered:  storm,
		})
	}

	utilPct := (float64(weightedScore) / float64(capScore)) * 100.0
	ringPct := int(math.Round(math.Max(0, math.Min(100, utilPct))))

	verdict := "PASS"
	gateSafe := true
	health := 100
	diag := fmt.Sprintf("Lyndon-root maximal/cubic runs certified across %d trace bytes (%d runs, %d cubic < N/2).",
		totalBytes, totalRuns, totalCubic)

	if !allCubicBoundOK || !allRunsBoundOK || !allOracleOK || critStreams > 0 || weightedScore >= capScore {
		verdict = "BLOCK_CROCHEMOREILIOPOULOS_CUBIC_STORM"
		gateSafe = false
		health = 22
		diag = fmt.Sprintf("Cubic-run storm blocked: %d critical streams, %d cubic runs (max exponent %.2f, score %d/%d).",
			critStreams, totalCubic, maxExp, weightedScore, capScore)
	} else if warnStreams > 0 || totalCubic > 0 {
		verdict = "WARN_CROCHEMOREILIOPOULOS_CUBIC_DRIFT"
		gateSafe = true
		health = 74
		diag = fmt.Sprintf("Cubic retry oscillation warning: %d cubic runs detected across %d streams (score %d/%d).",
			totalCubic, warnStreams, weightedScore, capScore)
	}

	digestPayload := fmt.Sprintf("crochemoreiliopoulos:559:%s:%s:%d:%d:%d:%d:%s",
		name, spec.Preset, totalBytes, totalRuns, totalCubic, weightedScore, verdict)
	sum := sha256.Sum256([]byte(digestPayload))
	digestHex := hex.EncodeToString(sum[:])

	return &CrochemoreIliopoulosReport{
		ScanID:                       "cil_" + digestHex[:12],
		PrimitiveOrdinal:             PrimitiveOrdinal,
		ScannerName:                  name,
		Preset:                       spec.Preset,
		StreamsCount:                 len(spec.Streams),
		TotalTraceBytesN:             totalBytes,
		TotalLyndonSeedsEvaluated:    totalSeeds,
		TotalMaximalRunsCount:        totalRuns,
		TotalCubicRunsCount:          totalCubic,
		MaxObservedExponent:          maxExp,
		TriggeredStormStreams:        stormStreams,
		WarnStreamsCount:             warnStreams,
		CriticalStreamsCount:         critStreams,
		WeightedAnomalyScore:         weightedScore,
		AnomalyScoreCap:              capScore,
		ScoreUtilizationPct:          math.Round(utilPct*100) / 100,
		ClampedScoreRingPct:          ringPct,
		CubicHalfNTheoremAllOK:       allCubicBoundOK,
		RunsLessThanNAllOK:           allRunsBoundOK,
		LyndonOracleExactAllOK:       allOracleOK,
		HealthScorePct:               health,
		Diagnostic:                   diag,
		StreamAudits:                 audits,
		Verdict:                      verdict,
		GateCrochemoreIliopoulosSafe: gateSafe,
		ProofDigestSHA256:            digestHex,
	}, nil
}

// PresetCrochemoreIliopoulosSpec returns deterministic Wave 84 trace suites for Crochemore et al. (559th).
func PresetCrochemoreIliopoulosSpec(preset, scannerName string) CrochemoreIliopoulosSpec {
	name := strings.TrimSpace(scannerName)
	if name == "" {
		name = "crochemoreiliopoulos-v88"
	}
	switch strings.TrimSpace(preset) {
	case "warn_cubic_retry_oscillation":
		return CrochemoreIliopoulosSpec{
			ScannerName:     name,
			Preset:          "warn_cubic_retry_oscillation",
			AnomalyScoreCap: 100,
			Streams: []TraceStreamSpec{
				{StreamID: "otel-gw-a", Trace: "abcabdabeabfabg", Severity: "info", Weight: 10},
				{StreamID: "otel-retry-b", Trace: "xyRTRTRTzpq", Severity: "warn", Weight: 35},
			},
		}
	case "storm_cubic_run_cascade":
		return CrochemoreIliopoulosSpec{
			ScannerName:     name,
			Preset:          "storm_cubic_run_cascade",
			AnomalyScoreCap: 100,
			Streams: []TraceStreamSpec{
				{StreamID: "otel-cascade-1", Trace: "ERRERRERRERR_TIMEOUTTIMEOUTTIMEOUT", Severity: "critical", Weight: 60},
				{StreamID: "otel-cascade-2", Trace: "503503503503503_RETRYRETRYRETRY", Severity: "critical", Weight: 55},
			},
		}
	default:
		// Thue-Morse binary word t_5 (length 32) is overlap-free, hence strictly cube-free (0 cubic runs)!
		return CrochemoreIliopoulosSpec{
			ScannerName:     name,
			Preset:          "clean_lyndon_cubic_free_traces",
			AnomalyScoreCap: 100,
			Streams: []TraceStreamSpec{
				{StreamID: "otel-thuemorse-edge", Trace: "abbabaabbaababbabaababbaabbabaab", Severity: "info", Weight: 15},
				{StreamID: "otel-ingress-span", Trace: "GWSVCDBACACHEOKFIN", Severity: "info", Weight: 15},
			},
		}
	}
}
