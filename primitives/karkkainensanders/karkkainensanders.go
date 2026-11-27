// Package karkkainensanders implements the Burkhardt-Karkkainen-Sanders (JACM 2006)
// Difference-Cover Modulo 7 (DC7 = {1, 2, 4} mod 7) Sublinear-Sample Linear Suffix
// & LCP Scanner (486th standalone RawGo primitive).
//
// Zero external or sibling RawGo dependencies (100% Go standard library).
package karkkainensanders

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strings"
)

// KarkkainenSandersFactor defines one telemetry factor queried over the DC7 suffix index.
type KarkkainenSandersFactor struct {
	FactorID string `json:"factor_id"`
	Pattern  string `json:"pattern"`
	Severity string `json:"severity"` // "info", "warn", "critical"
	Weight   int    `json:"weight"`
}

// KarkkainenSandersSpec configures a Difference-Cover DC7 suffix/LCP scan.
type KarkkainenSandersSpec struct {
	ScannerName     string                    `json:"scanner_name"`
	Preset          string                    `json:"preset"`
	Payload         string                    `json:"payload"`
	Factors         []KarkkainenSandersFactor `json:"factors"`
	AnomalyScoreCap int                       `json:"anomaly_score_cap"`
}

// KarkkainenSandersFactorStat records per-factor SA interval and Kasai LCP span.
type KarkkainenSandersFactorStat struct {
	FactorID    string `json:"factor_id"`
	Pattern     string `json:"pattern"`
	Severity    string `json:"severity"`
	Occurrences int    `json:"occurrences"`
	SALoIndex   int    `json:"sa_lo_index"`
	SAHiIndex   int    `json:"sa_hi_index"`
	FirstOffset int    `json:"first_offset"`
}

// KarkkainenSandersReport summarizes a Difference-Cover DC7 suffix scan (486th Primitive).
type KarkkainenSandersReport struct {
	ScanID                     string                        `json:"scan_id"`
	ScannerName                string                        `json:"scanner_name"`
	Preset                     string                        `json:"preset"`
	PayloadBytesN              int                           `json:"payload_bytes_n"`
	DC7SampleCount             int                           `json:"dc7_sample_count"`
	NonSampleCount             int                           `json:"non_sample_count"`
	RecursionDepth             int                           `json:"recursion_depth"`
	MaxDeltaShiftObserved      int                           `json:"max_delta_shift_observed"`
	TotalFactorHits            int                           `json:"total_factor_hits"`
	WarnFactorHits             int                           `json:"warn_factor_hits"`
	CriticalFactorHits         int                           `json:"critical_factor_hits"`
	WeightedAnomalyScore       int                           `json:"weighted_anomaly_score"`
	AnomalyScoreCap            int                           `json:"anomaly_score_cap"`
	ScoreUtilizationPct        float64                       `json:"score_utilization_pct"`
	ClampedScoreRingPct        int                           `json:"clamped_score_ring_pct"`
	DifferenceCoverMod7ValidOK bool                          `json:"difference_cover_mod7_valid_ok"`
	ConstantDeltaCompareOK     bool                          `json:"constant_delta_compare_ok"`
	DirectSuffixOracleExactOK  bool                          `json:"direct_suffix_oracle_exact_ok"`
	HealthScorePct             int                           `json:"health_score_pct"`
	Diagnostic                 string                        `json:"diagnostic"`
	FactorStats                []KarkkainenSandersFactorStat `json:"factor_stats"`
	Verdict                    string                        `json:"verdict"`
	GateKarkkainenSandersSafe  bool                          `json:"gate_karkkainen_sanders_safe"`
	ProofDigestSHA256          string                        `json:"proof_digest_sha256"`
}

func inDC7(r int) bool {
	m := ((r % 7) + 7) % 7
	return m == 1 || m == 2 || m == 4
}

func buildDC7DeltaTable() (delta [7][7]int, valid bool) {
	valid = true
	for a := 0; a < 7; a++ {
		for b := 0; b < 7; b++ {
			found := -1
			for d := 0; d < 7; d++ {
				if inDC7(a+d) && inDC7(b+d) {
					found = d
					break
				}
			}
			if found < 0 {
				valid = false
			} else {
				delta[a][b] = found
			}
		}
	}
	return delta, valid
}

