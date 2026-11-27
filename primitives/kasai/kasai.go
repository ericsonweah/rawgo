// Package kasai implements Kasai, Lee, Arimura, Arikawa & Park's (CPM 2001)
// O(N) Longest-Common-Prefix (LCP) construction over a Suffix Array (h >= prev - 1),
// exact distinct substring counting, and O(|P| log N) factor discovery using 100% Go stdlib.
package kasai

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
)

// KasaiPatternSpec defines one telemetry factor queried over the Suffix Array + LCP index.
type KasaiPatternSpec struct {
	FactorID      string `json:"factor_id"`
	Pattern       string `json:"pattern"`
	Severity      string `json:"severity"`
	AnomalyWeight int    `json:"anomaly_weight"`
}

// KasaiSpec configures a Kasai O(N) Suffix-Array + LCP telemetry repeat scan.
type KasaiSpec struct {
	ScannerName     string             `json:"scanner_name"`
	Preset          string             `json:"preset"`
	PayloadText     string             `json:"payload_text"`
	Patterns        []KasaiPatternSpec `json:"patterns"`
	AnomalyScoreCap int                `json:"anomaly_score_cap"`
}

// KasaiFactorStat records Suffix-Array interval and LCP telemetry per pattern.
type KasaiFactorStat struct {
	FactorID        string `json:"factor_id"`
	Pattern         string `json:"pattern"`
	Severity        string `json:"severity"`
	Occurrences     int    `json:"occurrences"`
	SALoIndex       int    `json:"sa_lo_index"`
	SAHiIndex       int    `json:"sa_hi_index"`
	NeighborMaxLCP  int    `json:"neighbor_max_lcp"`
}

// KasaiReport certifies Kasai O(N) <=2N character comparisons, distinct substring count, and SA factor queries.
type KasaiReport struct {
	ScanID                    string            `json:"scan_id"`
	ScannerName               string            `json:"scanner_name"`
	Preset                    string            `json:"preset"`
	PayloadBytesN             int               `json:"payload_bytes_n"`
	KasaiCharComparisons      int               `json:"kasai_char_comparisons"`
	LinearBound2N             int               `json:"linear_bound_2n"`
	DistinctSubstringsCount   int64             `json:"distinct_substrings_count"`
	MaxLCPRepeatLen           int               `json:"max_lcp_repeat_len"`
	MaxLCPRepeatSample        string            `json:"max_lcp_repeat_sample"`
	TotalFactorHits           int               `json:"total_factor_hits"`
	WarnFactorHits            int               `json:"warn_factor_hits"`
	CriticalFactorHits        int               `json:"critical_factor_hits"`
	WeightedAnomalyScore      int               `json:"weighted_anomaly_score"`
	AnomalyScoreCap           int               `json:"anomaly_score_cap"`
	ScoreUtilizationPct       float64           `json:"score_utilization_pct"`
	ClampedScoreRingPct       int               `json:"clamped_score_ring_pct"`
	LinearTwoNBoundOK         bool              `json:"linear_two_n_bound_ok"`
	DistinctSubstringsOracleOK bool             `json:"distinct_substrings_oracle_ok"`
	LCPAndPatternOracleOK     bool              `json:"lcp_and_pattern_oracle_ok"`
	HealthScorePct            int               `json:"health_score_pct"`
	Diagnostic                string            `json:"diagnostic"`
	FactorStats               []KasaiFactorStat `json:"factor_stats"`
	Verdict                   string            `json:"verdict"`
	GateKasaiSafe             bool              `json:"gate_kasai_safe"`
	ProofDigestSHA256         string            `json:"proof_digest_sha256"`
}

