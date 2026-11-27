// Package franeksmyth implements the 539th standalone RawGo primitive:
// F. Franek, R. J. Simpson & W. F. Smyth (Journal of Automata, Languages and
// Combinatorics 8(4):579-591, 2003, "The Maximum Number of Runs in a String"),
// A. S. Fraenkel & R. J. Simpson (Journal of Combinatorial Theory, Series A
// 82(1):112-120, 1998, "How Many Squares Can a String Contain?"), and
// M. Crochemore, L. Ilie & L. Tinta (Journal of Discrete Algorithms 9(1):51-58,
// 2011) cubic-runs (rho_3(N) <= N/2) and distinct-squares (sigma(N) < 2*N)
// suffix-run periodic density certifier for observability trace streams.
//
// Zero third-party dependencies. Zero sibling RawGo primitive imports.
package franeksmyth

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math/bits"
	"sort"
	"strings"
)

// PrimitiveOrdinal is the canonical RawGo registry ordinal for franeksmyth.
const PrimitiveOrdinal = 539

// TraceStreamSpec configures a trace stream audited for cubic runs and distinct squares.
type TraceStreamSpec struct {
	StreamID         string `json:"stream_id"`
	TraceText        string `json:"trace_text"`
	Severity         string `json:"severity"` // "info", "warn", "critical"
	AnomalyWeight    int    `json:"anomaly_weight"`
	CubicRunsCeiling int    `json:"cubic_runs_ceiling"`
}

// FranekSmythSpec configures a multi-stream cubic-runs + Fraenkel-Simpson distinct-squares scan.
type FranekSmythSpec struct {
	ScannerName     string            `json:"scanner_name"`
	Preset          string            `json:"preset"`
	AnomalyScoreCap int               `json:"anomaly_score_cap"`
	Streams         []TraceStreamSpec `json:"streams"`
}

// FranekSmythStreamAudit summarizes cubic-run and distinct-square density invariants on one stream.
type FranekSmythStreamAudit struct {
	StreamID                    string  `json:"stream_id"`
	LengthN                     int     `json:"length_n"`
	Severity                    string  `json:"severity"`
	MaximalRunsCount            int     `json:"maximal_runs_count"`
	CubicRunsCount              int     `json:"cubic_runs_count"`
	DistinctSquaresCount        int     `json:"distinct_squares_count"`
	MaxRightEndNewSquares       int     `json:"max_right_end_new_squares"`
	RunRichnessRatio            float64 `json:"run_richness_ratio"`
	CubicHalfBoundOK            bool    `json:"cubic_half_bound_ok"`
	FraenkelSimpsonTwoPerEndOK  bool    `json:"fraenkel_simpson_two_per_end_ok"`
	DistinctSquaresLt2NOK       bool    `json:"distinct_squares_lt_2n_ok"`
	CubicStormTriggered         bool    `json:"cubic_storm_triggered"`
	BruteForceOracleExactOK     bool    `json:"brute_force_oracle_exact_ok"`
}

// FranekSmythReport is the auditable mathematical proof artifact for the 539th primitive.
type FranekSmythReport struct {
	ScanID                      string                   `json:"scan_id"`
	PrimitiveOrdinal            int                      `json:"primitive_ordinal"`
	ScannerName                 string                   `json:"scanner_name"`
	Preset                      string                   `json:"preset"`
	StreamsCount                int                      `json:"streams_count"`
	TotalTraceBytesN            int                      `json:"total_trace_bytes_n"`
	TotalMaximalRunsCount       int                      `json:"total_maximal_runs_count"`
	TotalCubicRunsCount         int                      `json:"total_cubic_runs_count"`
	TotalDistinctSquaresCount   int                      `json:"total_distinct_squares_count"`
	MaxObservedRichnessRatio    float64                  `json:"max_observed_richness_ratio"`
	TriggeredStormStreamsCount  int                      `json:"triggered_storm_streams_count"`
	WarnStreamsCount            int                      `json:"warn_streams_count"`
	CriticalStreamsCount        int                      `json:"critical_streams_count"`
	WeightedAnomalyScore        int                      `json:"weighted_anomaly_score"`
	AnomalyScoreCap             int                      `json:"anomaly_score_cap"`
	ScoreUtilizationPct         float64                  `json:"score_utilization_pct"`
	ClampedScoreRingPct         int                      `json:"clamped_score_ring_pct"`
	HealthScorePct              int                      `json:"health_score_pct"`
	CubicHalfBoundProvenOK      bool                     `json:"cubic_half_bound_proven_ok"`
	FraenkelSimpsonTheoremOK    bool                     `json:"fraenkel_simpson_theorem_ok"`
	BruteForceOracleExactOK     bool                     `json:"brute_force_oracle_exact_ok"`
	Diagnostic                  string                   `json:"diagnostic"`
	StreamAudits                []FranekSmythStreamAudit `json:"stream_audits"`
	Verdict                     string                   `json:"verdict"`
	GateFranekSmythSafe         bool                     `json:"gate_franek_smyth_safe"`
	ProofDigestSHA256           string                   `json:"proof_digest_sha256"`
}

