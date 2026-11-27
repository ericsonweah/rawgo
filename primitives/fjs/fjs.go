// Package fjs implements the Franek-Jennings-Smyth (2007) hybrid pattern-matching
// primitive ("A simple fast hybrid pattern-matching algorithm", Journal of Discrete
// Algorithms 5(4):682-690, 2007), combining Sunday's QuickSearch (m+1)-lookahead
// bad-character shifts on the rightmost pattern byte with Knuth-Morris-Pratt strong
// beta' border shifts for guaranteed linear O(N + M) worst-case time.
//
// Zero external or sibling RawGo dependencies.
package fjs

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
)

// PrimitiveOrdinal is FJS's canonical ordinal in the RawGo ecosystem.
const PrimitiveOrdinal = 513

// FJSRule defines a signature pattern for Franek-Jennings-Smyth hybrid scanning.
type FJSRule struct {
	SigID    string `json:"sig_id"`
	Pattern  string `json:"pattern"`
	Severity string `json:"severity"` // "info", "warn", "critical"
	Weight   int    `json:"weight"`
}

// FJSSpec configures a Franek-Jennings-Smyth (2007) certification run.
type FJSSpec struct {
	ScannerName string    `json:"scanner_name"`
	Preset      string    `json:"preset"`
	StreamText  string    `json:"stream_text"`
	Rules       []FJSRule `json:"rules"`
	RiskCap     int       `json:"risk_cap"`
}

// FJSRuleAudit captures per-signature Sunday vs KMP phase telemetry.
type FJSRuleAudit struct {
	SigID              string  `json:"sig_id"`
	Pattern            string  `json:"pattern"`
	PatternLenM        int     `json:"pattern_len_m"`
	Severity           string  `json:"severity"`
	SundayPhaseShifts  int     `json:"sunday_phase_shifts"`
	KMPPhaseShifts     int     `json:"kmp_phase_shifts"`
	FullMPlusOneJumps  int     `json:"full_m_plus_one_jumps"`
	MeanStrideLength   float64 `json:"mean_stride_length"`
	MatchesFound       int     `json:"matches_found"`
	ByteComparisons    int     `json:"byte_comparisons"`
	LinearBound3NOK    bool    `json:"linear_bound_3n_ok"`
	NaiveWorstComps    int     `json:"naive_worst_comps"`
	SavedVsNaiveComps  int     `json:"saved_vs_naive_comps"`
	MatchPositionsHead []int   `json:"match_positions_head,omitempty"`
}

// FJSReport holds the cryptographic proof and operational metrics for FJS (2007).
type FJSReport struct {
	ProofID                 string         `json:"proof_id"`
	PrimitiveOrdinal        int            `json:"primitive_ordinal"`
	ScannerName             string         `json:"scanner_name"`
	Preset                  string         `json:"preset"`
	SignaturesCount         int            `json:"signatures_count"`
	StreamBytesN            int            `json:"stream_bytes_n"`
	TotalSundayShifts       int            `json:"total_sunday_shifts"`
	TotalKMPShifts          int            `json:"total_kmp_shifts"`
	TotalMPlusOneJumps      int            `json:"total_m_plus_one_jumps"`
	OverallMeanStrideLength float64        `json:"overall_mean_stride_length"`
	TotalByteComparisons    int            `json:"total_byte_comparisons"`
	TotalNaiveWorstComps    int            `json:"total_naive_worst_comps"`
	SavedVsNaiveComps       int            `json:"saved_vs_naive_comps"`
	MeanComparisonsPerByte  float64        `json:"mean_comparisons_per_byte"`
	TotalMatchesFound       int            `json:"total_matches_found"`
	WarnMatchesCount        int            `json:"warn_matches_count"`
	CriticalMatchesCount    int            `json:"critical_matches_count"`
	WeightedRiskScore       int            `json:"weighted_risk_score"`
	RiskCap                 int            `json:"risk_cap"`
	RiskUtilizationPct      float64        `json:"risk_utilization_pct"`
	ClampedRiskRingPct      int            `json:"clamped_risk_ring_pct"`
	SundayDeltaBoundsOK     bool           `json:"sunday_delta_bounds_ok"`
	StrongKMPBetaValidOK    bool           `json:"strong_kmp_beta_valid_ok"`
	LinearWorstCase3NOK     bool           `json:"linear_worst_case_3n_ok"`
	BruteForceOracleExactOK bool           `json:"brute_force_oracle_exact_ok"`
	AssuranceScorePct       int            `json:"assurance_score_pct"`
	Diagnostic              string         `json:"diagnostic"`
	RuleStats               []FJSRuleAudit `json:"rule_stats"`
	Verdict                 string         `json:"verdict"`
	GateFJSSafe             bool           `json:"gate_fjs_safe"`
	ProofDigestSHA256       string         `json:"proof_digest_sha256"`
}

