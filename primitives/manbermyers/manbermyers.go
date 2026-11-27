// Package manbermyers implements the Manber-Myers (SIAM J. Comput. 1993)
// Bucket-Promotion Suffix-Array & LCP-Accelerated Interval Scanner (482nd RawGo primitive).
//
// Zero external or sibling RawGo dependencies (100% Go standard library).
package manbermyers

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strings"
)

// ManberMyersFactor defines one telemetry factor queried via LCP-accelerated binary search.
type ManberMyersFactor struct {
	FactorID string `json:"factor_id"`
	Pattern  string `json:"pattern"`
	Severity string `json:"severity"` // "info", "warn", "critical"
	Weight   int    `json:"weight"`
}

// ManberMyersSpec configures a Manber-Myers suffix-array & LCP-interval scan.
type ManberMyersSpec struct {
	ScannerName     string              `json:"scanner_name"`
	Preset          string              `json:"preset"`
	Payload         string              `json:"payload"`
	Factors         []ManberMyersFactor `json:"factors"`
	AnomalyScoreCap int                 `json:"anomaly_score_cap"`
}

// ManberMyersFactorStat records per-factor SA interval, first offset, and LCP-saved char comparisons.
type ManberMyersFactorStat struct {
	FactorID        string `json:"factor_id"`
	Pattern         string `json:"pattern"`
	Severity        string `json:"severity"`
	Occurrences     int    `json:"occurrences"`
	SALoIndex       int    `json:"sa_lo_index"`
	SAHiIndex       int    `json:"sa_hi_index"`
	FirstOffset     int    `json:"first_offset"`
	LCPBinaryComps  int    `json:"lcp_binary_comps"`
	NaiveBinaryCap  int    `json:"naive_binary_cap"`
}

// ManberMyersReport summarizes a Manber-Myers bucket-promotion & LCP-interval scan.
type ManberMyersReport struct {
	ScanID                    string                  `json:"scan_id"`
	ScannerName               string                  `json:"scanner_name"`
	Preset                    string                  `json:"preset"`
	PayloadBytesN             int                     `json:"payload_bytes_n"`
	DoublingStagesCount       int                     `json:"doubling_stages_count"`
	BucketPromotionsCount     int                     `json:"bucket_promotions_count"`
	SingletonBucketsCount     int                     `json:"singleton_buckets_count"`
	TotalFactorHits           int                     `json:"total_factor_hits"`
	WarnFactorHits            int                     `json:"warn_factor_hits"`
	CriticalFactorHits        int                     `json:"critical_factor_hits"`
	WeightedAnomalyScore      int                     `json:"weighted_anomaly_score"`
	AnomalyScoreCap           int                     `json:"anomaly_score_cap"`
	ScoreUtilizationPct       float64                 `json:"score_utilization_pct"`
	ClampedScoreRingPct       int                     `json:"clamped_score_ring_pct"`
	AllBucketsSingletonOK     bool                    `json:"all_buckets_singleton_ok"`
	DirectSuffixOracleExactOK bool                    `json:"direct_suffix_oracle_exact_ok"`
	LCPAccelIntervalExactOK   bool                    `json:"lcp_accel_interval_exact_ok"`
	HealthScorePct            int                     `json:"health_score_pct"`
	Diagnostic                string                  `json:"diagnostic"`
	FactorStats               []ManberMyersFactorStat `json:"factor_stats"`
	Verdict                   string                  `json:"verdict"`
	GateManberMyersSafe       bool                    `json:"gate_manber_myers_safe"`
	ProofDigestSHA256         string                  `json:"proof_digest_sha256"`
}