func radixPassInt(src []int, dst []int, text []int, offset int, n int, alphaMax int) {
	cnt := make([]int, alphaMax+2)
	for _, idx := range src {
		v := 0
		if idx+offset < len(text) {
			v = text[idx+offset]
		}
		cnt[v+1]++
	}
	for i := 1; i < len(cnt); i++ {
		cnt[i] += cnt[i-1]
	}
	for _, idx := range src {
		v := 0
		if idx+offset < len(text) {
			v = text[idx+offset]
		}
		dst[cnt[v]] = idx
		cnt[v]++
	}
	_ = n
}

func dc7SuffixArrayInt(s []int, alphaMax int, delta [7][7]int, depth *int, maxDelta *int) []int {
	n := len(s)
	if n == 0 {
		return nil
	}
	*depth++
	if n <= 14 {
		sa := make([]int, n)
		for i := 0; i < n; i++ {
			sa[i] = i
		}
		sort.Slice(sa, func(i, j int) bool {
			a, b := sa[i], sa[j]
			for a < n && b < n {
				if s[a] != s[b] {
					return s[a] < s[b]
				}
				a++
				b++
			}
			return a > b // shorter suffix is smaller
		})
		return sa
	}

	padded := make([]int, n+24)
	copy(padded, s)

	// Collect DC7 sample positions: i in [0..n] (including virtual sentinel n if needed) with i mod 7 in {1, 2, 4}.
	var B1, B2, B4 []int
	for i := 0; i < n; i++ {
		switch i % 7 {
		case 1:
			B1 = append(B1, i)
		case 2:
			B2 = append(B2, i)
		case 4:
			B4 = append(B4, i)
		}
	}
	// Pad virtual sample sentinels so rank lookup i+d (d<=6) for any i < n is always defined!
	for i := n; i < n+7; i++ {
		switch i % 7 {
		case 1:
			B1 = append(B1, i)
		case 2:
			B2 = append(B2, i)
		case 4:
			B4 = append(B4, i)
		}
	}

	samples := make([]int, 0, len(B1)+len(B2)+len(B4))
	samples = append(samples, B1...)
	samples = append(samples, B2...)
	samples = append(samples, B4...)
	m := len(samples)

	// 7-pass LSB radix sort on 7-tuples s[idx .. idx+6].
	cur := append([]int(nil), samples...)
	buf := make([]int, m)
	for off := 6; off >= 0; off-- {
		radixPassInt(cur, buf, padded, off, n, alphaMax)
		cur, buf = buf, cur
	}

	// Assign 1-based lexicographic names to sorted 7-tuples.
	name := 0
	prev := -1
	posToBlockIdx := make([]int, n+24)
	for i := range posToBlockIdx {
		posToBlockIdx[i] = -1
	}
	// Reduced string R = [block(B1...) , block(B2...) , block(B4...)] with 0-separators so suffixes don't bleed across residue classes!
	len1, len2, len4 := len(B1), len(B2), len(B4)
	for k, p := range B1 {
		posToBlockIdx[p] = k
	}
	for k, p := range B2 {
		posToBlockIdx[p] = len1 + 1 + k
	}
	for k, p := range B4 {
		posToBlockIdx[p] = len1 + 1 + len2 + 1 + k
	}
	rLen := len1 + 1 + len2 + 1 + len4
	reduced := make([]int, rLen)

	equal7 := func(a, b int) bool {
		for k := 0; k < 7; k++ {
			if padded[a+k] != padded[b+k] {
				return false
			}
		}
		return true
	}
	for _, p := range cur {
		if prev < 0 || !equal7(prev, p) {
			name++
			prev = p
		}
		reduced[posToBlockIdx[p]] = name
	}

	// Map reduced indices back to original positions:
	blockIdxToPos := make([]int, rLen)
	for i := range blockIdxToPos {
		blockIdxToPos[i] = -1
	}
	for k, p := range B1 {
		blockIdxToPos[k] = p
	}
	for k, p := range B2 {
		blockIdxToPos[len1+1+k] = p
	}
	for k, p := range B4 {
		blockIdxToPos[len1+1+len2+1+k] = p
	}

	rankD7 := make([]int, n+24)
	if name < m {
		subDepth := 0
		saR := dc7SuffixArrayInt(reduced, name, delta, &subDepth, maxDelta)
		*depth += subDepth
		rk := 1
		for _, rIdx := range saR {
			orig := blockIdxToPos[rIdx]
			if orig >= 0 {
				rankD7[orig] = rk
				rk++
			}
		}
	} else {
		for rk, p := range cur {
			rankD7[p] = rk + 1
		}
	}

	// Now compare ANY two suffixes i, j in [0..n-1] in O(1) time via d = delta[i%7][j%7] <= 6!
	sa := make([]int, n)
	for i := 0; i < n; i++ {
		sa[i] = i
	}
	sort.Slice(sa, func(aIdx, bIdx int) bool {
		i, j := sa[aIdx], sa[bIdx]
		d := delta[i%7][j%7]
		if d > *maxDelta {
			*maxDelta = d
		}
		for k := 0; k < d; k++ {
			if padded[i+k] != padded[j+k] {
				return padded[i+k] < padded[j+k]
			}
		}
		return rankD7[i+d] < rankD7[j+d]
	})
	return sa
}

