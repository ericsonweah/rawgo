// Package inducedsa implements Nong-Zhang-Chan (IEEE Trans. Comput., 2011) O(N) linear-time
// L/S-type & Leftmost-S (LMS) induced-sorting suffix array construction, Kasai O(N) LCP,
// factor interval search, and direct suffix-oracle parity verification (490th RawGo Primitive).
package inducedsa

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

// FactorQuery defines a telemetry substring factor searched in the induced suffix array.
type FactorQuery struct {
	FactorID string `json:"factor_id"`
	Pattern  string `json:"pattern"`
	Severity string `json:"severity"` // "info", "warn", "critical"
	Weight   int    `json:"weight"`
}

// InducedSASpec configures a Nong-Zhang-Chan SA-IS telemetry scan.
type InducedSASpec struct {
	ScannerName     string        `json:"scanner_name"`
	Preset          string        `json:"preset"`
	Payload         string        `json:"payload"`
	Factors         []FactorQuery `json:"factors"`
	AnomalyScoreCap int           `json:"anomaly_score_cap"`
}

// InducedSAFactorStat summarizes SA interval and occurrence telemetry for one factor.
type InducedSAFactorStat struct {
	FactorID    string `json:"factor_id"`
	Pattern     string `json:"pattern"`
	Severity    string `json:"severity"`
	Occurrences int    `json:"occurrences"`
	SALoIndex   int    `json:"sa_lo_index"`
	SAHiIndex   int    `json:"sa_hi_index"`
	FirstOffset int    `json:"first_offset"`
}

// InducedSAReport summarizes a verified Nong-Zhang-Chan linear-time induced-sorting scan.
type InducedSAReport struct {
	ScanID                    string                `json:"scan_id"`
	ScannerName               string                `json:"scanner_name"`
	Preset                    string                `json:"preset"`
	PayloadBytesN             int                   `json:"payload_bytes_n"`
	STypeSuffixCount          int                   `json:"s_type_suffix_count"`
	LTypeSuffixCount          int                   `json:"l_type_suffix_count"`
	LMSSubstringCount         int                   `json:"lms_substring_count"`
	RecursionDepth            int                   `json:"recursion_depth"`
	MaxLCPHeight              int                   `json:"max_lcp_height"`
	TotalFactorHits           int                   `json:"total_factor_hits"`
	WarnFactorHits            int                   `json:"warn_factor_hits"`
	CriticalFactorHits        int                   `json:"critical_factor_hits"`
	WeightedAnomalyScore      int                   `json:"weighted_anomaly_score"`
	AnomalyScoreCap           int                   `json:"anomaly_score_cap"`
	ScoreUtilizationPct       float64               `json:"score_utilization_pct"`
	ClampedScoreRingPct       int                   `json:"clamped_score_ring_pct"`
	LMSHalfLengthBoundOK      bool                  `json:"lms_half_length_bound_ok"`
	DirectSuffixOracleExactOK bool                  `json:"direct_suffix_oracle_exact_ok"`
	KasaiLCPOracleExactOK     bool                  `json:"kasai_lcp_oracle_exact_ok"`
	HealthScorePct            int                   `json:"health_score_pct"`
	Diagnostic                string                `json:"diagnostic"`
	FactorStats               []InducedSAFactorStat `json:"factor_stats"`
	Verdict                   string                `json:"verdict"`
	GateInducedSASafe         bool                  `json:"gate_induced_sa_safe"`
	ProofDigestSHA256         string                `json:"proof_digest_sha256"`
}

// BuildInducedSuffixArray constructs the exact suffix array SA[0..n-1] (excluding sentinel)
// for raw byte slice text in O(N) linear time using Nong-Zhang-Chan L/S/LMS induced sorting.
func BuildInducedSuffixArray(text []byte) (sa []int, sCount, lCount, lmsCount, depth int) {
	n := len(text)
	if n == 0 {
		return nil, 0, 0, 0, 0
	}
	s := make([]int, n+1)
	for i := 0; i < n; i++ {
		s[i] = int(text[i]) + 1
	}
	s[n] = 0
	fullSA, sCnt, lCnt, lmsCnt, recDepth := saisCore(s, 257)
	return fullSA[1:], sCnt - 1, lCnt, lmsCnt, recDepth
}