// BuildManberMyers constructs POS (suffix array), PRM (inverse rank), and adjacent LCP array
// using Manber & Myers (SIAM J. Comput. 1993) BH/B2H bucket promotion without inner comparison sorts.
func BuildManberMyers(text []byte) (pos []int, prm []int, lcp []int, stages int, promotions int, allSingleton bool) {
	n := len(text)
	if n == 0 {
		return nil, nil, nil, 0, 0, true
	}
	pos = make([]int, n)
	prm = make([]int, n)
	bh := make([]bool, n+1)
	b2h := make([]bool, n+1)
	count := make([]int, n)
	next := make([]int, n)

	// Stage 0: 256-radix counting bucket initialization over single bytes.
	var freq [256]int
	for _, c := range text {
		freq[c]++
	}
	var starts [256]int
	cur := 0
	for c := 0; c < 256; c++ {
		starts[c] = cur
		if freq[c] > 0 {
			bh[cur] = true
		}
		cur += freq[c]
	}
	bh[n] = true
	offsets := starts
	for i, c := range text {
		idx := offsets[c]
		offsets[c]++
		pos[idx] = i
	}
	for i := 0; i < n; i++ {
		if bh[i] {
			cur = i
		}
		prm[pos[i]] = cur
	}

	// Manber-Myers doubling stages: H = 1, 2, 4, ...
	for h := 1; h < n; h <<= 1 {
		buckets := 0
		for i := 0; i < n; {
			j := i + 1
			for j < n && !bh[j] {
				j++
			}
			next[i] = j
			buckets++
			i = j
		}
		if buckets == n {
			break
		}
		stages++

		for i := 0; i < n; i = next[i] {
			count[i] = 0
			for j := i; j < next[i]; j++ {
				prm[pos[j]] = i
			}
		}

		// Promote suffix n-h first (its +h half is empty sentinel, strictly smallest in its bucket).
		d := n - h
		e := prm[d]
		prm[d] = e + count[e]
		count[e]++
		b2h[prm[d]] = true
		promotions++

		for i := 0; i < n; i = next[i] {
			for j := i; j < next[i]; j++ {
				d = pos[j] - h
				if d >= 0 {
					e = prm[d]
					prm[d] = e + count[e]
					count[e]++
					b2h[prm[d]] = true
					promotions++
				}
			}
			for j := i; j < next[i]; j++ {
				d = pos[j] - h
				if d >= 0 && b2h[prm[d]] {
					for k := prm[d] + 1; !bh[k] && b2h[k]; k++ {
						b2h[k] = false
					}
				}
			}
		}

		for i := 0; i < n; i++ {
			pos[prm[i]] = i
			if b2h[i] {
				bh[i] = true
				b2h[i] = false
			}
		}
	}

	singletons := 0
	for i := 0; i < n; i++ {
		prm[pos[i]] = i
		if bh[i] {
			singletons++
		}
	}
	allSingleton = (singletons == n) && bh[n]

	// Adjacent LCP + binary-search midpoint LCP tree (Llcp/Rlcp) for O(m + log N) searches.
	lcp = make([]int, n)
	k := 0
	for i := 0; i < n; i++ {
		r := prm[i]
		if r == 0 {
			k = 0
			continue
		}
		j := pos[r-1]
		for i+k < n && j+k < n && text[i+k] == text[j+k] {
			k++
		}
		lcp[r] = k
		if k > 0 {
			k--
		}
	}
	return pos, prm, lcp, stages, promotions, allSingleton
}

type lcpMidTree struct {
	llcp []int
	rlcp []int
}

func buildLCPMidTree(lcp []int) lcpMidTree {
	n := len(lcp)
	t := lcpMidTree{
		llcp: make([]int, n+2),
		rlcp: make([]int, n+2),
	}
	if n <= 1 {
		return t
	}
	// Precompute segment LCP(L, R) = min_{L < k <= R} lcp[k] at exact binary search midpoints M = (L+R)/2.
	var build func(l, r int) int
	build = func(l, r int) int {
		if r-l <= 1 {
			if r >= 0 && r < n {
				return lcp[r]
			}
			return 0
		}
		m := (l + r) >> 1
		leftV := build(l, m)
		rightV := build(m, r)
		t.llcp[m] = leftV
		t.rlcp[m] = rightV
		if leftV < rightV {
			return leftV
		}
		return rightV
	}
	// Extend virtual right boundary to n: lcp[n] = 0
	ext := make([]int, n+1)
	copy(ext, lcp)
	nExt := len(ext)
	t.llcp = make([]int, nExt+2)
	t.rlcp = make([]int, nExt+2)
	var buildExt func(l, r int) int
	buildExt = func(l, r int) int {
		if r-l <= 1 {
			if r > 0 && r < n {
				return ext[r]
			}
			return 0
		}
		m := (l + r) >> 1
		lv := buildExt(l, m)
		rv := buildExt(m, r)
		t.llcp[m] = lv
		t.rlcp[m] = rv
		if lv < rv {
			return lv
		}
		return rv
	}
	_ = build
	buildExt(0, n)
	return t
}