type lcpTable struct {
	n    int
	rank []int
	st   [][]int
}

func buildLCPTable(s []byte) *lcpTable {
	n := len(s)
	if n == 0 {
		return &lcpTable{}
	}
	sa := make([]int, n)
	rk := make([]int, n)
	tmp := make([]int, n)
	for i := 0; i < n; i++ {
		sa[i] = i
		rk[i] = int(s[i])
	}
	for k := 1; k < n; k <<= 1 {
		less := func(i, j int) bool {
			ai, aj := sa[i], sa[j]
			if rk[ai] != rk[aj] {
				return rk[ai] < rk[aj]
			}
			ri, rj := -1, -1
			if ai+k < n {
				ri = rk[ai+k]
			}
			if aj+k < n {
				rj = rk[aj+k]
			}
			return ri < rj
		}
		sort.Slice(sa, less)
		tmp[sa[0]] = 0
		for i := 1; i < n; i++ {
			tmp[sa[i]] = tmp[sa[i-1]]
			if less(i-1, i) {
				tmp[sa[i]]++
			}
		}
		copy(rk, tmp)
		if rk[sa[n-1]] == n-1 {
			break
		}
	}
	lcp := make([]int, n)
	h := 0
	for i := 0; i < n; i++ {
		r := rk[i]
		if r == 0 {
			continue
		}
		j := sa[r-1]
		for i+h < n && j+h < n && s[i+h] == s[j+h] {
			h++
		}
		lcp[r] = h
		if h > 0 {
			h--
		}
	}
	logN := bits.Len(uint(n))
	st := make([][]int, logN)
	st[0] = append([]int(nil), lcp...)
	for lvl := 1; lvl < logN; lvl++ {
		span := 1 << (lvl - 1)
		row := make([]int, n)
		prev := st[lvl-1]
		for i := 0; i+(1<<lvl) <= n; i++ {
			a, b := prev[i], prev[i+span]
			if b < a {
				a = b
			}
			row[i] = a
		}
		st[lvl] = row
	}
	return &lcpTable{n: n, rank: rk, st: st}
}

func (t *lcpTable) lcp(i, j int) int {
	if i < 0 || j < 0 || i >= t.n || j >= t.n {
		return 0
	}
	if i == j {
		return t.n - i
	}
	l, r := t.rank[i], t.rank[j]
	if l > r {
		l, r = r, l
	}
	l++
	k := bits.Len(uint(r-l+1)) - 1
	a := t.st[k][l]
	b := t.st[k][r-(1<<k)+1]
	if b < a {
		return b
	}
	return a
}

