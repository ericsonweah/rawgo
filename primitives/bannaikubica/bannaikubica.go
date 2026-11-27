// Package bannaikubica implements Bannai, I, Inenaga, Nakashima, Takeda &
// Tsuruta's Exact Lyndon-Tree & L-Root Runs Theorem (rho(N) < N) Certifier
// (563rd standalone RawGo primitive, zero external/sibling dependencies),
// grounded in H. Bannai, T. I, S. Inenaga, Y. Nakashima, M. Takeda & K. Tsuruta
// (SIAM Journal on Computing 46(5):1501-1514, 2017 — "The 'Runs' Theorem").
//
// Constructs explicit Chen-Fox-Lyndon standard-factorization Lyndon trees under
// both forward (<_0) and inverted (<_1) alphabet orders (certifying u <_alpha v
// and Lyndon primitivity at all internal split nodes), extracts longest Lyndon
// roots l_0[i], l_1[i], maps every maximal run r = (b, e, p) to an explicit
// witnessing L-root, and verifies rho(N) < N, sum(e_r) < 3*N, and 100% set
// equality against an independent brute-force periodicity oracle.
package bannaikubica

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
)

// PrimitiveOrdinal is the canonical RawGo registry ordinal for bannaikubica.
const PrimitiveOrdinal = 563

// LyndonTreeNode represents a node [Left .. Right) in the standard-factorization
// Lyndon tree of sentinel-prepended word ~w[0..N].
type LyndonTreeNode struct {
	Left      int `json:"left"`
	Right     int `json:"right"`
	SplitMid  int `json:"split_mid"` // -1 for leaf
	LeftChild int `json:"left_child"`
	RightCh   int `json:"right_child"`
}

// MaximalRun represents a maximal periodicity w[Start .. End] of minimal period Period
// together with its witnessing Bannai et al. (2017) Lyndon root [LRootStart .. LRootStart+Period-1].
type MaximalRun struct {
	Start      int     `json:"start"`
	End        int     `json:"end"`
	Period     int     `json:"period"`
	Length     int     `json:"length"`
	Exponent   float64 `json:"exponent"`
	LRootOrder int     `json:"lroot_order"` // 0 (<_0) or 1 (<_1)
	LRootStart int     `json:"lroot_start"`
}

// LyndonRunsCertificate holds the complete Bannai et al. (2017) proof for one word.
type LyndonRunsCertificate struct {
	LengthN                    int          `json:"length_n"`
	ForwardTreeNodes           int          `json:"forward_tree_nodes"`
	InvertedTreeNodes          int          `json:"inverted_tree_nodes"`
	DistinctLRootCandidates    int          `json:"distinct_lroot_candidates"`
	MaximalRunCount            int          `json:"maximal_run_count"`
	MaxExponent                float64      `json:"max_exponent"`
	SumOfExponents             float64      `json:"sum_of_exponents"`
	RunsLessThanNHolds         bool         `json:"runs_less_than_n_holds"`
	SumExponentsBelow3NHolds   bool         `json:"sum_exponents_below_3n_holds"`
	StandardFactorizationAllOK bool         `json:"standard_factorization_all_ok"`
	EveryRunHasLRootWitnessOK  bool         `json:"every_run_has_lroot_witness_ok"`
	OracleExactMatchOK         bool         `json:"oracle_exact_match_ok"`
	Runs                       []MaximalRun `json:"runs"`
}

// TraceStreamSpec configures one observability span trace word to audit.
type TraceStreamSpec struct {
	StreamID string `json:"stream_id"`
	Trace    string `json:"trace"`
	Severity string `json:"severity"` // "info", "warn", "critical"
	Weight   int    `json:"weight"`
}

// BannaiKubicaSpec configures a Bannai et al. (2017) Lyndon-tree runs scan.
type BannaiKubicaSpec struct {
	ScannerName     string            `json:"scanner_name"`
	Preset          string            `json:"preset"`
	AnomalyScoreCap int               `json:"anomaly_score_cap"`
	Streams         []TraceStreamSpec `json:"streams"`
}

// BannaiKubicaStreamAudit stores per-stream Lyndon-tree & runs theorem invariants.
type BannaiKubicaStreamAudit struct {
	StreamID                   string  `json:"stream_id"`
	LengthN                    int     `json:"length_n"`
	Severity                   string  `json:"severity"`
	LyndonTreeNodesTotal       int     `json:"lyndon_tree_nodes_total"`
	MaximalRunsCount           int     `json:"maximal_runs_count"`
	MaxExponentObserved        float64 `json:"max_exponent_observed"`
	SumOfExponents             float64 `json:"sum_of_exponents"`
	RunsLessThanNOK            bool    `json:"runs_less_than_n_ok"`
	StandardFactorizationAllOK bool    `json:"standard_factorization_all_ok"`
	EveryRunWitnessedOK        bool    `json:"every_run_witnessed_ok"`
	OracleExactMatchOK         bool    `json:"oracle_exact_match_ok"`
	PeriodicStormTriggered     bool    `json:"periodic_storm_triggered"`
}