func lcpCompareFrom(a, b []byte, start int) (shared int, cmp int, comps int) {
	i := start
	for i < len(a) && i < len(b) {
		comps++
		if a[i] < b[i] {
			return i, -1, comps
		}
		if a[i] > b[i] {
			return i, 1, comps
		}
		i++
	}
	if len(a) == len(b) {
		return i, 0, comps
	}
	if len(a) < len(b) {
		return i, -1, comps
	}
	return i, 1, comps
}

// SearchLCPInterval finds [lo, hi) in POS where pat is a prefix of text[POS[idx]:]
// using Manber-Myers Llcp/Rlcp midpoint skipping in O(m + log N) comparisons.
func SearchLCPInterval(text []byte, pos []int, mid lcpMidTree, pat []byte) (lo, hi, comps int) {
	n := len(pos)
	if n == 0 || len(pat) == 0 {
		return 0, 0, 0
	}

	lowerBound := func(strictGreater bool) int {
		// Find smallest idx in [0, n] where suffix(pos[idx]) >= pat (or > pat for upper bound via pat+'\xff' semantics).
		suffAt := func(idx int) []byte {
			if idx < 0 {
				return nil
			}
			if idx >= n {
				return nil
			}
			return text[pos[idx]:]
		}
		cmpTarget := func(suff []byte, skip int) (int, bool) {
			// Returns (matchedPrefixLen, suffIsLessThanBound)
			i := skip
			for i < len(pat) && i < len(suff) {
				comps++
				if suff[i] != pat[i] {
					return i, suff[i] < pat[i]
				}
				i++
			}
			if i == len(pat) {
				// suff starts with pat! For lowerBound (>= pat), suff is NOT less. For upperBound (> pat prefix), suff IS inside prefix range so treat as less!
				return i, strictGreater
			}
			// suff ended before pat => suff < pat lexicographically!
			return i, true
		}

		lPref, lLess := cmpTarget(suffAt(0), 0)
		if !lLess {
			return 0
		}
		L := 0
		R := n
		rPref := 0
		for R-L > 1 {
			M := (L + R) >> 1
			if lPref >= rPref {
				if mid.llcp[M] > lPref {
					L = M
				} else if mid.llcp[M] < lPref {
					R = M
					rPref = mid.llcp[M]
				} else {
					p, less := cmpTarget(suffAt(M), lPref)
					if less {
						L = M
						lPref = p
					} else {
						R = M
						rPref = p
					}
				}
			} else {
				if mid.rlcp[M] > rPref {
					R = M
				} else if mid.rlcp[M] < rPref {
					L = M
					lPref = mid.rlcp[M]
				} else {
					p, less := cmpTarget(suffAt(M), rPref)
					if less {
						L = M
						lPref = p
					} else {
						R = M
						rPref = p
					}
				}
			}
		}
		_ = lcpCompareFrom
		return R
	}

	lo = lowerBound(false)
	hi = lowerBound(true)
	if hi < lo {
		hi = lo
	}
	return lo, hi, comps
}

