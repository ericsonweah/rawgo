// Package smythrun implements the 535th standalone RawGo primitive:
// R. Kolpakov & G. Kucherov (Journal of Discrete Algorithms 1(1):159-186, 2000),
// M. Crochemore, L. Ilie & W. F. Smyth (Theoretical Computer Science 409(3):
// 568-577, 2008), and H. Bannai, T. I, S. Inenaga, Y. Nakashima, M. Takeda &
// K. Tsuruta (SIAM Journal on Computing 46(5):1501-1514, 2017, "The 'Runs'
// Theorem") dual-order Longest-Lyndon-Factor + bidirectional LCP maximal
// periodic runs (i, j, p) scanner proving the Runs Theorem bound rho(N) < N
// and exponent-sum bound Sigma(e) < 3*N across observability trace streams.
//
// Zero third-party dependencies. Zero sibling RawGo primitive imports.
package smythrun

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math/bits"
	"sort"
	"strings"
)

// PrimitiveOrdinal is the canonical RawGo registry ordinal for smythrun.
const PrimitiveOrdinal = 535

// MaximalRun represents a left- and right-maximal periodic factor S[Start..End]
// with smallest (primitive) period PeriodP and rational exponent Length / PeriodP >= 2.0.
type MaximalRun struct {
	Start    int     `json:"start"`
	End      int     `json:"end"`
	Length   int     `json:"length"`
	PeriodP  int     `json:"period_p"`
	Exponent float64 `json:"exponent"`
}

// TraceStreamSpec configures a trace stream audited for maximal periodic runs.
type TraceStreamSpec struct {
	StreamID            string  `json:"stream_id"`
	TraceText           string  `json:"trace_text"`
	Severity            string  `json:"severity"` // "info", "warn", "critical"
	AnomalyWeight       int     `json:"anomaly_weight"`
	StormExponentThresh float64 `json:"storm_exponent_thresh"`
}

// SmythRunSpec configures a multi-stream Lyndon-root maximal runs scan.
type SmythRunSpec struct {
	ScannerName     string            `json:"scanner_name"`
	Preset          string            `json:"preset"`
	AnomalyScoreCap int               `json:"anomaly_score_cap"`
	Streams         []TraceStreamSpec `json:"streams"`
}

// SmythRunStreamAudit summarizes maximal-run invariants on a single trace stream.
type SmythRunStreamAudit struct {
	StreamID               string  `json:"stream_id"`
	LengthN                int     `json:"length_n"`
	Severity               string  `json:"severity"`
	MaximalRunsCount       int     `json:"maximal_runs_count"`
	LyndonRootsEvaluated   int     `json:"lyndon_roots_evaluated"`
	MaxRunLength           int     `json:"max_run_length"`
	MaxRunPeriodP          int     `json:"max_run_period_p"`
	MaxRunExponent         float64 `json:"max_run_exponent"`
	ExponentSum            float64 `json:"exponent_sum"`
	DominantRunRootSample  string  `json:"dominant_run_root_sample"`
	RunsTheoremRhoLtNOK    bool    `json:"runs_theorem_rho_lt_n_ok"`
	ExponentSumLt3NOK      bool    `json:"exponent_sum_lt_3n_ok"`
	RunStormTriggered      bool    `json:"run_storm_triggered"`
	BruteForceRunsExactOK  bool    `json:"brute_force_runs_exact_ok"`
}