func saisCore(s []int, alphaSize int) ([]int, int, int, int, int) {
	n := len(s)
	isS := make([]bool, n)
	isS[n-1] = true
	sCnt := 1
	for i := n - 2; i >= 0; i-- {
		if s[i] < s[i+1] || (s[i] == s[i+1] && isS[i+1]) {
			isS[i] = true
			sCnt++
		}
	}
	lCnt := n - sCnt

	isLMS := func(i int) bool {
		return i > 0 && isS[i] && !isS[i-1]
	}

	var lmsPositions []int
	for i := 1; i < n; i++ {
		if isLMS(i) {
			lmsPositions = append(lmsPositions, i)
		}
	}
	lmsCnt := len(lmsPositions)

	bucketSizes := make([]int, alphaSize)
	for _, ch := range s {
		bucketSizes[ch]++
	}
	bucketHeads := func() []int {
		h := make([]int, alphaSize)
		sum := 0
		for c := 0; c < alphaSize; c++ {
			h[c] = sum
			sum += bucketSizes[c]
		}
		return h
	}
	bucketTails := func() []int {
		t := make([]int, alphaSize)
		sum := 0
		for c := 0; c < alphaSize; c++ {
			sum += bucketSizes[c]
			t[c] = sum - 1
		}
		return t
	}

	induceSort := func(sa []int, orderedLMS []int) {
		for i := range sa {
			sa[i] = -1
		}
		tails := bucketTails()
		for i := len(orderedLMS) - 1; i >= 0; i-- {
			pos := orderedLMS[i]
			c := s[pos]
			sa[tails[c]] = pos
			tails[c]--
		}
		heads := bucketHeads()
		for i := 0; i < n; i++ {
			p := sa[i]
			if p > 0 && !isS[p-1] {
				c := s[p-1]
				sa[heads[c]] = p - 1
				heads[c]++
			}
		}
		tails = bucketTails()
		for i := n - 1; i >= 0; i-- {
			p := sa[i]
			if p > 0 && isS[p-1] {
				c := s[p-1]
				sa[tails[c]] = p - 1
				tails[c]--
			}
		}
	}

	sa := make([]int, n)
	induceSort(sa, lmsPositions)

	lmsSubEqual := func(a, b int) bool {
		if a == b {
			return true
		}
		k := 0
		for {
			if a+k >= n || b+k >= n {
				return false
			}
			if s[a+k] != s[b+k] || isS[a+k] != isS[b+k] {
				return false
			}
			if k > 0 && (isLMS(a+k) || isLMS(b+k)) {
				return isLMS(a+k) && isLMS(b+k)
			}
			k++
		}
	}

	lmsNames := make([]int, n)
	for i := range lmsNames {
		lmsNames[i] = -1
	}
	curName := 0
	prevLMS := -1
	for _, p := range sa {
		if isLMS(p) {
			if prevLMS != -1 && !lmsSubEqual(prevLMS, p) {
				curName++
			}
			lmsNames[p] = curName
			prevLMS = p
		}
	}
	numUniqueNames := curName + 1

	s1 := make([]int, lmsCnt)
	for idx, pos := range lmsPositions {
		s1[idx] = lmsNames[pos]
	}

	orderedLMS := make([]int, lmsCnt)
	recDepth := 1
	if numUniqueNames < lmsCnt {
		sa1, _, _, _, subDepth := saisCore(s1, numUniqueNames)
		recDepth += subDepth
		for i := 0; i < lmsCnt; i++ {
			orderedLMS[i] = lmsPositions[sa1[i]]
		}
	} else {
		for i := 0; i < lmsCnt; i++ {
			orderedLMS[s1[i]] = lmsPositions[i]
		}
	}

	induceSort(sa, orderedLMS)
	return sa, sCnt, lCnt, lmsCnt, recDepth
}

// BuildKasaiLCP computes the O(N) Kasai LCP array where LCP[i] = lcp(text[SA[i-1]:], text[SA[i]:]) for i >= 1.
func BuildKasaiLCP(text []byte, sa []int) []int {
	n := len(sa)
	if n == 0 {
		return nil
	}
	rank := make([]int, n)
	for i, pos := range sa {
		rank[pos] = i
	}
	lcp := make([]int, n)
	h := 0
	for i := 0; i < n; i++ {
		r := rank[i]
		if r == 0 {
			h = 0
			continue
		}
		j := sa[r-1]
		for i+h < n && j+h < n && text[i+h] == text[j+h] {
			h++
		}
		lcp[r] = h
		if h > 0 {
			h--
		}
	}
	return lcp
}

func searchFactorInterval(text []byte, sa []int, pat []byte) (lo, hi int) {
	n := len(sa)
	m := len(pat)
	lo = sort.Search(n, func(i int) bool {
		suf := text[sa[i]:]
		if len(suf) > m {
			suf = suf[:m]
		}
		return bytes.Compare(suf, pat) >= 0
	})
	hi = sort.Search(n, func(i int) bool {
		suf := text[sa[i]:]
		if len(suf) > m {
			suf = suf[:m]
		}
		return bytes.Compare(suf, pat) > 0
	})
	return lo, hi
}