// BuildDC7SuffixArray constructs SA, Rank, and LCP via Burkhardt-Karkkainen DC7 = {1,2,4} mod 7.
func BuildDC7SuffixArray(text []byte) (sa []int, rank []int, lcp []int, sampleCnt int, depth int, maxDelta int, coverValid bool) {
	delta, valid := buildDC7DeltaTable()
	n := len(text)
	if n == 0 {
		return nil, nil, nil, 0, 0, 0, valid
	}
	sInt := make([]int, n)
	for i, c := range text {
		sInt[i] = int(c) + 1
		if inDC7(i) {
			sampleCnt++
		}
	}
	sa = dc7SuffixArrayInt(sInt, 257, delta, &depth, &maxDelta)
	rank = make([]int, n)
	for i, p := range sa {
		rank[p] = i
	}
	lcp = make([]int, n)
	k := 0
	for i := 0; i < n; i++ {
		r := rank[i]
		if r == 0 {
			k = 0
			continue
		}
		j := sa[r-1]
		for i+k < n && j+k < n && text[i+k] == text[j+k] {
			k++
		}
		lcp[r] = k
		if k > 0 {
			k--
		}
	}
	return sa, rank, lcp, sampleCnt, depth, maxDelta, valid
}

func directDC7Oracle(text []byte) []int {
	n := len(text)
	sa := make([]int, n)
	for i := 0; i < n; i++ {
		sa[i] = i
	}
	sort.Slice(sa, func(i, j int) bool {
		return bytes.Compare(text[sa[i]:], text[sa[j]:]) < 0
	})
	return sa
}