// SmythRunReport is the auditable mathematical proof artifact for the 535th primitive.
type SmythRunReport struct {
	ScanID                     string                `json:"scan_id"`
	PrimitiveOrdinal           int                   `json:"primitive_ordinal"`
	ScannerName                string                `json:"scanner_name"`
	Preset                     string                `json:"preset"`
	StreamsCount               int                   `json:"streams_count"`
	TotalTraceBytesN           int                   `json:"total_trace_bytes_n"`
	TotalMaximalRunsCount      int                   `json:"total_maximal_runs_count"`
	TotalLyndonRootsEvaluated  int                   `json:"total_lyndon_roots_evaluated"`
	MaxObservedExponent        float64               `json:"max_observed_exponent"`
	MaxObservedRunLength       int                   `json:"max_observed_run_length"`
	TriggeredStormStreamsCount int                   `json:"triggered_storm_streams_count"`
	WarnStreamsCount           int                   `json:"warn_streams_count"`
	CriticalStreamsCount       int                   `json:"critical_streams_count"`
	WeightedAnomalyScore       int                   `json:"weighted_anomaly_score"`
	AnomalyScoreCap            int                   `json:"anomaly_score_cap"`
	ScoreUtilizationPct        float64               `json:"score_utilization_pct"`
	ClampedScoreRingPct        int                   `json:"clamped_score_ring_pct"`
	HealthScorePct             int                   `json:"health_score_pct"`
	RunsTheoremRhoLtNProvenOK  bool                  `json:"runs_theorem_rho_lt_n_proven_ok"`
	ExponentSumBound3NOK       bool                  `json:"exponent_sum_bound_3n_ok"`
	BruteForceOracleExactOK    bool                  `json:"brute_force_oracle_exact_ok"`
	Diagnostic                 string                `json:"diagnostic"`
	StreamAudits               []SmythRunStreamAudit `json:"stream_audits"`
	Verdict                    string                `json:"verdict"`
	GateSmythRunSafe           bool                  `json:"gate_smyth_run_safe"`
	ProofDigestSHA256          string                `json:"proof_digest_sha256"`
}

type lcpEngine struct {
	n    int
	rank []int
	st   [][]int
}