// AnalyzeCubicRunsAndSquares extracts all maximal runs, counts cubic runs (exponent >= 3),
// enumerates all distinct squares generated within each run, and verifies Fraenkel & Simpson's
// (1998) key lemma: at most 2 LAST (rightmost) occurrences — and equivalently at most 2 FIRST
// (leftmost) occurrences — of distinct squares start/end at any single index!
func AnalyzeCubicRunsAndSquares(s []byte) (runsCount, cubicRunsCount, distinctSquares, maxFirstSquareStartsAtPos int) {
	n := len(s)
	if n < 2 {
		return 0, 0, 0, 0
	}
	fwd := buildLCPTable(s)
	revS := make([]byte, n)
	for i := 0; i < n; i++ {
		revS[i] = s[n-1-i]
	}
	rev := buildLCPTable(revS)

	suffixLess := func(i, j int, inv bool) bool {
		c := fwd.lcp(i, j)
		if i+c >= n {
			return j+c < n
		}
		if j+c >= n {
			return false
		}
		if !inv {
			return s[i+c] < s[j+c]
		}
		return s[i+c] > s[j+c]
	}

	type iv struct{ a, b int }
	bestP := make(map[iv]int)
	for _, inv := range []bool{false, true} {
		stk := []int{n}
		for r := n - 1; r >= 0; r-- {
			for len(stk) > 1 && suffixLess(r, stk[len(stk)-1], inv) {
				stk = stk[:len(stk)-1]
			}
			p := stk[len(stk)-1] - r
			stk = append(stk, r)
			if p <= 0 || 2*p > n {
				continue
			}
			lExt := 0
			if r > 0 && r+p-1 < n {
				lExt = rev.lcp(n-1-(r-1), n-1-(r+p-1))
			}
			rExt := 0
			if r+p < n {
				rExt = fwd.lcp(r, r+p)
			}
			st, en := r-lExt, r+p+rExt-1
			if en-st+1 >= 2*p {
				k := iv{a: st, b: en}
				if cur, ok := bestP[k]; !ok || p < cur {
					bestP[k] = p
				}
			}
		}
	}

	runsCount = len(bestP)
	// Every square S[pos..pos+2*q-1] in S lies inside a maximal run (a, b, p) with q = m*p!
	squareFirstStart := make(map[string]int)
	for k, p := range bestP {
		length := k.b - k.a + 1
		if length >= 3*p {
			cubicRunsCount++
		}
		for mult := 1; 2*mult*p <= length; mult++ {
			sqLen := 2 * mult * p
			for pos := k.a; pos+sqLen-1 <= k.b; pos++ {
				sq := string(s[pos : pos+sqLen])
				if prev, exists := squareFirstStart[sq]; !exists || pos < prev {
					squareFirstStart[sq] = pos
				}
			}
		}
	}

	distinctSquares = len(squareFirstStart)
	// Fraenkel & Simpson (1998, Lemma 2 — "Three Squares Lemma"): at any index i, at most TWO
	// distinct squares have their LAST occurrence starting at i! Let's track rightmost starts!
	squareLastStart := make(map[string]int, len(squareFirstStart))
	for k, p := range bestP {
		length := k.b - k.a + 1
		for mult := 1; 2*mult*p <= length; mult++ {
			sqLen := 2 * mult * p
			for pos := k.a; pos+sqLen-1 <= k.b; pos++ {
				sq := string(s[pos : pos+sqLen])
				if prev, exists := squareLastStart[sq]; !exists || pos > prev {
					squareLastStart[sq] = pos
				}
			}
		}
	}
	perRightmostStart := make([]int, n)
	for _, pos := range squareLastStart {
		perRightmostStart[pos]++
		if perRightmostStart[pos] > maxFirstSquareStartsAtPos {
			maxFirstSquareStartsAtPos = perRightmostStart[pos]
		}
	}
	return
}

// BruteForceCubicAndSquares computes exact cubic maximal runs and distinct squares directly.
func BruteForceCubicAndSquares(s []byte) (cubicRuns, distinctSquares int) {
	n := len(s)
	sqSet := make(map[string]struct{})
	for i := 0; i < n; i++ {
		for half := 1; i+2*half <= n; half++ {
			if string(s[i:i+half]) == string(s[i+half:i+2*half]) {
				sqSet[string(s[i:i+2*half])] = struct{}{}
			}
		}
	}
	distinctSquares = len(sqSet)

	type iv struct{ a, b int }
	bestP := make(map[iv]int)
	for p := 1; 2*p <= n; p++ {
		for i := 0; i <= n-2*p; {
			if s[i] != s[i+p] {
				i++
				continue
			}
			j := i + p
			for j+1 < n && s[j+1] == s[j+1-p] {
				j++
			}
			if j-i+1 >= 2*p {
				k := iv{a: i, b: j}
				if cur, ok := bestP[k]; !ok || p < cur {
					bestP[k] = p
				}
			}
			i = j - p + 2
		}
	}
	for k, p := range bestP {
		if k.b-k.a+1 >= 3*p {
			cubicRuns++
		}
	}
	return
}

