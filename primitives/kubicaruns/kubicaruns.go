// Package kubicaruns implements M. Kubica, J. Radoszewski, W. Rytter & T. Waleń
// (Inf. Process. Lett. 113(12):430-433, 2013) / Crochemore-Iliopoulos-Kubica-Radoszewski-Rytter-Waleń
// & Bannai-I-Inenaga-Nakashima-Takeda-Tsuruta (SIAM J. Comput. 46(2):570-589, 2017)
// Linear-Time Dual Lyndon-Root Tree (L_< union L_>) & Fraenkel-Simpson Distinct
// Primitively-Rooted Squares (< 2N) Span Factorizer (579th standalone RawGo primitive).
//
// Zero external or sibling RawGo dependencies.
package kubicaruns

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
)

// PrimitiveOrdinal marks kubicaruns as the 579th standalone RawGo primitive.
const PrimitiveOrdinal = 579

// ErrInvalidRunsSpec is returned when a trace specification is malformed.
var ErrInvalidRunsSpec = errors.New("kubicaruns: invalid Lyndon-runs trace specification")

// TraceStream configures a symbolic observability span sequence.
type TraceStream struct {
	StreamID string `json:"stream_id"`
	Symbols  string `json:"symbols"`
	Severity string `json:"severity"` // "info", "warn", "critical"
	Weight   int    `json:"weight"`
}

// KubicaRunsSpec configures a Wave 89 (579th) Dual Lyndon-Root & Distinct-Squares scan.
type KubicaRunsSpec struct {
	ScannerName     string        `json:"scanner_name"`
	Preset          string        `json:"preset"`
	AnomalyScoreCap int           `json:"anomaly_score_cap"`
	Streams         []TraceStream `json:"streams"`
}

// KubicaStreamAudit records per-stream Dual Lyndon-Root, Bannai rho(N) < N, and Fraenkel-Simpson sigma(N) < 2N invariants.
type KubicaStreamAudit struct {
	StreamID                        string  `json:"stream_id"`
	LengthN                         int     `json:"length_n"`
	Severity                        string  `json:"severity"`
	LyndonRootsEvaluated            int     `json:"lyndon_roots_evaluated"`
	MaximalRunsCount                int     `json:"maximal_runs_count"`
	DistinctPrimitiveSquares        int     `json:"distinct_primitive_squares"`
	MaxRunExponent                  float64 `json:"max_run_exponent"`
	RunsLessThanNOK                 bool    `json:"runs_less_than_n_ok"`
	DistinctSquaresLessThanTwoNOK   bool    `json:"distinct_squares_less_than_two_n_ok"`
	LyndonTreeCoversAllOracleRunsOK bool    `json:"lyndon_tree_covers_all_oracle_runs_ok"`
	SquareStormTriggered            bool    `json:"square_storm_triggered"`
}

// KubicaRunsReport summarizes a certified Wave 89 (579th) Dual Lyndon-Root & Distinct-Squares scan.
type KubicaRunsReport struct {
	ScanID                         string              `json:"scan_id"`
	PrimitiveOrdinal               int                 `json:"primitive_ordinal"`
	ScannerName                    string              `json:"scanner_name"`
	Preset                         string              `json:"preset"`
	StreamsCount                   int                 `json:"streams_count"`
	TotalTraceBytesN               int                 `json:"total_trace_bytes_n"`
	TotalLyndonRootsEvaluated      int                 `json:"total_lyndon_roots_evaluated"`
	TotalMaximalRuns               int                 `json:"total_maximal_runs"`
	TotalDistinctPrimitiveSquares  int                 `json:"total_distinct_primitive_squares"`
	MaxObservedExponent            float64             `json:"max_observed_exponent"`
	TriggeredStormStreams          int                 `json:"triggered_storm_streams"`
	WarnStreamsCount               int                 `json:"warn_streams_count"`
	CriticalStreamsCount           int                 `json:"critical_streams_count"`
	WeightedAnomalyScore           int                 `json:"weighted_anomaly_score"`
	AnomalyScoreCap                int                 `json:"anomaly_score_cap"`
	ScoreUtilizationPct            float64             `json:"score_utilization_pct"`
	ClampedScoreRingPct            int                 `json:"clamped_score_ring_pct"`
	HealthScorePct                 int                 `json:"health_score_pct"`
	RunsLessThanNAllOK             bool                `json:"runs_less_than_n_all_ok"`
	SquaresLessThanTwoNAllOK       bool                `json:"squares_less_than_two_n_all_ok"`
	LyndonOracleExactAllOK         bool                `json:"lyndon_oracle_exact_all_ok"`
	Diagnostic                     string              `json:"diagnostic"`
	StreamAudits                   []KubicaStreamAudit `json:"stream_audits"`
	Verdict                        string              `json:"verdict"`
	GateKubicaRunsSafe             bool                `json:"gate_kubica_runs_safe"`
	ProofDigestSHA256              string              `json:"proof_digest_sha256"`
}