func directOracleSAAndLCP(text []byte) ([]int, []int) {
	n := len(text)
	sa := make([]int, n)
	for i := range sa {
		sa[i] = i
	}
	sort.Slice(sa, func(i, j int) bool {
		return bytes.Compare(text[sa[i]:], text[sa[j]:]) < 0
	})
	lcp := make([]int, n)
	for i := 1; i < n; i++ {
		a, b := text[sa[i-1]:], text[sa[i]:]
		k := 0
		for k < len(a) && k < len(b) && a[k] == b[k] {
			k++
		}
		lcp[i] = k
	}
	return sa, lcp
}

// PresetInducedSASpec returns one of the three canonical 490th-milestone SA-IS telemetry presets.
func PresetInducedSASpec(preset, scannerName string) InducedSASpec {
	name := strings.TrimSpace(scannerName)
	if name == "" {
		name = "induced-sa-490-v71"
	}
	p := strings.ToLower(strings.TrimSpace(preset))
	if p == "" {
		p = "certified_induced_sa_lms_490_clean"
	}

	baseClean := strings.Repeat("trace_id=490_sais_lms_bucket=ok_http_200_lat_ms=3_mississippi_abracadabra_", 6)
	switch p {
	case "lms_bucket_recursion_near_cap_warn":
		payload := baseClean + strings.Repeat("sais_lms_tie_recurse_warn=1_banana_anana_", 4)
		return InducedSASpec{
			ScannerName:     name,
			Preset:          p,
			Payload:         payload,
			AnomalyScoreCap: 100,
			Factors: []FactorQuery{
				{FactorID: "SAIS-490-01", Pattern: "sais_lms_bucket=ok", Severity: "info", Weight: 2},
				{FactorID: "SAIS-490-02", Pattern: "sais_lms_tie_recurse_warn=1", Severity: "warn", Weight: 18},
				{FactorID: "SAIS-490-03", Pattern: "panic_segfault_core_dumped", Severity: "critical", Weight: 90},
			},
		}
	case "critical_induced_sa_storm_breach":
		payload := baseClean +
			"panic_segfault_core_dumped:oom_killer_invoked;panic_segfault_core_dumped:epoch_split;" +
			"sais_lms_tie_recurse_warn=1"
		return InducedSASpec{
			ScannerName:     name,
			Preset:          p,
			Payload:         payload,
			AnomalyScoreCap: 100,
			Factors: []FactorQuery{
				{FactorID: "SAIS-490-01", Pattern: "sais_lms_bucket=ok", Severity: "info", Weight: 2},
				{FactorID: "SAIS-490-02", Pattern: "sais_lms_tie_recurse_warn=1", Severity: "warn", Weight: 18},
				{FactorID: "SAIS-490-03", Pattern: "panic_segfault_core_dumped", Severity: "critical", Weight: 65},
			},
		}
	default:
		return InducedSASpec{
			ScannerName:     name,
			Preset:          "certified_induced_sa_lms_490_clean",
			Payload:         baseClean,
			AnomalyScoreCap: 100,
			Factors: []FactorQuery{
				{FactorID: "SAIS-490-01", Pattern: "sais_lms_bucket=ok", Severity: "info", Weight: 2},
				{FactorID: "SAIS-490-02", Pattern: "mississippi_abracadabra", Severity: "info", Weight: 1},
				{FactorID: "SAIS-490-03", Pattern: "sais_lms_tie_recurse_warn=1", Severity: "warn", Weight: 18},
				{FactorID: "SAIS-490-04", Pattern: "panic_segfault_core_dumped", Severity: "critical", Weight: 90},
			},
		}
	}
}

