// Package dc3skew implements Karkkainen, Sanders & Burkhardt's (JACM 2006)
// O(N) Difference-Cover Modulo-3 (DC3 / Skew) recursive suffix-array construction
// (2/3 sample i mod 3 != 0 + linear i mod 3 == 0 induction & O(1) merge) in 100% Go stdlib.
package dc3skew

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

// DC3PatternSpec defines one telemetry factor queried over the DC3 Suffix Array.
type DC3PatternSpec struct {
	FactorID      string `json:"factor_id"`
	Pattern       string `json:"pattern"`
	Severity      string `json:"severity"`
	AnomalyWeight int    `json:"anomaly_weight"`
}

// DC3SkewSpec configures a DC3 / Skew Modulo-3 Suffix-Array telemetry scan.
type DC3SkewSpec struct {
	ScannerName     string           `json:"scanner_name"`
	Preset          string           `json:"preset"`
	PayloadText     string           `json:"payload_text"`
	Patterns        []DC3PatternSpec `json:"patterns"`
	AnomalyScoreCap int              `json:"anomaly_score_cap"`
}

// DC3FactorStat records DC3 suffix-array interval and modulo-3 bucket distribution per factor.
type DC3FactorStat struct {
	FactorID       string `json:"factor_id"`
	Pattern        string `json:"pattern"`
	Severity       string `json:"severity"`
	Occurrences    int    `json:"occurrences"`
	SALoIndex      int    `json:"sa_lo_index"`
	SAHiIndex      int    `json:"sa_hi_index"`
	Mod12SampleHits int   `json:"mod12_sample_hits"`
	Mod0InducedHits int   `json:"mod0_induced_hits"`
}

// DC3SkewReport certifies DC3 recursion depth, radix/merge linearity, and exact suffix-sort parity.
type DC3SkewReport struct {
	ScanID                    string          `json:"scan_id"`
	ScannerName               string          `json:"scanner_name"`
	Preset                    string          `json:"preset"`
	PayloadBytesN             int             `json:"payload_bytes_n"`
	SampleB12Count            int             `json:"sample_b12_count"`
	InducedB0Count            int             `json:"induced_b0_count"`
	RecursionLevels           int             `json:"recursion_levels"`
	RadixPassesTotal          int             `json:"radix_passes_total"`
	MergeComparisons          int             `json:"merge_comparisons"`
	TotalFactorHits           int             `json:"total_factor_hits"`
	WarnFactorHits            int             `json:"warn_factor_hits"`
	CriticalFactorHits        int             `json:"critical_factor_hits"`
	WeightedAnomalyScore      int             `json:"weighted_anomaly_score"`
	AnomalyScoreCap           int             `json:"anomaly_score_cap"`
	ScoreUtilizationPct       float64         `json:"score_utilization_pct"`
	ClampedScoreRingPct       int             `json:"clamped_score_ring_pct"`
	CoverMod3PartitionOK      bool            `json:"cover_mod3_partition_ok"`
	SuffixPermutationValidOK  bool            `json:"suffix_permutation_valid_ok"`
	DirectSortOracleExactOK   bool            `json:"direct_sort_oracle_exact_ok"`
	HealthScorePct            int             `json:"health_score_pct"`
	Diagnostic                string          `json:"diagnostic"`
	FactorStats               []DC3FactorStat `json:"factor_stats"`
	Verdict                   string          `json:"verdict"`
	GateDC3SkewSafe           bool            `json:"gate_dc3_skew_safe"`
	ProofDigestSHA256         string          `json:"proof_digest_sha256"`
}

type dc3Counters struct {
	levels      int
	radixPasses int
	mergeComps  int
}

func radixPass(a, b, r []int, offset, n, K int, cnt *dc3Counters) {
	cnt.radixPasses++
	c := make([]int, K+1)
	for i := 0; i < n; i++ {
		c[r[a[i]+offset]]++
	}
	sum := 0
	for i := 0; i <= K; i++ {
		t := c[i]
		c[i] = sum
		sum += t
	}
	for i := 0; i < n; i++ {
		v := r[a[i]+offset]
		b[c[v]] = a[i]
		c[v]++
	}
}

func leqPair(a1, a2, b1, b2 int) bool {
	return a1 < b1 || (a1 == b1 && a2 <= b2)
}