// CompiledFJS holds precomputed Sunday QuickSearch Delta' and strong KMP beta' tables.
type CompiledFJS struct {
	Pattern   []byte
	Delta     [256]int
	Border    []int
	BetaPrime []int
}

// CompileFJS precomputes Sunday's (m+1) shift table and strong KMP beta' failure array in O(m + |Sigma|).
func CompileFJS(pattern string) (*CompiledFJS, error) {
	pat := []byte(pattern)
	m := len(pat)
	if m == 0 {
		return nil, errors.New("fjs: pattern must be non-empty")
	}

	c := &CompiledFJS{
		Pattern:   pat,
		Border:    make([]int, m+1),
		BetaPrime: make([]int, m+1),
	}
	for ch := 0; ch < 256; ch++ {
		c.Delta[ch] = m + 1
	}
	for k := 0; k < m; k++ {
		c.Delta[pat[k]] = m - k
	}

	c.Border[0] = -1
	k := -1
	for j := 0; j < m; j++ {
		for k >= 0 && pat[j] != pat[k] {
			k = c.Border[k]
		}
		k++
		c.Border[j+1] = k
	}

	c.BetaPrime[0] = -1
	for j := 1; j < m; j++ {
		bj := c.Border[j]
		if pat[j] != pat[bj] {
			c.BetaPrime[j] = bj
		} else {
			c.BetaPrime[j] = c.BetaPrime[bj]
		}
	}
	c.BetaPrime[m] = c.Border[m]
	return c, nil
}

// Search executes the exact Franek-Jennings-Smyth (2007) hybrid search over text,
// returning all 0-based match offsets along with Sunday/KMP shift telemetry.
func (c *CompiledFJS) Search(text []byte) (matches []int, comps, sundayShifts, kmpShifts, mPlusOneJumps, totalSteps int) {
	n := len(text)
	m := len(c.Pattern)
	if m == 0 || n < m {
		return nil, 0, 0, 0, 0, 0
	}

	if m == 1 {
		p0 := c.Pattern[0]
		i := 0
		for i < n {
			comps++
			if text[i] == p0 {
				matches = append(matches, i)
			}
			sundayShifts++
			totalSteps++
			if i+1 >= n {
				break
			}
			sh := c.Delta[text[i+1]]
			if sh == 2 {
				mPlusOneJumps++
			}
			i += sh
		}
		return matches, comps, sundayShifts, kmpShifts, mPlusOneJumps, totalSteps
	}

	i := 0
	j := 0
	for i <= n-m {
		if j == 0 {
			// Sunday Phase: match rightmost byte P[m-1] first using T[i+m] lookahead jumps.
			for {
				comps++
				if c.Pattern[m-1] == text[i+m-1] {
					break
				}
				sundayShifts++
				totalSteps++
				if i+m >= n {
					return matches, comps, sundayShifts, kmpShifts, mPlusOneJumps, totalSteps
				}
				sh := c.Delta[text[i+m]]
				if sh == m+1 {
					mPlusOneJumps++
				}
				i += sh
				if i > n-m {
					return matches, comps, sundayShifts, kmpShifts, mPlusOneJumps, totalSteps
				}
			}
			// P[m-1] == T[i+m-1] is already verified; scan prefix j = 0 .. m-2.
			for j < m-1 {
				comps++
				if c.Pattern[j] != text[i+j] {
					break
				}
				j++
			}
			if j == m-1 {
				matches = append(matches, i)
				nextJ := c.Border[m]
				i += m - nextJ
				j = nextJ
				kmpShifts++
				totalSteps++
			} else {
				nextJ := c.BetaPrime[j]
				i += j - nextJ
				if nextJ > 0 {
					j = nextJ
					kmpShifts++
				} else {
					j = 0
					sundayShifts++
				}
				totalSteps++
			}
		} else {
			// KMP Phase: prefix P[0..j-1] is carried over from a non-empty border; scan j .. m-1.
			for j < m {
				comps++
				if c.Pattern[j] != text[i+j] {
					break
				}
				j++
			}
			if j == m {
				matches = append(matches, i)
				nextJ := c.Border[m]
				i += m - nextJ
				j = nextJ
				kmpShifts++
				totalSteps++
			} else {
				nextJ := c.BetaPrime[j]
				i += j - nextJ
				if nextJ > 0 {
					j = nextJ
				} else {
					j = 0
				}
				kmpShifts++
				totalSteps++
			}
		}
	}
	return matches, comps, sundayShifts, kmpShifts, mPlusOneJumps, totalSteps
}