// BannaiKubicaReport is the immutable SHA-256 certificate returned by ScanBannaiKubica.
type BannaiKubicaReport struct {
	ScanID                     string                    `json:"scan_id"`
	PrimitiveOrdinal           int                       `json:"primitive_ordinal"`
	ScannerName                string                    `json:"scanner_name"`
	Preset                     string                    `json:"preset"`
	StreamsCount               int                       `json:"streams_count"`
	TotalTraceBytesN           int                       `json:"total_trace_bytes_n"`
	TotalLyndonTreeNodes       int                       `json:"total_lyndon_tree_nodes"`
	TotalMaximalRunsCount      int                       `json:"total_maximal_runs_count"`
	MaxObservedExponent        float64                   `json:"max_observed_exponent"`
	TriggeredStormStreams      int                       `json:"triggered_storm_streams"`
	WarnStreamsCount           int                       `json:"warn_streams_count"`
	CriticalStreamsCount       int                       `json:"critical_streams_count"`
	WeightedAnomalyScore       int                       `json:"weighted_anomaly_score"`
	AnomalyScoreCap            int                       `json:"anomaly_score_cap"`
	ScoreUtilizationPct        float64                   `json:"score_utilization_pct"`
	ClampedScoreRingPct        int                       `json:"clamped_score_ring_pct"`
	RunsTheoremLessThanNAllOK  bool                      `json:"runs_theorem_less_than_n_all_ok"`
	LyndonTreeStdFactorAllOK   bool                      `json:"lyndon_tree_std_factor_all_ok"`
	EveryRunLRootWitnessAllOK  bool                      `json:"every_run_lroot_witness_all_ok"`
	BruteForceOracleExactAllOK bool                      `json:"brute_force_oracle_exact_all_ok"`
	HealthScorePct             int                       `json:"health_score_pct"`
	Diagnostic                 string                    `json:"diagnostic"`
	StreamAudits               []BannaiKubicaStreamAudit `json:"stream_audits"`
	Verdict                    string                    `json:"verdict"`
	GateBannaiKubicaSafe       bool                      `json:"gate_bannaikubica_safe"`
	ProofDigestSHA256          string                    `json:"proof_digest_sha256"`
}

func sliceLess(a, b []int) bool {
	minL := len(a)
	if len(b) < minL {
		minL = len(b)
	}
	for k := 0; k < minL; k++ {
		if a[k] != b[k] {
			return a[k] < b[k]
		}
	}
	return len(a) < len(b)
}

func isLyndonInt(w []int) bool {
	m := len(w)
	if m <= 1 {
		return m == 1
	}
	for i := 1; i < m; i++ {
		if !sliceLess(w, w[i:]) {
			return false
		}
	}
	return true
}

// buildStandardLyndonTree constructs the exact Chen-Fox-Lyndon standard-factorization
// binary tree on sentinel-prepended word wtilde[0..N] (which has unique minimum 0 at index 0)
// and verifies u < v and Lyndon primitivity at every internal node.
func buildStandardLyndonTree(s []byte, invert bool) ([]LyndonTreeNode, bool) {
	n := len(s)
	wtilde := make([]int, n+1)
	wtilde[0] = 0 // unique minimal sentinel ensures wtilde[0..n+1) is a Lyndon word
	for i := 0; i < n; i++ {
		if invert {
			wtilde[i+1] = 257 - int(s[i])
		} else {
			wtilde[i+1] = int(s[i]) + 1
		}
	}

	var nodes []LyndonTreeNode
	valid := true

	var build func(l, r int) int
	build = func(l, r int) int {
		idx := len(nodes)
		if r-l <= 1 {
			nodes = append(nodes, LyndonTreeNode{
				Left:      l,
				Right:     r,
				SplitMid:  -1,
				LeftChild: -1,
				RightCh:   -1,
			})
			return idx
		}
		// Standard factorization (Lothaire Prop. 5.1.3): v = wtilde[bestM:r] is the
		// lexicographically smallest proper nonempty suffix of Lyndon word wtilde[l:r].
		bestM := l + 1
		for m := l + 2; m < r; m++ {
			if sliceLess(wtilde[m:r], wtilde[bestM:r]) {
				bestM = m
			}
		}
		u := wtilde[l:bestM]
		v := wtilde[bestM:r]
		if !sliceLess(u, v) || !isLyndonInt(u) || !isLyndonInt(v) {
			valid = false
		}
		nodes = append(nodes, LyndonTreeNode{
			Left:     l,
			Right:    r,
			SplitMid: bestM,
		})
		lc := build(l, bestM)
		rc := build(bestM, r)
		nodes[idx].LeftChild = lc
		nodes[idx].RightCh = rc
		return idx
	}

	build(0, n+1)
	if len(nodes) != 2*(n+1)-1 {
		valid = false
	}
	return nodes, valid
}

