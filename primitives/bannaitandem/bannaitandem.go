// Package bannaitandem implements H. Bannai, T. I, S. Inenaga, Y. Nakashima,
// M. Takeda & K. Tsuruta's Lyndon-Root Maximal-Runs ("Runs" Theorem, SIAM J. Comput.
// 46(2):570-589, 2017) & Minimal Unique Substring (MUS) Telemetry Scanner as RawGo's
// 587th standalone zero-dependency primitive.
package bannaitandem

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strings"
)

// PrimitiveOrdinal marks bannaitandem as RawGo's 587th standalone primitive.
const PrimitiveOrdinal = 587

// MaximalRun represents a maximal periodic repetition T[start .. end] (inclusive) of minimal period p >= 1.
type MaximalRun struct {
	Start  int `json:"start"`
	End    int `json:"end"`
	Period int `json:"period"`
}

// MinimalUniqueSpan represents an interval [Start .. End] (inclusive) occurring once in T
// whose proper substrings [Start+1..End] and [Start..End-1] occur at least twice.
type MinimalUniqueSpan struct {
	Start int `json:"start"`
	End   int `json:"end"`
}

// TelemetryStream configures one distributed trace / event stream audited by BannaiTandem.
type TelemetryStream struct {
	StreamID string `json:"stream_id"`
	Trace    string `json:"trace"`
	Severity string `json:"severity"` // "nominal", "drift_warn", "storm_critical"
}

// BannaiTandemSpec configures a Wave 91 (587th) Lyndon-Root Runs & MUS telemetry scan.
type BannaiTandemSpec struct {
	ScannerName     string            `json:"scanner_name"`
	Preset          string            `json:"preset"`
	AnomalyScoreCap float64           `json:"anomaly_score_cap"`
	Streams         []TelemetryStream `json:"streams"`
}

// StreamRunAudit records per-stream Lyndon-root runs and MUS invariants.
type StreamRunAudit struct {
	StreamID                  string  `json:"stream_id"`
	LengthN                   int     `json:"length_n"`
	Severity                  string  `json:"severity"`
	MaximalRunsCount          int     `json:"maximal_runs_count"`
	MinimalUniqueCount        int     `json:"minimal_unique_count"`
	MaxRunExponent            float64 `json:"max_run_exponent"`
	SumRunExponents           float64 `json:"sum_run_exponents"`
	BannaiRhoLessThanNOK      bool    `json:"bannai_rho_less_than_n_ok"`
	SumExponentsBelowThreeNOK bool    `json:"sum_exponents_below_three_n_ok"`
	MUSAtMostNOK              bool    `json:"mus_at_most_n_ok"`
	OracleExactMatchOK        bool    `json:"oracle_exact_match_ok"`
	RunStormTriggered         bool    `json:"run_storm_triggered"`
}

// BannaiTandemReport summarizes a Wave 91 (587th) Lyndon-Root Runs & MUS telemetry audit.
type BannaiTandemReport struct {
	ScanID                  string           `json:"scan_id"`
	PrimitiveOrdinal        int              `json:"primitive_ordinal"`
	ScannerName             string           `json:"scanner_name"`
	Preset                  string           `json:"preset"`
	StreamsCount            int              `json:"streams_count"`
	TotalTraceBytesN        int              `json:"total_trace_bytes_n"`
	TotalMaximalRuns        int              `json:"total_maximal_runs"`
	TotalMinimalUniqueSpans int              `json:"total_minimal_unique_spans"`
	MaxRunExponentObserved  float64          `json:"max_run_exponent_observed"`
	TriggeredStormStreams   int              `json:"triggered_storm_streams"`
	WarnStreamsCount        int              `json:"warn_streams_count"`
	CriticalStreamsCount    int              `json:"critical_streams_count"`
	WeightedAnomalyScore    float64          `json:"weighted_anomaly_score"`
	AnomalyScoreCap         float64          `json:"anomaly_score_cap"`
	ScoreUtilizationPct     float64          `json:"score_utilization_pct"`
	ClampedAssurancePct     int              `json:"clamped_assurance_pct"`
	HealthScorePct          int              `json:"health_score_pct"`
	BannaiBoundAllOK        bool             `json:"bannai_bound_all_ok"`
	ExponentSumBoundAllOK   bool             `json:"exponent_sum_bound_all_ok"`
	OracleExactAllOK        bool             `json:"oracle_exact_all_ok"`
	StreamAudits            []StreamRunAudit `json:"stream_audits"`
	Diagnostic              string           `json:"diagnostic"`
	Verdict                 string           `json:"verdict"`
	GateBannaiTandemSafe    bool             `json:"gate_bannai_tandem_safe"`
	ProofDigestSHA256       string           `json:"proof_digest_sha256"`
}