type runInterval struct {
	l int
	r int
	p int
}

func lceForward(s []byte, i, j int) int {
	n := len(s)
	k := 0
	for i+k < n && j+k < n && s[i+k] == s[j+k] {
		k++
	}
	return k
}

func lceBackward(s []byte, i, j int) int {
	k := 0
	for i-k >= 0 && j-k >= 0 && s[i-k] == s[j-k] {
		k++
	}
	return k
}

// computeLongestLyndonRight computes for every start index i in [0..n-1] the exclusive end
// index lyn[i] > i of the longest Lyndon word starting at i under standard (<) or inverted (>) order,
// using the O(N) right-to-left monotone Lyndon stack (Bannai et al., SIAM J. Comput. 2017).
func computeLongestLyndonRight(s []byte, invert bool) []int {
	n := len(s)
	lyn := make([]int, n)
	type stackItem struct {
		idx int
		end int
	}
	stack := make([]stackItem, 0, n)

	lexLess := func(i, j int) bool {
		k := lceForward(s, i, j)
		if i+k >= n || j+k >= n {
			return (n - i) < (n - j)
		}
		if invert {
			return s[i+k] > s[j+k]
		}
		return s[i+k] < s[j+k]
	}

	for i := n - 1; i >= 0; i-- {
		end := i + 1
		for len(stack) > 0 && lexLess(i, stack[len(stack)-1].idx) {
			end = stack[len(stack)-1].end
			stack = stack[:len(stack)-1]
		}
		lyn[i] = end
		stack = append(stack, stackItem{idx: i, end: end})
	}
	return lyn
}

func isPrimitiveWord(u []byte) bool {
	m := len(u)
	if m == 0 {
		return false
	}
	for d := 1; d <= m/2; d++ {
		if m%d != 0 {
			continue
		}
		rep := true
		for i := d; i < m; i++ {
			if u[i] != u[i-d] {
				rep = false
				break
			}
		}
		if rep {
			return false
		}
	}
	return true
}