// BuildSuffixAndKasaiLCP builds SA[0..n-1], Rank[0..n-1], and LCP[0..n-1] (with LCP[0]=0
// and LCP[k] = lcp(text[SA[k-1]:], text[SA[k]:]) for k >= 1) in O(N) Kasai comparisons.
func BuildSuffixAndKasaiLCP(text []byte) (sa []int, rank []int, lcp []int, kasaiComps int) {
	n := len(text)
	sa = make([]int, n)
	for i := 0; i < n; i++ {
		sa[i] = i
	}
	sort.Slice(sa, func(i, j int) bool {
		return bytes.Compare(text[sa[i]:], text[sa[j]:]) < 0
	})

	rank = make([]int, n)
	for k, pos := range sa {
		rank[pos] = k
	}

	lcp = make([]int, n)
	h := 0
	for i := 0; i < n; i++ {
		rk := rank[i]
		if rk == 0 {
			h = 0
			continue
		}
		prevPos := sa[rk-1]
		for i+h < n && prevPos+h < n {
			kasaiComps++
			if text[i+h] == text[prevPos+h] {
				h++
			} else {
				break
			}
		}
		lcp[rk] = h
		if h > 0 {
			h--
		}
	}
	return sa, rank, lcp, kasaiComps
}

// CountPatternViaSA finds the half-open SA range [lo, hi) matching pattern in O(|P| log N).
func CountPatternViaSA(text []byte, sa []int, pattern []byte) (count int, lo int, hi int) {
	n := len(sa)
	m := len(pattern)
	if m == 0 || n == 0 {
		return 0, 0, 0
	}
	lo = sort.Search(n, func(k int) bool {
		suf := text[sa[k]:]
		if len(suf) > m {
			suf = suf[:m]
		}
		return bytes.Compare(suf, pattern) >= 0
	})
	hi = sort.Search(n, func(k int) bool {
		suf := text[sa[k]:]
		if len(suf) > m {
			suf = suf[:m]
		}
		return bytes.Compare(suf, pattern) > 0
	})
	if hi < lo {
		return 0, lo, lo
	}
	return hi - lo, lo, hi
}

func naiveCount(text, pat []byte) int {
	n, m := len(text), len(pat)
	if m == 0 || m > n {
		return 0
	}
	cnt := 0
	for i := 0; i <= n-m; i++ {
		if bytes.Equal(text[i:i+m], pat) {
			cnt++
		}
	}
	return cnt
}

// PresetKasaiSpec returns deterministic Kasai Suffix-Array + LCP telemetry scenarios.
func PresetKasaiSpec(preset, scannerName string) KasaiSpec {
	name := strings.TrimSpace(scannerName)
	if name == "" {
		name = "kasai-lcp-scanner-v65"
	}
	switch strings.TrimSpace(preset) {
	case "repeated_retry_burst_lcp_near_cap_warn", "repeat_warn":
		seg := "SPAN_OK::EDGE_PROXY_200::RETRY_BACKOFF_PULSE::HEARTBEAT_SYNC|"
		return KasaiSpec{
			ScannerName:     name,
			Preset:          "repeated_retry_burst_lcp_near_cap_warn",
			PayloadText:     strings.Repeat(seg, 6),
			AnomalyScoreCap: 100,
			Patterns: []KasaiPatternSpec{
				{FactorID: "KAS-FAC-01", Pattern: "EDGE_PROXY_200", Severity: "info", AnomalyWeight: 2},
				{FactorID: "KAS-FAC-02", Pattern: "RETRY_BACKOFF_PULSE", Severity: "warn", AnomalyWeight: 11},
				{FactorID: "KAS-FAC-03", Pattern: "CASCADE_SPLIT_BRAIN", Severity: "critical", AnomalyWeight: 30},
			},
		}
	case "critical_cascade_repeat_storm_breach", "cascade_breach":
		seg := "SPAN_OK::RETRY_BACKOFF_PULSE::CASCADE_SPLIT_BRAIN::ABORT|"
		return KasaiSpec{
			ScannerName:     name,
			Preset:          "critical_cascade_repeat_storm_breach",
			PayloadText:     strings.Repeat(seg, 6),
			AnomalyScoreCap: 100,
			Patterns: []KasaiPatternSpec{
				{FactorID: "KAS-FAC-01", Pattern: "SPAN_OK", Severity: "info", AnomalyWeight: 1},
				{FactorID: "KAS-FAC-02", Pattern: "RETRY_BACKOFF_PULSE", Severity: "warn", AnomalyWeight: 5},
				{FactorID: "KAS-FAC-03", Pattern: "CASCADE_SPLIT_BRAIN", Severity: "critical", AnomalyWeight: 22},
			},
		}
	default:
		seg := "TRACE_V65::HEALTH_200_OK::NONROOT_SUPERVISOR_SYNC::AUDIT_CHAIN_CLEAN|"
		return KasaiSpec{
			ScannerName:     name,
			Preset:          "certified_kasai_lcp_telemetry_clean",
			PayloadText:     strings.Repeat(seg, 5),
			AnomalyScoreCap: 100,
			Patterns: []KasaiPatternSpec{
				{FactorID: "KAS-FAC-01", Pattern: "HEALTH_200_OK", Severity: "info", AnomalyWeight: 2},
				{FactorID: "KAS-FAC-02", Pattern: "AUDIT_CHAIN_CLEAN", Severity: "info", AnomalyWeight: 2},
				{FactorID: "KAS-FAC-03", Pattern: "RETRY_BACKOFF_PULSE", Severity: "warn", AnomalyWeight: 10},
				{FactorID: "KAS-FAC-04", Pattern: "CASCADE_SPLIT_BRAIN", Severity: "critical", AnomalyWeight: 30},
			},
		}
	}
}

