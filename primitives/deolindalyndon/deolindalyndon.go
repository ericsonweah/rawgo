// Package deolindalyndon implements a Standard Right-Lyndon Tree, Duval
// Chen-Fox-Lyndon Factorization, and Subword-Run Structural Certifier (543rd
// standalone RawGo primitive, zero external/sibling dependencies), grounded in
// H. Bannai, T. I, S. Inenaga, Y. Nakashima, M. Takeda & K. Tsuruta (SIAM J.
// Comput. 46(5):1501-1514, 2017 — "The 'Runs' Theorem"), M. Crochemore et al.
// (Journal of Discrete Algorithms 26:49-58, 2014), and M. Lothaire
// (Combinatorics on Words, Ch. 5).
package deolindalyndon

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
)

// PrimitiveOrdinal is the canonical RawGo registry ordinal for deolindalyndon.
const PrimitiveOrdinal = 543

// TraceStreamSpec defines a single telemetry trace word to factorize and certify.
type TraceStreamSpec struct {
	StreamID string `json:"stream_id"`
	Trace    string `json:"trace"`
	Severity string `json:"severity"` // "info", "warn", "critical"
	Weight   int    `json:"weight"`
}

// DeolindaLyndonSpec configures a Lyndon-tree and subword-run structural scan.
type DeolindaLyndonSpec struct {
	ScannerName     string            `json:"scanner_name"`
	Preset          string            `json:"preset"`
	AnomalyScoreCap int               `json:"anomaly_score_cap"`
	Streams         []TraceStreamSpec `json:"streams"`
}

// MaximalRun represents a maximal periodic run [Start..End] (inclusive) of minimal period Period.
type MaximalRun struct {
	Start  int `json:"start"`
	End    int `json:"end"`
	Period int `json:"period"`
}

// DeolindaLyndonStreamAudit captures per-stream CFL, Standard Right Split, and Lyndon-Run invariants.
type DeolindaLyndonStreamAudit struct {
	StreamID                  string  `json:"stream_id"`
	LengthN                   int     `json:"length_n"`
	Severity                  string  `json:"severity"`
	CFLFactorsCount           int     `json:"cfl_factors_count"`
	LyndonTreeNodesCount      int     `json:"lyndon_tree_nodes_count"`
	StandardRightSplitsCount  int     `json:"standard_right_splits_count"`
	MaximalRunsCount          int     `json:"maximal_runs_count"`
	MaxRunExponent            float64 `json:"max_run_exponent"`
	CFLFactorizationValidOK   bool    `json:"cfl_factorization_valid_ok"`
	StandardRightSplitValidOK bool    `json:"standard_right_split_valid_ok"`
	RunsLessThanNOK           bool    `json:"runs_less_than_n_ok"`
	RunCascadeTriggered       bool    `json:"run_cascade_triggered"`
	BruteForceOracleExactOK   bool    `json:"brute_force_oracle_exact_ok"`
}

// DeolindaLyndonReport is the immutable mathematical certificate returned by ScanDeolindaLyndon.
type DeolindaLyndonReport struct {
	ScanID                     string                      `json:"scan_id"`
	PrimitiveOrdinal           int                         `json:"primitive_ordinal"`
	ScannerName                string                      `json:"scanner_name"`
	Preset                     string                      `json:"preset"`
	StreamsCount               int                         `json:"streams_count"`
	TotalTraceBytesN           int                         `json:"total_trace_bytes_n"`
	TotalCFLFactorsCount       int                         `json:"total_cfl_factors_count"`
	TotalLyndonTreeNodesCount  int                         `json:"total_lyndon_tree_nodes_count"`
	TotalMaximalRunsCount      int                         `json:"total_maximal_runs_count"`
	MaxObservedRunExponent     float64                     `json:"max_observed_run_exponent"`
	TriggeredCascadeStreams    int                         `json:"triggered_cascade_streams"`
	WarnStreamsCount           int                         `json:"warn_streams_count"`
	CriticalStreamsCount       int                         `json:"critical_streams_count"`
	WeightedAnomalyScore       int                         `json:"weighted_anomaly_score"`
	AnomalyScoreCap            int                         `json:"anomaly_score_cap"`
	ScoreUtilizationPct        float64                     `json:"score_utilization_pct"`
	ClampedScoreRingPct        int                         `json:"clamped_score_ring_pct"`
	CFLTheoremProvenOK         bool                        `json:"cfl_theorem_proven_ok"`
	StandardRightSplitProvenOK bool                        `json:"standard_right_split_proven_ok"`
	RunsTheoremLessThanNOK     bool                        `json:"runs_theorem_less_than_n_ok"`
	BruteForceOracleExactOK    bool                        `json:"brute_force_oracle_exact_ok"`
	HealthScorePct             int                         `json:"health_score_pct"`
	Diagnostic                 string                      `json:"diagnostic"`
	StreamAudits               []DeolindaLyndonStreamAudit `json:"stream_audits"`
	Verdict                    string                      `json:"verdict"`
	GateDeolindaLyndonSafe     bool                        `json:"gate_deolinda_lyndon_safe"`
	ProofDigestSHA256          string                      `json:"proof_digest_sha256"`
}

