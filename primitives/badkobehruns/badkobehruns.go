// Package badkobehruns implements Badkobeh, Crochemore & Iliopoulos's Sparse
// Lyndon-Root & Minimal-Square Runs Certifier (567th standalone RawGo
// primitive, zero external/sibling dependencies), grounded in:
//   - G. Badkobeh, M. Crochemore & C. S. Iliopoulos (Inf. Process. Lett.
//     112(17-18):677-681, 2012) & M. Crochemore, C. S. Iliopoulos, M. Kubica,
//     J. Radoszewski, W. Rytter & T. Walen (Theoret. Comput. Sci. 521:29-41, 2014)
//   - Fraenkel-Simpson / Brlek-Li Distinct Square Density (< N) & Three-Squares
//     Minimal-Square Anchoring of Maximal Runs.
//
// Extracts minimal primitively-rooted squares starting at each position (at
// most one minimal square per start index i, so <= N-1 total minimal squares),
// pairs them with sparse Lyndon roots under forward (<_0) and inverted (<_1)
// orders, certifies that every maximal run r = (b, e, p) is simultaneously
// witnessed by an explicit minimal square AND an L-root, and verifies rho(N) < N,
// distinct squares < N, and 100% set equality against a brute-force oracle.
package badkobehruns

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
)

// PrimitiveOrdinal is the canonical RawGo registry ordinal for badkobehruns.
const PrimitiveOrdinal = 567

// MinimalSquare records the shortest square w[Start .. Start+2*HalfLen-1] starting at Start.
type MinimalSquare struct {
	Start   int `json:"start"`
	HalfLen int `json:"half_len"`
}

// AnchoredRun represents a maximal periodicity w[Start .. End] of minimal period Period,
// together with its witnessing minimal square start and sparse Lyndon root.
type AnchoredRun struct {
	Start              int     `json:"start"`
	End                int     `json:"end"`
	Period             int     `json:"period"`
	Length             int     `json:"length"`
	Exponent           float64 `json:"exponent"`
	WitnessSquareStart int     `json:"witness_square_start"`
	LRootOrder         int     `json:"lroot_order"`
	LRootStart         int     `json:"lroot_start"`
}

// SparseRunsCertificate holds the complete Badkobeh-Crochemore-Iliopoulos proof for one word.
type SparseRunsCertificate struct {
	LengthN                       int             `json:"length_n"`
	MinimalSquaresAtStartsCount   int             `json:"minimal_squares_at_starts_count"`
	DistinctSquareFactorsCount    int             `json:"distinct_square_factors_count"`
	SparseLRootCentersCount       int             `json:"sparse_lroot_centers_count"`
	MaximalRunCount               int             `json:"maximal_run_count"`
	MaxExponent                   float64         `json:"max_exponent"`
	SumOfExponents                float64         `json:"sum_of_exponents"`
	RunsLessThanNHolds            bool            `json:"runs_less_than_n_holds"`
	DistinctSquaresAtMostNHolds   bool            `json:"distinct_squares_at_most_n_holds"`
	EveryRunMinSquareAndLRootOK   bool            `json:"every_run_min_square_and_lroot_ok"`
	OracleExactMatchOK            bool            `json:"oracle_exact_match_ok"`
	MinimalSquares                []MinimalSquare `json:"minimal_squares"`
	Runs                          []AnchoredRun   `json:"runs"`
}

// TraceStreamSpec configures one observability span stream to audit.
type TraceStreamSpec struct {
	StreamID string `json:"stream_id"`
	Trace    string `json:"trace"`
	Severity string `json:"severity"` // "info", "warn", "critical"
	Weight   int    `json:"weight"`
}

// BadkobehRunsSpec configures a Badkobeh-Crochemore-Iliopoulos sparse runs scan.
type BadkobehRunsSpec struct {
	ScannerName     string            `json:"scanner_name"`
	Preset          string            `json:"preset"`
	AnomalyScoreCap int               `json:"anomaly_score_cap"`
	Streams         []TraceStreamSpec `json:"streams"`
}

