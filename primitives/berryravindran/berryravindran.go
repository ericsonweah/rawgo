// Package berryravindran implements T. Berry & S. Ravindran's (1999) two-character
// lookahead substring search algorithm ("A Fast String Matching Algorithm and
// Experimental Results", Software: Practice and Experience 29(15):1425-1435),
// precomputing a 256x256 shift table BR[T[i+m]][T[i+m+1]] capable of advancing
// up to m + 2 bytes in a single stride with zero external dependencies.
package berryravindran

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
)

// PrimitiveOrdinal marks berryravindran as RawGo's 505th standalone primitive.
const PrimitiveOrdinal = 505

// ErrInvalidBerryRavindranSpec indicates an invalid scanner specification.
var ErrInvalidBerryRavindranSpec = errors.New("berryravindran: invalid specification")

// BerryRavindranRule defines one signature rule scanned via the 2-byte lookahead table.
type BerryRavindranRule struct {
	SigID      string  `json:"sig_id"`
	Pattern    string  `json:"pattern"`
	Severity   string  `json:"severity"` // "info", "warn", "critical"
	RiskWeight float64 `json:"risk_weight"`
}

// BerryRavindranSpec configures a multi-rule Berry-Ravindran stream certification run.
type BerryRavindranSpec struct {
	ScannerName string               `json:"scanner_name"`
	Preset      string               `json:"preset"`
	Payload     string               `json:"payload"`
	RiskCap     float64              `json:"risk_cap"`
	Rules       []BerryRavindranRule `json:"rules"`
}

// BerryRavindranRuleStat records per-signature 2-byte lookahead stride and comparison telemetry.
type BerryRavindranRuleStat struct {
	SigID              string  `json:"sig_id"`
	Pattern            string  `json:"pattern"`
	PatternLenM        int     `json:"pattern_len_m"`
	Severity           string  `json:"severity"`
	WindowsAligned     int     `json:"windows_aligned"`
	MaxMPlus2Jumps     int     `json:"max_m_plus_2_jumps"`
	MeanStrideLength   float64 `json:"mean_stride_length"`
	MatchesFound       int     `json:"matches_found"`
	ByteComparisons    int     `json:"byte_comparisons"`
	NaiveWorstComps    int     `json:"naive_worst_comps"`
	SavedVsNaiveComps  int     `json:"saved_vs_naive_comps"`
}

// BerryRavindranReport summarizes Berry-Ravindran (1999) two-character lookahead stream certification.
type BerryRavindranReport struct {
	ProofID                     string                   `json:"proof_id"`
	PrimitiveOrdinal            int                      `json:"primitive_ordinal"`
	ScannerName                 string                   `json:"scanner_name"`
	Preset                      string                   `json:"preset"`
	SignaturesCount             int                      `json:"signatures_count"`
	StreamBytesN                int                      `json:"stream_bytes_n"`
	TotalWindowsAligned         int                      `json:"total_windows_aligned"`
	TotalMPlus2MaxJumps         int                      `json:"total_m_plus_2_max_jumps"`
	OverallMeanStrideLength     float64                  `json:"overall_mean_stride_length"`
	TotalByteComparisons        int                      `json:"total_byte_comparisons"`
	TotalNaiveWorstComps        int                      `json:"total_naive_worst_comps"`
	SavedVsNaiveComps           int                      `json:"saved_vs_naive_comps"`
	MeanComparisonsPerByte      float64                  `json:"mean_comparisons_per_byte"`
	TotalMatchesFound           int                      `json:"total_matches_found"`
	WarnMatchesCount            int                      `json:"warn_matches_count"`
	CriticalMatchesCount        int                      `json:"critical_matches_count"`
	WeightedRiskScore           float64                  `json:"weighted_risk_score"`
	RiskCap                     float64                  `json:"risk_cap"`
	RiskUtilizationPct          float64                  `json:"risk_utilization_pct"`
	ClampedRiskRingPct          int                      `json:"clamped_risk_ring_pct"`
	TwoCharShiftBoundsSoundOK   bool                     `json:"two_char_shift_bounds_sound_ok"`
	SublinearMPlus2StrideOK     bool                     `json:"sublinear_m_plus_2_stride_ok"`
	BruteForceOracleExactOK     bool                     `json:"brute_force_oracle_exact_ok"`
	AssuranceScorePct           int                      `json:"assurance_score_pct"`
	Diagnostic                  string                   `json:"diagnostic"`
	RuleStats                   []BerryRavindranRuleStat `json:"rule_stats"`
	Verdict                     string                   `json:"verdict"`
	GateBerryRavindranSafe      bool                     `json:"gate_berryravindran_safe"`
	ProofDigestSHA256           string                   `json:"proof_digest_sha256"`
}

