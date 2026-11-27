// Package bndm implements Navarro & Raffinot's (Algorithmica 2000) Backward
// Nondeterministic DAWG Matching (BNDM) sublinear bit-parallel string search
// and release-stream certifier using 100% Go standard library.
package bndm

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
)

// BNDMRuleSpec defines one BNDM reverse-DAWG signature (1 <= len(Pattern) <= 64).
type BNDMRuleSpec struct {
	SigID      string `json:"sig_id"`
	Pattern    string `json:"pattern"`
	Severity   string `json:"severity"`
	RiskWeight int    `json:"risk_weight"`
}

// BNDMSpec configures a multi-signature BNDM sublinear stream certification run.
type BNDMSpec struct {
	ScannerName string         `json:"scanner_name"`
	Preset      string         `json:"preset"`
	StreamText  string         `json:"stream_text"`
	Rules       []BNDMRuleSpec `json:"rules"`
	RiskCap     int            `json:"risk_cap"`
}

// BNDMRuleStat records per-signature backward DAWG leap and byte-skip telemetry.
type BNDMRuleStat struct {
	SigID               string  `json:"sig_id"`
	Pattern             string  `json:"pattern"`
	PatternLenM         int     `json:"pattern_len_m"`
	Severity            string  `json:"severity"`
	MatchesFound        int     `json:"matches_found"`
	WindowLeaps         int     `json:"window_leaps"`
	MaxLeapObserved     int     `json:"max_leap_observed"`
	ByteInspections     int     `json:"byte_inspections"`
	SublinearSkippedPct float64 `json:"sublinear_skipped_pct"`
	ClampedSkipPct      int     `json:"clamped_skip_pct"`
}

// BNDMReport certifies Navarro-Raffinot BNDM sublinear leaps and naive-oracle parity.
type BNDMReport struct {
	ProofID                   string         `json:"proof_id"`
	ScannerName               string         `json:"scanner_name"`
	Preset                    string         `json:"preset"`
	SignaturesCount           int            `json:"signatures_count"`
	StreamBytesN              int            `json:"stream_bytes_n"`
	TotalByteInspections      int            `json:"total_byte_inspections"`
	NaiveBaselineBytes        int            `json:"naive_baseline_bytes"`
	SublinearSkippedBytes     int            `json:"sublinear_skipped_bytes"`
	SublinearSkipRatioPct     float64        `json:"sublinear_skip_ratio_pct"`
	TotalWindowLeaps          int            `json:"total_window_leaps"`
	MaxWindowLeapObserved     int            `json:"max_window_leap_observed"`
	TotalMatchesFound         int            `json:"total_matches_found"`
	ShortLeapWarnMatches      int            `json:"short_leap_warn_matches"`
	CriticalBreachMatches     int            `json:"critical_breach_matches"`
	WeightedRiskScore         int            `json:"weighted_risk_score"`
	RiskCap                   int            `json:"risk_cap"`
	RiskUtilizationPct        float64        `json:"risk_utilization_pct"`
	ClampedRiskRingPct        int            `json:"clamped_risk_ring_pct"`
	ReverseBitmaskValidOK     bool           `json:"reverse_bitmask_valid_ok"`
	SublinearByteSkipVerified bool           `json:"sublinear_byte_skip_verified"`
	NaiveOracleAgreementOK    bool           `json:"naive_oracle_agreement_ok"`
	AssuranceScorePct         int            `json:"assurance_score_pct"`
	Diagnostic                string         `json:"diagnostic"`
	RuleStats                 []BNDMRuleStat `json:"rule_stats"`
	Verdict                   string         `json:"verdict"`
	GateBNDMSafe              bool           `json:"gate_bndm_safe"`
	ProofDigestSHA256         string         `json:"proof_digest_sha256"`
}

// BuildReverseMask constructs the 256-entry 64-bit reverse pattern bitmask B[c]:
// bit (m - 1 - j) of B[c] is 1 iff pattern[j] == c.
func BuildReverseMask(pattern []byte) ([256]uint64, uint64, error) {
	var table [256]uint64
	m := len(pattern)
	if m == 0 || m > 64 {
		return table, 0, errors.New("bndm: pattern length m must satisfy 1 <= m <= 64")
	}
	for j := 0; j < m; j++ {
		table[pattern[j]] |= uint64(1) << uint(m-1-j)
	}
	var activeMask uint64
	if m == 64 {
		activeMask = ^uint64(0)
	} else {
		activeMask = (uint64(1) << uint(m)) - 1
	}
	return table, activeMask, nil
}