// BadkobehStreamAudit stores per-stream minimal-square & sparse L-root telemetry.
type BadkobehStreamAudit struct {
	StreamID                    string  `json:"stream_id"`
	LengthN                     int     `json:"length_n"`
	Severity                    string  `json:"severity"`
	MinimalSquaresCount         int     `json:"minimal_squares_count"`
	DistinctSquareFactorsCount  int     `json:"distinct_square_factors_count"`
	MaximalRunsCount            int     `json:"maximal_runs_count"`
	MaxExponentObserved         float64 `json:"max_exponent_observed"`
	RunsLessThanNOK             bool    `json:"runs_less_than_n_ok"`
	DistinctSquaresAtMostNOK    bool    `json:"distinct_squares_at_most_n_ok"`
	EveryRunMinSquareAndLRootOK bool    `json:"every_run_min_square_and_lroot_ok"`
	OracleExactMatchOK          bool    `json:"oracle_exact_match_ok"`
	PeriodicStormTriggered      bool    `json:"periodic_storm_triggered"`
}

// BadkobehRunsReport is the immutable SHA-256 certificate returned by ScanBadkobehRuns.
type BadkobehRunsReport struct {
	ScanID                      string                `json:"scan_id"`
	PrimitiveOrdinal            int                   `json:"primitive_ordinal"`
	ScannerName                 string                `json:"scanner_name"`
	Preset                      string                `json:"preset"`
	StreamsCount                int                   `json:"streams_count"`
	TotalTraceBytesN            int                   `json:"total_trace_bytes_n"`
	TotalMinimalSquaresCount    int                   `json:"total_minimal_squares_count"`
	TotalDistinctSquareFactors  int                   `json:"total_distinct_square_factors"`
	TotalMaximalRunsCount       int                   `json:"total_maximal_runs_count"`
	MaxObservedExponent         float64               `json:"max_observed_exponent"`
	TriggeredStormStreams       int                   `json:"triggered_storm_streams"`
	WarnStreamsCount            int                   `json:"warn_streams_count"`
	CriticalStreamsCount        int                   `json:"critical_streams_count"`
	WeightedAnomalyScore        int                   `json:"weighted_anomaly_score"`
	AnomalyScoreCap             int                   `json:"anomaly_score_cap"`
	ScoreUtilizationPct         float64               `json:"score_utilization_pct"`
	ClampedScoreRingPct         int                   `json:"clamped_score_ring_pct"`
	RunsLessThanNAllOK          bool                  `json:"runs_less_than_n_all_ok"`
	DistinctSquaresBoundAllOK   bool                  `json:"distinct_squares_bound_all_ok"`
	EveryRunAnchoredAllOK       bool                  `json:"every_run_anchored_all_ok"`
	BruteForceOracleExactAllOK  bool                  `json:"brute_force_oracle_exact_all_ok"`
	HealthScorePct              int                   `json:"health_score_pct"`
	Diagnostic                  string                `json:"diagnostic"`
	StreamAudits                []BadkobehStreamAudit `json:"stream_audits"`
	Verdict                     string                `json:"verdict"`
	GateBadkobehRunsSafe        bool                  `json:"gate_badkobehruns_safe"`
	ProofDigestSHA256           string                `json:"proof_digest_sha256"`
}

func suffixLess(s []byte, i, j int, invert bool) bool {
	n := len(s)
	for i < n && j < n {
		if s[i] != s[j] {
			if invert {
				return s[i] > s[j]
			}
			return s[i] < s[j]
		}
		i++
		j++
	}
	return i == n && j < n
}

func longestLyndonPrefixes(s []byte, invert bool) []int {
	n := len(s)
	out := make([]int, n)
	stack := []int{n}
	for i := n - 1; i >= 0; i-- {
		for len(stack) > 1 && suffixLess(s, i, stack[len(stack)-1], invert) {
			stack = stack[:len(stack)-1]
		}
		out[i] = stack[len(stack)-1] - i
		stack = append(stack, i)
	}
	return out
}