func verifyTablesSound(c *CompiledFJS) (deltaOK, betaOK bool) {
	m := len(c.Pattern)
	for b := 0; b < 256; b++ {
		want := m + 1
		for k := 0; k < m; k++ {
			if c.Pattern[k] == byte(b) {
				want = m - k
			}
		}
		if c.Delta[b] != want || c.Delta[b] < 1 || c.Delta[b] > m+1 {
			return false, false
		}
	}
	if c.BetaPrime[0] != -1 {
		return true, false
	}
	for j := 1; j < m; j++ {
		bp := c.BetaPrime[j]
		if bp >= j || bp < -1 {
			return true, false
		}
		if bp >= 0 {
			if string(c.Pattern[:bp]) != string(c.Pattern[j-bp:j]) || c.Pattern[bp] == c.Pattern[j] {
				return true, false
			}
		}
	}
	bm := c.Border[m]
	if bm < 0 || bm >= m || string(c.Pattern[:bm]) != string(c.Pattern[m-bm:]) {
		return true, false
	}
	return true, true
}

func naiveMatches(text []byte, pat string) []int {
	p := []byte(pat)
	m := len(p)
	if m == 0 || len(text) < m {
		return nil
	}
	var out []int
	for i := 0; i <= len(text)-m; i++ {
		ok := true
		for j := 0; j < m; j++ {
			if text[i+j] != p[j] {
				ok = false
				break
			}
		}
		if ok {
			out = append(out, i)
		}
	}
	return out
}

// PresetFJSSpec returns deterministic presets for clean, warn-drift, and critical-breach host streams.
func PresetFJSSpec(preset, scannerName string) FJSSpec {
	name := strings.TrimSpace(scannerName)
	if name == "" {
		name = "fjs-hybrid-v77"
	}
	p := strings.ToLower(strings.TrimSpace(preset))
	baseRules := []FJSRule{
		{SigID: "FJS-DOCKER-SOCK", Pattern: "/var/run/docker.sock", Severity: "critical", Weight: 55},
		{SigID: "FJS-IMDS-TOKEN", Pattern: "X-aws-ec2-metadata-token", Severity: "critical", Weight: 50},
		{SigID: "FJS-HOST-REWRITE", Pattern: "X-Forwarded-Host: internal", Severity: "warn", Weight: 32},
		{SigID: "FJS-HEALTH-200", Pattern: "HTTP/1.1 200 OK", Severity: "info", Weight: 2},
	}

	switch p {
	case "elevated_fjs_drift_warn", "warn":
		stream := strings.Repeat(
			"GET /healthz HTTP/1.1\r\nHost: edge.pilot.internal\r\nX-Forwarded-Host: internal.corp\r\nHTTP/1.1 200 OK\r\n\r\n",
			2,
		)
		return FJSSpec{
			ScannerName: name,
			Preset:      "elevated_fjs_drift_warn",
			StreamText:  stream,
			Rules:       baseRules,
			RiskCap:     100,
		}
	case "critical_fjs_breach", "breach", "critical":
		stream := strings.Repeat(
			"GET /proxy?unix=/var/run/docker.sock HTTP/1.1\r\nX-aws-ec2-metadata-token: leaked\r\nX-Forwarded-Host: internal\r\n",
			5,
		)
		return FJSSpec{
			ScannerName: name,
			Preset:      "critical_fjs_breach",
			StreamText:  stream,
			Rules:       baseRules,
			RiskCap:     100,
		}
	default:
		stream := strings.Repeat(
			"GET /api/v1/status HTTP/1.1\r\nHost: app.firstprinciple.internal\r\nAccept: application/json\r\nHTTP/1.1 200 OK\r\n\r\n",
			6,
		)
		return FJSSpec{
			ScannerName: name,
			Preset:      "certified_fjs_clean",
			StreamText:  stream,
			Rules:       baseRules,
			RiskCap:     100,
		}
	}
}