// SearchBNDM scans text right-to-left inside each m-byte window via bit-parallel
// reverse DAWG simulation, advancing by the longest matched prefix shift `last`.
func SearchBNDM(text, pattern []byte) (matches []int, inspections int, leaps int, maxLeap int, maskOK bool, err error) {
	table, activeMask, err := BuildReverseMask(pattern)
	if err != nil {
		return nil, 0, 0, 0, false, err
	}
	n, m := len(text), len(pattern)
	maskOK = true
	for j := 0; j < m; j++ {
		if (table[pattern[j]] & (uint64(1) << uint(m-1-j))) == 0 {
			maskOK = false
			break
		}
	}
	if m > n {
		return nil, 0, 0, 0, maskOK, nil
	}

	prefixBit := uint64(1) << uint(m-1)
	pos := 0
	for pos <= n-m {
		j := m
		last := m
		d := activeMask
		for d != 0 {
			d &= table[text[pos+j-1]]
			inspections++
			j--
			if (d & prefixBit) != 0 {
				if j > 0 {
					last = j
				} else {
					matches = append(matches, pos)
				}
			}
			d = (d << 1) & activeMask
		}
		if last < 1 {
			last = 1
		}
		if last > maxLeap {
			maxLeap = last
		}
		pos += last
		leaps++
	}
	return matches, inspections, leaps, maxLeap, maskOK, nil
}