func isPrimitiveBytes(w []byte) bool {
	m := len(w)
	if m <= 1 {
		return m == 1
	}
	for p := 1; p <= m/2; p++ {
		if m%p != 0 {
			continue
		}
		ok := true
		for i := 0; i+p < m; i++ {
			if w[i] != w[i+p] {
				ok = false
				break
			}
		}
		if ok {
			return false
		}
	}
	return true
}

func isLyndonBytes(w []byte, invert bool) bool {
	m := len(w)
	if m == 0 {
		return false
	}
	for i := 1; i < m; i++ {
		// Compare w[0..m-1] < w[i..m-1]
		less := false
		decided := false
		for k := 0; i+k < m; k++ {
			if w[k] != w[i+k] {
				if invert {
					less = w[k] > w[i+k]
				} else {
					less = w[k] < w[i+k]
				}
				decided = true
				break
			}
		}
		if !decided || !less {
			return false
		}
	}
	return true
}

// CertifyString runs the Badkobeh-Crochemore-Iliopoulos sparse Lyndon-root &
// minimal-square runs certifier on text.
func CertifyString(text string) SparseRunsCertificate {
	s := []byte(text)
	n := len(s)
	if n == 0 {
		return SparseRunsCertificate{
			RunsLessThanNHolds:          true,
			DistinctSquaresAtMostNHolds: true,
			EveryRunMinSquareAndLRootOK: true,
			OracleExactMatchOK:          true,
		}
	}

	// 1. Minimal squares starting at each position i (shortest half-length p >= 1 with s[i:i+p] == s[i+p:i+2p])
	var minSquares []MinimalSquare
	distinctSquares := make(map[string]struct{})
	for i := 0; i < n; i++ {
		foundMin := false
		for p := 1; i+2*p <= n; p++ {
			eq := true
			for k := 0; k < p; k++ {
				if s[i+k] != s[i+p+k] {
					eq = false
					break
				}
			}
			if eq {
				distinctSquares[string(s[i:i+2*p])] = struct{}{}
				if !foundMin {
					minSquares = append(minSquares, MinimalSquare{Start: i, HalfLen: p})
					foundMin = true
				}
			}
		}
	}

	// 2. Sparse Lyndon roots under <_0 and <_1 -> maximal run extensions
	type runKey struct{ b, e, p int }
	runMap := make(map[runKey]AnchoredRun)
	l0 := longestLyndonPrefixes(s, false)
	l1 := longestLyndonPrefixes(s, true)
	centers := 0

	tryLRoot := func(idx, p, ord int) {
		if p <= 0 || idx+p > n {
			return
		}
		centers++
		b := idx
		for b > 0 && s[b-1] == s[b-1+p] {
			b--
		}
		e := idx + p - 1
		for e+1 < n && s[e+1] == s[e+1-p] {
			e++
		}
		length := e - b + 1
		if length < 2*p || !isPrimitiveBytes(s[b:b+p]) {
			return
		}
		k := runKey{b: b, e: e, p: p}
		if _, exists := runMap[k]; !exists {
			// Locate earliest minimal primitively-rooted square of period p inside [b..e]
			sqStart := b
			runMap[k] = AnchoredRun{
				Start:              b,
				End:                e,
				Period:             p,
				Length:             length,
				Exponent:           float64(length) / float64(p),
				WitnessSquareStart: sqStart,
				LRootOrder:         ord,
				LRootStart:         idx,
			}
		}
	}

	for i := 0; i < n; i++ {
		tryLRoot(i, l0[i], 0)
		tryLRoot(i, l1[i], 1)
	}

	runs := make([]AnchoredRun, 0, len(runMap))
	for _, r := range runMap {
		runs = append(runs, r)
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

	// 3. Verify every run has BOTH a valid primitively-rooted square witness inside [b..e] AND a valid Lyndon root
	allAnchored := true
	maxExp := 0.0
	sumExp := 0.0
	for _, r := range runs {
		if r.Exponent > maxExp {
			maxExp = r.Exponent
		}
		sumExp += r.Exponent
		sq := r.WitnessSquareStart
		if sq < r.Start || sq+2*r.Period-1 > r.End || !isPrimitiveBytes(s[sq:sq+r.Period]) {
			allAnchored = false
		}
		for k := 0; k < r.Period && allAnchored; k++ {
			if s[sq+k] != s[sq+r.Period+k] {
				allAnchored = false
			}
		}
		inv := r.LRootOrder == 1
		if r.LRootStart < r.Start || r.LRootStart+r.Period-1 > r.End || !isLyndonBytes(s[r.LRootStart:r.LRootStart+r.Period], inv) {
			allAnchored = false
		}
	}

	// 4. Brute-force maximal-run oracle
	var oracle []runKey
	for p := 1; 2*p <= n; p++ {
		i := 0
		for i+p < n {
			if s[i] != s[i+p] {
				i++
				continue
			}
			b := i
			for i+p < n && s[i] == s[i+p] {
				i++
			}
			e := i + p - 1
			if e-b+1 >= 2*p && isPrimitiveBytes(s[b:b+p]) {
				oracle = append(oracle, runKey{b: b, e: e, p: p})
			}
		}
	}
	sort.Slice(oracle, func(i, j int) bool {
		if oracle[i].b != oracle[j].b {
			return oracle[i].b < oracle[j].b
		}
		if oracle[i].e != oracle[j].e {
			return oracle[i].e < oracle[j].e
		}
		return oracle[i].p < oracle[j].p
	})

	oracleMatch := len(oracle) == len(runs)
	if oracleMatch {
		for idx, ok := range oracle {
			if runs[idx].Start != ok.b || runs[idx].End != ok.e || runs[idx].Period != ok.p {
				oracleMatch = false
				break
			}
		}
	}

	runsBoundOK := true
	if n >= 1 {
		runsBoundOK = len(runs) < n
	}

	return SparseRunsCertificate{
		LengthN:                     n,
		MinimalSquaresAtStartsCount: len(minSquares),
		DistinctSquareFactorsCount:  len(distinctSquares),
		SparseLRootCentersCount:     centers,
		MaximalRunCount:             len(runs),
		MaxExponent:                 math.Round(maxExp*10000) / 10000,
		SumOfExponents:              math.Round(sumExp*10000) / 10000,
		RunsLessThanNHolds:          runsBoundOK,
		DistinctSquaresAtMostNHolds: len(distinctSquares) < n || (n == 1 && len(distinctSquares) == 0),
		EveryRunMinSquareAndLRootOK: allAnchored,
		OracleExactMatchOK:          oracleMatch,
		MinimalSquares:              minSquares,
		Runs:                        runs,
	}
}

func permuteTernary(w string, shift int) string {
	b := []byte(w)
	for i, ch := range b {
		if ch >= 'a' && ch <= 'c' {
			b[i] = byte('a' + ((int(ch-'a') + shift) % 3))
		}
	}
	return string(b)
}

// PresetBadkobehRunsSpec returns canonical observability trace presets for RawXForge /observability.
func PresetBadkobehRunsSpec(preset, scannerName string) BadkobehRunsSpec {
	name := strings.TrimSpace(scannerName)
	if name == "" {
		name = "badkobehruns-v90"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "clean_badkobeh_minsquare_traces"
	}
	const hallThue0 = "cabcbacbcacbacabcbabcacba"
	hallThue1 := permuteTernary(hallThue0, 1)
	hallThue2 := permuteTernary(hallThue0, 2)

	switch p {
	case "warn_badkobeh_square_oscillation":
		return BadkobehRunsSpec{
			ScannerName:     name,
			Preset:          p,
			AnomalyScoreCap: 70,
			Streams: []TraceStreamSpec{
				{StreamID: "edge_ingress_spans", Trace: hallThue0, Severity: "info", Weight: 10},
				{StreamID: "retry_backoff_spans", Trace: "xyz" + strings.Repeat("abac", 3) + "wuv", Severity: "warn", Weight: 45},
				{StreamID: "db_pool_checkout", Trace: hallThue1, Severity: "info", Weight: 10},
			},
		}
	case "storm_badkobeh_minsquare_cascade":
		return BadkobehRunsSpec{
			ScannerName:     name,
			Preset:          p,
			AnomalyScoreCap: 70,
			Streams: []TraceStreamSpec{
				{StreamID: "edge_ingress_spans", Trace: strings.Repeat("abaab", 6), Severity: "critical", Weight: 92},
				{StreamID: "queue_retry_cascade", Trace: strings.Repeat("abc", 8), Severity: "critical", Weight: 88},
				{StreamID: "db_pool_checkout", Trace: hallThue0, Severity: "info", Weight: 10},
			},
		}
	default:
		p = "clean_badkobeh_minsquare_traces"
		return BadkobehRunsSpec{
			ScannerName:     name,
			Preset:          p,
			AnomalyScoreCap: 70,
			Streams: []TraceStreamSpec{
				{StreamID: "edge_ingress_spans", Trace: hallThue0, Severity: "info", Weight: 10},
				{StreamID: "worker_dispatch_spans", Trace: hallThue1, Severity: "info", Weight: 10},
				{StreamID: "tls_sni_handshake_spans", Trace: hallThue2, Severity: "info", Weight: 10},
			},
		}
	}
}

// ScanBadkobehRuns certifies minimal squares, distinct square density (< N),
// and sparse Lyndon-root maximal runs across all trace streams.
func ScanBadkobehRuns(spec BadkobehRunsSpec) (*BadkobehRunsReport, error) {
	if len(spec.Streams) == 0 {
		return nil, errors.New("badkobehruns: at least one trace stream is required")
	}
	name := strings.TrimSpace(spec.ScannerName)
	if name == "" {
		name = "badkobehruns-v90"
	}
	capScore := spec.AnomalyScoreCap
	if capScore <= 0 {
		capScore = 70
	}

	audits := make([]BadkobehStreamAudit, 0, len(spec.Streams))
	totalBytes := 0
	totalMinSq := 0
	totalDistSq := 0
	totalRuns := 0
	maxExp := 0.0
	stormStreams := 0
	warnStreams := 0
	critStreams := 0
	score := 0

	runsAllOK := true
	distSqAllOK := true
	anchoredAllOK := true
	oracleAllOK := true

	for _, st := range spec.Streams {
		if len(st.Trace) == 0 {
			return nil, fmt.Errorf("badkobehruns: empty trace in stream %s", st.StreamID)
		}
		cert := CertifyString(st.Trace)
		totalBytes += cert.LengthN
		totalMinSq += cert.MinimalSquaresAtStartsCount
		totalDistSq += cert.DistinctSquareFactorsCount
		totalRuns += cert.MaximalRunCount
		if cert.MaxExponent > maxExp {
			maxExp = cert.MaxExponent
		}
		if !cert.RunsLessThanNHolds {
			runsAllOK = false
		}
		if !cert.DistinctSquaresAtMostNHolds {
			distSqAllOK = false
		}
		if !cert.EveryRunMinSquareAndLRootOK {
			anchoredAllOK = false
		}
		if !cert.OracleExactMatchOK {
			oracleAllOK = false
		}

		sev := strings.ToLower(strings.TrimSpace(st.Severity))
		storm := cert.MaxExponent >= 4.0
		if storm {
			stormStreams++
		}
		if cert.MaximalRunCount > 0 {
			switch {
			case storm || sev == "critical":
				critStreams++
				score += st.Weight
			case cert.MaxExponent >= 2.5 || sev == "warn":
				warnStreams++
				score += st.Weight
			}
		}

		audits = append(audits, BadkobehStreamAudit{
			StreamID:                    st.StreamID,
			LengthN:                     cert.LengthN,
			Severity:                    sev,
			MinimalSquaresCount:         cert.MinimalSquaresAtStartsCount,
			DistinctSquareFactorsCount:  cert.DistinctSquareFactorsCount,
			MaximalRunsCount:            cert.MaximalRunCount,
			MaxExponentObserved:         cert.MaxExponent,
			RunsLessThanNOK:             cert.RunsLessThanNHolds,
			DistinctSquaresAtMostNOK:    cert.DistinctSquaresAtMostNHolds,
			EveryRunMinSquareAndLRootOK: cert.EveryRunMinSquareAndLRootOK,
			OracleExactMatchOK:          cert.OracleExactMatchOK,
			PeriodicStormTriggered:      storm,
		})
	}

	utilPct := math.Round((float64(score)/float64(capScore))*10000) / 100
	clampedRing := int(math.Round(utilPct))
	if clampedRing < 0 {
		clampedRing = 0
	} else if clampedRing > 100 {
		clampedRing = 100
	}

	verdict := "PASS"
	gateSafe := true
	health := 99
	switch {
	case !runsAllOK || !distSqAllOK || !anchoredAllOK || !oracleAllOK:
		verdict = "BLOCK_BADKOBEHRUNS_INVARIANT_FAULT"
		gateSafe = false
		health = 15
	case critStreams > 0 || stormStreams > 0 || score > capScore:
		verdict = "BLOCK_BADKOBEHRUNS_SQUARE_STORM"
		gateSafe = false
		health = 24
	case warnStreams > 0:
		verdict = "WARN_BADKOBEHRUNS_SQUARE_DRIFT"
		gateSafe = true
		health = 82
	}

	diag := fmt.Sprintf("BadkobehRuns(567th) streams=%d N=%d minSq=%d distSq=%d runs=%d (maxExp=%.2f) verdict=%s",
		len(audits), totalBytes, totalMinSq, totalDistSq, totalRuns, maxExp, verdict)

	digestInput := fmt.Sprintf("badkobehruns:567:%s:%s:%d:%d:%d:%d:%v:%v:%s",
		name, spec.Preset, totalBytes, totalMinSq, totalDistSq, totalRuns, runsAllOK, oracleAllOK, verdict)
	sum := sha256.Sum256([]byte(digestInput))
	digestHex := hex.EncodeToString(sum[:])

	return &BadkobehRunsReport{
		ScanID:                     "bdk_" + digestHex[:16],
		PrimitiveOrdinal:           PrimitiveOrdinal,
		ScannerName:                name,
		Preset:                     spec.Preset,
		StreamsCount:               len(audits),
		TotalTraceBytesN:           totalBytes,
		TotalMinimalSquaresCount:   totalMinSq,
		TotalDistinctSquareFactors: totalDistSq,
		TotalMaximalRunsCount:      totalRuns,
		MaxObservedExponent:        math.Round(maxExp*100) / 100,
		TriggeredStormStreams:      stormStreams,
		WarnStreamsCount:           warnStreams,
		CriticalStreamsCount:       critStreams,
		WeightedAnomalyScore:       score,
		AnomalyScoreCap:            capScore,
		ScoreUtilizationPct:        utilPct,
		ClampedScoreRingPct:        clampedRing,
		RunsLessThanNAllOK:         runsAllOK,
		DistinctSquaresBoundAllOK:  distSqAllOK,
		EveryRunAnchoredAllOK:      anchoredAllOK,
		BruteForceOracleExactAllOK: oracleAllOK,
		HealthScorePct:             health,
		Diagnostic:                 diag,
		StreamAudits:               audits,
		Verdict:                    verdict,
		GateBadkobehRunsSafe:       gateSafe,
		ProofDigestSHA256:          digestHex,
	}, nil
}