func leqTriple(a1, a2, a3, b1, b2, b3 int) bool {
	return a1 < b1 || (a1 == b1 && leqPair(a2, a3, b2, b3))
}

func skewSuffixArray(s []int, n, K int, cnt *dc3Counters) []int {
	cnt.levels++
	n0 := (n + 2) / 3
	n1 := (n + 1) / 3
	n2 := n / 3
	n02 := n0 + n2

	s12 := make([]int, n02+3)
	sa12 := make([]int, n02+3)
	s0 := make([]int, n0)
	sa0 := make([]int, n0)

	pIdx := 0
	for i := 0; i < n+(n0-n1); i++ {
		if i%3 != 0 {
			s12[pIdx] = i
			pIdx++
		}
	}

	radixPass(s12, sa12, s, 2, n02, K, cnt)
	radixPass(sa12, s12, s, 1, n02, K, cnt)
	radixPass(s12, sa12, s, 0, n02, K, cnt)

	name := 0
	c0, c1, c2 := -1, -1, -1
	for i := 0; i < n02; i++ {
		pos := sa12[i]
		if s[pos] != c0 || s[pos+1] != c1 || s[pos+2] != c2 {
			name++
			c0, c1, c2 = s[pos], s[pos+1], s[pos+2]
		}
		if pos%3 == 1 {
			s12[pos/3] = name
		} else {
			s12[pos/3+n0] = name
		}
	}

	if name < n02 {
		subSA := skewSuffixArray(s12, n02, name, cnt)
		copy(sa12, subSA)
		for i := 0; i < n02; i++ {
			s12[sa12[i]] = i + 1
		}
	} else {
		for i := 0; i < n02; i++ {
			sa12[s12[i]-1] = i
		}
	}

	jIdx := 0
	for i := 0; i < n02; i++ {
		if sa12[i] < n0 {
			s0[jIdx] = 3 * sa12[i]
			jIdx++
		}
	}
	radixPass(s0, sa0, s, 0, n0, K, cnt)

	sa := make([]int, n)
	p := 0
	t := n0 - n1
	k := 0
	getI := func() int {
		if sa12[t] < n0 {
			return sa12[t]*3 + 1
		}
		return (sa12[t]-n0)*3 + 2
	}

	for k < n {
		i := getI()
		j := sa0[p]
		cnt.mergeComps++
		var cond bool
		if sa12[t] < n0 {
			cond = leqPair(s[i], s12[sa12[t]+n0], s[j], s12[j/3])
		} else {
			cond = leqTriple(s[i], s[i+1], s12[sa12[t]-n0+1], s[j], s[j+1], s12[j/3+n0])
		}
		if cond {
			sa[k] = i
			k++
			t++
			if t == n02 {
				for p < n0 && k < n {
					sa[k] = sa0[p]
					p++
					k++
				}
			}
		} else {
			sa[k] = j
			k++
			p++
			if p == n0 {
				for t < n02 && k < n {
					sa[k] = getI()
					t++
					k++
				}
			}
		}
	}
	return sa
}

// BuildSuffixArrayDC3 constructs SA[0..n-1] in O(N) worst-case time via Karkkainen-Sanders DC3.
func BuildSuffixArrayDC3(text []byte) (sa []int, levels int, radixPasses int, mergeComps int) {
	n := len(text)
	if n == 0 {
		return nil, 0, 0, 0
	}
	if n == 1 {
		return []int{0}, 1, 0, 0
	}
	s := make([]int, n+3)
	for i, b := range text {
		s[i] = int(b) + 1
	}
	var cnt dc3Counters
	sa = skewSuffixArray(s, n, 256, &cnt)
	return sa, cnt.levels, cnt.radixPasses, cnt.mergeComps
}

func countViaSA(text []byte, sa []int, pat []byte) (cnt, lo, hi int) {
	n, m := len(sa), len(pat)
	if m == 0 || n == 0 {
		return 0, 0, 0
	}
	lo = sort.Search(n, func(k int) bool {
		suf := text[sa[k]:]
		if len(suf) > m {
			suf = suf[:m]
		}
		return bytes.Compare(suf, pat) >= 0
	})
	hi = sort.Search(n, func(k int) bool {
		suf := text[sa[k]:]
		if len(suf) > m {
			suf = suf[:m]
		}
		return bytes.Compare(suf, pat) > 0
	})
	if hi < lo {
		return 0, lo, lo
	}
	return hi - lo, lo, hi
}