func suffixLessBytes(s []byte, i, j int, invert bool) bool {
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
	llyn := make([]int, n)
	stack := []int{n}
	for i := n - 1; i >= 0; i-- {
		for len(stack) > 1 && suffixLessBytes(s, i, stack[len(stack)-1], invert) {
			stack = stack[:len(stack)-1]
		}
		llyn[i] = stack[len(stack)-1] - i
		stack = append(stack, i)
	}
	return llyn
}

// CertifyString runs Bannai et al.'s (2017) Lyndon-tree & L-root runs certifier on text.
func CertifyString(text string) LyndonRunsCertificate {
	s := []byte(text)
	n := len(s)
	if n == 0 {
		return LyndonRunsCertificate{
			RunsLessThanNHolds:         true,
			SumExponentsBelow3NHolds:   true,
			StandardFactorizationAllOK: true,
			EveryRunHasLRootWitnessOK:  true,
			OracleExactMatchOK:         true,
		}
	}

	fwdTree, fwdOK := buildStandardLyndonTree(s, false)
	invTree, invOK := buildStandardLyndonTree(s, true)

	l0 := longestLyndonPrefixes(s, false)
	l1 := longestLyndonPrefixes(s, true)

	type runKey struct{ b, e, p int }
	type lrootWitness struct {
		order int
		start int
	}
	seen := make(map[runKey]lrootWitness)
	candidates := 0

	harvest := func(llyn []int, order int) {
		for i := 0; i < n; i++ {
			p := llyn[i]
			if p <= 0 {
				continue
			}
			candidates++
			// Extend left and right with period p
			b := i
			for b > 0 && b-1+p < n && s[b-1] == s[b-1+p] {
				b--
			}
			e := i + p - 1
			for e+1 < n && s[e+1] == s[e+1-p] {
				e++
			}
			if e-b+1 < 2*p {
				continue
			}
			// Verify minimal period p (primitivity of w[b..b+p-1])
			prim := true
			for d := 1; d < p; d++ {
				if p%d != 0 {
					continue
				}
				perOK := true
				for k := 0; k < p-d; k++ {
					if s[b+k] != s[b+k+d] {
						perOK = false
						break
					}
				}
				if perOK {
					prim = false
					break
				}
			}
			if !prim {
				continue
			}
			rk := runKey{b: b, e: e, p: p}
			if prev, exists := seen[rk]; !exists || (i > 0 && prev.start == 0) {
				seen[rk] = lrootWitness{order: order, start: i}
			}
		}
	}
	harvest(l0, 0)
	harvest(l1, 1)

	runs := make([]MaximalRun, 0, len(seen))
	sumExp := 0.0
	maxExp := 0.0
	witnessOK := true

	for rk, wit := range seen {
		ln := rk.e - rk.b + 1
		exp := float64(ln) / float64(rk.p)
		sumExp += exp
		if exp > maxExp {
			maxExp = exp
		}
		// Verify wit actually lies inside [b .. e-p+1] and matches l_alpha[wit.start] == p
		var lTab []int
		if wit.order == 0 {
			lTab = l0
		} else {
			lTab = l1
		}
		if wit.start < rk.b || wit.start+rk.p-1 > rk.e || lTab[wit.start] != rk.p {
			witnessOK = false
		}
		runs = append(runs, MaximalRun{
			Start:      rk.b,
			End:        rk.e,
			Period:     rk.p,
			Length:     ln,
			Exponent:   math.Round(exp*10000) / 10000,
			LRootOrder: wit.order,
			LRootStart: wit.start,
		})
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

	// Independent brute-force maximal-run oracle
	oracle := make(map[runKey]struct{})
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
			if e-b+1 >= 2*p {
				prim := true
				for d := 1; d < p; d++ {
					perOK := true
					for k := b; k+d <= e; k++ {
						if s[k] != s[k+d] {
							perOK = false
							break
						}
					}
					if perOK {
						prim = false
						break
					}
				}
				if prim {
					oracle[runKey{b: b, e: e, p: p}] = struct{}{}
				}
			}
		}
	}

	oracleExact := len(oracle) == len(seen)
	if oracleExact {
		for rk := range oracle {
			if _, ok := seen[rk]; !ok {
				oracleExact = false
				break
			}
		}
	}

	return LyndonRunsCertificate{
		LengthN:                    n,
		ForwardTreeNodes:           len(fwdTree),
		InvertedTreeNodes:          len(invTree),
		DistinctLRootCandidates:    candidates,
		MaximalRunCount:            len(runs),
		MaxExponent:                math.Round(maxExp*10000) / 10000,
		SumOfExponents:             math.Round(sumExp*10000) / 10000,
		RunsLessThanNHolds:         len(runs) < n,
		SumExponentsBelow3NHolds:   sumExp < 3.0*float64(n),
		StandardFactorizationAllOK: fwdOK && invOK,
		EveryRunHasLRootWitnessOK:  witnessOK && oracleExact,
		OracleExactMatchOK:         oracleExact,
		Runs:                       runs,
	}
}

