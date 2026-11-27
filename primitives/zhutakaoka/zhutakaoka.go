// Package zhutakaoka implements R. F. Zhu & T. Takaoka's (1987) two-character
// hashed Boyer-Moore string matching algorithm ("On Improving the Average Case
// of the Boyer-Moore String Matching Algorithm", The Computer Journal 30(3):257-267),
// combining a 256x256 two-byte bad-character shift table ztBc[T[i+m-2]][T[i+m-1]]
// with exact Boyer-Moore strong good-suffix shifts with zero external dependencies.
package zhutakaoka

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
)

// PrimitiveOrdinal marks zhutakaoka as RawGo's 509th standalone primitive.
const PrimitiveOrdinal = 509

// ErrInvalidZhuTakaokaSpec indicates an invalid scanner specification.
var ErrInvalidZhuTakaokaSpec = errors.New("zhutakaoka: invalid specification")

// ZhuTakaokaRule defines one signature rule scanned via Zhu-Takaoka's dual shift tables.
type ZhuTakaokaRule struct {
	SigID      string  `json:"sig_id"`
	Pattern    string  `json:"pattern"`
	Severity   string  `json:"severity"` // "info", "warn", "critical"
	RiskWeight float64 `json:"risk_weight"`
}

// ZhuTakaokaSpec configures a multi-rule Zhu-Takaoka stream certification run.
type ZhuTakaokaSpec struct {
	ScannerName string           `json:"scanner_name"`
	Preset      string           `json:"preset"`
	Payload     string           `json:"payload"`
	RiskCap     float64          `json:"risk_cap"`
	Rules       []ZhuTakaokaRule `json:"rules"`
}

// ZhuTakaokaRuleStat records per-signature 2-byte bad-char vs good-suffix stride telemetry.
type ZhuTakaokaRuleStat struct {
	SigID             string  `json:"sig_id"`
	Pattern           string  `json:"pattern"`
	PatternLenM       int     `json:"pattern_len_m"`
	Severity          string  `json:"severity"`
	WindowsAligned    int     `json:"windows_aligned"`
	ZTBcWonCount      int     `json:"zt_bc_won_count"`
	BMGsWonCount      int     `json:"bm_gs_won_count"`
	TiedShiftCount    int     `json:"tied_shift_count"`
	FullMShiftsCount  int     `json:"full_m_shifts_count"`
	MeanStrideLength  float64 `json:"mean_stride_length"`
	MatchesFound      int     `json:"matches_found"`
	ByteComparisons   int     `json:"byte_comparisons"`
	NaiveWorstComps   int     `json:"naive_worst_comps"`
	SavedVsNaiveComps int     `json:"saved_vs_naive_comps"`
}

// ZhuTakaokaReport summarizes Zhu-Takaoka (1987) two-byte Boyer-Moore stream certification.
type ZhuTakaokaReport struct {
	ProofID                   string               `json:"proof_id"`
	PrimitiveOrdinal          int                  `json:"primitive_ordinal"`
	ScannerName               string               `json:"scanner_name"`
	Preset                    string               `json:"preset"`
	SignaturesCount           int                  `json:"signatures_count"`
	StreamBytesN              int                  `json:"stream_bytes_n"`
	TotalWindowsAligned       int                  `json:"total_windows_aligned"`
	TotalZTBcWonWindows       int                  `json:"total_zt_bc_won_windows"`
	TotalBMGsWonWindows       int                  `json:"total_bm_gs_won_windows"`
	TotalFullMShifts          int                  `json:"total_full_m_shifts"`
	OverallMeanStrideLength   float64              `json:"overall_mean_stride_length"`
	TotalByteComparisons      int                  `json:"total_byte_comparisons"`
	TotalNaiveWorstComps      int                  `json:"total_naive_worst_comps"`
	SavedVsNaiveComps         int                  `json:"saved_vs_naive_comps"`
	MeanComparisonsPerByte    float64              `json:"mean_comparisons_per_byte"`
	TotalMatchesFound         int                  `json:"total_matches_found"`
	WarnMatchesCount          int                  `json:"warn_matches_count"`
	CriticalMatchesCount      int                  `json:"critical_matches_count"`
	WeightedRiskScore         float64              `json:"weighted_risk_score"`
	RiskCap                   float64              `json:"risk_cap"`
	RiskUtilizationPct        float64              `json:"risk_utilization_pct"`
	ClampedRiskRingPct        int                  `json:"clamped_risk_ring_pct"`
	TwoByteBCBoundsSoundOK    bool                 `json:"two_byte_bc_bounds_sound_ok"`
	GoodSuffixBoundsSoundOK   bool                 `json:"good_suffix_bounds_sound_ok"`
	BruteForceOracleExactOK   bool                 `json:"brute_force_oracle_exact_ok"`
	AssuranceScorePct         int                  `json:"assurance_score_pct"`
	Diagnostic                string               `json:"diagnostic"`
	RuleStats                 []ZhuTakaokaRuleStat `json:"rule_stats"`
	Verdict                   string               `json:"verdict"`
	GateZhuTakaokaSafe        bool                 `json:"gate_zhutakaoka_safe"`
	ProofDigestSHA256         string               `json:"proof_digest_sha256"`
}