func directLexSuffixArray(text []byte) []int {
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

// PresetManberMyersSpec returns deterministic Manber-Myers observability scan presets.
func PresetManberMyersSpec(preset, scannerName string) ManberMyersSpec {
	name := strings.TrimSpace(scannerName)
	if name == "" {
		name = "manber-myers-v69"
	}
	switch strings.TrimSpace(preset) {
	case "deep_lcp_bucket_promotion_near_cap_warn":
		payload := strings.Repeat("ts=2026Z lvl=INFO mm_bucket=singleton_ok lcp_accel=ok\n", 4) +
			strings.Repeat("ts=2026Z lvl=WARN mm_deep_tie_retry=backoff_bucket_repromote\n", 5)
		return ManberMyersSpec{
			ScannerName:     name,
			Preset:          "deep_lcp_bucket_promotion_near_cap_warn",
			Payload:         payload,
			AnomalyScoreCap: 100,
			Factors: []ManberMyersFactor{
				{FactorID: "MM-FAC-01", Pattern: "mm_bucket=singleton_ok", Severity: "info", Weight: 2},
				{FactorID: "MM-FAC-02", Pattern: "mm_deep_tie_retry", Severity: "warn", Weight: 14},
				{FactorID: "MM-FAC-03", Pattern: "MM_CASCADE_CORRUPT", Severity: "critical", Weight: 40},
			},
		}
	case "critical_manber_myers_storm_breach":
		payload := strings.Repeat("ts=2026Z lvl=INFO mm_bucket=singleton_ok\n", 3) +
			strings.Repeat("ts=2026Z lvl=CRIT MM_CASCADE_CORRUPT=1 BUCKET_INVARIANT_STORM=1\n", 5)
		return ManberMyersSpec{
			ScannerName:     name,
			Preset:          "critical_manber_myers_storm_breach",
			Payload:         payload,
			AnomalyScoreCap: 100,
			Factors: []ManberMyersFactor{
				{FactorID: "MM-FAC-01", Pattern: "mm_bucket=singleton_ok", Severity: "info", Weight: 2},
				{FactorID: "MM-FAC-02", Pattern: "MM_CASCADE_CORRUPT=1", Severity: "critical", Weight: 20},
				{FactorID: "MM-FAC-03", Pattern: "BUCKET_INVARIANT_STORM=1", Severity: "critical", Weight: 20},
			},
		}
	default:
		payload := strings.Repeat("ts=2026Z lvl=INFO mm_bucket=singleton_ok lcp_accel=exact trace=verified\n", 5)
		return ManberMyersSpec{
			ScannerName:     name,
			Preset:          "certified_manber_myers_bucket_lcp_clean",
			Payload:         payload,
			AnomalyScoreCap: 100,
			Factors: []ManberMyersFactor{
				{FactorID: "MM-FAC-01", Pattern: "mm_bucket=singleton_ok", Severity: "info", Weight: 2},
				{FactorID: "MM-FAC-02", Pattern: "lcp_accel=exact", Severity: "info", Weight: 2},
				{FactorID: "MM-FAC-03", Pattern: "mm_deep_tie_retry", Severity: "warn", Weight: 14},
				{FactorID: "MM-FAC-04", Pattern: "MM_CASCADE_CORRUPT", Severity: "critical", Weight: 40},
			},
		}
	}
}

// ScanManberMyers executes Manber-Myers suffix-array construction and LCP-accelerated factor queries.
func ScanManberMyers(spec ManberMyersSpec) (*ManberMyersReport, error) {
	name := strings.TrimSpace(spec.ScannerName)
	if name == "" {
		return nil, errors.New("manbermyers: scanner_name is required")
	}
	if len(spec.Payload) == 0 {
		return nil, errors.New("manbermyers: non-empty payload is required")
	}
	if len(spec.Factors) == 0 {
		return nil, errors.New("manbermyers: at least one factor is required")
	}
	capScore := spec.AnomalyScoreCap
	if capScore <= 0 {
		capScore = 100
	}

	text := []byte(spec.Payload)
	n := len(text)
	pos, prm, lcp, stages, promotions, allSingleton := BuildManberMyers(text)
	oracleSA := directLexSuffixArray(text)

	oracleOK := len(pos) == n
	for i := 0; oracleOK && i < n; i++ {
		if pos[i] != oracleSA[i] || pos[prm[i]] != i {
			oracleOK = false
		}
	}

	midTree := buildLCPMidTree(lcp)
	lcpExactOK := true
	logCeil := 1
	for (1 << logCeil) < n+2 {
		logCeil++
	}

	fStats := make([]ManberMyersFactorStat, 0, len(spec.Factors))
	totalHits := 0
	warnHits := 0
	critHits := 0
	weightedScore := 0

	for _, f := range spec.Factors {
		pat := []byte(f.Pattern)
		if len(pat) == 0 {
			return nil, fmt.Errorf("manbermyers: empty factor pattern in %s", f.FactorID)
		}
		lo, hi, comps := SearchLCPInterval(text, pos, midTree, pat)
		occ := hi - lo
		firstOff := -1
		var saMatches []int
		for idx := lo; idx < hi; idx++ {
			saMatches = append(saMatches, pos[idx])
			if firstOff == -1 || pos[idx] < firstOff {
				firstOff = pos[idx]
			}
		}
		sort.Ints(saMatches)

		var naive []int
		for i := 0; i <= n-len(pat); i++ {
			if bytes.Equal(text[i:i+len(pat)], pat) {
				naive = append(naive, i)
			}
		}
		if len(saMatches) != len(naive) {
			lcpExactOK = false
		} else {
			for i := range saMatches {
				if saMatches[i] != naive[i] {
					lcpExactOK = false
					break
				}
			}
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

		fStats = append(fStats, ManberMyersFactorStat{
			FactorID:       f.FactorID,
			Pattern:        f.Pattern,
			Severity:       f.Severity,
			Occurrences:    occ,
			SALoIndex:      lo,
			SAHiIndex:      hi,
			FirstOffset:    firstOff,
			LCPBinaryComps: comps,
			NaiveBinaryCap: 2 * len(pat) * logCeil,
		})
	}

	utilPct := (float64(weightedScore) * 100.0) / float64(capScore)
	ringPct := int(utilPct + 0.5)
	if ringPct < 0 {
		ringPct = 0
	} else if ringPct > 100 {
		ringPct = 100
	}

	verdict := "CERTIFIED_MANBER_MYERS_BUCKET_CLEAN"
	safe := true
	if !allSingleton || !oracleOK || !lcpExactOK || critHits > 0 || weightedScore > capScore {
		verdict = "BREACH_MANBER_MYERS_ANOMALY_CAP"
		safe = false
	} else if warnHits > 0 || utilPct >= 75.0 {
		verdict = "WARN_MANBER_MYERS_PROMOTION_NEAR_CAP"
		safe = true
	}

	health := 100
	if !safe {
		health = 22
	} else if verdict == "WARN_MANBER_MYERS_PROMOTION_NEAR_CAP" {
		health = 82
	}

	singletons := 0
	if allSingleton {
		singletons = n
	}

	diag := fmt.Sprintf("Manber-Myers %s on %s: N=%dB, stages=%d, promotions=%d, singletons=%d/%d, score=%d/%d.",
		verdict, name, n, stages, promotions, singletons, n, weightedScore, capScore)

	sum := sha256.Sum256([]byte(fmt.Sprintf("%s|%s|%d|%d|%d|%d|%v|%v|%v|%s",
		name, spec.Preset, n, stages, promotions, weightedScore, allSingleton, oracleOK, lcpExactOK, verdict)))
	digest := hex.EncodeToString(sum[:])

	return &ManberMyersReport{
		ScanID:                    "mm_" + digest[:12],
		ScannerName:               name,
		Preset:                    spec.Preset,
		PayloadBytesN:             n,
		DoublingStagesCount:       stages,
		BucketPromotionsCount:     promotions,
		SingletonBucketsCount:     singletons,
		TotalFactorHits:           totalHits,
		WarnFactorHits:            warnHits,
		CriticalFactorHits:        critHits,
		WeightedAnomalyScore:      weightedScore,
		AnomalyScoreCap:           capScore,
		ScoreUtilizationPct:       utilPct,
		ClampedScoreRingPct:       ringPct,
		AllBucketsSingletonOK:     allSingleton,
		DirectSuffixOracleExactOK: oracleOK,
		LCPAccelIntervalExactOK:   lcpExactOK,
		HealthScorePct:            health,
		Diagnostic:                diag,
		FactorStats:               fStats,
		Verdict:                   verdict,
		GateManberMyersSafe:       safe,
		ProofDigestSHA256:         digest,
	}, nil
}