// PresetBannaiKubicaSpec returns canonical observability span trace presets for bannaikubica (563rd).
func PresetBannaiKubicaSpec(preset, scannerName string) BannaiKubicaSpec {
	name := strings.TrimSpace(scannerName)
	if name == "" {
		name = "bannaikubica-runs-563"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "clean_lyndon_tree_runs_traces"
	}

	switch p {
	case "warn_lyndon_tree_retry_oscillation":
		return BannaiKubicaSpec{
			ScannerName:     name,
			Preset:          p,
			AnomalyScoreCap: 100,
			Streams: []TraceStreamSpec{
				{StreamID: "edge_gateway_spans", Trace: "abcacbabcbacabcacbcabcbac", Severity: "info", Weight: 15},
				{StreamID: "queue_retry_oscillation", Trace: "xyz" + strings.Repeat("ab", 3) + "pqrst", Severity: "warn", Weight: 55},
			},
		}
	case "storm_lyndon_tree_run_cascade":
		return BannaiKubicaSpec{
			ScannerName:     name,
			Preset:          p,
			AnomalyScoreCap: 100,
			Streams: []TraceStreamSpec{
				{StreamID: "rpc_retry_avalanche", Trace: strings.Repeat("abc", 6), Severity: "critical", Weight: 85},
				{StreamID: "fibonacci_cascade_spans", Trace: "abaababaabaababaababa", Severity: "critical", Weight: 65},
			},
		}
	default:
		// Square-free ternary Thue-Morse / Hall-Thue trace words (zero runs!)
		return BannaiKubicaSpec{
			ScannerName:     name,
			Preset:          "clean_lyndon_tree_runs_traces",
			AnomalyScoreCap: 100,
			Streams: []TraceStreamSpec{
				{StreamID: "http_ingress_spans", Trace: "abcacbabcbacabcacbcabcbac", Severity: "info", Weight: 20},
				{StreamID: "worker_dispatch_spans", Trace: "cabcbacbcacbacabcbabcacba", Severity: "info", Weight: 20},
			},
		}
	}
}

