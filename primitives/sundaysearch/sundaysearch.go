// Package sundaysearch implements Daniel M. Sunday's Quick-Search (CACM 1990)
// sublinear substring matching algorithm with a 256-entry next-byte (T[i+m])
// shift table (1 <= shift[c] <= m+1) and cryptographic proof generation.
// Zero third-party dependencies; zero sibling RawGo imports.
package sundaysearch

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
)

// SignatureRule defines a binary or log frame signature evaluated via Sunday Quick-Search.
type SignatureRule struct {
	SigID    string `json:"sig_id"`
	Pattern  string `json:"pattern"`
	Severity string `json:"severity"` // "info", "warn", "critical"
	Weight   int    `json:"weight"`
}

// SundaySpec configures a Sunday Quick-Search stream certification run.
type SundaySpec struct {
	ScannerName string          `json:"scanner_name"`
	Preset      string          `json:"preset"`
	Stream      string          `json:"stream"`
	Rules       []SignatureRule `json:"rules"`
	RiskCap     int             `json:"risk_cap"`
}

// SundayRuleStat records per-signature Sunday Quick-Search m+1 shift telemetry.
type SundayRuleStat struct {
	SigID               string  `json:"sig_id"`
	Pattern             string  `json:"pattern"`
	PatternLenM         int     `json:"pattern_len_m"`
	MaxShiftMPlus1      int     `json:"max_shift_m_plus_1"`
	Severity            string  `json:"severity"`
	MatchesFound        int     `json:"matches_found"`
	WindowAlignments    int     `json:"window_alignments"`
	ByteComparisons     int     `json:"byte_comparisons"`
	SublinearSkippedPct float64 `json:"sublinear_skipped_pct"`
	ClampedSkipPct      int     `json:"clamped_skip_pct"`
}

// SundayReport summarizes a certified Sunday Quick-Search sublinear stream scan.
type SundayReport struct {
	ProofID                   string           `json:"proof_id"`
	ScannerName               string           `json:"scanner_name"`
	Preset                    string           `json:"preset"`
	SignaturesCount           int              `json:"signatures_count"`
	StreamBytesN              int              `json:"stream_bytes_n"`
	TotalByteComparisons      int              `json:"total_byte_comparisons"`
	NaiveBaselineBytes        int              `json:"naive_baseline_bytes"`
	SublinearSkippedBytes     int              `json:"sublinear_skipped_bytes"`
	SublinearSkipRatioPct     float64          `json:"sublinear_skip_ratio_pct"`
	TotalWindowJumps          int              `json:"total_window_jumps"`
	MaxShiftObserved          int              `json:"max_shift_observed"`
	TotalMatchesFound         int              `json:"total_matches_found"`
	ShortShiftWarnMatches     int              `json:"short_shift_warn_matches"`
	CriticalBreachMatches     int              `json:"critical_breach_matches"`
	WeightedRiskScore         int              `json:"weighted_risk_score"`
	RiskCap                   int              `json:"risk_cap"`
	RiskUtilizationPct        float64          `json:"risk_utilization_pct"`
	ClampedRiskRingPct        int              `json:"clamped_risk_ring_pct"`
	MaxShiftMPlus1Verified    bool             `json:"max_shift_m_plus_1_verified"`
	SublinearByteSkipVerified bool             `json:"sublinear_byte_skip_verified"`
	NaiveOracleAgreementOK    bool             `json:"naive_oracle_agreement_ok"`
	AssuranceScorePct         int              `json:"assurance_score_pct"`
	Diagnostic                string           `json:"diagnostic"`
	RuleStats                 []SundayRuleStat `json:"rule_stats"`
	Verdict                   string           `json:"verdict"`
	GateSundaySafe            bool             `json:"gate_sunday_safe"`
	ProofDigestSHA256         string           `json:"proof_digest_sha256"`
}