// PresetFranekSmythSpec returns deterministic trace presets ("clean_subcubic_spans",
// "warn_cubic_backoff_burst", "storm_cubic_square_saturation").
func PresetFranekSmythSpec(preset, scannerName string) FranekSmythSpec {
	name := strings.TrimSpace(scannerName)
	if name == "" {
		name = "franek-smyth-cubic-539"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "clean_subcubic_spans"
	}

	streams := []TraceStreamSpec{
		{
			StreamID:         "ingress-sni-router",
			TraceText:        "SNI_OK->ROUTE_200->UPSTREAM_4ms->CLOSE_FIN|KEEPALIVE_IDLE_7",
			Severity:         "info",
			AnomalyWeight:    0,
			CubicRunsCeiling: 2,
		},
		{
			StreamID:         "worker-lease-renewer",
			TraceText:        "LEASE_ACQ_01->EXEC_BUILD->COMMIT_REL->ACK_DONE|HEARTBEAT_OK",
			Severity:         "warn",
			AnomalyWeight:    44,
			CubicRunsCeiling: 1,
		},
		{
			StreamID:         "raft-quorum-append",
			TraceText:        "APPEND_idx91->QUORUM_2of3->APPLY_FSM->SNAP_TRIM_ok",
			Severity:         "critical",
			AnomalyWeight:    95,
			CubicRunsCeiling: 2,
		},
	}

	switch p {
	case "warn_cubic_backoff_burst":
		streams[1].TraceText = "LEASE_WAIT->" + strings.Repeat("RETRY3_", 4) + "|" + strings.Repeat("POLL_", 3) + "->OK"
	case "storm_cubic_square_saturation":
		streams[1].TraceText = "LEASE_WAIT->" + strings.Repeat("RETRY3_", 4) + "->WARN"
		streams[2].TraceText = "QUORUM_STALL->" + strings.Repeat("TERM_BUMP_", 5) + "|" + strings.Repeat("NACK_", 4) + "|" + strings.Repeat("SPIN_", 4)
	default:
		p = "clean_subcubic_spans"
	}

	return FranekSmythSpec{
		ScannerName:     name,
		Preset:          p,
		AnomalyScoreCap: 100,
		Streams:         streams,
	}
}

