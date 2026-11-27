// Package shiftor implements the Baeza-Yates & Gonnet (CACM 1992) Shift-Or
// bit-parallel exact string matching and release-stream certification primitive
// using 100% Go standard library with zero external or sibling dependencies.
package shiftor

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
)

// ShiftOrRuleSpec defines one bit-parallel signature (1 <= len(Pattern) <= 64).
type ShiftOrRuleSpec struct {
	SigID      string `json:"sig_id"`
	Pattern    string `json:"pattern"`
	Severity   string `json:"severity"`
	RiskWeight int    `json:"risk_weight"`
}

// ShiftOrSpec configures a multi-signature Shift-Or stream certification run.
type ShiftOrSpec struct {
	ScannerName string            `json:"scanner_name"`
	Preset      string            `json:"preset"`
	StreamText  string            `json:"stream_text"`
	Rules       []ShiftOrRuleSpec `json:"rules"`
	RiskCap     int               `json:"risk_cap"`
}

// ShiftOrRuleStat captures per-signature 64-bit word update and match telemetry.
type ShiftOrRuleStat struct {
	SigID                 string  `json:"sig_id"`
	Pattern               string  `json:"pattern"`
	PatternLenM           int     `json:"pattern_len_m"`
	DistinctAlphabetBytes int     `json:"distinct_alphabet_bytes"`
	Severity              string  `json:"severity"`
	MatchesFound          int     `json:"matches_found"`
	WordOpsExecuted       int     `json:"word_ops_executed"`
	BitParallelSpeedupX   float64 `json:"bit_parallel_speedup_x"`
	ClampedSpeedupPct     int     `json:"clamped_speedup_pct"`
}

// ShiftOrReport certifies a Baeza-Yates & Gonnet Shift-Or bit-parallel scan.
type ShiftOrReport struct {
	ProofID                 string            `json:"proof_id"`
	ScannerName             string            `json:"scanner_name"`
	Preset                  string            `json:"preset"`
	SignaturesCount         int               `json:"signatures_count"`
	StreamBytesN            int               `json:"stream_bytes_n"`
	TotalWordUpdates        int               `json:"total_word_updates"`
	NaiveWorstCaseComps     int               `json:"naive_worst_case_comps"`
	BitParallelSavingsOps   int               `json:"bit_parallel_savings_ops"`
	BitParallelSavingsPct   float64           `json:"bit_parallel_savings_pct"`
	TotalMatchesFound       int               `json:"total_matches_found"`
	DriftWarnMatches        int               `json:"drift_warn_matches"`
	CriticalBreachMatches   int               `json:"critical_breach_matches"`
	WeightedRiskScore       int               `json:"weighted_risk_score"`
	RiskCap                 int               `json:"risk_cap"`
	RiskUtilizationPct      float64           `json:"risk_utilization_pct"`
	ClampedRiskRingPct      int               `json:"clamped_risk_ring_pct"`
	BitMaskWidthBoundOK     bool              `json:"bit_mask_width_bound_ok"`
	ZeroBranchWordOpsOK     bool              `json:"zero_branch_word_ops_ok"`
	NaiveOracleAgreementOK  bool              `json:"naive_oracle_agreement_ok"`
	AssuranceScorePct       int               `json:"assurance_score_pct"`
	Diagnostic              string            `json:"diagnostic"`
	RuleStats               []ShiftOrRuleStat `json:"rule_stats"`
	Verdict                 string            `json:"verdict"`
	GateShiftOrSafe         bool              `json:"gate_shift_or_safe"`
	ProofDigestSHA256       string            `json:"proof_digest_sha256"`
}

// BuildShiftOrMaskTable constructs the 256-entry 64-bit inverted character bitmask B[c].
// Bit j of B[c] is 0 iff pattern[j] == c, and 1 otherwise.
func BuildShiftOrMaskTable(pattern []byte) ([256]uint64, int, error) {
	var table [256]uint64
	m := len(pattern)
	if m == 0 || m > 64 {
		return table, 0, errors.New("shiftor: pattern length m must satisfy 1 <= m <= 64")
	}
	for i := 0; i < 256; i++ {
		table[i] = ^uint64(0)
	}
	var seen [256]bool
	distinct := 0
	for j := 0; j < m; j++ {
		c := pattern[j]
		if !seen[c] {
			seen[c] = true
			distinct++
		}
		table[c] &^= uint64(1) << uint(j)
	}
	return table, distinct, nil
}