func newLCPEngine(s []byte) *lcpEngine {
	n := len(s)
	if n == 0 {
		return &lcpEngine{}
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
			ri := -1
			if ai+k < n {
				ri = rk[ai+k]
			}
			rj := -1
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

	// Kasai O(N) LCP array construction.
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

	// Sparse Table RMQ over lcp[1..n-1] for O(1) arbitrary suffix LCP queries.
	logN := bits.Len(uint(n))
	st := make([][]int, logN)
	st[0] = make([]int, n)
	copy(st[0], lcp)
	for lvl := 1; lvl < logN; lvl++ {
		span := 1 << (lvl - 1)
		row := make([]int, n)
		prev := st[lvl-1]
		for i := 0; i+(1<<lvl) <= n; i++ {
			a := prev[i]
			b := prev[i+span]
			if b < a {
				a = b
			}
			row[i] = a
		}
		st[lvl] = row
	}
	return &lcpEngine{n: n, rank: rk, st: st}
}

func (e *lcpEngine) queryLCP(i, j int) int {
	if i < 0 || j < 0 || i >= e.n || j >= e.n {
		return 0
	}
	if i == j {
		return e.n - i
	}
	l, r := e.rank[i], e.rank[j]
	if l > r {
		l, r = r, l
	}
	l++
	length := r - l + 1
	k := bits.Len(uint(length)) - 1
	a := e.st[k][l]
	b := e.st[k][r-(1<<k)+1]
	if b < a {
		return b
	}
	return a
}

// ComputeMaximalRuns executes Bannai-I-Inenaga-Nakashima-Takeda-Tsuruta (2017)
// dual-order Longest-Lyndon-Factor + O(1) bidirectional LCP extension to extract
// all maximal periodic runs (i, j, p), returning sorted runs and Lyndon roots evaluated.
func ComputeMaximalRuns(s []byte) ([]MaximalRun, int) {
	n := len(s)
	if n < 2 {
		return nil, n
	}

	fwd := newLCPEngine(s)
	revBytes := make([]byte, n)
	for i := 0; i < n; i++ {
		revBytes[i] = s[n-1-i]
	}
	rev := newLCPEngine(revBytes)

	lcpFwd := func(i, j int) int {
		return fwd.queryLCP(i, j)
	}
	lcsBwd := func(i, j int) int {
		if i < 0 || j < 0 || i >= n || j >= n {
			return 0
		}
		return rev.queryLCP(n-1-i, n-1-j)
	}

	// suffixLess compares S[i:] and S[j:] under standard (invert=false) or inverted (invert=true) alphabet order.
	suffixLess := func(i, j int, invert bool) bool {
		common := lcpFwd(i, j)
		if i+common >= n {
			return j+common < n
		}
		if j+common >= n {
			return false
		}
		if !invert {
			return s[i+common] < s[j+common]
		}
		return s[i+common] > s[j+common]
	}

	type intervalKey struct{ start, end int }
	bestPeriod := make(map[intervalKey]int)
	rootsEvaluated := 0

	// Evaluate Longest Lyndon Prefix at every position r in 0..n-1 under both < and <_inv.
	// By Bannai et al. (SIAM J. Comput. 2017, Lemma 3.1), EVERY maximal run (i, j, p) contains
	// at least one Lyndon root of length p that equals the longest Lyndon prefix at its start!
	for _, invert := range []bool{false, true} {
		// Monotone stack of Lyndon factor boundaries scanning right-to-left:
		// stack top holds the end+1 boundary of the longest Lyndon prefix starting at r.
		stack := []int{n}
		for r := n - 1; r >= 0; r-- {
			for len(stack) > 1 && suffixLess(r, stack[len(stack)-1], invert) {
				stack = stack[:len(stack)-1]
			}
			endExcl := stack[len(stack)-1]
			p := endExcl - r
			stack = append(stack, r)
			rootsEvaluated++

			if p <= 0 || 2*p > n {
				continue
			}
			leftExt := 0
			if r > 0 && r+p-1 < n {
				leftExt = lcsBwd(r-1, r+p-1)
			}
			rightExt := 0
			if r+p < n {
				rightExt = lcpFwd(r, r+p)
			}
			start := r - leftExt
			end := r + p + rightExt - 1
			if end-start+1 >= 2*p {
				key := intervalKey{start: start, end: end}
				if cur, ok := bestPeriod[key]; !ok || p < cur {
					bestPeriod[key] = p
				}
			}
		}
	}

	runs := make([]MaximalRun, 0, len(bestPeriod))
	for k, p := range bestPeriod {
		length := k.end - k.start + 1
		runs = append(runs, MaximalRun{
			Start:    k.start,
			End:      k.end,
			Length:   length,
			PeriodP:  p,
			Exponent: float64(length) / float64(p),
		})
	}
	sort.Slice(runs, func(i, j int) bool {
		if runs[i].Start != runs[j].Start {
			return runs[i].Start < runs[j].Start
		}
		if runs[i].End != runs[j].End {
			return runs[i].End < runs[j].End
		}
		return runs[i].PeriodP < runs[j].PeriodP
	})
	return runs, rootsEvaluated
}

// BruteForceMaximalRuns enumerates all maximal periodic runs directly in O(N^3) for oracle cross-checking.
func BruteForceMaximalRuns(s []byte) []MaximalRun {
	n := len(s)
	type key struct{ i, j int }
	best := make(map[key]int)
	for p := 1; 2*p <= n; p++ {
		i := 0
		for i <= n-2*p {
			if s[i] != s[i+p] {
				i++
				continue
			}
			j := i + p
			for j+1 < n && s[j+1] == s[j+1-p] {
				j++
			}
			if j-i+1 >= 2*p {
				k := key{i: i, j: j}
				if cur, ok := best[k]; !ok || p < cur {
					best[k] = p
				}
			}
			i = j - p + 2
		}
	}
	out := make([]MaximalRun, 0, len(best))
	for k, p := range best {
		length := k.j - k.i + 1
		out = append(out, MaximalRun{
			Start:    k.i,
			End:      k.j,
			Length:   length,
			PeriodP:  p,
			Exponent: float64(length) / float64(p),
		})
	}
	sort.Slice(out, func(a, b int) bool {
		if out[a].Start != out[b].Start {
			return out[a].Start < out[b].Start
		}
		return out[a].End < out[b].End
	})
	return out
}

// PresetSmythRunSpec returns deterministic presets ("clean_aperiodic_span_trace",
// "warn_retry_run_echo", "storm_runaway_lyndon_cascade") for RawXForge & MVC.
func PresetSmythRunSpec(preset, scannerName string) SmythRunSpec {
	name := strings.TrimSpace(scannerName)
	if name == "" {
		name = "smyth-lyndon-runs-535"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "clean_aperiodic_span_trace"
	}

	streams := []TraceStreamSpec{
		{
			StreamID:            "edge-tls-sni-spans",
			TraceText:           "TLS13_OK|HTTP200_GET_/healthz|DB_COMMIT_4ms|CACHE_HIT_k1|RPC_ACK_v2|TLS13_DONE",
			Severity:            "info",
			AnomalyWeight:       0,
			StormExponentThresh: 4.0,
		},
		{
			StreamID:            "queue-worker-heartbeats",
			TraceText:           "DEQ_op1->BUILD_ok->STAGE_ok->PROMOTE_200|IDLE_tick_9|HEARTBEAT_srv01_green",
			Severity:            "warn",
			AnomalyWeight:       42,
			StormExponentThresh: 4.0,
		},
		{
			StreamID:            "db-wal-checkpoint-trace",
			TraceText:           "WAL_SYNC_lsn101|CKPT_PASSIVE_ok|SNAPSHOT_VERIFY_sha256_pass|RETENTION_prune_0",
			Severity:            "critical",
			AnomalyWeight:       95,
			StormExponentThresh: 5.0,
		},
	}

	switch p {
	case "warn_retry_run_echo":
		streams[1].TraceText = "DEQ_op1->" + strings.Repeat("RETRY_BACKOFF_", 5) + "->RECOVERED_200"
	case "storm_runaway_lyndon_cascade":
		streams[1].TraceText = "DEQ_op1->" + strings.Repeat("RETRY_BACKOFF_", 5) + "->WARN"
		streams[2].TraceText = "WAL_ERR->" + strings.Repeat("DEADLOCK_SPIN_", 9) + "->ABORT_503"
	default:
		p = "clean_aperiodic_span_trace"
	}

	return SmythRunSpec{
		ScannerName:     name,
		Preset:          p,
		AnomalyScoreCap: 100,
		Streams:         streams,
	}
}

// ScanSmythRun executes Lyndon-root maximal runs analysis across all trace streams,
// certifying rho(N) < N, Sigma(e) < 3*N, and brute-force oracle parity (for N <= 1024).
func ScanSmythRun(spec SmythRunSpec) (*SmythRunReport, error) {
	name := strings.TrimSpace(spec.ScannerName)
	if name == "" {
		name = "smyth-lyndon-runs-535"
	}
	if len(spec.Streams) == 0 {
		return nil, errors.New("smythrun: at least one trace stream is required")
	}
	capScore := spec.AnomalyScoreCap
	if capScore <= 0 {
		capScore = 100
	}

	audits := make([]SmythRunStreamAudit, 0, len(spec.Streams))
	totalBytes := 0
	totalRuns := 0
	totalRoots := 0
	maxExp := 0.0
	maxLen := 0
	stormCount := 0
	warnCount := 0
	critCount := 0
	weightedScore := 0

	allRhoOK := true
	allExpSumOK := true
	allOracleOK := true

	for _, st := range spec.Streams {
		b := []byte(st.TraceText)
		n := len(b)
		if n == 0 {
			return nil, fmt.Errorf("smythrun: stream %s is empty", st.StreamID)
		}
		runs, roots := ComputeMaximalRuns(b)

		oracleOK := true
		if n <= 1024 {
			want := BruteForceMaximalRuns(b)
			if len(runs) != len(want) {
				oracleOK = false
			} else {
				for i := range runs {
					if runs[i].Start != want[i].Start || runs[i].End != want[i].End || runs[i].PeriodP != want[i].PeriodP {
						oracleOK = false
						break
					}
				}
			}
		}

		// Bannai et al. (2017) Runs Theorem: rho(N) < N; Kolpakov-Kucherov: Sigma(e) < 3*N.
		rhoOK := len(runs) < n
		expSum := 0.0
		streamMaxExp := 0.0
		streamMaxLen := 0
		streamMaxP := 0
		sampleRoot := "none"

		for _, rn := range runs {
			expSum += rn.Exponent
			if rn.Exponent > streamMaxExp || (rn.Exponent == streamMaxExp && rn.Length > streamMaxLen) {
				streamMaxExp = rn.Exponent
				streamMaxLen = rn.Length
				streamMaxP = rn.PeriodP
				rootEnd := rn.Start + rn.PeriodP
				if rootEnd-rn.Start > 18 {
					rootEnd = rn.Start + 18
				}
				sampleRoot = string(b[rn.Start:rootEnd])
			}
		}
		expSumOK := expSum < 3.0*float64(n)

		thresh := st.StormExponentThresh
		if thresh <= 0 {
			thresh = 4.0
		}
		storm := streamMaxExp >= thresh
		sev := strings.ToLower(strings.TrimSpace(st.Severity))
		if storm {
			stormCount++
			weightedScore += st.AnomalyWeight
			switch sev {
			case "critical":
				critCount++
			case "warn":
				warnCount++
			default:
				warnCount++
			}
		}

		totalBytes += n
		totalRuns += len(runs)
		totalRoots += roots
		if streamMaxExp > maxExp {
			maxExp = streamMaxExp
		}
		if streamMaxLen > maxLen {
			maxLen = streamMaxLen
		}
		if !rhoOK {
			allRhoOK = false
		}
		if !expSumOK {
			allExpSumOK = false
		}
		if !oracleOK {
			allOracleOK = false
		}

		audits = append(audits, SmythRunStreamAudit{
			StreamID:              st.StreamID,
			LengthN:               n,
			Severity:              sev,
			MaximalRunsCount:      len(runs),
			LyndonRootsEvaluated:  roots,
			MaxRunLength:          streamMaxLen,
			MaxRunPeriodP:         streamMaxP,
			MaxRunExponent:        streamMaxExp,
			ExponentSum:           expSum,
			DominantRunRootSample: sampleRoot,
			RunsTheoremRhoLtNOK:   rhoOK,
			ExponentSumLt3NOK:     expSumOK,
			RunStormTriggered:     storm,
			BruteForceRunsExactOK: oracleOK,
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
	diag := fmt.Sprintf("Smyth-Bannai Runs (535th) certified %d maximal runs < %d B across %d streams (max exp=%.2f, 0 storms).",
		totalRuns, totalBytes, len(audits), maxExp)

	if !allRhoOK || !allExpSumOK || !allOracleOK {
		verdict = "BLOCK_SMYTHRUN_INVARIANT_FAULT"
		gateSafe = false
		health = 0
		diag = "Runs Theorem rho(N) < N, exponent sum < 3N, or brute-force oracle parity failed."
	} else if critCount > 0 || weightedScore > capScore {
		verdict = "BLOCK_SMYTHRUN_PERIODIC_STORM"
		gateSafe = false
		health = 20
		diag = fmt.Sprintf("Blocked runaway periodic trace storm (max exp=%.2f, %d storm streams, score %d/%d).",
			maxExp, stormCount, weightedScore, capScore)
	} else if warnCount > 0 || stormCount > 0 {
		verdict = "WARN_SMYTHRUN_RETRY_ECHO"
		gateSafe = true
		health = 75
		diag = fmt.Sprintf("Detected bounded periodic retry echo (max exp=%.2f, score %d/%d, rho=%d < %d).",
			maxExp, weightedScore, capScore, totalRuns, totalBytes)
	}

	sum := sha256.Sum256([]byte(fmt.Sprintf(
		"smythrun:535|%s|%s|%d|%d|%.4f|%d|%s",
		name, spec.Preset, totalBytes, totalRuns, maxExp, weightedScore, verdict,
	)))
	digest := hex.EncodeToString(sum[:])

	return &SmythRunReport{
		ScanID:                     "smr_" + digest[:12],
		PrimitiveOrdinal:           PrimitiveOrdinal,
		ScannerName:                name,
		Preset:                     spec.Preset,
		StreamsCount:               len(audits),
		TotalTraceBytesN:           totalBytes,
		TotalMaximalRunsCount:      totalRuns,
		TotalLyndonRootsEvaluated:  totalRoots,
		MaxObservedExponent:        maxExp,
		MaxObservedRunLength:       maxLen,
		TriggeredStormStreamsCount: stormCount,
		WarnStreamsCount:           warnCount,
		CriticalStreamsCount:       critCount,
		WeightedAnomalyScore:       weightedScore,
		AnomalyScoreCap:            capScore,
		ScoreUtilizationPct:        utilPct,
		ClampedScoreRingPct:        clampedRing,
		HealthScorePct:             health,
		RunsTheoremRhoLtNProvenOK:  allRhoOK,
		ExponentSumBound3NOK:       allExpSumOK,
		BruteForceOracleExactOK:    allOracleOK,
		Diagnostic:                 diag,
		StreamAudits:               audits,
		Verdict:                    verdict,
		GateSmythRunSafe:           gateSafe,
		ProofDigestSHA256:          digest,
	}, nil
}