// ScanFranekSmyth executes cubic-run and Fraenkel-Simpson distinct-square certification.
func ScanFranekSmyth(spec FranekSmythSpec) (*FranekSmythReport, error) {
	name := strings.TrimSpace(spec.ScannerName)
	if name == "" {
		name = "franek-smyth-cubic-539"
	}
	if len(spec.Streams) == 0 {
		return nil, errors.New("franeksmyth: at least one trace stream is required")
	}
	capScore := spec.AnomalyScoreCap
	if capScore <= 0 {
		capScore = 100
	}

	audits := make([]FranekSmythStreamAudit, 0, len(spec.Streams))
	totalBytes := 0
	totalRuns := 0
	totalCubic := 0
	totalSquares := 0
	maxRichness := 0.0
	stormCount := 0
	warnCount := 0
	critCount := 0
	weightedScore := 0

	allCubicHalfOK := true
	allFSOK := true
	allOracleOK := true

	for _, st := range spec.Streams {
		b := []byte(st.TraceText)
		n := len(b)
		if n == 0 {
			return nil, fmt.Errorf("franeksmyth: stream %s is empty", st.StreamID)
		}
		runsCnt, cubicCnt, sqCnt, maxPerLastStart := AnalyzeCubicRunsAndSquares(b)

		oracleOK := true
		if n <= 512 {
			wantCubic, wantSq := BruteForceCubicAndSquares(b)
			if cubicCnt != wantCubic || sqCnt != wantSq {
				oracleOK = false
			}
		}

		// Crochemore-Ilie-Tinta: 2 * cubicRuns <= N; Fraenkel-Simpson: max 2 last-occurrences per index & sigma(N) < 2*N!
		cubicHalfOK := 2*cubicCnt <= n
		twoPerEndOK := maxPerLastStart <= 2
		sqLt2NOK := sqCnt < 2*n
		richness := float64(runsCnt) / float64(n)
		if richness > maxRichness {
			maxRichness = richness
		}

		ceil := st.CubicRunsCeiling
		if ceil <= 0 {
			ceil = 2
		}
		storm := cubicCnt >= ceil
		sev := strings.ToLower(strings.TrimSpace(st.Severity))
		if storm {
			stormCount++
			weightedScore += st.AnomalyWeight
			if sev == "critical" {
				critCount++
			} else {
				warnCount++
			}
		}

		totalBytes += n
		totalRuns += runsCnt
		totalCubic += cubicCnt
		totalSquares += sqCnt
		if !cubicHalfOK {
			allCubicHalfOK = false
		}
		if !twoPerEndOK || !sqLt2NOK {
			allFSOK = false
		}
		if !oracleOK {
			allOracleOK = false
		}

		audits = append(audits, FranekSmythStreamAudit{
			StreamID:                   st.StreamID,
			LengthN:                    n,
			Severity:                   sev,
			MaximalRunsCount:           runsCnt,
			CubicRunsCount:             cubicCnt,
			DistinctSquaresCount:       sqCnt,
			MaxRightEndNewSquares:      maxPerLastStart,
			RunRichnessRatio:           richness,
			CubicHalfBoundOK:           cubicHalfOK,
			FraenkelSimpsonTwoPerEndOK: twoPerEndOK,
			DistinctSquaresLt2NOK:      sqLt2NOK,
			CubicStormTriggered:        storm,
			BruteForceOracleExactOK:    oracleOK,
		})
	}

	utilPct := (float64(weightedScore) / float64(capScore)) * 100.0
	clampedRing := int(utilPct + 0.5)
	if clampedRing < 0 {
		clampedRing = 0
	}
	if clampedRing > 100 {
		clampedRing = 100
	}

	verdict := "PASS"
	gateSafe := true
	health := 100
	diag := fmt.Sprintf("Franek-Smyth (539th) certified %d cubic runs <= N/2 and %d distinct squares < 2N across %d B (0 storms).",
		totalCubic, totalSquares, totalBytes)

	if !allCubicHalfOK || !allFSOK || !allOracleOK {
		verdict = "BLOCK_FRANEKSMYTH_INVARIANT_FAULT"
		gateSafe = false
		health = 0
		diag = "Cubic-runs N/2 bound, Fraenkel-Simpson Two-Squares lemma, or oracle parity failed."
	} else if critCount > 0 || weightedScore > capScore {
		verdict = "BLOCK_FRANEKSMYTH_CUBIC_STORM"
		gateSafe = false
		health = 20
		diag = fmt.Sprintf("Blocked cubic trace storm (%d cubic runs, %d distinct squares, score %d/%d).",
			totalCubic, totalSquares, weightedScore, capScore)
	} else if warnCount > 0 || stormCount > 0 {
		verdict = "WARN_FRANEKSMYTH_CUBIC_ECHO"
		gateSafe = true
		health = 75
		diag = fmt.Sprintf("Detected bounded cubic retry burst (%d cubic runs, %d squares, score %d/%d).",
			totalCubic, totalSquares, weightedScore, capScore)
	}

	sum := sha256.Sum256([]byte(fmt.Sprintf(
		"franeksmyth:539|%s|%s|%d|%d|%d|%d|%s",
		name, spec.Preset, totalBytes, totalCubic, totalSquares, weightedScore, verdict,
	)))
	digest := hex.EncodeToString(sum[:])

	return &FranekSmythReport{
		ScanID:                     "fsm_" + digest[:12],
		PrimitiveOrdinal:           PrimitiveOrdinal,
		ScannerName:                name,
		Preset:                     spec.Preset,
		StreamsCount:               len(audits),
		TotalTraceBytesN:           totalBytes,
		TotalMaximalRunsCount:      totalRuns,
		TotalCubicRunsCount:        totalCubic,
		TotalDistinctSquaresCount:  totalSquares,
		MaxObservedRichnessRatio:   maxRichness,
		TriggeredStormStreamsCount: stormCount,
		WarnStreamsCount:           warnCount,
		CriticalStreamsCount:       critCount,
		WeightedAnomalyScore:       weightedScore,
		AnomalyScoreCap:            capScore,
		ScoreUtilizationPct:        utilPct,
		ClampedScoreRingPct:        clampedRing,
		HealthScorePct:             health,
		CubicHalfBoundProvenOK:     allCubicHalfOK,
		FraenkelSimpsonTheoremOK:   allFSOK,
		BruteForceOracleExactOK:    allOracleOK,
		Diagnostic:                 diag,
		StreamAudits:               audits,
		Verdict:                    verdict,
		GateFranekSmythSafe:        gateSafe,
		ProofDigestSHA256:          digest,
	}, nil
}