// ScanBannaiKubica audits observability trace streams using Bannai et al.'s (2017)
// Lyndon-tree runs certifier and returns a SHA-256 signed report.
func ScanBannaiKubica(spec BannaiKubicaSpec) (*BannaiKubicaReport, error) {
	name := strings.TrimSpace(spec.ScannerName)
	if name == "" {
		return nil, errors.New("bannaikubica: scanner_name is required")
	}
	if len(spec.Streams) == 0 {
		return nil, errors.New("bannaikubica: at least one trace stream required")
	}
	capScore := spec.AnomalyScoreCap
	if capScore <= 0 {
		capScore = 100
	}

	audits := make([]BannaiKubicaStreamAudit, 0, len(spec.Streams))
	totalBytes := 0
	totalTreeNodes := 0
	totalRuns := 0
	maxExp := 0.0
	stormStreams := 0
	warnCount := 0
	critCount := 0
	score := 0

	allRunsLtN := true
	allStdFactor := true
	allWitness := true
	allOracle := true

	for _, st := range spec.Streams {
		if len(st.Trace) == 0 {
			return nil, errors.New("bannaikubica: stream trace must be non-empty")
		}
		cert := CertifyString(st.Trace)
		totalBytes += cert.LengthN
		treeNodes := cert.ForwardTreeNodes + cert.InvertedTreeNodes
		totalTreeNodes += treeNodes
		totalRuns += cert.MaximalRunCount
		if cert.MaxExponent > maxExp {
			maxExp = cert.MaxExponent
		}
		if !cert.RunsLessThanNHolds || !cert.SumExponentsBelow3NHolds {
			allRunsLtN = false
		}
		if !cert.StandardFactorizationAllOK {
			allStdFactor = false
		}
		if !cert.EveryRunHasLRootWitnessOK {
			allWitness = false
		}
		if !cert.OracleExactMatchOK {
			allOracle = false
		}

		sev := strings.ToLower(strings.TrimSpace(st.Severity))
		storm := cert.MaxExponent >= 3.5
		if cert.MaximalRunCount > 0 {
			if storm {
				stormStreams++
			}
			switch sev {
			case "critical":
				critCount++
				score += st.Weight
			case "warn":
				warnCount++
				score += st.Weight
			}
		}

		audits = append(audits, BannaiKubicaStreamAudit{
			StreamID:                   st.StreamID,
			LengthN:                    cert.LengthN,
			Severity:                   sev,
			LyndonTreeNodesTotal:       treeNodes,
			MaximalRunsCount:           cert.MaximalRunCount,
			MaxExponentObserved:        cert.MaxExponent,
			SumOfExponents:             cert.SumOfExponents,
			RunsLessThanNOK:            cert.RunsLessThanNHolds,
			StandardFactorizationAllOK: cert.StandardFactorizationAllOK,
			EveryRunWitnessedOK:        cert.EveryRunHasLRootWitnessOK,
			OracleExactMatchOK:         cert.OracleExactMatchOK,
			PeriodicStormTriggered:     storm,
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
	gateSafe := true
	health := 100
	diag := fmt.Sprintf("Bannai-I-Inenaga-Nakashima-Takeda-Tsuruta Lyndon trees (%d nodes) certified rho(N)=%d < N=%d",
		totalTreeNodes, totalRuns, totalBytes)

	switch {
	case !allRunsLtN || !allStdFactor || !allWitness || !allOracle:
		verdict = "BLOCK_BANNAIKUBICA_THEOREM_FAULT"
		gateSafe = false
		health = 0
		diag = "Lyndon-tree standard factorization or rho(N) < N invariant failed"
	case critCount > 0 || stormStreams > 0 || score > capScore:
		verdict = "BLOCK_BANNAIKUBICA_LYNDON_STORM"
		gateSafe = false
		health = 20
		diag = fmt.Sprintf("Blocked %d periodic Lyndon-run cascade stream(s) (maxExp=%.2f, score=%d/%d)", stormStreams, maxExp, score, capScore)
	case warnCount > 0:
		verdict = "WARN_BANNAIKUBICA_LYNDON_DRIFT"
		gateSafe = true
		health = 75
		diag = fmt.Sprintf("Observed %d bounded Lyndon-root retry oscillation stream(s) (maxExp=%.2f)", warnCount, maxExp)
	}

	h := sha256.New()
	_, _ = fmt.Fprintf(h, "bannaikubica:%d:%s:%s:%d:%d:%d:%s:%v",
		PrimitiveOrdinal, name, spec.Preset, totalBytes, totalTreeNodes, totalRuns, verdict, gateSafe)
	digest := hex.EncodeToString(h.Sum(nil))

	return &BannaiKubicaReport{
		ScanID:                     "bnk_" + digest[:16],
		PrimitiveOrdinal:           PrimitiveOrdinal,
		ScannerName:                name,
		Preset:                     spec.Preset,
		StreamsCount:               len(audits),
		TotalTraceBytesN:           totalBytes,
		TotalLyndonTreeNodes:       totalTreeNodes,
		TotalMaximalRunsCount:      totalRuns,
		MaxObservedExponent:        maxExp,
		TriggeredStormStreams:      stormStreams,
		WarnStreamsCount:           warnCount,
		CriticalStreamsCount:       critCount,
		WeightedAnomalyScore:       score,
		AnomalyScoreCap:            capScore,
		ScoreUtilizationPct:        utilPct,
		ClampedScoreRingPct:        ringPct,
		RunsTheoremLessThanNAllOK:  allRunsLtN,
		LyndonTreeStdFactorAllOK:   allStdFactor,
		EveryRunLRootWitnessAllOK:  allWitness,
		BruteForceOracleExactAllOK: allOracle,
		HealthScorePct:             health,
		Diagnostic:                 diag,
		StreamAudits:               audits,
		Verdict:                    verdict,
		GateBannaiKubicaSafe:       gateSafe,
		ProofDigestSHA256:          digest,
	}, nil
}