// ZhuTakaokaTable stores the precomputed 256x256 2-byte bad-character table and strong good-suffix shifts.
type ZhuTakaokaTable struct {
	Pattern []byte
	ZTBc    [256][256]int
	BC1     [256]int
	BMGs    []int
}

func computeSuffixLengths(pat []byte) []int {
	m := len(pat)
	suff := make([]int, m)
	suff[m-1] = m
	g := m - 1
	f := 0
	for i := m - 2; i >= 0; i-- {
		if i > g && suff[i+m-1-f] < i-g {
			suff[i] = suff[i+m-1-f]
		} else {
			if i < g {
				g = i
			}
			f = i
			for g >= 0 && pat[g] == pat[g+m-1-f] {
				g--
			}
			suff[i] = f - g
		}
	}
	return suff
}

// BuildZhuTakaokaTable precomputes ztBc[256][256] and strong good-suffix bmGs[0..m-1].
func BuildZhuTakaokaTable(pattern []byte) (*ZhuTakaokaTable, error) {
	m := len(pattern)
	if m == 0 {
		return nil, fmt.Errorf("%w: empty pattern", ErrInvalidZhuTakaokaSpec)
	}
	tbl := &ZhuTakaokaTable{
		Pattern: append([]byte(nil), pattern...),
		BMGs:    make([]int, m),
	}

	if m == 1 {
		for a := 0; a < 256; a++ {
			tbl.BC1[a] = 1
			for b := 0; b < 256; b++ {
				tbl.ZTBc[a][b] = 1
			}
		}
		tbl.BMGs[0] = 1
		return tbl, nil
	}

	// 1. Zhu-Takaoka 2-byte bad-character shift table ztBc[a][b] in [1 .. m]
	for a := 0; a < 256; a++ {
		tbl.BC1[a] = m
		for b := 0; b < 256; b++ {
			tbl.ZTBc[a][b] = m
		}
	}
	p0 := pattern[0]
	for a := 0; a < 256; a++ {
		tbl.ZTBc[a][p0] = m - 1
	}
	for k := 1; k < m-1; k++ {
		tbl.ZTBc[pattern[k-1]][pattern[k]] = m - 1 - k
	}
	for j := 0; j < m-1; j++ {
		tbl.BC1[pattern[j]] = m - 1 - j
	}

	// 2. Boyer-Moore strong good-suffix shift table bmGs[0..m-1]
	suff := computeSuffixLengths(pattern)
	for i := 0; i < m; i++ {
		tbl.BMGs[i] = m
	}
	j := 0
	for i := m - 1; i >= 0; i-- {
		if suff[i] == i+1 {
			for ; j < m-1-i; j++ {
				if tbl.BMGs[j] == m {
					tbl.BMGs[j] = m - 1 - i
				}
			}
		}
	}
	for i := 0; i <= m-2; i++ {
		tbl.BMGs[m-1-suff[i]] = m - 1 - i
	}
	return tbl, nil
}

// ZhuTakaokaScanResult captures detailed match offsets and dual-table stride telemetry.
type ZhuTakaokaScanResult struct {
	Matches         []int
	WindowsAligned  int
	ZTBcWonCount    int
	BMGsWonCount    int
	TiedShiftCount  int
	FullMShifts     int
	TotalSteps      int
	ByteComparisons int
}