// DuvalCFL computes Duval's linear-time Chen-Fox-Lyndon factorization of s.
func DuvalCFL(s string) []string {
	n := len(s)
	var factors []string
	i := 0
	for i < n {
		j := i + 1
		k := i
		for j < n && s[k] <= s[j] {
			if s[k] < s[j] {
				k = i
			} else {
				k++
			}
			j++
		}
		step := j - k
		for i <= k {
			factors = append(factors, s[i:i+step])
			i += step
		}
	}
	return factors
}

func isLyndonUnder(w string, invert bool) bool {
	if len(w) == 0 {
		return false
	}
	for i := 1; i < len(w); i++ {
		suf := w[i:]
		if !invert {
			if !(w < suf) {
				return false
			}
		} else {
			if !(invertCmp(w, suf) < 0) {
				return false
			}
		}
	}
	return true
}

func invertCmp(a, b string) int {
	lim := len(a)
	if len(b) < lim {
		lim = len(b)
	}
	for i := 0; i < lim; i++ {
		if a[i] != b[i] {
			if a[i] > b[i] {
				return -1
			}
			return 1
		}
	}
	if len(a) < len(b) {
		return -1
	}
	if len(a) > len(b) {
		return 1
	}
	return 0
}

// StandardRightSplit computes the Standard Right Factorization (u, v) of a Lyndon word w (|w| >= 2),
// where v is the longest proper suffix of w that is itself a Lyndon word.
func StandardRightSplit(w string) (string, string, bool) {
	if len(w) < 2 || !isLyndonUnder(w, false) {
		return "", "", false
	}
	for split := 1; split < len(w); split++ {
		if isLyndonUnder(w[split:], false) {
			return w[:split], w[split:], true
		}
	}
	return "", "", false
}

// longestLyndonPrefixes computes for every i in [0..n-1] the right endpoint r >= i
// of the longest Lyndon prefix starting at i under (<) or (>) using a monotone stack.
func longestLyndonPrefixes(s string, invert bool) []int {
	n := len(s)
	llf := make([]int, n)
	type item struct {
		pos int
		end int
	}
	stack := make([]item, 0, n)
	suffixLess := func(i, j int) bool {
		for k := 0; i+k < n && j+k < n; k++ {
			a, b := s[i+k], s[j+k]
			if a != b {
				if invert {
					return a > b
				}
				return a < b
			}
		}
		return (n - i) < (n - j)
	}
	for i := n - 1; i >= 0; i-- {
		end := i
		for len(stack) > 0 && suffixLess(i, stack[len(stack)-1].pos) {
			end = stack[len(stack)-1].end
			stack = stack[:len(stack)-1]
		}
		llf[i] = end
		stack = append(stack, item{pos: i, end: end})
	}
	return llf
}