// BuildShiftTable constructs Sunday's 256-entry next-byte shift table:
// shift[c] = m + 1 for bytes absent from P, and m - j for the rightmost occurrence P[j] = c.
func BuildShiftTable(pattern []byte) ([256]int, error) {
	var table [256]int
	m := len(pattern)
	if m == 0 {
		return table, errors.New("sundaysearch: pattern must be non-empty")
	}
	for c := 0; c < 256; c++ {
		table[c] = m + 1
	}
	for j := 0; j < m; j++ {
		table[pattern[j]] = m - j
	}
	return table, nil
}

// SearchAll executes Sunday's Quick-Search on text, returning all exact match offsets,
// window alignments, total byte comparisons, and maximum shift jump observed.
func SearchAll(text, pattern []byte) (matches []int, alignments int, comparisons int, maxShift int, tableOK bool, err error) {
	table, err := BuildShiftTable(pattern)
	if err != nil {
		return nil, 0, 0, 0, false, err
	}
	m := len(pattern)
	n := len(text)

	present := make(map[byte]bool, m)
	for _, b := range pattern {
		present[b] = true
	}
	tableOK = true
	for c := 0; c < 256; c++ {
		if table[c] < 1 || table[c] > m+1 {
			tableOK = false
			break
		}
		if !present[byte(c)] && table[c] != m+1 {
			tableOK = false
			break
		}
	}

	if n < m {
		return nil, 0, 0, m + 1, tableOK, nil
	}

	i := 0
	for i <= n-m {
		alignments++
		matched := true
		for j := 0; j < m; j++ {
			comparisons++
			if text[i+j] != pattern[j] {
				matched = false
				break
			}
		}
		if matched {
			matches = append(matches, i)
		}
		if i+m < n {
			jump := table[text[i+m]]
			if jump > maxShift {
				maxShift = jump
			}
			i += jump
		} else {
			if m+1 > maxShift {
				maxShift = m + 1
			}
			break
		}
	}
	return matches, alignments, comparisons, maxShift, tableOK, nil
}