// SearchShiftOr executes the Baeza-Yates & Gonnet branchless 64-bit state update
// D = (D << 1) | B[text[i]], returning all match start offsets and word updates executed.
func SearchShiftOr(text, pattern []byte) (matches []int, wordOps int, maskOK bool, distinct int, err error) {
	table, dist, err := BuildShiftOrMaskTable(pattern)
	if err != nil {
		return nil, 0, false, 0, err
	}
	m := len(pattern)
	maskOK = true
	for j := 0; j < m; j++ {
		if (table[pattern[j]] & (uint64(1) << uint(j))) != 0 {
			maskOK = false
			break
		}
	}
	for c := 0; c < 256; c++ {
		if !bytes.Contains(pattern, []byte{byte(c)}) && table[c] != ^uint64(0) {
			maskOK = false
			break
		}
	}

	state := ^uint64(0)
	hitBit := uint64(1) << uint(m-1)
	for i := 0; i < len(text); i++ {
		state = (state << 1) | table[text[i]]
		wordOps++
		if (state & hitBit) == 0 {
			matches = append(matches, i-m+1)
		}
	}
	return matches, wordOps, maskOK, dist, nil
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

// PresetShiftOrSpec returns deterministic release-frame bit-parallel certification scenarios.
func PresetShiftOrSpec(preset, scannerName string) ShiftOrSpec {
	name := strings.TrimSpace(scannerName)
	if name == "" {
		name = "shiftor-bitmask-v64"
	}
	p := strings.TrimSpace(preset)
	switch p {
	case "dense_mask_drift_signature_near_cap_warn", "drift_warn":
		frame := "FRAME_HDR::ED25519_BUNDLE_OK::OCI_LAYER_SEALED::MASK_RETRY_DRIFT_WARN::END_FRAME|"
		return ShiftOrSpec{
			ScannerName: name,
			Preset:      "dense_mask_drift_signature_near_cap_warn",
			StreamText:  strings.Repeat(frame, 14),
			RiskCap:     100,
			Rules: []ShiftOrRuleSpec{
				{SigID: "SHO-SIG-01", Pattern: "ED25519_BUNDLE_OK", Severity: "info", RiskWeight: 1},
				{SigID: "SHO-SIG-02", Pattern: "MASK_RETRY_DRIFT_WARN", Severity: "warn", RiskWeight: 5},
				{SigID: "SHO-SIG-03", Pattern: "TAMPER_ROOT_SHELL_EXEC", Severity: "critical", RiskWeight: 30},
			},
		}
	case "critical_frame_tamper_bitmask_breach", "tamper_breach":
		frame := "FRAME_HDR::ED25519_BUNDLE_OK::MASK_RETRY_DRIFT_WARN::TAMPER_ROOT_SHELL_EXEC::END|"
		return ShiftOrSpec{
			ScannerName: name,
			Preset:      "critical_frame_tamper_bitmask_breach",
			StreamText:  strings.Repeat(frame, 8),
			RiskCap:     100,
			Rules: []ShiftOrRuleSpec{
				{SigID: "SHO-SIG-01", Pattern: "ED25519_BUNDLE_OK", Severity: "info", RiskWeight: 1},
				{SigID: "SHO-SIG-02", Pattern: "MASK_RETRY_DRIFT_WARN", Severity: "warn", RiskWeight: 4},
				{SigID: "SHO-SIG-03", Pattern: "TAMPER_ROOT_SHELL_EXEC", Severity: "critical", RiskWeight: 25},
			},
		}
	default:
		frame := "RELEASE_V64::ED25519_ATTESTED_CLEAN::SLSA_PROVENANCE_VERIFIED::NONROOT_SVCWORK_OK|"
		return ShiftOrSpec{
			ScannerName: name,
			Preset:      "certified_shiftor_bitparallel_stream_clean",
			StreamText:  strings.Repeat(frame, 14),
			RiskCap:     100,
			Rules: []ShiftOrRuleSpec{
				{SigID: "SHO-SIG-01", Pattern: "ED25519_ATTESTED_CLEAN", Severity: "info", RiskWeight: 1},
				{SigID: "SHO-SIG-02", Pattern: "SLSA_PROVENANCE_VERIFIED", Severity: "info", RiskWeight: 1},
				{SigID: "SHO-SIG-03", Pattern: "MASK_RETRY_DRIFT_WARN", Severity: "warn", RiskWeight: 6},
				{SigID: "SHO-SIG-04", Pattern: "TAMPER_ROOT_SHELL_EXEC", Severity: "critical", RiskWeight: 30},
			},
		}
	}
}

// CertifyShiftOr executes multi-signature 64-bit Shift-Or verification and mathematical proof synthesis.
func CertifyShiftOr(spec ShiftOrSpec) (*ShiftOrReport, error) {
	name := strings.TrimSpace(spec.ScannerName)
	if name == "" {
		name = "shiftor-bitmask-v64"
	}
	text := []byte(spec.StreamText)
	if len(text) == 0 {
		return nil, errors.New("shiftor: stream_text must be non-empty")
	}
	if len(spec.Rules) == 0 {
		return nil, errors.New("shiftor: at least one rule is required")
	}
	riskCap := spec.RiskCap
	if riskCap <= 0 {
		riskCap = 100
	}

	n := len(text)
	totalWordOps := 0
	totalNaiveWorst := 0
	totalMatches := 0
	warnMatches := 0
	critMatches := 0
	riskScore := 0

	allMaskOK := true
	allWordOpsOK := true
	allOracleOK := true

	stats := make([]ShiftOrRuleStat, 0, len(spec.Rules))
	for _, r := range spec.Rules {
		pat := []byte(r.Pattern)
		matches, wordOps, maskOK, dist, err := SearchShiftOr(text, pat)
		if err != nil {
			return nil, err
		}
		if !maskOK {
			allMaskOK = false
		}
		if wordOps != n {
			allWordOpsOK = false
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
		naiveWorst := max(1, (n-m+1)*m)
		totalWordOps += wordOps
		totalNaiveWorst += naiveWorst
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

		speedup := math.Round((float64(naiveWorst)/float64(max(1, wordOps)))*10.0) / 10.0
		clampedSpeedup := min(100, max(10, int(math.Round((float64(naiveWorst-wordOps)/float64(naiveWorst))*100.0))))

		stats = append(stats, ShiftOrRuleStat{
			SigID:                 r.SigID,
			Pattern:               r.Pattern,
			PatternLenM:           m,
			DistinctAlphabetBytes: dist,
			Severity:              sev,
			MatchesFound:          hits,
			WordOpsExecuted:       wordOps,
			BitParallelSpeedupX:   speedup,
			ClampedSpeedupPct:     clampedSpeedup,
		})
	}

	savingsOps := max(0, totalNaiveWorst-totalWordOps)
	savingsPct := math.Round((float64(savingsOps)/float64(max(1, totalNaiveWorst)))*1000.0) / 10.0
	riskUtil := math.Round((float64(riskScore)/float64(riskCap))*1000.0) / 10.0
	clampedRing := min(100, max(0, int(math.Round(riskUtil))))

	verdict := "CERTIFIED_SHIFTOR_BITPARALLEL_CLEAN"
	gateSafe := true
	assurance := 100
	if !allMaskOK || !allWordOpsOK || !allOracleOK || critMatches > 0 || riskScore > riskCap {
		verdict = "BREACH_SHIFTOR_CRITICAL_TAMPER_SIGNATURE"
		gateSafe = false
		assurance = 23
	} else if warnMatches > 0 || riskUtil >= 65.0 {
		verdict = "WARN_SHIFTOR_DRIFT_NEAR_CAP"
		gateSafe = true
		assurance = 85
	}

	canon := fmt.Sprintf("shiftor:v1|name=%s|preset=%s|n=%d|wordops=%d|naive=%d|hits=%d|crit=%d|risk=%d/%d|verdict=%s",
		name, spec.Preset, n, totalWordOps, totalNaiveWorst, totalMatches, critMatches, riskScore, riskCap, verdict)
	sum := sha256.Sum256([]byte(canon))
	digestHex := hex.EncodeToString(sum[:])

	diag := fmt.Sprintf("Shift-Or 64-Bit %s on %s: %d branchless word ops vs %d worst-case byte comps (-%.1f%%), hits=%d (warn=%d, critical=%d), risk=%d/%d.",
		verdict, name, totalWordOps, totalNaiveWorst, savingsPct, totalMatches, warnMatches, critMatches, riskScore, riskCap)

	return &ShiftOrReport{
		ProofID:                "sho_" + digestHex[:12],
		ScannerName:            name,
		Preset:                 spec.Preset,
		SignaturesCount:        len(stats),
		StreamBytesN:           n,
		TotalWordUpdates:       totalWordOps,
		NaiveWorstCaseComps:    totalNaiveWorst,
		BitParallelSavingsOps:  savingsOps,
		BitParallelSavingsPct:  savingsPct,
		TotalMatchesFound:      totalMatches,
		DriftWarnMatches:       warnMatches,
		CriticalBreachMatches:  critMatches,
		WeightedRiskScore:      riskScore,
		RiskCap:                riskCap,
		RiskUtilizationPct:     riskUtil,
		ClampedRiskRingPct:     clampedRing,
		BitMaskWidthBoundOK:    allMaskOK,
		ZeroBranchWordOpsOK:    allWordOpsOK,
		NaiveOracleAgreementOK: allOracleOK,
		AssuranceScorePct:      assurance,
		Diagnostic:             diag,
		RuleStats:              stats,
		Verdict:                verdict,
		GateShiftOrSafe:        gateSafe,
		ProofDigestSHA256:      digestHex,
	}, nil
}