// BerryRavindranTable holds the precomputed 256x256 two-byte lookahead shift table and 1-byte tail fallback.
type BerryRavindranTable struct {
	Pattern []byte
	Shift   [256][256]int
	TailQS  [256]int
}

// BuildBerryRavindranTable precomputes BR[a][b] in [1 .. m+2] for lookahead pair (T[i+m], T[i+m+1]).
func BuildBerryRavindranTable(pattern []byte) (*BerryRavindranTable, error) {
	m := len(pattern)
	if m == 0 {
		return nil, fmt.Errorf("%w: empty pattern", ErrInvalidBerryRavindranSpec)
	}
	tbl := &BerryRavindranTable{
		Pattern: append([]byte(nil), pattern...),
	}
	// 1. Default shift = m + 2 when neither a nor b aligns with any compatible offset.
	for a := 0; a < 256; a++ {
		tbl.TailQS[a] = m + 1
		for b := 0; b < 256; b++ {
			tbl.Shift[a][b] = m + 2
		}
	}
	// 2. Shift = m + 1 when T[i+m+1] == P[0].
	p0 := pattern[0]
	for a := 0; a < 256; a++ {
		tbl.Shift[a][p0] = m + 1
	}
	// 3. Shifts m down to 2 when (T[i+m], T[i+m+1]) == (P[j], P[j+1]) for j = 0 .. m-2.
	for j := 0; j <= m-2; j++ {
		tbl.Shift[pattern[j]][pattern[j+1]] = m - j
	}
	// 4. Shift = 1 when T[i+m] == P[m-1].
	pm1 := pattern[m-1]
	for b := 0; b < 256; b++ {
		tbl.Shift[pm1][b] = 1
	}
	// Sunday 1-byte fallback for the penultimate boundary i + m == n - 1 where T[i+m+1] is past EOF.
	for j := 0; j < m; j++ {
		tbl.TailQS[pattern[j]] = m - j
	}
	return tbl, nil
}

// BerryRavindranScanResult records match positions and two-character lookahead telemetry.
type BerryRavindranScanResult struct {
	Matches            []int
	WindowsAligned     int
	MaxMPlus2Jumps     int
	TotalStrideSteps   int
	ByteComparisons    int
	ShiftBoundsSoundOK bool
}

// BerryRavindranIndexAll finds all occurrences of pattern in text using BR[T[i+m]][T[i+m+1]].
func BerryRavindranIndexAll(text, pattern []byte) (BerryRavindranScanResult, error) {
	tbl, err := BuildBerryRavindranTable(pattern)
	if err != nil {
		return BerryRavindranScanResult{}, err
	}
	n := len(text)
	m := len(tbl.Pattern)
	res := BerryRavindranScanResult{ShiftBoundsSoundOK: true}
	if m > n {
		return res, nil
	}

	i := 0
	for i <= n-m {
		res.WindowsAligned++

		matched := false
		res.ByteComparisons++
		if text[i+m-1] == tbl.Pattern[m-1] {
			if m == 1 {
				matched = true
			} else {
				res.ByteComparisons++
				if text[i] == tbl.Pattern[0] {
					matched = true
					for k := 1; k < m-1; k++ {
						res.ByteComparisons++
						if text[i+k] != tbl.Pattern[k] {
							matched = false
							break
						}
					}
				}
			}
		}
		if matched {
			res.Matches = append(res.Matches, i)
		}

		stride := 1
		if i+m+1 < n {
			stride = tbl.Shift[text[i+m]][text[i+m+1]]
			if stride < 1 || stride > m+2 {
				res.ShiftBoundsSoundOK = false
				stride = max(1, min(m+2, stride))
			}
			if stride == m+2 {
				res.MaxMPlus2Jumps++
			}
		} else if i+m < n {
			stride = tbl.TailQS[text[i+m]]
		} else {
			stride = m + 1
		}

		res.TotalStrideSteps += stride
		i += stride
	}
	return res, nil
}