// PresetDC3SkewSpec returns deterministic DC3 / Skew Modulo-3 telemetry scenarios.
func PresetDC3SkewSpec(preset, scannerName string) DC3SkewSpec {
	name := strings.TrimSpace(scannerName)
	if name == "" {
		name = "dc3skew-mod3-v67"
	}
	switch strings.TrimSpace(preset) {
	case "skew_mod3_retry_cluster_near_cap_warn", "mod3_warn":
		seg := "TRACE_V67::MOD12_SAMPLE_OK::MOD0_INDUCE_RETRY::HEARTBEAT|"
		return DC3SkewSpec{
			ScannerName:     name,
			Preset:          "skew_mod3_retry_cluster_near_cap_warn",
			PayloadText:     strings.Repeat(seg, 6),
			AnomalyScoreCap: 100,
			Patterns: []DC3PatternSpec{
				{FactorID: "DC3-FAC-01", Pattern: "MOD12_SAMPLE_OK", Severity: "info", AnomalyWeight: 2},
				{FactorID: "DC3-FAC-02", Pattern: "MOD0_INDUCE_RETRY", Severity: "warn", AnomalyWeight: 11},
				{FactorID: "DC3-FAC-03", Pattern: "SPLIT_COVER_BREACH", Severity: "critical", AnomalyWeight: 30},
			},
		}
	case "critical_dc3_cascade_storm_breach", "cascade_breach":
		seg := "TRACE_V67::MOD0_INDUCE_RETRY::SPLIT_COVER_BREACH::ABORT|"
		return DC3SkewSpec{
			ScannerName:     name,
			Preset:          "critical_dc3_cascade_storm_breach",
			PayloadText:     strings.Repeat(seg, 6),
			AnomalyScoreCap: 100,
			Patterns: []DC3PatternSpec{
				{FactorID: "DC3-FAC-01", Pattern: "TRACE_V67", Severity: "info", AnomalyWeight: 1},
				{FactorID: "DC3-FAC-02", Pattern: "MOD0_INDUCE_RETRY", Severity: "warn", AnomalyWeight: 5},
				{FactorID: "DC3-FAC-03", Pattern: "SPLIT_COVER_BREACH", Severity: "critical", AnomalyWeight: 22},
			},
		}
	default:
		seg := "SPAN_V67::DC3_DIFFERENCE_COVER_CLEAN::NONROOT_EXEC_200::AUDIT_OK|"
		return DC3SkewSpec{
			ScannerName:     name,
			Preset:          "certified_dc3_skew_mod3_linear_clean",
			PayloadText:     strings.Repeat(seg, 5),
			AnomalyScoreCap: 100,
			Patterns: []DC3PatternSpec{
				{FactorID: "DC3-FAC-01", Pattern: "DC3_DIFFERENCE_COVER_CLEAN", Severity: "info", AnomalyWeight: 2},
				{FactorID: "DC3-FAC-02", Pattern: "NONROOT_EXEC_200", Severity: "info", AnomalyWeight: 2},
				{FactorID: "DC3-FAC-03", Pattern: "MOD0_INDUCE_RETRY", Severity: "warn", AnomalyWeight: 10},
				{FactorID: "DC3-FAC-04", Pattern: "SPLIT_COVER_BREACH", Severity: "critical", AnomalyWeight: 30},
			},
		}
	}
}