// SearchZhuTakaoka scans text using Zhu-Takaoka's max(bmGs[j], ztBc[T[i+m-2]][T[i+m-1]]) shift rule.
func SearchZhuTakaoka(text []byte, tbl *ZhuTakaokaTable) ZhuTakaokaScanResult {
	var res ZhuTakaokaScanResult
	if tbl == nil || len(tbl.Pattern) == 0 || len(text) < len(tbl.Pattern) {
		return res
	}
	n := len(text)
	pat := tbl.Pattern
	m := len(pat)

	if m == 1 {
		b0 := pat[0]
		for i := 0; i < n; i++ {
			res.WindowsAligned++
			res.ByteComparisons++
			if text[i] == b0 {
				res.Matches = append(res.Matches, i)
			}
			res.TiedShiftCount++
			res.FullMShifts++
			res.TotalSteps++
		}
		return res
	}

	i := 0
	for i <= n-m {
		res.WindowsAligned++
		j := m - 1
		for j >= 0 {
			res.ByteComparisons++
			if pat[j] != text[i+j] {
				break
			}
			j--
		}

		bcShift := tbl.ZTBc[text[i+m-2]][text[i+m-1]]
		var gsShift int
		if j < 0 {
			res.Matches = append(res.Matches, i)
			gsShift = tbl.BMGs[0]
		} else {
			gsShift = tbl.BMGs[j]
		}

		stride := max(gsShift, bcShift)
		if bcShift > gsShift {
			res.ZTBcWonCount++
		} else if gsShift > bcShift {
			res.BMGsWonCount++
		} else {
			res.TiedShiftCount++
		}
		if stride >= m {
			res.FullMShifts++
		}
		res.TotalSteps += stride
		i += stride
	}
	return res
}