func naiveOffsets(text, pattern []byte) []int {
	var out []int
	n, m := len(text), len(pattern)
	if m == 0 || m > n {
		return out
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

// PresetBNDMSpec returns deterministic Navarro-Raffinot BNDM stream certification scenarios.
func PresetBNDMSpec(preset, scannerName string) BNDMSpec {
	name := strings.TrimSpace(scannerName)
	if name == "" {
		name = "bndm-dawg-v65"
	}
	switch strings.TrimSpace(preset) {
	case "short_prefix_leap_churn_near_cap_warn", "leap_warn":
		frame := "BUNDLE_V65::OCI_LAYER_VERIFIED::PREFIX_LEAP_CHURN_WARN::CHECKSUM_OK|"
		return BNDMSpec{
			ScannerName: name,
			Preset:      "short_prefix_leap_churn_near_cap_warn",
			StreamText:  strings.Repeat(frame, 14),
			RiskCap:     100,
			Rules: []BNDMRuleSpec{
				{SigID: "BND-SIG-01", Pattern: "OCI_LAYER_VERIFIED", Severity: "info", RiskWeight: 1},
				{SigID: "BND-SIG-02", Pattern: "PREFIX_LEAP_CHURN_WARN", Severity: "warn", RiskWeight: 5},
				{SigID: "BND-SIG-03", Pattern: "TAMPER_UID0_ESCALATION", Severity: "critical", RiskWeight: 30},
			},
		}
	case "critical_frame_tamper_bndm_breach", "tamper_breach":
		frame := "BUNDLE_V65::OCI_LAYER_VERIFIED::PREFIX_LEAP_CHURN_WARN::TAMPER_UID0_ESCALATION|"
		return BNDMSpec{
			ScannerName: name,
			Preset:      "critical_frame_tamper_bndm_breach",
			StreamText:  strings.Repeat(frame, 8),
			RiskCap:     100,
			Rules: []BNDMRuleSpec{
				{SigID: "BND-SIG-01", Pattern: "OCI_LAYER_VERIFIED", Severity: "info", RiskWeight: 1},
				{SigID: "BND-SIG-02", Pattern: "PREFIX_LEAP_CHURN_WARN", Severity: "warn", RiskWeight: 4},
				{SigID: "BND-SIG-03", Pattern: "TAMPER_UID0_ESCALATION", Severity: "critical", RiskWeight: 25},
			},
		}
	default:
		frame := "ARTIFACT_V65::ED25519_BUNDLE_SEALED::SLSA_PROVENANCE_ATTESTED::NONROOT_EXEC_CLEAN|"
		return BNDMSpec{
			ScannerName: name,
			Preset:      "certified_bndm_backward_dawg_clean",
			StreamText:  strings.Repeat(frame, 14),
			RiskCap:     100,
			Rules: []BNDMRuleSpec{
				{SigID: "BND-SIG-01", Pattern: "ED25519_BUNDLE_SEALED", Severity: "info", RiskWeight: 1},
				{SigID: "BND-SIG-02", Pattern: "SLSA_PROVENANCE_ATTESTED", Severity: "info", RiskWeight: 1},
				{SigID: "BND-SIG-03", Pattern: "PREFIX_LEAP_CHURN_WARN", Severity: "warn", RiskWeight: 6},
				{SigID: "BND-SIG-04", Pattern: "TAMPER_UID0_ESCALATION", Severity: "critical", RiskWeight: 30},
			},
		}
	}
}

// CertifyBNDM executes Navarro-Raffinot BNDM scanning and verifies sublinear skip & oracle parity.
func CertifyBNDM(spec BNDMSpec) (*BNDMReport, error) {
	name := strings.TrimSpace(spec.ScannerName)
	if name == "" {
		name = "bndm-dawg-v65"
	}
	text := []byte(spec.StreamText)
	if len(text) == 0 {
		return nil, errors.New("bndm: stream_text must be non-empty")
	}
	if len(spec.Rules) == 0 {
		return nil, errors.New("bndm: at least one rule is required")
	}
	riskCap := spec.RiskCap
	if riskCap <= 0 {
		riskCap = 100
	}

	n := len(text)
	totalInsp := 0
	totalNaive := 0
	totalLeaps := 0
	maxObsLeap := 0
	totalMatches := 0
	warnMatches := 0
	critMatches := 0
	riskScore := 0

	allMaskOK := true
	allOracleOK := true

	stats := make([]BNDMRuleStat, 0, len(spec.Rules))
	for _, r := range spec.Rules {
		pat := []byte(r.Pattern)
		matches, insp, leaps, maxLeap, maskOK, err := SearchBNDM(text, pat)
		if err != nil {
			return nil, err
		}
		if !maskOK {
			allMaskOK = false
		}
		oracle := naiveOffsets(text, pat)
		if len(matches) != len(oracle) {
			allOracleOK = false
		} else {
			for i := range matches {
				if matches[i] != oracle[i] {
					allOracleOK = false
					break
				}
			}
		}

		m := len(pat)
		naiveBytes := max(1, (n-m+1)*m)
		totalInsp += insp
		totalNaive += naiveBytes
		totalLeaps += leaps
		if maxLeap > maxObsLeap {
			maxObsLeap = maxLeap
		}
		hits := len(matches)
		totalMatches += hits

		sev := strings.ToLower(strings.TrimSpace(r.Severity))
		if sev == "" {
			sev = "info"
		}
		w := max(1, r.RiskWeight)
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

		skipped := max(0, naiveBytes-insp)
		skipPct := math.Round((float64(skipped)/float64(naiveBytes))*1000.0) / 10.0
		clampedSkip := min(100, max(5, int(math.Round(skipPct))))

		stats = append(stats, BNDMRuleStat{
			SigID:               r.SigID,
			Pattern:             r.Pattern,
			PatternLenM:         m,
			Severity:            sev,
			MatchesFound:        hits,
			WindowLeaps:         leaps,
			MaxLeapObserved:     maxLeap,
			ByteInspections:     insp,
			SublinearSkippedPct: skipPct,
			ClampedSkipPct:      clampedSkip,
		})
	}

	totalSkipped := max(0, totalNaive-totalInsp)
	skipRatio := math.Round((float64(totalSkipped)/float64(max(1, totalNaive)))*1000.0) / 10.0
	sublinearOK := totalInsp < totalNaive && skipRatio > 50.0
	riskUtil := math.Round((float64(riskScore)/float64(riskCap))*1000.0) / 10.0
	clampedRing := min(100, max(0, int(math.Round(riskUtil))))

	verdict := "CERTIFIED_BNDM_SUBLINEAR_DAWG_CLEAN"
	gateSafe := true
	assurance := 100
	if !allMaskOK || !allOracleOK || critMatches > 0 || riskScore > riskCap {
		verdict = "BREACH_BNDM_CRITICAL_TAMPER_SIGNATURE"
		gateSafe = false
		assurance = 24
	} else if warnMatches > 0 || riskUtil >= 65.0 {
		verdict = "WARN_BNDM_SHORT_LEAP_NEAR_CAP"
		gateSafe = true
		assurance = 84
	}

	canon := fmt.Sprintf("bndm:v1|name=%s|preset=%s|n=%d|insp=%d|naive=%d|leaps=%d|maxleap=%d|hits=%d|crit=%d|risk=%d/%d|verdict=%s",
		name, spec.Preset, n, totalInsp, totalNaive, totalLeaps, maxObsLeap, totalMatches, critMatches, riskScore, riskCap, verdict)
	sum := sha256.Sum256([]byte(canon))
	digestHex := hex.EncodeToString(sum[:])

	diag := fmt.Sprintf("Navarro-Raffinot BNDM %s on %s: skipped %.1f%% (%d/%d B, max DAWG leap=%dB), hits=%d (warn=%d, critical=%d), risk=%d/%d.",
		verdict, name, skipRatio, totalSkipped, totalNaive, maxObsLeap, totalMatches, warnMatches, critMatches, riskScore, riskCap)

	return &BNDMReport{
		ProofID:                   "bnd_" + digestHex[:12],
		ScannerName:               name,
		Preset:                    spec.Preset,
		SignaturesCount:           len(stats),
		StreamBytesN:              n,
		TotalByteInspections:      totalInsp,
		NaiveBaselineBytes:        totalNaive,
		SublinearSkippedBytes:     totalSkipped,
		SublinearSkipRatioPct:     skipRatio,
		TotalWindowLeaps:          totalLeaps,
		MaxWindowLeapObserved:     maxObsLeap,
		TotalMatchesFound:         totalMatches,
		ShortLeapWarnMatches:      warnMatches,
		CriticalBreachMatches:     critMatches,
		WeightedRiskScore:         riskScore,
		RiskCap:                   riskCap,
		RiskUtilizationPct:        riskUtil,
		ClampedRiskRingPct:        clampedRing,
		ReverseBitmaskValidOK:     allMaskOK,
		SublinearByteSkipVerified: sublinearOK,
		NaiveOracleAgreementOK:    allOracleOK,
		AssuranceScorePct:         assurance,
		Diagnostic:                diag,
		RuleStats:                 stats,
		Verdict:                   verdict,
		GateBNDMSafe:              gateSafe,
		ProofDigestSHA256:         digestHex,
	}, nil
}