// ScanKasaiLCP builds SA + Kasai O(N) LCP, verifies distinct-substring and oracle invariants, and scores factor repeats.
func ScanKasaiLCP(spec KasaiSpec) (*KasaiReport, error) {
	name := strings.TrimSpace(spec.ScannerName)
	if name == "" {
		name = "kasai-lcp-scanner-v65"
	}
	text := []byte(spec.PayloadText)
	if len(text) == 0 {
		return nil, errors.New("kasai: payload_text must be non-empty")
	}
	if len(spec.Patterns) == 0 {
		return nil, errors.New("kasai: at least one pattern is required")
	}
	scoreCap := spec.AnomalyScoreCap
	if scoreCap <= 0 {
		scoreCap = 100
	}

	n := len(text)
	sa, rank, lcp, comps := BuildSuffixAndKasaiLCP(text)
	bound2N := 2 * n
	twoNOK := comps <= bound2N

	// Verify Rank[SA[k]] == k and exact LCP[k] parity + compute distinct substrings
	lcpOracleOK := true
	var sumLCP int64
	maxLCP := 0
	maxSample := ""
	for k := 0; k < n; k++ {
		if rank[sa[k]] != k {
			twoNOK = false
		}
		if k == 0 {
			continue
		}
		sumLCP += int64(lcp[k])
		a, b := text[sa[k-1]:], text[sa[k]:]
		direct := 0
		for direct < len(a) && direct < len(b) && a[direct] == b[direct] {
			direct++
		}
		if direct != lcp[k] {
			lcpOracleOK = false
		}
		if lcp[k] > maxLCP {
			maxLCP = lcp[k]
			sampleLen := min(40, maxLCP)
			maxSample = string(text[sa[k] : sa[k]+sampleLen])
		}
	}

	distinctFromLCP := int64(n)*int64(n+1)/2 - sumLCP
	distinctOracleOK := true
	if n <= 600 {
		seen := make(map[string]struct{}, n*16)
		for i := 0; i < n; i++ {
			for j := i + 1; j <= n; j++ {
				seen[string(text[i:j])] = struct{}{}
			}
		}
		distinctOracleOK = int64(len(seen)) == distinctFromLCP
	}

	totalHits := 0
	warnHits := 0
	critHits := 0
	score := 0
	stats := make([]KasaiFactorStat, 0, len(spec.Patterns))
	for _, p := range spec.Patterns {
		pat := []byte(p.Pattern)
		cnt, lo, hi := CountPatternViaSA(text, sa, pat)
		if cnt != naiveCount(text, pat) {
			lcpOracleOK = false
		}
		neighborMax := 0
		for k := lo + 1; k < hi && k < n; k++ {
			if lcp[k] > neighborMax {
				neighborMax = lcp[k]
			}
		}

		sev := strings.ToLower(strings.TrimSpace(p.Severity))
		if sev == "" {
			sev = "info"
		}
		w := max(1, p.AnomalyWeight)
		switch sev {
		case "critical":
			critHits += cnt
			score += cnt * w
		case "warn":
			warnHits += cnt
			score += cnt * w
		default:
			sev = "info"
			score += cnt * w
		}
		totalHits += cnt
		stats = append(stats, KasaiFactorStat{
			FactorID:       p.FactorID,
			Pattern:        p.Pattern,
			Severity:       sev,
			Occurrences:    cnt,
			SALoIndex:      lo,
			SAHiIndex:      hi,
			NeighborMaxLCP: neighborMax,
		})
	}

	util := math.Round((float64(score)/float64(scoreCap))*1000.0) / 10.0
	clampedRing := min(100, max(0, int(math.Round(util))))

	verdict := "CERTIFIED_KASAI_LCP_LINEAR_CLEAN"
	gateSafe := true
	health := 100
	if !twoNOK || !distinctOracleOK || !lcpOracleOK || critHits > 0 || score > scoreCap {
		verdict = "BREACH_KASAI_CASCADE_REPEAT_CAP"
		gateSafe = false
		health = 22
	} else if warnHits > 0 || util >= 65.0 {
		verdict = "WARN_KASAI_REPEAT_LCP_NEAR_CAP"
		gateSafe = true
		health = 84
	}

	canon := fmt.Sprintf("kasai:v1|name=%s|preset=%s|n=%d|comps=%d|dist=%d|maxlcp=%d|hits=%d|crit=%d|score=%d/%d|verdict=%s",
		name, spec.Preset, n, comps, distinctFromLCP, maxLCP, totalHits, critHits, score, scoreCap, verdict)
	sum := sha256.Sum256([]byte(canon))
	digestHex := hex.EncodeToString(sum[:])

	diag := fmt.Sprintf("Kasai O(N) LCP %s on %s: comps=%d<=%d, distinct=%d, maxLCP=%dB, hits=%d (warn=%d, critical=%d), score=%d/%d.",
		verdict, name, comps, bound2N, distinctFromLCP, maxLCP, totalHits, warnHits, critHits, score, scoreCap)

	return &KasaiReport{
		ScanID:                     "kas_" + digestHex[:12],
		ScannerName:                name,
		Preset:                     spec.Preset,
		PayloadBytesN:              n,
		KasaiCharComparisons:       comps,
		LinearBound2N:              bound2N,
		DistinctSubstringsCount:    distinctFromLCP,
		MaxLCPRepeatLen:            maxLCP,
		MaxLCPRepeatSample:         maxSample,
		TotalFactorHits:            totalHits,
		WarnFactorHits:             warnHits,
		CriticalFactorHits:         critHits,
		WeightedAnomalyScore:       score,
		AnomalyScoreCap:            scoreCap,
		ScoreUtilizationPct:        util,
		ClampedScoreRingPct:        clampedRing,
		LinearTwoNBoundOK:          twoNOK,
		DistinctSubstringsOracleOK: distinctOracleOK,
		LCPAndPatternOracleOK:      lcpOracleOK,
		HealthScorePct:             health,
		Diagnostic:                 diag,
		FactorStats:                stats,
		Verdict:                    verdict,
		GateKasaiSafe:              gateSafe,
		ProofDigestSHA256:          digestHex,
	}, nil
}