func naiveFindAll(text, pattern []byte) []int {
	var out []int
	n, m := len(text), len(pattern)
	if m == 0 || n < m {
		return nil
	}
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

// PresetSundaySpec returns one of three deterministic Sunday Quick-Search stream scenarios.
func PresetSundaySpec(preset, scannerName string) SundaySpec {
	name := strings.TrimSpace(scannerName)
	if name == "" {
		name = "sunday-quicksearch-v63"
	}
	p := strings.ToLower(strings.TrimSpace(preset))
	switch p {
	case "dense_window_short_shift_near_cap_warn", "short_shift_warn":
		chunk := "RELEASE_HDR::OCI_LAYER_OK::RETRY_TAIL_DRIFT_WARN::EDGE_SYNC_NOMINAL::"
		return SundaySpec{
			ScannerName: name,
			Preset:      "dense_window_short_shift_near_cap_warn",
			Stream:      strings.Repeat(chunk, 12),
			RiskCap:     100,
			Rules: []SignatureRule{
				{SigID: "SUN-SIG-01", Pattern: "OCI_LAYER_OK", Severity: "info", Weight: 1},
				{SigID: "SUN-SIG-02", Pattern: "RETRY_TAIL_DRIFT_WARN", Severity: "warn", Weight: 6},
				{SigID: "SUN-SIG-03", Pattern: "TAMPER_EXEC_SHELL_BREACH", Severity: "critical", Weight: 45},
			},
		}
	case "critical_payload_tamper_signature_breach", "tamper_breach":
		chunk := "RELEASE_HDR::TAMPER_EXEC_SHELL_BREACH::FORGED_ATTEST_FOOTER::OCI_LAYER_OK::"
		return SundaySpec{
			ScannerName: name,
			Preset:      "critical_payload_tamper_signature_breach",
			Stream:      strings.Repeat(chunk, 8),
			RiskCap:     100,
			Rules: []SignatureRule{
				{SigID: "SUN-SIG-01", Pattern: "OCI_LAYER_OK", Severity: "info", Weight: 1},
				{SigID: "SUN-SIG-02", Pattern: "FORGED_ATTEST_FOOTER", Severity: "critical", Weight: 30},
				{SigID: "SUN-SIG-03", Pattern: "TAMPER_EXEC_SHELL_BREACH", Severity: "critical", Weight: 45},
			},
		}
	default:
		chunk := "RAWX_OCI_BUNDLE_V1::ED25519_VERIFIED_MANIFEST::SLSA_PROVENANCE_CLEAN::ZERO_DEPS_ARTIFACT::"
		return SundaySpec{
			ScannerName: name,
			Preset:      "certified_sunday_quicksearch_stream_clean",
			Stream:      strings.Repeat(chunk, 14),
			RiskCap:     100,
			Rules: []SignatureRule{
				{SigID: "SUN-SIG-01", Pattern: "ED25519_VERIFIED_MANIFEST", Severity: "info", Weight: 1},
				{SigID: "SUN-SIG-02", Pattern: "SLSA_PROVENANCE_CLEAN", Severity: "info", Weight: 1},
				{SigID: "SUN-SIG-03", Pattern: "RETRY_TAIL_DRIFT_WARN", Severity: "warn", Weight: 6},
				{SigID: "SUN-SIG-04", Pattern: "TAMPER_EXEC_SHELL_BREACH", Severity: "critical", Weight: 45},
			},
		}
	}
}

// CertifySundaySearch executes Sunday Quick-Search across all configured signatures and emits a deterministic proof.
func CertifySundaySearch(spec SundaySpec) (*SundayReport, error) {
	name := strings.TrimSpace(spec.ScannerName)
	if name == "" {
		return nil, errors.New("sundaysearch: scanner_name is required")
	}
	if len(spec.Stream) < 16 {
		return nil, errors.New("sundaysearch: stream must be at least 16 bytes")
	}
	if len(spec.Rules) == 0 {
		return nil, errors.New("sundaysearch: at least one signature rule is required")
	}
	riskCap := spec.RiskCap
	if riskCap <= 0 {
		riskCap = 100
	}

	text := []byte(spec.Stream)
	n := len(text)
	allTableOK := true
	allOracleOK := true
	totalComps := 0
	totalNaive := 0
	totalJumps := 0
	maxObsShift := 0
	totalMatches := 0
	warnMatches := 0
	critMatches := 0
	riskScore := 0

	stats := make([]SundayRuleStat, 0, len(spec.Rules))
	for _, r := range spec.Rules {
		pat := []byte(r.Pattern)
		m := len(pat)
		if m == 0 || m > n {
			return nil, fmt.Errorf("sundaysearch: invalid pattern length for rule %q", r.SigID)
		}
		matches, aligns, comps, maxJump, tblOK, err := SearchAll(text, pat)
		if err != nil {
			return nil, err
		}
		if !tblOK {
			allTableOK = false
		}
		oracle := naiveFindAll(text, pat)
		if len(matches) != len(oracle) {
			allOracleOK = false
		} else {
			for idx := range matches {
				if matches[idx] != oracle[idx] {
					allOracleOK = false
					break
				}
			}
		}

		naiveBytes := (n - m + 1) * m
		skipped := max(0, naiveBytes-comps)
		skipPct := 0.0
		if naiveBytes > 0 {
			skipPct = math.Round((float64(skipped)/float64(naiveBytes))*1000.0) / 10.0
		}
		clampedSkip := min(100, max(0, int(math.Round(skipPct))))

		totalComps += comps
		totalNaive += naiveBytes
		totalJumps += aligns
		if maxJump > maxObsShift {
			maxObsShift = maxJump
		}
		hits := len(matches)
		totalMatches += hits
		sev := strings.ToLower(strings.TrimSpace(r.Severity))
		w := max(1, r.Weight)
		switch sev {
		case "critical":
			critMatches += hits
			riskScore += hits * w
		case "warn":
			warnMatches += hits
			riskScore += hits * w
		default:
			sev = "info"
			riskScore += hits * w
		}

		stats = append(stats, SundayRuleStat{
			SigID:               r.SigID,
			Pattern:             r.Pattern,
			PatternLenM:         m,
			MaxShiftMPlus1:      m + 1,
			Severity:            sev,
			MatchesFound:        hits,
			WindowAlignments:    aligns,
			ByteComparisons:     comps,
			SublinearSkippedPct: skipPct,
			ClampedSkipPct:      clampedSkip,
		})
	}

	totalSkipped := max(0, totalNaive-totalComps)
	skipRatio := 0.0
	if totalNaive > 0 {
		skipRatio = math.Round((float64(totalSkipped)/float64(totalNaive))*1000.0) / 10.0
	}
	sublinearOK := totalComps < totalNaive && skipRatio > 35.0
	riskUtil := math.Round((float64(riskScore)/float64(riskCap))*1000.0) / 10.0
	clampedRing := min(100, max(0, int(math.Round(riskUtil))))

	verdict := "CERTIFIED_SUNDAY_QUICKSEARCH_CLEAN"
	gateSafe := true
	assurance := 100
	if !allTableOK || !allOracleOK || critMatches > 0 || riskScore > riskCap {
		verdict = "BREACH_SUNDAY_CRITICAL_TAMPER_SIGNATURE"
		gateSafe = false
		assurance = 24
	} else if warnMatches > 0 || riskUtil >= 65.0 {
		verdict = "WARN_SUNDAY_SHORT_SHIFT_NEAR_CAP"
		gateSafe = true
		assurance = 84
	}

	canon := fmt.Sprintf("sundaysearch:v1|name=%s|preset=%s|n=%d|comps=%d|naive=%d|jumps=%d|maxshift=%d|hits=%d|crit=%d|risk=%d/%d|verdict=%s",
		name, spec.Preset, n, totalComps, totalNaive, totalJumps, maxObsShift, totalMatches, critMatches, riskScore, riskCap, verdict)
	sum := sha256.Sum256([]byte(canon))
	digestHex := hex.EncodeToString(sum[:])

	diag := fmt.Sprintf("Sunday Quick-Search %s on %s: skipped %.1f%% (%d/%d B, max m+1 jump=%dB), matches=%d (warn=%d, critical=%d), risk=%d/%d.",
		verdict, name, skipRatio, totalSkipped, totalNaive, maxObsShift, totalMatches, warnMatches, critMatches, riskScore, riskCap)

	return &SundayReport{
		ProofID:                   "sun_" + digestHex[:12],
		ScannerName:               name,
		Preset:                    spec.Preset,
		SignaturesCount:           len(stats),
		StreamBytesN:              n,
		TotalByteComparisons:      totalComps,
		NaiveBaselineBytes:        totalNaive,
		SublinearSkippedBytes:     totalSkipped,
		SublinearSkipRatioPct:     skipRatio,
		TotalWindowJumps:          totalJumps,
		MaxShiftObserved:          maxObsShift,
		TotalMatchesFound:         totalMatches,
		ShortShiftWarnMatches:     warnMatches,
		CriticalBreachMatches:     critMatches,
		WeightedRiskScore:         riskScore,
		RiskCap:                   riskCap,
		RiskUtilizationPct:        riskUtil,
		ClampedRiskRingPct:        clampedRing,
		MaxShiftMPlus1Verified:    allTableOK,
		SublinearByteSkipVerified: sublinearOK,
		NaiveOracleAgreementOK:    allOracleOK,
		AssuranceScorePct:         assurance,
		Diagnostic:                diag,
		RuleStats:                 stats,
		Verdict:                   verdict,
		GateSundaySafe:            gateSafe,
		ProofDigestSHA256:         digestHex,
	}, nil
}