// ExtractLyndonRuns extracts all maximal periodic runs via Bannai et al. dual-order LLF + bidirectional extension.
func ExtractLyndonRuns(s string) (runs []MaximalRun, treeNodes int) {
	n := len(s)
	if n < 2 {
		return nil, n
	}
	seen := make(map[[3]int]struct{})
	nodeIntervals := make(map[[2]int]struct{})

	for _, inv := range []bool{false, true} {
		llf := longestLyndonPrefixes(s, inv)
		for i := 0; i < n; i++ {
			r := llf[i]
			nodeIntervals[[2]int{i, r}] = struct{}{}
			p := r - i + 1
			// Extend periodicity p left from i and right from r
			left := i
			for left > 0 && left+p-1 < n && s[left-1] == s[left+p-1] {
				left--
			}
			right := r
			for right+1 < n && right+1-p >= 0 && s[right+1] == s[right+1-p] {
				right++
			}
			length := right - left + 1
			if length >= 2*p {
				// Verify p is the minimal period of s[left:right+1]
				minP := p
				sub := s[left : right+1]
				for cand := 1; cand < p; cand++ {
					if p%cand != 0 {
						continue
					}
					ok := true
					for k := 0; k+cand < len(sub); k++ {
						if sub[k] != sub[k+cand] {
							ok = false
							break
						}
					}
					if ok {
						minP = cand
						break
					}
				}
				if minP == p {
					seen[[3]int{left, right, p}] = struct{}{}
				}
			}
		}
	}

	runs = make([]MaximalRun, 0, len(seen))
	for k := range seen {
		runs = append(runs, MaximalRun{Start: k[0], End: k[1], Period: k[2]})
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
	return runs, len(nodeIntervals)
}

func bruteForceRuns(s string) []MaximalRun {
	n := len(s)
	var out []MaximalRun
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
			end := j + p - 1
			if end-i+1 >= 2*p {
				sub := s[i : end+1]
				minimal := true
				for cand := 1; cand < p; cand++ {
					ok := true
					for k := 0; k+cand < len(sub); k++ {
						if sub[k] != sub[k+cand] {
							ok = false
							break
						}
					}
					if ok {
						minimal = false
						break
					}
				}
				if minimal {
					out = append(out, MaximalRun{Start: i, End: end, Period: p})
				}
			}
			i = j + 1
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

// PresetDeolindaLyndonSpec returns deterministic observability span-trace presets.
func PresetDeolindaLyndonSpec(preset, scannerName string) DeolindaLyndonSpec {
	name := strings.TrimSpace(scannerName)
	if name == "" {
		name = "deolindalyndon-543"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "clean_lyndon_tree_traces"
	}

	switch p {
	case "warn_lyndon_right_split_echo":
		return DeolindaLyndonSpec{
			ScannerName:     name,
			Preset:          p,
			AnomalyScoreCap: 40,
			Streams: []TraceStreamSpec{
				{StreamID: "span-gateway-ok", Trace: "abacabadabacabaeabacabad", Severity: "info", Weight: 0},
				{StreamID: "span-retry-echo", Trace: "abcabcabcabxyzxyzxyz", Severity: "warn", Weight: 48},
			},
		}
	case "storm_lyndon_tree_cascade":
		return DeolindaLyndonSpec{
			ScannerName:     name,
			Preset:          p,
			AnomalyScoreCap: 40,
			Streams: []TraceStreamSpec{
				{StreamID: "span-gateway-ok", Trace: "abacabadabacabaeabacabad", Severity: "info", Weight: 0},
				{StreamID: "span-lyndon-cascade", Trace: "ababababababababcdcdcdcdcdcd", Severity: "critical", Weight: 95},
			},
		}
	default:
		return DeolindaLyndonSpec{
			ScannerName:     name,
			Preset:          "clean_lyndon_tree_traces",
			AnomalyScoreCap: 40,
			Streams: []TraceStreamSpec{
				{StreamID: "span-edge-aperiodic", Trace: "abacabadabacabaeabacabadabacabaf", Severity: "info", Weight: 0},
				{StreamID: "span-worker-aperiodic", Trace: "adebfcgdhiejfkglhm", Severity: "info", Weight: 0},
			},
		}
	}
}

// ScanDeolindaLyndon certifies CFL factorizations, Standard Right Lyndon splits, and Bannai Runs < N.
func ScanDeolindaLyndon(spec DeolindaLyndonSpec) (*DeolindaLyndonReport, error) {
	if len(spec.Streams) == 0 {
		return nil, errors.New("deolindalyndon: at least one trace stream is required")
	}
	capScore := spec.AnomalyScoreCap
	if capScore <= 0 {
		capScore = 40
	}

	audits := make([]DeolindaLyndonStreamAudit, 0, len(spec.Streams))
	totBytes, totCFL, totNodes, totRuns := 0, 0, 0, 0
	maxExp := 0.0
	cascades, warnCnt, critCnt, score := 0, 0, 0, 0
	allCFL, allSplit, allRunsLtN, allOracle := true, true, true, true

	for _, st := range spec.Streams {
		if len(st.Trace) < 2 {
			return nil, errors.New("deolindalyndon: trace length must be >= 2")
		}
		n := len(st.Trace)
		cfl := DuvalCFL(st.Trace)
		cflOK := strings.Join(cfl, "") == st.Trace
		splitsCnt := 0
		splitOK := true
		for idx, f := range cfl {
			if !isLyndonUnder(f, false) {
				cflOK = false
			}
			if idx > 0 && !(cfl[idx-1] >= f) {
				cflOK = false
			}
			if len(f) >= 2 {
				u, v, ok := StandardRightSplit(f)
				if !ok || u+v != f || !isLyndonUnder(u, false) || !isLyndonUnder(v, false) || !(u < v) {
					splitOK = false
				} else {
					splitsCnt++
				}
			}
		}

		runs, nodes := ExtractLyndonRuns(st.Trace)
		want := bruteForceRuns(st.Trace)
		oracleOK := len(runs) == len(want)
		if oracleOK {
			for idx := range runs {
				if runs[idx] != want[idx] {
					oracleOK = false
					break
				}
			}
		}
		runsLtN := len(runs) < n
		streamMaxExp := 0.0
		for _, rn := range runs {
			exp := float64(rn.End-rn.Start+1) / float64(rn.Period)
			if exp > streamMaxExp {
				streamMaxExp = exp
			}
		}
		if streamMaxExp > maxExp {
			maxExp = streamMaxExp
		}
		cascade := streamMaxExp >= 3.5

		if !cflOK {
			allCFL = false
		}
		if !splitOK {
			allSplit = false
		}
		if !runsLtN {
			allRunsLtN = false
		}
		if !oracleOK {
			allOracle = false
		}

		totBytes += n
		totCFL += len(cfl)
		totNodes += nodes
		totRuns += len(runs)
		if cascade {
			cascades++
			score += st.Weight
			switch st.Severity {
			case "warn":
				warnCnt++
			case "critical":
				critCnt++
			}
		}

		audits = append(audits, DeolindaLyndonStreamAudit{
			StreamID:                  st.StreamID,
			LengthN:                   n,
			Severity:                  st.Severity,
			CFLFactorsCount:           len(cfl),
			LyndonTreeNodesCount:      nodes,
			StandardRightSplitsCount:  splitsCnt,
			MaximalRunsCount:          len(runs),
			MaxRunExponent:            math.Round(streamMaxExp*1000) / 1000,
			CFLFactorizationValidOK:   cflOK,
			StandardRightSplitValidOK: splitOK,
			RunsLessThanNOK:           runsLtN,
			RunCascadeTriggered:       cascade,
			BruteForceOracleExactOK:   oracleOK,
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
	diag := fmt.Sprintf("Lyndon-tree & CFL factorization certified %d streams (%d runs < %dB, maxExponent=%.2f).",
		len(audits), totRuns, totBytes, maxExp)

	if !allCFL || !allSplit || !allRunsLtN || !allOracle || critCnt > 0 {
		verdict = "BLOCK_DEOLINDALYNDON_RUN_STORM"
		gate = false
		health = 24
		diag = fmt.Sprintf("Critical Lyndon run cascade detected (maxExponent=%.2f, score=%d/%d).", maxExp, score, capScore)
	} else if score > capScore || warnCnt > 0 {
		verdict = "WARN_DEOLINDALYNDON_SPLIT_ECHO"
		gate = false
		health = 65
		diag = fmt.Sprintf("Periodic Lyndon right-split retry echo detected (maxExponent=%.2f, score=%d/%d).", maxExp, score, capScore)
	}

	sum := sha256.Sum256([]byte(fmt.Sprintf(
		"deolindalyndon:543:%s:%s:%d:%d:%d:%d:%s",
		spec.ScannerName, spec.Preset, totBytes, totCFL, totRuns, score, verdict,
	)))
	digest := hex.EncodeToString(sum[:])

	return &DeolindaLyndonReport{
		ScanID:                     "dln_" + digest[:12],
		PrimitiveOrdinal:           PrimitiveOrdinal,
		ScannerName:                spec.ScannerName,
		Preset:                     spec.Preset,
		StreamsCount:               len(audits),
		TotalTraceBytesN:           totBytes,
		TotalCFLFactorsCount:       totCFL,
		TotalLyndonTreeNodesCount:  totNodes,
		TotalMaximalRunsCount:      totRuns,
		MaxObservedRunExponent:     math.Round(maxExp*1000) / 1000,
		TriggeredCascadeStreams:    cascades,
		WarnStreamsCount:           warnCnt,
		CriticalStreamsCount:       critCnt,
		WeightedAnomalyScore:       score,
		AnomalyScoreCap:            capScore,
		ScoreUtilizationPct:        utilPct,
		ClampedScoreRingPct:        ringPct,
		CFLTheoremProvenOK:         allCFL,
		StandardRightSplitProvenOK: allSplit,
		RunsTheoremLessThanNOK:     allRunsLtN,
		BruteForceOracleExactOK:    allOracle,
		HealthScorePct:             health,
		Diagnostic:                 diag,
		StreamAudits:               audits,
		Verdict:                    verdict,
		GateDeolindaLyndonSafe:     gate,
		ProofDigestSHA256:          digest,
	}, nil
}