// factorizeLyndonRuns discovers all maximal primitively-rooted runs via the Dual Lyndon-Root
// trees L_< and L_> (2*N candidate Lyndon intervals total) and extracts all distinct
// primitively-rooted squares u^2 occurring in s.
func factorizeLyndonRuns(s []byte) ([]runInterval, int, int) {
	n := len(s)
	if n < 2 {
		return nil, 2 * n, 0
	}

	lynStd := computeLongestLyndonRight(s, false)
	lynInv := computeLongestLyndonRight(s, true)

	seen := make(map[[2]int]int)
	processTree := func(lyn []int) {
		for i := 0; i < n; i++ {
			j := lyn[i] - 1 // inclusive end of Lyndon root s[i..j]
			p := j - i + 1
			l1 := lceBackward(s, i-1, j)
			l2 := lceForward(s, i, j+1)
			start := i - l1
			end := j + l2
			if end-start+1 >= 2*p {
				key := [2]int{start, end}
				if oldP, ok := seen[key]; !ok || p < oldP {
					seen[key] = p
				}
			}
		}
	}
	processTree(lynStd)
	processTree(lynInv)

	runs := make([]runInterval, 0, len(seen))
	distinctSquares := make(map[string]struct{})
	for bounds, p := range seen {
		l, r := bounds[0], bounds[1]
		if !isPrimitiveWord(s[l : l+p]) {
			continue
		}
		runs = append(runs, runInterval{l: l, r: r, p: p})
		// Enumerate all primitively-rooted squares of period p generated inside this run [l..r]
		for sqStart := l; sqStart+2*p-1 <= r; sqStart++ {
			distinctSquares[string(s[sqStart:sqStart+2*p])] = struct{}{}
		}
	}
	sort.Slice(runs, func(a, b int) bool {
		if runs[a].l != runs[b].l {
			return runs[a].l < runs[b].l
		}
		if runs[a].r != runs[b].r {
			return runs[a].r < runs[b].r
		}
		return runs[a].p < runs[b].p
	})
	return runs, 2 * n, len(distinctSquares)
}

func bruteForceRunsAndSquaresOracle(s []byte) ([]runInterval, int) {
	n := len(s)
	var runs []runInterval
	squares := make(map[string]struct{})

	for p := 1; 2*p <= n; p++ {
		for l := 0; l+2*p <= n; l++ {
			if l > 0 && s[l-1] == s[l-1+p] {
				continue // not left-maximal
			}
			r := l + p - 1
			for r+1 < n && s[r+1] == s[r+1-p] {
				r++
			}
			if r-l+1 >= 2*p && isPrimitiveWord(s[l:l+p]) {
				runs = append(runs, runInterval{l: l, r: r, p: p})
			}
		}
		for pos := 0; pos+2*p <= n; pos++ {
			ok := true
			for k := 0; k < p; k++ {
				if s[pos+k] != s[pos+p+k] {
					ok = false
					break
				}
			}
			if ok && isPrimitiveWord(s[pos:pos+p]) {
				squares[string(s[pos:pos+2*p])] = struct{}{}
			}
		}
	}

	// Keep minimal period per [l, r]
	best := make(map[[2]int]int)
	for _, rn := range runs {
		key := [2]int{rn.l, rn.r}
		if cur, ok := best[key]; !ok || rn.p < cur {
			best[key] = rn.p
		}
	}
	dedup := make([]runInterval, 0, len(best))
	for bounds, p := range best {
		dedup = append(dedup, runInterval{l: bounds[0], r: bounds[1], p: p})
	}
	sort.Slice(dedup, func(a, b int) bool {
		if dedup[a].l != dedup[b].l {
			return dedup[a].l < dedup[b].l
		}
		if dedup[a].r != dedup[b].r {
			return dedup[a].r < dedup[b].r
		}
		return dedup[a].p < dedup[b].p
	})
	return dedup, len(squares)
}