// ScanInducedSA builds the Nong-Zhang-Chan SA-IS suffix array and Kasai LCP array, verifies
// LMS <= (N+1)/2 density and direct oracle parity, evaluates all factor intervals, and signs a SHA-256 digest.
func ScanInducedSA(spec InducedSASpec) (*InducedSAReport, error) {
	name := strings.TrimSpace(spec.ScannerName)
	if name == "" {
		return nil, errors.New("inducedsa: scanner_name is required")
	}
	if len(spec.Payload) == 0 {
		return nil, errors.New("inducedsa: non-empty payload is required")
	}
	if len(spec.Factors) == 0 {
		return nil, errors.New("inducedsa: at least one factor query is required")
	}
	capScore := spec.AnomalyScoreCap
	if capScore <= 0 {
		capScore = 100
	}

	raw := []byte(spec.Payload)
	n := len(raw)
	sa, sCnt, lCnt, lmsCnt, recDepth := BuildInducedSuffixArray(raw)
	lcp := BuildKasaiLCP(raw, sa)
	wantSA, wantLCP := directOracleSAAndLCP(raw)

	saExact := len(sa) == len(wantSA)
	if saExact {
		for i := range sa {
			if sa[i] != wantSA[i] {
				saExact = false
				break
			}
		}
	}
	lcpExact := len(lcp) == len(wantLCP)
	maxLCP := 0
	for i := range lcp {
		if lcp[i] > maxLCP {
			maxLCP = lcp[i]
		}
		if lcpExact && lcp[i] != wantLCP[i] {
			lcpExact = false
		}
	}
	lmsBoundOK := lmsCnt <= (n+1)/2

	fStats := make([]InducedSAFactorStat, 0, len(spec.Factors))
	totalHits := 0
	warnHits := 0
	critHits := 0
	score := 0

	for _, fq := range spec.Factors {
		pat := []byte(fq.Pattern)
		if len(pat) == 0 {
			return nil, fmt.Errorf("inducedsa: empty factor pattern in %q", fq.FactorID)
		}
		lo, hi := searchFactorInterval(raw, sa, pat)
		occ := max(0, hi-lo)
		firstOff := -1
		for idx := lo; idx < hi; idx++ {
			if firstOff == -1 || sa[idx] < firstOff {
				firstOff = sa[idx]
			}
		}
		totalHits += occ
		score += occ * max(1, fq.Weight)
		switch strings.ToLower(strings.TrimSpace(fq.Severity)) {
		case "warn":
			warnHits += occ
		case "critical":
			critHits += occ
		}
		fStats = append(fStats, InducedSAFactorStat{
			FactorID:    fq.FactorID,
			Pattern:     fq.Pattern,
			Severity:    fq.Severity,
			Occurrences: occ,
			SALoIndex:   lo,
			SAHiIndex:   hi,
			FirstOffset: firstOff,
		})
	}

	utilPct := math.Round((float64(score)/float64(capScore))*10000) / 100
	ringPct := int(math.Round(utilPct))
	if ringPct < 0 {
		ringPct = 0
	}
	if ringPct > 100 {
		ringPct = 100
	}

	verdict := "CERTIFIED_INDUCED_SA_LMS_CLEAN"
	gateSafe := true
	health := 100
	if !saExact || !lcpExact || !lmsBoundOK || critHits > 0 || score > capScore {
		verdict = "BREACH_INDUCED_SA_ANOMALY_CAP"
		gateSafe = false
		health = 20
	} else if warnHits > 0 || utilPct >= 75.0 {
		verdict = "WARN_INDUCED_SA_LMS_TIE_NEAR_CAP"
		gateSafe = true
		health = 85
	}

	diag := fmt.Sprintf(
		"SA-IS (490th) %s on %s: N=%dB (S=%d, L=%d, LMS=%d, depth=%d, maxLCP=%d), hits=%d (warn=%d, crit=%d), score=%d/%d (%.1f%%), saOracle=%v, lcpOracle=%v",
		verdict, name, n, sCnt, lCnt, lmsCnt, recDepth, maxLCP, totalHits, warnHits, critHits, score, capScore, utilPct, saExact, lcpExact,
	)

	h := sha256.New()
	_, _ = fmt.Fprintf(h, "sais490|%s|%s|%d|%d|%d|%d|%d|%d|%v|%v|%v|%s",
		name, spec.Preset, n, sCnt, lCnt, lmsCnt, recDepth, score, saExact, lcpExact, lmsBoundOK, verdict)
	digest := hex.EncodeToString(h.Sum(nil))

	return &InducedSAReport{
		ScanID:                    "isa_" + digest[:12],
		ScannerName:               name,
		Preset:                    spec.Preset,
		PayloadBytesN:             n,
		STypeSuffixCount:          sCnt,
		LTypeSuffixCount:          lCnt,
		LMSSubstringCount:         lmsCnt,
		RecursionDepth:            recDepth,
		MaxLCPHeight:              maxLCP,
		TotalFactorHits:           totalHits,
		WarnFactorHits:            warnHits,
		CriticalFactorHits:        critHits,
		WeightedAnomalyScore:      score,
		AnomalyScoreCap:           capScore,
		ScoreUtilizationPct:       utilPct,
		ClampedScoreRingPct:       ringPct,
		LMSHalfLengthBoundOK:      lmsBoundOK,
		DirectSuffixOracleExactOK: saExact,
		KasaiLCPOracleExactOK:     lcpExact,
		HealthScorePct:            health,
		Diagnostic:                diag,
		FactorStats:               fStats,
		Verdict:                   verdict,
		GateInducedSASafe:         gateSafe,
		ProofDigestSHA256:         digest,
	}, nil
}