// CertifyFJS compiles all signature rules, runs Franek-Jennings-Smyth (2007) scanning,
// and cross-verifies table soundness, linear O(N) bounds, and brute-force oracle parity.
func CertifyFJS(spec FJSSpec) (*FJSReport, error) {
	text := []byte(spec.StreamText)
	if len(text) == 0 {
		return nil, errors.New("fjs: stream_text must be non-empty")
	}
	if len(spec.Rules) == 0 {
		return nil, errors.New("fjs: at least one rule is required")
	}
	capScore := spec.RiskCap
	if capScore <= 0 {
		capScore = 100
	}
	name := strings.TrimSpace(spec.ScannerName)
	if name == "" {
		name = "fjs-hybrid-v77"
	}
	preset := strings.TrimSpace(spec.Preset)
	if preset == "" {
		preset = "certified_fjs_clean"
	}

	allDeltaOK := true
	allBetaOK := true
	allLinearOK := true
	allOracleOK := true

	var totalSunday, totalKMP, totalMPlusOne, totalComps, totalNaive, totalMatches, warnHits, critHits, riskScore int
	var sumStrides float64
	var strideRules int
	audits := make([]FJSRuleAudit, 0, len(spec.Rules))

	for _, r := range spec.Rules {
		cf, err := CompileFJS(r.Pattern)
		if err != nil {
			return nil, err
		}
		dOK, bOK := verifyTablesSound(cf)
		if !dOK {
			allDeltaOK = false
		}
		if !bOK {
			allBetaOK = false
		}

		matches, comps, sunSh, kmpSh, m1Jumps, steps := cf.Search(text)
		want := naiveMatches(text, r.Pattern)
		if len(matches) != len(want) {
			allOracleOK = false
		} else {
			for idx := range matches {
				if matches[idx] != want[idx] {
					allOracleOK = false
					break
				}
			}
		}

		m := len(cf.Pattern)
		n := len(text)
		linOK := comps <= 3*n+m
		if !linOK {
			allLinearOK = false
		}
		naiveWorst := 0
		if n >= m {
			naiveWorst = (n - m + 1) * m
		}
		saved := naiveWorst - comps
		if saved < 0 {
			saved = 0
		}
		meanStride := float64(n)
		if steps > 0 {
			meanStride = math.Round((float64(n)/float64(steps))*100) / 100
			sumStrides += meanStride
			strideRules++
		}

		sev := strings.ToLower(strings.TrimSpace(r.Severity))
		cnt := len(matches)
		totalMatches += cnt
		switch sev {
		case "critical":
			critHits += cnt
		case "warn":
			warnHits += cnt
		}
		w := r.Weight
		if w <= 0 {
			w = 10
		}
		riskScore += cnt * w

		totalSunday += sunSh
		totalKMP += kmpSh
		totalMPlusOne += m1Jumps
		totalComps += comps
		totalNaive += naiveWorst

		var head []int
		if len(matches) > 4 {
			head = append(head, matches[:4]...)
		} else if len(matches) > 0 {
			head = append(head, matches...)
		}

		audits = append(audits, FJSRuleAudit{
			SigID:              r.SigID,
			Pattern:            r.Pattern,
			PatternLenM:        m,
			Severity:           sev,
			SundayPhaseShifts:  sunSh,
			KMPPhaseShifts:     kmpSh,
			FullMPlusOneJumps:  m1Jumps,
			MeanStrideLength:   meanStride,
			MatchesFound:       cnt,
			ByteComparisons:    comps,
			LinearBound3NOK:    linOK,
			NaiveWorstComps:    naiveWorst,
			SavedVsNaiveComps:  saved,
			MatchPositionsHead: head,
		})
	}

	overallStride := float64(len(text))
	if strideRules > 0 {
		overallStride = math.Round((sumStrides/float64(strideRules))*1000) / 1000
	}
	meanCompsPerByte := math.Round((float64(totalComps)/float64(len(text)*len(spec.Rules)))*10000) / 10000
	utilPct := math.Round((float64(riskScore)/float64(capScore))*1000) / 10
	ringPct := int(math.Round(utilPct))
	if ringPct < 0 {
		ringPct = 0
	}
	if ringPct > 100 {
		ringPct = 100
	}

	verdict := "CERTIFIED_FJS_HYBRID_CLEAN"
	gateSafe := allDeltaOK && allBetaOK && allLinearOK && allOracleOK
	assurance := 99
	if !gateSafe || critHits > 0 || riskScore > capScore {
		verdict = "CRITICAL_FJS_BREACH"
		gateSafe = false
		assurance = 42
	} else if warnHits > 0 || utilPct >= 60.0 {
		verdict = "WARN_FJS_DRIFT"
		gateSafe = false
		assurance = 76
	}

	diag := fmt.Sprintf("FJS(2007) Sunday+KMP: rules=%d bytes=%d sunday=%d kmp=%d m+1_jumps=%d stride=%.2f comps=%d/%d (%s)",
		len(spec.Rules), len(text), totalSunday, totalKMP, totalMPlusOne, overallStride, totalComps, totalNaive, verdict)

	h := sha256.New()
	_, _ = fmt.Fprintf(h, "fjs-v77|%d|%s|%s|%d|%d|%d|%d|%d|%s",
		PrimitiveOrdinal, name, preset, len(text), totalSunday, totalKMP, totalComps, riskScore, verdict)
	digest := hex.EncodeToString(h.Sum(nil))

	return &FJSReport{
		ProofID:                 "fjs_" + digest[:12],
		PrimitiveOrdinal:        PrimitiveOrdinal,
		ScannerName:             name,
		Preset:                  preset,
		SignaturesCount:         len(spec.Rules),
		StreamBytesN:            len(text),
		TotalSundayShifts:       totalSunday,
		TotalKMPShifts:          totalKMP,
		TotalMPlusOneJumps:      totalMPlusOne,
		OverallMeanStrideLength: overallStride,
		TotalByteComparisons:    totalComps,
		TotalNaiveWorstComps:    totalNaive,
		SavedVsNaiveComps:       max(0, totalNaive-totalComps),
		MeanComparisonsPerByte:  meanCompsPerByte,
		TotalMatchesFound:       totalMatches,
		WarnMatchesCount:        warnHits,
		CriticalMatchesCount:    critHits,
		WeightedRiskScore:       riskScore,
		RiskCap:                 capScore,
		RiskUtilizationPct:      utilPct,
		ClampedRiskRingPct:      ringPct,
		SundayDeltaBoundsOK:     allDeltaOK,
		StrongKMPBetaValidOK:    allBetaOK,
		LinearWorstCase3NOK:     allLinearOK,
		BruteForceOracleExactOK: allOracleOK,
		AssuranceScorePct:       assurance,
		Diagnostic:              diag,
		RuleStats:               audits,
		Verdict:                 verdict,
		GateFJSSafe:             gateSafe,
		ProofDigestSHA256:       digest,
	}, nil
}