func equalRuns(a, b []runInterval) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// PresetKubicaRunsSpec returns canonical deterministic presets for Wave 89 (579th).
func PresetKubicaRunsSpec(preset, scannerName string) KubicaRunsSpec {
	name := strings.TrimSpace(scannerName)
	if name == "" {
		name = "kubicaruns-v93"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "clean_kubica_lyndon_squares_traces"
	}

	switch p {
	case "adversarial_kubica_lyndon_square_storm":
		return KubicaRunsSpec{
			ScannerName:     name,
			Preset:          p,
			AnomalyScoreCap: 85,
			Streams: []TraceStream{
				{StreamID: "otel_retry_loop", Symbols: "abaababaabaababaababaabaab", Severity: "critical", Weight: 55},
				{StreamID: "grpc_mux_oscillation", Symbols: "xyzxyzxyzxyzxyzxyz", Severity: "critical", Weight: 50},
				{StreamID: "edge_keepalive", Symbols: "abcdefghijklmno", Severity: "info", Weight: 5},
			},
		}
	case "degraded_kubica_lyndon_mild_squares":
		return KubicaRunsSpec{
			ScannerName:     name,
			Preset:          p,
			AnomalyScoreCap: 85,
			Streams: []TraceStream{
				{StreamID: "otel_poll_cadence", Symbols: "abacababacabde", Severity: "warn", Weight: 30},
				{StreamID: "rpc_heartbeat", Symbols: "pqrstuvwxpqrst", Severity: "info", Weight: 10},
			},
		}
	default:
		p = "clean_kubica_lyndon_squares_traces"
		return KubicaRunsSpec{
			ScannerName:     name,
			Preset:          p,
			AnomalyScoreCap: 85,
			Streams: []TraceStream{
				{StreamID: "ingress_trace_a", Symbols: "abcdefg_hijklmn_opqrstu", Severity: "info", Weight: 10},
				{StreamID: "worker_span_b", Symbols: "v1_stage_verify_promote_ok", Severity: "info", Weight: 10},
				{StreamID: "vault_audit_c", Symbols: "seal_kdf_gcm_commit_done", Severity: "info", Weight: 10},
			},
		}
	}
}