func naiveIndexAll(text, pattern []byte) []int {
	n, m := len(text), len(pattern)
	if m == 0 || m > n {
		return nil
	}
	var out []int
	for i := 0; i <= n-m; i++ {
		ok := true
		for j := 0; j < m; j++ {
			if text[i+j] != pattern[j] {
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

// PresetBerryRavindranSpec returns deterministic production presets for Berry-Ravindran (1999) scanning.
func PresetBerryRavindranSpec(preset, scannerName string) BerryRavindranSpec {
	name := strings.TrimSpace(scannerName)
	if name == "" {
		name = "berryravindran-2char-v75"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "certified_berryravindran_clean"
	}

	baseClean := strings.Repeat(
		"POST /api/v2/deployments/stage HTTP/1.1\r\nHost: edge-br.rawxforge.internal\r\nContent-Type: application/json\r\nX-Request-ID: req_9921a8c4\r\n\r\n",
		5,
	)

	switch p {
	case "elevated_berryravindran_warn":
		payload := baseClean +
			"X-Forwarded-Host: evil-canary.example.org\r\n" +
			baseClean +
			"X-Forwarded-Host: shadow-probe.example.org\r\n"
		return BerryRavindranSpec{
			ScannerName: name,
			Preset:      p,
			Payload:     payload,
			RiskCap:     100.0,
			Rules: []BerryRavindranRule{
				{SigID: "BR-HOST-SPOOF", Pattern: "X-Forwarded-Host:", Severity: "warn", RiskWeight: 31.0},
				{SigID: "BR-PATH-TRAV", Pattern: "/../../etc/passwd", Severity: "critical", RiskWeight: 72.0},
				{SigID: "BR-JSON-CTYPE", Pattern: "Content-Type: application/json", Severity: "info", RiskWeight: 2.0},
			},
		}

	case "critical_berryravindran_breach":
		payload := baseClean +
			"GET /static/../../etc/passwd HTTP/1.1\r\n" +
			"Authorization: Bearer file:///proc/self/environ\r\n" +
			"X-Forwarded-Host: attacker.internal\r\n"
		return BerryRavindranSpec{
			ScannerName: name,
			Preset:      p,
			Payload:     payload,
			RiskCap:     100.0,
			Rules: []BerryRavindranRule{
				{SigID: "BR-PATH-TRAV", Pattern: "/../../etc/passwd", Severity: "critical", RiskWeight: 72.0},
				{SigID: "BR-PROC-ENVIRON", Pattern: "file:///proc/self/environ", Severity: "critical", RiskWeight: 76.0},
				{SigID: "BR-HOST-SPOOF", Pattern: "X-Forwarded-Host:", Severity: "warn", RiskWeight: 28.0},
			},
		}

	default:
		return BerryRavindranSpec{
			ScannerName: name,
			Preset:      "certified_berryravindran_clean",
			Payload:     baseClean,
			RiskCap:     100.0,
			Rules: []BerryRavindranRule{
				{SigID: "BR-PATH-TRAV", Pattern: "/../../etc/passwd", Severity: "critical", RiskWeight: 72.0},
				{SigID: "BR-PROC-ENVIRON", Pattern: "file:///proc/self/environ", Severity: "critical", RiskWeight: 76.0},
				{SigID: "BR-JSON-CTYPE", Pattern: "Content-Type: application/json", Severity: "info", RiskWeight: 2.0},
			},
		}
	}
}

// CertifyBerryRavindran executes Berry-Ravindran's 2-character lookahead scanner across all rules
// and cross-checks every match list against a deterministic brute-force oracle.
func CertifyBerryRavindran(spec BerryRavindranSpec) (*BerryRavindranReport, error) {
	name := strings.TrimSpace(spec.ScannerName)
	if name == "" {
		name = "berryravindran-2char-v75"
	}
	if len(spec.Payload) == 0 {
		return nil, fmt.Errorf("%w: empty payload stream", ErrInvalidBerryRavindranSpec)
	}
	if len(spec.Rules) == 0 {
		return nil, fmt.Errorf("%w: at least one signature rule is required", ErrInvalidBerryRavindranSpec)
	}
	riskCap := spec.RiskCap
	if riskCap <= 0 || math.IsNaN(riskCap) || math.IsInf(riskCap, 0) {
		riskCap = 100.0
	}

	text := []byte(spec.Payload)
	n := len(text)

	var (
		stats            = make([]BerryRavindranRuleStat, 0, len(spec.Rules))
		totWindows       int
		totMaxJumps      int
		totStrideSteps   int
		totComps         int
		totNaive         int
		totMatches       int
		warnMatches      int
		critMatches      int
		riskScore        float64
		allBoundsOK      = true
		allOracleExactOK = true
	)

	for idx, r := range spec.Rules {
		if len(r.Pattern) == 0 {
			return nil, fmt.Errorf("%w: rule %d has empty pattern", ErrInvalidBerryRavindranSpec, idx)
		}
		sigID := strings.TrimSpace(r.SigID)
		if sigID == "" {
			sigID = fmt.Sprintf("BR-RULE-%02d", idx+1)
		}
		sev := strings.ToLower(strings.TrimSpace(r.Severity))
		if sev != "warn" && sev != "critical" {
			sev = "info"
		}
		w := r.RiskWeight
		if w < 0 || math.IsNaN(w) || math.IsInf(w, 0) {
			w = 0
		}

		patBytes := []byte(r.Pattern)
		scanRes, err := BerryRavindranIndexAll(text, patBytes)
		if err != nil {
			return nil, err
		}
		oracle := naiveIndexAll(text, patBytes)
		if len(scanRes.Matches) != len(oracle) {
			allOracleExactOK = false
		} else {
			for k := range scanRes.Matches {
				if scanRes.Matches[k] != oracle[k] {
					allOracleExactOK = false
					break
				}
			}
		}
		if !scanRes.ShiftBoundsSoundOK {
			allBoundsOK = false
		}

		m := len(patBytes)
		naiveWorst := 0
		if n >= m {
			naiveWorst = m * (n - m + 1)
		}
		saved := max(0, naiveWorst-scanRes.ByteComparisons)
		meanStride := 0.0
		if scanRes.WindowsAligned > 0 {
			meanStride = math.Round((float64(scanRes.TotalStrideSteps)/float64(scanRes.WindowsAligned))*1000.0) / 1000.0
		}

		hits := len(scanRes.Matches)
		totWindows += scanRes.WindowsAligned
		totMaxJumps += scanRes.MaxMPlus2Jumps
		totStrideSteps += scanRes.TotalStrideSteps
		totComps += scanRes.ByteComparisons
		totNaive += naiveWorst
		totMatches += hits

		switch sev {
		case "warn":
			warnMatches += hits
		case "critical":
			critMatches += hits
		}
		riskScore += float64(hits) * w

		stats = append(stats, BerryRavindranRuleStat{
			SigID:             sigID,
			Pattern:           r.Pattern,
			PatternLenM:       m,
			Severity:          sev,
			WindowsAligned:    scanRes.WindowsAligned,
			MaxMPlus2Jumps:    scanRes.MaxMPlus2Jumps,
			MeanStrideLength:  meanStride,
			MatchesFound:      hits,
			ByteComparisons:   scanRes.ByteComparisons,
			NaiveWorstComps:   naiveWorst,
			SavedVsNaiveComps: saved,
		})
	}

	overallMeanStride := 0.0
	if totWindows > 0 {
		overallMeanStride = math.Round((float64(totStrideSteps)/float64(totWindows))*1000.0) / 1000.0
	}
	savedTot := max(0, totNaive-totComps)
	meanPerByte := math.Round((float64(totComps)/float64(max(1, n*len(spec.Rules))))*10000.0) / 10000.0
	sublinearOK := totNaive == 0 || (totComps < totNaive && overallMeanStride > 1.0 && totMaxJumps > 0)

	riskScore = math.Round(riskScore*100.0) / 100.0
	utilPct := math.Round((riskScore/riskCap)*1000.0) / 10.0
	ringPct := int(math.Round(min(100.0, max(0.0, utilPct))))

	verdict := "CERTIFIED_BERRYRAVINDRAN_2CHAR_CLEAN"
	gateSafe := true
	score := 99
	if !allBoundsOK || !allOracleExactOK || critMatches > 0 || riskScore > riskCap {
		verdict = "CRITICAL_BERRYRAVINDRAN_BREACH"
		gateSafe = false
		score = 32
	} else if warnMatches > 0 || utilPct >= 50.0 {
		verdict = "WARN_BERRYRAVINDRAN_DRIFT"
		gateSafe = true
		score = 84
	}

	diag := fmt.Sprintf(
		"Berry-Ravindran(1999) 2-Char Lookahead: rules=%d bytes=%d windows=%d m+2_jumps=%d mean_stride=%.2f comps=%d/%d risk=%.1f/%.1f (%s)",
		len(stats), n, totWindows, totMaxJumps, overallMeanStride, totComps, totNaive, riskScore, riskCap, verdict,
	)

	h := sha256.New()
	_, _ = fmt.Fprintf(h, "berryravindran:v1:%d:%s:%s:%d:%d:%d:%d:%.2f:%t:%t:%s",
		PrimitiveOrdinal, name, spec.Preset, n, totWindows, totMaxJumps, totComps,
		riskScore, allBoundsOK, allOracleExactOK, verdict)
	for _, rs := range stats {
		_, _ = fmt.Fprintf(h, "|%s:%d:%d:%d", rs.SigID, rs.MatchesFound, rs.ByteComparisons, rs.MaxMPlus2Jumps)
	}
	digest := hex.EncodeToString(h.Sum(nil))

	return &BerryRavindranReport{
		ProofID:                   "brvn_" + digest[:12],
		PrimitiveOrdinal:          PrimitiveOrdinal,
		ScannerName:               name,
		Preset:                    spec.Preset,
		SignaturesCount:           len(stats),
		StreamBytesN:              n,
		TotalWindowsAligned:       totWindows,
		TotalMPlus2MaxJumps:       totMaxJumps,
		OverallMeanStrideLength:   overallMeanStride,
		TotalByteComparisons:      totComps,
		TotalNaiveWorstComps:      totNaive,
		SavedVsNaiveComps:         savedTot,
		MeanComparisonsPerByte:    meanPerByte,
		TotalMatchesFound:         totMatches,
		WarnMatchesCount:          warnMatches,
		CriticalMatchesCount:      critMatches,
		WeightedRiskScore:         riskScore,
		RiskCap:                   riskCap,
		RiskUtilizationPct:        utilPct,
		ClampedRiskRingPct:        ringPct,
		TwoCharShiftBoundsSoundOK: allBoundsOK,
		SublinearMPlus2StrideOK:   sublinearOK,
		BruteForceOracleExactOK:   allOracleExactOK,
		AssuranceScorePct:         score,
		Diagnostic:                diag,
		RuleStats:                 stats,
		Verdict:                   verdict,
		GateBerryRavindranSafe:    gateSafe,
		ProofDigestSHA256:         digest,
	}, nil
}