// PresetKarkkainenSandersSpec returns deterministic DC7 suffix-scan presets.
func PresetKarkkainenSandersSpec(preset, scannerName string) KarkkainenSandersSpec {
	name := strings.TrimSpace(scannerName)
	if name == "" {
		name = "dc7-karkkainen-v70"
	}
	switch strings.TrimSpace(preset) {
	case "dc7_recursive_tie_near_cap_warn":
		payload := strings.Repeat("ts=2026Z lvl=INFO dc7_cover=1_2_4_mod7 sample_ratio=3_7\n", 4) +
			strings.Repeat("ts=2026Z lvl=WARN dc7_heptad_tie_recurse=backoff_retry\n", 5)
		return KarkkainenSandersSpec{
			ScannerName:     name,
			Preset:          "dc7_recursive_tie_near_cap_warn",
			Payload:         payload,
			AnomalyScoreCap: 100,
			Factors: []KarkkainenSandersFactor{
				{FactorID: "DC7-FAC-01", Pattern: "dc7_cover=1_2_4_mod7", Severity: "info", Weight: 2},
				{FactorID: "DC7-FAC-02", Pattern: "dc7_heptad_tie_recurse", Severity: "warn", Weight: 14},
				{FactorID: "DC7-FAC-03", Pattern: "DC7_COVER_CORRUPTION", Severity: "critical", Weight: 40},
			},
		}
	case "critical_dc7_cascade_storm_breach":
		payload := strings.Repeat("ts=2026Z lvl=INFO dc7_cover=1_2_4_mod7\n", 3) +
			strings.Repeat("ts=2026Z lvl=CRIT DC7_COVER_CORRUPTION=1 HEPTAD_RANK_STORM=1\n", 5)
		return KarkkainenSandersSpec{
			ScannerName:     name,
			Preset:          "critical_dc7_cascade_storm_breach",
			Payload:         payload,
			AnomalyScoreCap: 100,
			Factors: []KarkkainenSandersFactor{
				{FactorID: "DC7-FAC-01", Pattern: "dc7_cover=1_2_4_mod7", Severity: "info", Weight: 2},
				{FactorID: "DC7-FAC-02", Pattern: "DC7_COVER_CORRUPTION=1", Severity: "critical", Weight: 20},
				{FactorID: "DC7-FAC-03", Pattern: "HEPTAD_RANK_STORM=1", Severity: "critical", Weight: 20},
			},
		}
	default:
		payload := strings.Repeat("ts=2026Z lvl=INFO dc7_cover=1_2_4_mod7 sample_ratio=3_7 delta_cap=6\n", 5)
		return KarkkainenSandersSpec{
			ScannerName:     name,
			Preset:          "certified_dc7_karkkainen_sanders_clean",
			Payload:         payload,
			AnomalyScoreCap: 100,
			Factors: []KarkkainenSandersFactor{
				{FactorID: "DC7-FAC-01", Pattern: "dc7_cover=1_2_4_mod7", Severity: "info", Weight: 2},
				{FactorID: "DC7-FAC-02", Pattern: "sample_ratio=3_7", Severity: "info", Weight: 2},
				{FactorID: "DC7-FAC-03", Pattern: "dc7_heptad_tie_recurse", Severity: "warn", Weight: 14},
				{FactorID: "DC7-FAC-04", Pattern: "DC7_COVER_CORRUPTION", Severity: "critical", Weight: 40},
			},
		}
	}
}