func exactMinimalPeriod(s []byte) int {
	m := len(s)
	for p := 1; p <= m; p++ {
		ok := true
		for i := 0; i+p < m; i++ {
			if s[i] != s[i+p] {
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

// ComputeLyndonMaximalRuns computes all maximal runs of s via Bannai et al. (2017) dual
// Lyndon-tree longest-Lyndon-factor extensions under < and > alphabet orders.
func ComputeLyndonMaximalRuns(s []byte) []MaximalRun {
	n := len(s)
	if n < 2 {
		return nil
	}
	seen := make(map[[3]int]struct{})
	var runs []MaximalRun

	lceRight := func(i, j int) int {
		k := 0
		for i+k < n && j+k < n && s[i+k] == s[j+k] {
			k++
		}
		return k
	}
	lceLeft := func(i, j int) int {
		k := 0
		for i-k >= 0 && j-k >= 0 && s[i-k] == s[j-k] {
			k++
		}
		return k
	}

	for _, invert := range []bool{false, true} {
		sa := make([]int, n)
		for i := 0; i < n; i++ {
			sa[i] = i
		}
		sort.Slice(sa, func(a, b int) bool {
			ia, ib := sa[a], sa[b]
			for ia < n && ib < n {
				if s[ia] != s[ib] {
					if invert {
						return s[ia] > s[ib]
					}
					return s[ia] < s[ib]
				}
				ia++
				ib++
			}
			return ia == n && ib < n
		})
		rank := make([]int, n)
		for r, pos := range sa {
			rank[pos] = r
		}

		lynEnd := make([]int, n)
		stack := []int{n}
		for i := n - 1; i >= 0; i-- {
			for len(stack) > 1 && rank[stack[len(stack)-1]] > rank[i] {
				stack = stack[:len(stack)-1]
			}
			lynEnd[i] = stack[len(stack)-1]
			stack = append(stack, i)
		}

		for i := 0; i < n; i++ {
			j := lynEnd[i]
			p := j - i
			if p <= 0 {
				continue
			}
			leftExt := 0
			if i > 0 && j-1 >= 0 {
				leftExt = lceLeft(i-1, j-1)
			}
			rightExt := 0
			if j < n {
				rightExt = lceRight(i, j)
			}
			start := i - leftExt
			end := j + rightExt - 1
			length := end - start + 1
			if length >= 2*p && exactMinimalPeriod(s[start:end+1]) == p {
				key := [3]int{start, end, p}
				if _, exists := seen[key]; !exists {
					seen[key] = struct{}{}
					runs = append(runs, MaximalRun{Start: start, End: end, Period: p})
				}
			}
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
	return runs
}

// BruteForceMaximalRuns computes all maximal runs directly from the definition for oracle checks.
func BruteForceMaximalRuns(s []byte) []MaximalRun {
	n := len(s)
	if n < 2 {
		return nil
	}
	var out []MaximalRun
	for start := 0; start < n; start++ {
		for end := start + 1; end < n; end++ {
			p := exactMinimalPeriod(s[start : end+1])
			if end-start+1 < 2*p {
				continue
			}
			if start > 0 && s[start-1] == s[start-1+p] {
				continue
			}
			if end+1 < n && s[end+1] == s[end+1-p] {
				continue
			}
			out = append(out, MaximalRun{Start: start, End: end, Period: p})
		}
	}
	return out
}

// ComputeMinimalUniqueSubstrings extracts all Minimal Unique Substrings (MUS) via suffix array + Kasai LCP.
func ComputeMinimalUniqueSubstrings(s []byte) []MinimalUniqueSpan {
	n := len(s)
	if n == 0 {
		return nil
	}
	sa := make([]int, n)
	for i := 0; i < n; i++ {
		sa[i] = i
	}
	sort.Slice(sa, func(a, b int) bool {
		return string(s[sa[a]:]) < string(s[sa[b]:])
	})
	rank := make([]int, n)
	for r, p := range sa {
		rank[p] = r
	}
	lcp := make([]int, n)
	h := 0
	for i := 0; i < n; i++ {
		r := rank[i]
		if r > 0 {
			j := sa[r-1]
			for i+h < n && j+h < n && s[i+h] == s[j+h] {
				h++
			}
			lcp[r] = h
			if h > 0 {
				h--
			}
		} else {
			h = 0
		}
	}

	uniqueEnd := make([]int, n+1)
	const inf = 1 << 30
	uniqueEnd[n] = inf
	for i := 0; i < n; i++ {
		r := rank[i]
		mx := 0
		if r > 0 && lcp[r] > mx {
			mx = lcp[r]
		}
		if r+1 < n && lcp[r+1] > mx {
			mx = lcp[r+1]
		}
		end := i + mx
		if end < n {
			uniqueEnd[i] = end
		} else {
			uniqueEnd[i] = inf
		}
	}

	var out []MinimalUniqueSpan
	for i := 0; i < n; i++ {
		if uniqueEnd[i] < inf && uniqueEnd[i] < uniqueEnd[i+1] {
			out = append(out, MinimalUniqueSpan{Start: i, End: uniqueEnd[i]})
		}
	}
	return out
}

// BruteForceMinimalUniqueSubstrings computes MUS directly by substring frequency counting.
func BruteForceMinimalUniqueSubstrings(s []byte) []MinimalUniqueSpan {
	n := len(s)
	if n == 0 {
		return nil
	}
	freq := make(map[string]int)
	for i := 0; i < n; i++ {
		for j := i; j < n; j++ {
			freq[string(s[i:j+1])]++
		}
	}
	var out []MinimalUniqueSpan
	for i := 0; i < n; i++ {
		for j := i; j < n; j++ {
			if freq[string(s[i:j+1])] != 1 {
				continue
			}
			if i == j {
				out = append(out, MinimalUniqueSpan{Start: i, End: j})
				break
			}
			if freq[string(s[i+1:j+1])] >= 2 && freq[string(s[i:j])] >= 2 {
				out = append(out, MinimalUniqueSpan{Start: i, End: j})
				break
			}
		}
	}
	return out
}

// PresetBannaiTandemSpec returns one of the canonical Wave 91 (587th) telemetry presets.
func PresetBannaiTandemSpec(preset, scannerName string) BannaiTandemSpec {
	name := strings.TrimSpace(scannerName)
	if name == "" {
		name = "bannaitandem-587th"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "clean_bannai_tandem_mus_traces"
	}

	switch p {
	case "degraded_bannai_tandem_mild_drift":
		return BannaiTandemSpec{
			ScannerName:     name,
			Preset:          p,
			AnomalyScoreCap: 40.0,
			Streams: []TelemetryStream{
				{StreamID: "edge-http-sni", Trace: "0123456789abcdefABCDEF", Severity: "nominal"},
				{StreamID: "worker-queue", Trace: "xyzababcababcxyzpqrstuv", Severity: "drift_warn"},
				{StreamID: "rpc-heartbeat", Trace: "abcdefghijklmnpqrstuvwxyz", Severity: "nominal"},
			},
		}
	case "adversarial_bannai_tandem_run_storm":
		return BannaiTandemSpec{
			ScannerName:     name,
			Preset:          p,
			AnomalyScoreCap: 20.0,
			Streams: []TelemetryStream{
				{StreamID: "retry-cascade-01", Trace: "abaababaabaababaababaabaababaabaab", Severity: "storm_critical"},
				{StreamID: "lock-spin-02", Trace: "abababababababababababababab", Severity: "storm_critical"},
				{StreamID: "flap-loop-03", Trace: "abcabcabcabcabcabcabcabc", Severity: "storm_critical"},
			},
		}
	default:
		return BannaiTandemSpec{
			ScannerName:     name,
			Preset:          "clean_bannai_tandem_mus_traces",
			AnomalyScoreCap: 40.0,
			Streams: []TelemetryStream{
				{StreamID: "edge-http-sni", Trace: "0123456789abcdefABCDEF", Severity: "nominal"},
				{StreamID: "vault-envelope", Trace: "abcdefghijklmnopqrstuvwx", Severity: "nominal"},
				{StreamID: "acme-tls-renew", Trace: "ZYXWVUTSRQPONMLKJIHGFEDCBA", Severity: "nominal"},
			},
		}
	}
}

// ScanBannaiTandem executes Lyndon-root maximal-runs & minimal-unique-substring verification.
func ScanBannaiTandem(spec BannaiTandemSpec) (*BannaiTandemReport, error) {
	if len(spec.Streams) == 0 {
		return nil, errors.New("bannaitandem: at least one telemetry stream is required")
	}
	name := strings.TrimSpace(spec.ScannerName)
	if name == "" {
		name = "bannaitandem-587th"
	}
	preset := strings.TrimSpace(spec.Preset)
	if preset == "" {
		preset = "custom"
	}
	capScore := spec.AnomalyScoreCap
	if capScore <= 0 {
		capScore = 40.0
	}

	audits := make([]StreamRunAudit, 0, len(spec.Streams))
	totalN := 0
	totalRuns := 0
	totalMUS := 0
	maxExp := 0.0
	stormCnt := 0
	warnCnt := 0
	critCnt := 0
	weightedScore := 0.0
	allRhoOK := true
	allExpSumOK := true
	allOracleOK := true

	for _, st := range spec.Streams {
		b := []byte(st.Trace)
		if len(b) < 2 {
			return nil, fmt.Errorf("bannaitandem: stream %q must have length >= 2", st.StreamID)
		}
		runs := ComputeLyndonMaximalRuns(b)
		mus := ComputeMinimalUniqueSubstrings(b)

		oracleRuns := BruteForceMaximalRuns(b)
		oracleMUS := BruteForceMinimalUniqueSubstrings(b)
		runsEq := len(runs) == len(oracleRuns)
		if runsEq {
			for idx := range runs {
				if runs[idx] != oracleRuns[idx] {
					runsEq = false
					break
				}
			}
		}
		musEq := len(mus) == len(oracleMUS)
		if musEq {
			for idx := range mus {
				if mus[idx] != oracleMUS[idx] {
					musEq = false
					break
				}
			}
		}
		oracleOK := runsEq && musEq

		streamMaxExp := 0.0
		streamSumExp := 0.0
		for _, r := range runs {
			exp := float64(r.End-r.Start+1) / float64(r.Period)
			streamSumExp += exp
			if exp > streamMaxExp {
				streamMaxExp = exp
			}
		}
		if streamMaxExp > maxExp {
			maxExp = streamMaxExp
		}

		rhoOK := len(runs) < len(b)
		expSumOK := streamSumExp < 3.0*float64(len(b))
		musOK := len(mus) <= len(b)

		if !rhoOK || !musOK {
			allRhoOK = false
		}
		if !expSumOK {
			allExpSumOK = false
		}
		if !oracleOK {
			allOracleOK = false
		}

		storm := streamMaxExp >= 3.5 || len(runs)*3 >= len(b)
		if storm {
			stormCnt++
		}
		if st.Severity == "drift_warn" || (!storm && len(runs) > 0) {
			warnCnt++
		}
		if st.Severity == "storm_critical" || storm {
			critCnt++
		}
		weightedScore += float64(len(runs))*2.2 + streamMaxExp*1.5

		totalN += len(b)
		totalRuns += len(runs)
		totalMUS += len(mus)

		audits = append(audits, StreamRunAudit{
			StreamID:                  st.StreamID,
			LengthN:                   len(b),
			Severity:                  st.Severity,
			MaximalRunsCount:          len(runs),
			MinimalUniqueCount:        len(mus),
			MaxRunExponent:            streamMaxExp,
			SumRunExponents:           streamSumExp,
			BannaiRhoLessThanNOK:      rhoOK,
			SumExponentsBelowThreeNOK: expSumOK,
			MUSAtMostNOK:              musOK,
			OracleExactMatchOK:        oracleOK,
			RunStormTriggered:         storm,
		})
	}

	utilPct := weightedScore * 100.0 / capScore
	verdict := "CLEAN"
	gateSafe := true
	health := 100
	diag := fmt.Sprintf("Bannai Lyndon-runs verified %d runs (< %d N) & %d MUS spans across %d streams.",
		totalRuns, totalN, totalMUS, len(audits))

	if !allRhoOK || !allExpSumOK || !allOracleOK || stormCnt > 0 || weightedScore > capScore {
		verdict = "RUN_STORM_BREACH"
		gateSafe = false
		health = 20
		diag = fmt.Sprintf("PERIODIC RUN STORM BREACH: %d runs (max exponent %.2f, score %.1f > %.1f cap).",
			totalRuns, maxExp, weightedScore, capScore)
	} else if totalRuns > 0 {
		verdict = "MILD_RUN_DRIFT"
		gateSafe = true
		health = 82
		diag = fmt.Sprintf("Mild tandem run activity (%d runs, max exponent %.2f <= threshold; %d MUS spans).",
			totalRuns, maxExp, totalMUS)
	}

	h := sha256.New()
	_, _ = fmt.Fprintf(h, "w91:587:%s:%s:%d:%d:%d:%d:%.4f:%v:%v:%v:%s",
		name, preset, len(audits), totalN, totalRuns, totalMUS, maxExp,
		allRhoOK, allExpSumOK, allOracleOK, verdict)
	digest := hex.EncodeToString(h.Sum(nil))

	return &BannaiTandemReport{
		ScanID:                  "bnt_" + digest[:12],
		PrimitiveOrdinal:        PrimitiveOrdinal,
		ScannerName:             name,
		Preset:                  preset,
		StreamsCount:            len(audits),
		TotalTraceBytesN:        totalN,
		TotalMaximalRuns:        totalRuns,
		TotalMinimalUniqueSpans: totalMUS,
		MaxRunExponentObserved:  maxExp,
		TriggeredStormStreams:   stormCnt,
		WarnStreamsCount:        warnCnt,
		CriticalStreamsCount:    critCnt,
		WeightedAnomalyScore:    weightedScore,
		AnomalyScoreCap:         capScore,
		ScoreUtilizationPct:     utilPct,
		ClampedAssurancePct:     health,
		HealthScorePct:          health,
		BannaiBoundAllOK:        allRhoOK,
		ExponentSumBoundAllOK:   allExpSumOK,
		OracleExactAllOK:        allOracleOK,
		StreamAudits:            audits,
		Diagnostic:              diag,
		Verdict:                 verdict,
		GateBannaiTandemSafe:    gateSafe,
		ProofDigestSHA256:       digest,
	}, nil
}