// ScanKubicaRuns executes Wave 89 (579th) Dual Lyndon-Root & Fraenkel-Simpson Distinct-Squares certification.
func ScanKubicaRuns(spec KubicaRunsSpec) (*KubicaRunsReport, error) {
	name := strings.TrimSpace(spec.ScannerName)
	if name == "" {
		name = "kubicaruns-v93"
	}
	if len(spec.Streams) == 0 || spec.AnomalyScoreCap <= 0 {
		return nil, ErrInvalidRunsSpec
	}

	var (
		audits          = make([]KubicaStreamAudit, 0, len(spec.Streams))
		totalN          int
		totalLyndonEval int
		totalRuns       int
		totalSquares    int
		maxExp          float64
		stormStreams    int
		warnStreams     int
		critStreams     int
		anomalyScore    int
		runsBoundAllOK  = true
		sqBoundAllOK    = true
		oracleAllOK     = true
	)

	for _, st := range spec.Streams {
		raw := []byte(st.Symbols)
		if len(raw) < 2 {
			return nil, ErrInvalidRunsSpec
		}
		runs, lyndonEval, sqCnt := factorizeLyndonRuns(raw)
		oracleRuns, oracleSq := bruteForceRunsAndSquaresOracle(raw)

		streamMaxExp := 1.0
		for _, rn := range runs {
			exp := float64(rn.r-rn.l+1) / float64(rn.p)
			if exp > streamMaxExp {
				streamMaxExp = exp
			}
		}
		streamMaxExp = math.Round(streamMaxExp*1000) / 1000
		if streamMaxExp > maxExp {
			maxExp = streamMaxExp
		}

		n := len(raw)
		runsOK := len(runs) < n
		sqOK := sqCnt < 2*n
		orcOK := equalRuns(runs, oracleRuns) && sqCnt == oracleSq

		if !runsOK {
			runsBoundAllOK = false
		}
		if !sqOK {
			sqBoundAllOK = false
		}
		if !orcOK {
			oracleAllOK = false
		}

		storm := streamMaxExp >= 3.0 || sqCnt >= 6
		sev := strings.ToLower(strings.TrimSpace(st.Severity))
		if storm {
			stormStreams++
			if sev == "critical" {
				critStreams++
				anomalyScore += st.Weight
			} else {
				warnStreams++
				anomalyScore += st.Weight / 2
			}
		} else if len(runs) > 0 && sev == "warn" {
			warnStreams++
			anomalyScore += st.Weight
		}

		totalN += n
		totalLyndonEval += lyndonEval
		totalRuns += len(runs)
		totalSquares += sqCnt

		audits = append(audits, KubicaStreamAudit{
			StreamID:                        st.StreamID,
			LengthN:                         n,
			Severity:                        st.Severity,
			LyndonRootsEvaluated:            lyndonEval,
			MaximalRunsCount:                len(runs),
			DistinctPrimitiveSquares:        sqCnt,
			MaxRunExponent:                  streamMaxExp,
			RunsLessThanNOK:                 runsOK,
			DistinctSquaresLessThanTwoNOK:   sqOK,
			LyndonTreeCoversAllOracleRunsOK: orcOK,
			SquareStormTriggered:            storm,
		})
	}

	utilPct := math.Round((float64(anomalyScore)/float64(spec.AnomalyScoreCap))*10000) / 100
	clampedRing := int(math.Round(math.Min(100, math.Max(0, utilPct))))

	verdict := "CLEAN"
	gateSafe := false
	health := 100
	var diag string
	if !runsBoundAllOK || !sqBoundAllOK || !oracleAllOK || critStreams > 0 || anomalyScore > spec.AnomalyScoreCap {
		verdict = "SQUARE_STORM_BREACH"
		gateSafe = false
		health = max(15, 100-min(85, anomalyScore))
		diag = fmt.Sprintf("KubicaRuns(579th) square-storm breach on %s: storms=%d squares=%d maxExp=%.2f score=%d/%d",
			name, stormStreams, totalSquares, maxExp, anomalyScore, spec.AnomalyScoreCap)
	} else if warnStreams > 0 {
		verdict = "MILD_LYNDON_SQUARES"
		gateSafe = true
		health = max(72, 100-anomalyScore)
		diag = fmt.Sprintf("KubicaRuns(579th) mild Lyndon squares on %s: runs=%d squares=%d score=%d/%d (rho(N)<N & sigma(N)<2N)",
			name, totalRuns, totalSquares, anomalyScore, spec.AnomalyScoreCap)
	} else {
		verdict = "CLEAN"
		gateSafe = true
		health = 100
		diag = fmt.Sprintf("KubicaRuns(579th) certified %d streams (%dB): lyndonRoots=%d runs=%d squares=%d (rho(N)<N & sigma(N)<2N)",
			len(spec.Streams), totalN, totalLyndonEval, totalRuns, totalSquares)
	}

	canon := fmt.Sprintf("kubicaruns:579|%s|%s|%d|%d|%d|%d|%d|%v|%v|%v|%s",
		name, spec.Preset, totalN, totalLyndonEval, totalRuns, totalSquares, anomalyScore,
		runsBoundAllOK, sqBoundAllOK, oracleAllOK, verdict)
	sum := sha256.Sum256([]byte(canon))
	digest := hex.EncodeToString(sum[:])

	return &KubicaRunsReport{
		ScanID:                        "kbr_" + digest[:12],
		PrimitiveOrdinal:              PrimitiveOrdinal,
		ScannerName:                   name,
		Preset:                        spec.Preset,
		StreamsCount:                  len(spec.Streams),
		TotalTraceBytesN:              totalN,
		TotalLyndonRootsEvaluated:     totalLyndonEval,
		TotalMaximalRuns:              totalRuns,
		TotalDistinctPrimitiveSquares: totalSquares,
		MaxObservedExponent:           maxExp,
		TriggeredStormStreams:         stormStreams,
		WarnStreamsCount:              warnStreams,
		CriticalStreamsCount:          critStreams,
		WeightedAnomalyScore:          anomalyScore,
		AnomalyScoreCap:               spec.AnomalyScoreCap,
		ScoreUtilizationPct:           utilPct,
		ClampedScoreRingPct:           clampedRing,
		HealthScorePct:                health,
		RunsLessThanNAllOK:            runsBoundAllOK,
		SquaresLessThanTwoNAllOK:      sqBoundAllOK,
		LyndonOracleExactAllOK:        oracleAllOK,
		Diagnostic:                    diag,
		StreamAudits:                  audits,
		Verdict:                       verdict,
		GateKubicaRunsSafe:            gateSafe,
		ProofDigestSHA256:             digest,
	}, nil
}