// ScanDC3Skew builds the DC3 Suffix Array and verifies modulo-3 partition, permutation, and oracle parity.
func ScanDC3Skew(spec DC3SkewSpec) (*DC3SkewReport, error) {
	name := strings.TrimSpace(spec.ScannerName)
	if name == "" {
		name = "dc3skew-mod3-v67"
	}
	text := []byte(spec.PayloadText)
	if len(text) == 0 {
		return nil, errors.New("dc3skew: payload_text must be non-empty")
	}
	if len(spec.Patterns) == 0 {
		return nil, errors.New("dc3skew: at least one pattern is required")
	}
	scoreCap := spec.AnomalyScoreCap
	if scoreCap <= 0 {
		scoreCap = 100
	}

	n := len(text)
	sa, levels, radixPasses, mergeComps := BuildSuffixArrayDC3(text)

	b0Cnt := (n + 2) / 3
	b12Cnt := n - b0Cnt
	partitionOK := b0Cnt+b12Cnt == n && len(sa) == n

	seen := make([]bool, n)
	permOK := len(sa) == n
	for _, pos := range sa {
		if pos < 0 || pos >= n || seen[pos] {
			permOK = false
			break
		}
		seen[pos] = true
	}

	oracleSA := make([]int, n)
	for i := 0; i < n; i++ {
		oracleSA[i] = i
	}
	sort.Slice(oracleSA, func(i, j int) bool {
		return bytes.Compare(text[oracleSA[i]:], text[oracleSA[j]:]) < 0
	})
	oracleOK := permOK
	for k := 0; k < n && oracleOK; k++ {
		if sa[k] != oracleSA[k] {
			oracleOK = false
		}
	}

	totalHits := 0
	warnHits := 0
	critHits := 0
	score := 0
	stats := make([]DC3FactorStat, 0, len(spec.Patterns))
	for _, p := range spec.Patterns {
		pat := []byte(p.Pattern)
		cnt, lo, hi := countViaSA(text, sa, pat)
		m12, m0 := 0, 0
		for k := lo; k < hi && k < n; k++ {
			if sa[k]%3 == 0 {
				m0++
			} else {
				m12++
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
		stats = append(stats, DC3FactorStat{
			FactorID:        p.FactorID,
			Pattern:         p.Pattern,
			Severity:        sev,
			Occurrences:     cnt,
			SALoIndex:       lo,
			SAHiIndex:       hi,
			Mod12SampleHits: m12,
			Mod0InducedHits: m0,
		})
	}

	util := math.Round((float64(score)/float64(scoreCap))*1000.0) / 10.0
	clampedRing := min(100, max(0, int(math.Round(util))))

	verdict := "CERTIFIED_DC3_SKEW_MOD3_LINEAR_CLEAN"
	gateSafe := true
	health := 100
	if !partitionOK || !permOK || !oracleOK || critHits > 0 || score > scoreCap {
		verdict = "BREACH_DC3_SKEW_CASCADE_CAP"
		gateSafe = false
		health = 22
	} else if warnHits > 0 || util >= 65.0 {
		verdict = "WARN_DC3_SKEW_MOD3_NEAR_CAP"
		gateSafe = true
		health = 84
	}

	canon := fmt.Sprintf("dc3skew:v1|name=%s|preset=%s|n=%d|b12=%d|b0=%d|lvls=%d|radix=%d|merge=%d|hits=%d|score=%d/%d|verdict=%s",
		name, spec.Preset, n, b12Cnt, b0Cnt, levels, radixPasses, mergeComps, totalHits, score, scoreCap, verdict)
	sum := sha256.Sum256([]byte(canon))
	digestHex := hex.EncodeToString(sum[:])

	diag := fmt.Sprintf("DC3/Skew Mod-3 %s on %s: N=%d (B12=%d, B0=%d), levels=%d, radixPasses=%d, mergeComps=%d, score=%d/%d.",
		verdict, name, n, b12Cnt, b0Cnt, levels, radixPasses, mergeComps, score, scoreCap)

	return &DC3SkewReport{
		ScanID:                   "dc3_" + digestHex[:12],
		ScannerName:              name,
		Preset:                   spec.Preset,
		PayloadBytesN:            n,
		SampleB12Count:           b12Cnt,
		InducedB0Count:           b0Cnt,
		RecursionLevels:          levels,
		RadixPassesTotal:         radixPasses,
		MergeComparisons:         mergeComps,
		TotalFactorHits:          totalHits,
		WarnFactorHits:           warnHits,
		CriticalFactorHits:       critHits,
		WeightedAnomalyScore:     score,
		AnomalyScoreCap:          scoreCap,
		ScoreUtilizationPct:      util,
		ClampedScoreRingPct:      clampedRing,
		CoverMod3PartitionOK:     partitionOK,
		SuffixPermutationValidOK: permOK,
		DirectSortOracleExactOK:  oracleOK,
		HealthScorePct:           health,
		Diagnostic:               diag,
		FactorStats:              stats,
		Verdict:                  verdict,
		GateDC3SkewSafe:          gateSafe,
		ProofDigestSHA256:        digestHex,
	}, nil
}