// ScanKarkkainenSanders executes Difference-Cover DC7 suffix construction and factor verification.
func ScanKarkkainenSanders(spec KarkkainenSandersSpec) (*KarkkainenSandersReport, error) {
	name := strings.TrimSpace(spec.ScannerName)
	if name == "" {
		return nil, errors.New("karkkainensanders: scanner_name is required")
	}
	if len(spec.Payload) == 0 {
		return nil, errors.New("karkkainensanders: non-empty payload is required")
	}
	if len(spec.Factors) == 0 {
		return nil, errors.New("karkkainensanders: at least one factor is required")
	}
	capScore := spec.AnomalyScoreCap
	if capScore <= 0 {
		capScore = 100
	}

	text := []byte(spec.Payload)
	n := len(text)
	sa, rank, _, samples, depth, maxDelta, coverOK := BuildDC7SuffixArray(text)
	oracle := directDC7Oracle(text)

	oracleOK := len(sa) == n
	for i := 0; oracleOK && i < n; i++ {
		if sa[i] != oracle[i] || sa[rank[i]] != i {
			oracleOK = false
		}
	}
	deltaOK := maxDelta >= 0 && maxDelta <= 6

	fStats := make([]KarkkainenSandersFactorStat, 0, len(spec.Factors))
	totalHits := 0
	warnHits := 0
	critHits := 0
	weightedScore := 0

	for _, f := range spec.Factors {
		pat := []byte(f.Pattern)
		if len(pat) == 0 {
			return nil, fmt.Errorf("karkkainensanders: empty factor pattern in %s", f.FactorID)
		}
		lo := sort.Search(n, func(idx int) bool {
			return bytes.Compare(text[sa[idx]:], pat) >= 0
		})
		hi := sort.Search(n, func(idx int) bool {
			suff := text[sa[idx]:]
			if len(suff) >= len(pat) && bytes.Equal(suff[:len(pat)], pat) {
				return false
			}
			return bytes.Compare(suff, pat) > 0
		})
		occ := hi - lo
		firstOff := -1
		for idx := lo; idx < hi; idx++ {
			if firstOff == -1 || sa[idx] < firstOff {
				firstOff = sa[idx]
			}
		}

		var naiveCnt int
		for i := 0; i <= n-len(pat); i++ {
			if bytes.Equal(text[i:i+len(pat)], pat) {
				naiveCnt++
			}
		}
		if occ != naiveCnt {
			oracleOK = false
		}

		totalHits += occ
		switch f.Severity {
		case "critical":
			critHits += occ
		case "warn":
			warnHits += occ
		}
		w := f.Weight
		if w <= 0 {
			w = 1
		}
		weightedScore += occ * w

		fStats = append(fStats, KarkkainenSandersFactorStat{
			FactorID:    f.FactorID,
			Pattern:     f.Pattern,
			Severity:    f.Severity,
			Occurrences: occ,
			SALoIndex:   lo,
			SAHiIndex:   hi,
			FirstOffset: firstOff,
		})
	}

	utilPct := (float64(weightedScore) * 100.0) / float64(capScore)
	ringPct := int(utilPct + 0.5)
	if ringPct < 0 {
		ringPct = 0
	} else if ringPct > 100 {
		ringPct = 100
	}

	verdict := "CERTIFIED_DC7_DIFFERENCE_COVER_CLEAN"
	safe := true
	if !coverOK || !deltaOK || !oracleOK || critHits > 0 || weightedScore > capScore {
		verdict = "BREACH_DC7_DIFFERENCE_COVER_CAP"
		safe = false
	} else if warnHits > 0 || utilPct >= 75.0 {
		verdict = "WARN_DC7_RECURSIVE_TIE_NEAR_CAP"
		safe = true
	}

	health := 100
	if !safe {
		health = 22
	} else if verdict == "WARN_DC7_RECURSIVE_TIE_NEAR_CAP" {
		health = 82
	}

	diag := fmt.Sprintf("DC7 Karkkainen-Sanders %s on %s: N=%dB, samples=%d (3N/7), depth=%d, maxDelta=%d<=6, score=%d/%d.",
		verdict, name, n, samples, depth, maxDelta, weightedScore, capScore)

	sum := sha256.Sum256([]byte(fmt.Sprintf("%s|%s|%d|%d|%d|%d|%v|%v|%v|%s",
		name, spec.Preset, n, samples, depth, weightedScore, coverOK, deltaOK, oracleOK, verdict)))
	digest := hex.EncodeToString(sum[:])

	return &KarkkainenSandersReport{
		ScanID:                     "dc7_" + digest[:12],
		ScannerName:                name,
		Preset:                     spec.Preset,
		PayloadBytesN:              n,
		DC7SampleCount:             samples,
		NonSampleCount:             n - samples,
		RecursionDepth:             depth,
		MaxDeltaShiftObserved:      maxDelta,
		TotalFactorHits:            totalHits,
		WarnFactorHits:             warnHits,
		CriticalFactorHits:         critHits,
		WeightedAnomalyScore:       weightedScore,
		AnomalyScoreCap:            capScore,
		ScoreUtilizationPct:        utilPct,
		ClampedScoreRingPct:        ringPct,
		DifferenceCoverMod7ValidOK: coverOK,
		ConstantDeltaCompareOK:     deltaOK,
		DirectSuffixOracleExactOK:  oracleOK,
		HealthScorePct:             health,
		Diagnostic:                 diag,
		FactorStats:                fStats,
		Verdict:                    verdict,
		GateKarkkainenSandersSafe:  safe,
		ProofDigestSHA256:          digest,
	}, nil
}