func bruteForceAllMatches(text, pat []byte) []int {
	n, m := len(text), len(pat)
	if m == 0 || m > n {
		return nil
	}
	var out []int
	for i := 0; i <= n-m; i++ {
		ok := true
		for j := 0; j < m; j++ {
			if text[i+j] != pat[j] {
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

// PresetZhuTakaokaSpec returns deterministic server stream presets for Zhu-Takaoka (1987) scanning.
func PresetZhuTakaokaSpec(preset, scannerName string) ZhuTakaokaSpec {
	name := strings.TrimSpace(scannerName)
	if name == "" {
		name = "zhutakaoka-2charbm-v76"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "certified_zhutakaoka_clean"
	}

	baseClean := strings.Repeat(
		"POST /api/v2/releases/activate HTTP/1.1\r\nHost: zt-edge.rawgocore.internal\r\nContent-Type: application/json\r\nX-Trace-Epoch: 512\r\n\r\n",
		5,
	)

	switch p {
	case "elevated_zhutakaoka_warn":
		payload := baseClean +
			"X-Original-URL: /internal/admin-debug\r\n" +
			baseClean +
			"X-Original-URL: /internal/metrics-raw\r\n"
		return ZhuTakaokaSpec{
			ScannerName: name,
			Preset:      p,
			Payload:     payload,
			RiskCap:     100.0,
			Rules: []ZhuTakaokaRule{
				{SigID: "ZT-ORIG-URL-REWRITE", Pattern: "X-Original-URL:", Severity: "warn", RiskWeight: 32.0},
				{SigID: "ZT-DOCKER-SOCK", Pattern: "/var/run/docker.sock", Severity: "critical", RiskWeight: 78.0},
				{SigID: "ZT-JSON-HEADER", Pattern: "Content-Type: application/json", Severity: "info", RiskWeight: 2.0},
			},
		}

	case "critical_zhutakaoka_breach":
		payload := baseClean +
			"GET /proxy?unix=/var/run/docker.sock HTTP/1.1\r\n" +
			"X-Metadata-Target: http://169.254.169.254/latest/meta-data\r\n" +
			"X-Original-URL: /admin\r\n"
		return ZhuTakaokaSpec{
			ScannerName: name,
			Preset:      p,
			Payload:     payload,
			RiskCap:     100.0,
			Rules: []ZhuTakaokaRule{
				{SigID: "ZT-DOCKER-SOCK", Pattern: "/var/run/docker.sock", Severity: "critical", RiskWeight: 78.0},
				{SigID: "ZT-IMDS-SSRF", Pattern: "169.254.169.254/latest", Severity: "critical", RiskWeight: 74.0},
				{SigID: "ZT-ORIG-URL-REWRITE", Pattern: "X-Original-URL:", Severity: "warn", RiskWeight: 26.0},
			},
		}

	default:
		return ZhuTakaokaSpec{
			ScannerName: name,
			Preset:      "certified_zhutakaoka_clean",
			Payload:     baseClean,
			RiskCap:     100.0,
			Rules: []ZhuTakaokaRule{
				{SigID: "ZT-DOCKER-SOCK", Pattern: "/var/run/docker.sock", Severity: "critical", RiskWeight: 78.0},
				{SigID: "ZT-IMDS-SSRF", Pattern: "169.254.169.254/latest", Severity: "critical", RiskWeight: 74.0},
				{SigID: "ZT-JSON-HEADER", Pattern: "Content-Type: application/json", Severity: "info", RiskWeight: 2.0},
			},
		}
	}
}

// CertifyZhuTakaoka executes Zhu-Takaoka (1987) scanning across all rules and verifies brute-force oracle parity.
func CertifyZhuTakaoka(spec ZhuTakaokaSpec) (*ZhuTakaokaReport, error) {
	name := strings.TrimSpace(spec.ScannerName)
	if name == "" {
		name = "zhutakaoka-2charbm-v76"
	}
	if len(spec.Payload) == 0 {
		return nil, fmt.Errorf("%w: empty payload stream", ErrInvalidZhuTakaokaSpec)
	}
	if len(spec.Rules) == 0 {
		return nil, fmt.Errorf("%w: at least one signature rule is required", ErrInvalidZhuTakaokaSpec)
	}
	riskCap := spec.RiskCap
	if riskCap <= 0 || math.IsNaN(riskCap) || math.IsInf(riskCap, 0) {
		riskCap = 100.0
	}

	text := []byte(spec.Payload)
	n := len(text)

	var (
		stats       = make([]ZhuTakaokaRuleStat, 0, len(spec.Rules))
		totWin      int
		totZTWon    int
		totGSWon    int
		totFullM    int
		totSteps    int
		totComps    int
		totNaive    int
		totMatches  int
		warnMatches int
		critMatches int
		riskScore   float64
		allBCOK     = true
		allGSOK     = true
		allOracleOK = true
	)

	for idx, r := range spec.Rules {
		pat := []byte(r.Pattern)
		m := len(pat)
		if m == 0 {
			return nil, fmt.Errorf("%w: empty pattern in rule %d", ErrInvalidZhuTakaokaSpec, idx)
		}
		tbl, err := BuildZhuTakaokaTable(pat)
		if err != nil {
			return nil, err
		}

		for a := 0; a < 256; a++ {
			for b := 0; b < 256; b++ {
				s := tbl.ZTBc[a][b]
				if s < 1 || s > m {
					allBCOK = false
				}
			}
		}
		for j := 0; j < m; j++ {
			if tbl.BMGs[j] < 1 || tbl.BMGs[j] > m {
				allGSOK = false
			}
		}

		sr := SearchZhuTakaoka(text, tbl)
		oracle := bruteForceAllMatches(text, pat)
		if len(sr.Matches) != len(oracle) {
			allOracleOK = false
		} else {
			for k := range sr.Matches {
				if sr.Matches[k] != oracle[k] {
					allOracleOK = false
					break
				}
			}
		}

		naiveWorst := 0
		if n >= m {
			naiveWorst = (n - m + 1) * m
		}
		saved := max(0, naiveWorst-sr.ByteComparisons)
		meanStride := 0.0
		if sr.WindowsAligned > 0 {
			meanStride = math.Round((float64(sr.TotalSteps)/float64(sr.WindowsAligned))*100.0) / 100.0
		}

		sev := strings.ToLower(strings.TrimSpace(r.Severity))
		if sev == "" {
			sev = "info"
		}
		hits := len(sr.Matches)
		totWin += sr.WindowsAligned
		totZTWon += sr.ZTBcWonCount
		totGSWon += sr.BMGsWonCount
		totFullM += sr.FullMShifts
		totSteps += sr.TotalSteps
		totComps += sr.ByteComparisons
		totNaive += naiveWorst
		totMatches += hits

		switch sev {
		case "warn":
			warnMatches += hits
		case "critical":
			critMatches += hits
		}
		w := r.RiskWeight
		if w <= 0 {
			w = 5.0
		}
		riskScore += float64(hits) * w

		sigID := strings.TrimSpace(r.SigID)
		if sigID == "" {
			sigID = fmt.Sprintf("ZT-SIG-%02d", idx+1)
		}
		stats = append(stats, ZhuTakaokaRuleStat{
			SigID:             sigID,
			Pattern:           r.Pattern,
			PatternLenM:       m,
			Severity:          sev,
			WindowsAligned:    sr.WindowsAligned,
			ZTBcWonCount:      sr.ZTBcWonCount,
			BMGsWonCount:      sr.BMGsWonCount,
			TiedShiftCount:    sr.TiedShiftCount,
			FullMShiftsCount:  sr.FullMShifts,
			MeanStrideLength:  meanStride,
			MatchesFound:      hits,
			ByteComparisons:   sr.ByteComparisons,
			NaiveWorstComps:   naiveWorst,
			SavedVsNaiveComps: saved,
		})
	}

	overallStride := 0.0
	if totWin > 0 {
		overallStride = math.Round((float64(totSteps)/float64(totWin))*1000.0) / 1000.0
	}
	savedTot := max(0, totNaive-totComps)
	meanPerByte := math.Round((float64(totComps)/float64(max(1, n*len(spec.Rules))))*10000.0) / 10000.0

	riskScore = math.Round(riskScore*100.0) / 100.0
	utilPct := math.Round((riskScore/riskCap)*1000.0) / 10.0
	ringPct := int(math.Round(min(100.0, max(0.0, utilPct))))

	verdict := "CERTIFIED_ZHUTAKAOKA_2BYTEBM_CLEAN"
	gateSafe := true
	score := 99
	if !allBCOK || !allGSOK || !allOracleOK || critMatches > 0 || riskScore > riskCap {
		verdict = "CRITICAL_ZHUTAKAOKA_BREACH"
		gateSafe = false
		score = 32
	} else if warnMatches > 0 || utilPct >= 50.0 {
		verdict = "WARN_ZHUTAKAOKA_DRIFT"
		gateSafe = true
		score = 84
	}

	diag := fmt.Sprintf(
		"Zhu-Takaoka(1987) 2-Byte BM: rules=%d bytes=%d windows=%d ztBc_won=%d bmGs_won=%d full_m=%d stride=%.2f comps=%d/%d (%s)",
		len(stats), n, totWin, totZTWon, totGSWon, totFullM, overallStride, totComps, totNaive, verdict,
	)

	h := sha256.New()
	_, _ = fmt.Fprintf(h, "zhutakaoka:v1:%d:%s:%s:%d:%d:%d:%d:%d:%.2f:%t:%t:%t:%s",
		PrimitiveOrdinal, name, spec.Preset, n, totWin, totZTWon, totGSWon, totComps,
		riskScore, allBCOK, allGSOK, allOracleOK, verdict)
	for _, rs := range stats {
		_, _ = fmt.Fprintf(h, "|%s:%d:%d:%d:%d", rs.SigID, rs.MatchesFound, rs.ByteComparisons, rs.ZTBcWonCount, rs.BMGsWonCount)
	}
	digest := hex.EncodeToString(h.Sum(nil))

	return &ZhuTakaokaReport{
		ProofID:                 "zhtk_" + digest[:12],
		PrimitiveOrdinal:        PrimitiveOrdinal,
		ScannerName:             name,
		Preset:                  spec.Preset,
		SignaturesCount:         len(stats),
		StreamBytesN:            n,
		TotalWindowsAligned:     totWin,
		TotalZTBcWonWindows:     totZTWon,
		TotalBMGsWonWindows:     totGSWon,
		TotalFullMShifts:        totFullM,
		OverallMeanStrideLength: overallStride,
		TotalByteComparisons:    totComps,
		TotalNaiveWorstComps:    totNaive,
		SavedVsNaiveComps:       savedTot,
		MeanComparisonsPerByte:  meanPerByte,
		TotalMatchesFound:       totMatches,
		WarnMatchesCount:        warnMatches,
		CriticalMatchesCount:    critMatches,
		WeightedRiskScore:       riskScore,
		RiskCap:                 riskCap,
		RiskUtilizationPct:      utilPct,
		ClampedRiskRingPct:      ringPct,
		TwoByteBCBoundsSoundOK:  allBCOK,
		GoodSuffixBoundsSoundOK: allGSOK,
		BruteForceOracleExactOK: allOracleOK,
		AssuranceScorePct:       score,
		Diagnostic:              diag,
		RuleStats:               stats,
		Verdict:                 verdict,
		GateZhuTakaokaSafe:      gateSafe,
		ProofDigestSHA256:       digest,
	}, nil
}
