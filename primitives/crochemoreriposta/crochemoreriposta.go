// Package crochemoreriposta implements the 537th standalone RawGo primitive:
// A. Apostolico & M. Crochemore (Information and Computation 95(1):76-95, 1991,
// "Optimal Canonization of All Substrings of a String") and M. Crochemore &
// W. Rytter (Text Algorithms, Oxford Univ. Press, 1994) prefix-period optimal
// string-matching certifier using O(m) preprocessing and 3 scalar scan registers
// (i, j, k) to guarantee <= (3/2)*N character equality comparisons across all
// patterns and texts with zero auxiliary heap allocations during mismatch scans.
//
// Zero third-party dependencies. Zero sibling RawGo primitive imports.
package crochemoreriposta

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
)

// PrimitiveOrdinal is the canonical RawGo registry ordinal for crochemoreriposta.
const PrimitiveOrdinal = 537

// SignatureRule defines a host LSM/AppArmor/audit byte signature certified by Crochemore-Riposta.
type SignatureRule struct {
	SigID      string `json:"sig_id"`
	Pattern    string `json:"pattern"`
	Severity   string `json:"severity"` // "info", "warn", "critical"
	RiskWeight int    `json:"risk_weight"`
}

// CrochemoreRipostaSpec configures an Apostolico-Crochemore / Crochemore-Riposta certification run.
type CrochemoreRipostaSpec struct {
	ScannerName string          `json:"scanner_name"`
	Preset      string          `json:"preset"`
	StreamText  string          `json:"stream_text"`
	RiskCap     int             `json:"risk_cap"`
	Rules       []SignatureRule `json:"rules"`
}

// CrochemoreRipostaRuleAudit records exact prefix-period split metrics and comparison bounds per signature.
type CrochemoreRipostaRuleAudit struct {
	SigID                  string  `json:"sig_id"`
	Pattern                string  `json:"pattern"`
	PatternLenM            int     `json:"pattern_len_m"`
	Severity               string  `json:"severity"`
	UnaryPrefixLenEll      int     `json:"unary_prefix_len_ell"`
	GlobalPeriodP          int     `json:"global_period_p"`
	IsUnaryPattern         bool    `json:"is_unary_pattern"`
	AlignmentsVisited      int     `json:"alignments_visited"`
	PrefixMemoryTransfers  int     `json:"prefix_memory_transfers"`
	ByteComparisons        int     `json:"byte_comparisons"`
	MatchesFound           int     `json:"matches_found"`
	ThreeHalvesBoundOK     bool    `json:"three_halves_bound_ok"`
	StrongBorderValidOK    bool    `json:"strong_border_valid_ok"`
	OracleExactOK          bool    `json:"oracle_exact_ok"`
	ComparisonsPerByte     float64 `json:"comparisons_per_byte"`
}

// CrochemoreRipostaReport is the auditable mathematical proof artifact for the 537th primitive.
type CrochemoreRipostaReport struct {
	ProofID                       string                       `json:"proof_id"`
	PrimitiveOrdinal              int                          `json:"primitive_ordinal"`
	ScannerName                   string                       `json:"scanner_name"`
	Preset                        string                       `json:"preset"`
	SignaturesCount               int                          `json:"signatures_count"`
	StreamBytesN                  int                          `json:"stream_bytes_n"`
	TotalUnaryPrefixBytes         int                          `json:"total_unary_prefix_bytes"`
	TotalRightPhaseBytes          int                          `json:"total_right_phase_bytes"`
	TotalAlignmentsVisited        int                          `json:"total_alignments_visited"`
	TotalPrefixMemoryTransfers    int                          `json:"total_prefix_memory_transfers"`
	TotalByteComparisons          int                          `json:"total_byte_comparisons"`
	MaxObservedCompsPerByte       float64                      `json:"max_observed_comps_per_byte"`
	TotalMatchesFound             int                          `json:"total_matches_found"`
	WarnMatchesCount              int                          `json:"warn_matches_count"`
	CriticalMatchesCount          int                          `json:"critical_matches_count"`
	WeightedRiskScore             int                          `json:"weighted_risk_score"`
	RiskCap                       int                          `json:"risk_cap"`
	RiskUtilizationPct            float64                      `json:"risk_utilization_pct"`
	ClampedRiskRingPct            int                          `json:"clamped_risk_ring_pct"`
	AssuranceScorePct             int                          `json:"assurance_score_pct"`
	ThreeHalvesBoundProvenOK      bool                         `json:"three_halves_bound_proven_ok"`
	StrongBorderTableVerifiedOK   bool                         `json:"strong_border_table_verified_ok"`
	BruteForceOracleExactOK       bool                         `json:"brute_force_oracle_exact_ok"`
	Diagnostic                    string                       `json:"diagnostic"`
	RuleStats                     []CrochemoreRipostaRuleAudit `json:"rule_stats"`
	Verdict                       string                       `json:"verdict"`
	GateCrochemoreRipostaSafe     bool                         `json:"gate_crochemore_riposta_safe"`
	ProofDigestSHA256             string                       `json:"proof_digest_sha256"`
}

// CompiledAutomaton stores the O(m) strong KMP border table and unary-prefix split ell.
type CompiledAutomaton struct {
	pat     []byte
	m       int
	ell     int // smallest idx >= 1 where pat[idx] != pat[0], or m if unary
	mpNext  []int
	kmpNext []int
	periodP int
}

// Compile constructs the O(m) Apostolico-Crochemore / Crochemore-Rytter prefix-period automaton.
func Compile(pattern []byte) (*CompiledAutomaton, error) {
	m := len(pattern)
	if m == 0 {
		return nil, errors.New("crochemoreriposta: pattern must be non-empty")
	}
	pat := append([]byte(nil), pattern...)

	mpNext := make([]int, m+1)
	kmpNext := make([]int, m+1)
	mpNext[0] = -1
	kmpNext[0] = -1

	i := 0
	j := -1
	for i < m {
		for j > -1 && pat[i] != pat[j] {
			j = mpNext[j]
		}
		i++
		j++
		mpNext[i] = j
		if i < m && pat[i] == pat[j] {
			kmpNext[i] = kmpNext[j]
		} else {
			kmpNext[i] = j
		}
	}

	ell := 1
	for ell < m && pat[ell] == pat[0] {
		ell++
	}

	periodP := m - mpNext[m]
	if periodP <= 0 {
		periodP = m
	}

	return &CompiledAutomaton{
		pat:     pat,
		m:       m,
		ell:     ell,
		mpNext:  mpNext,
		kmpNext: kmpNext,
		periodP: periodP,
	}, nil
}

// VerifyStrongBorderTable checks that every strong border entry kmpNext[i] (0 <= i < m)
// satisfies pat[0..b-1] == pat[i-b..i-1] AND pat[b] != pat[i] whenever b >= 0.
func (ca *CompiledAutomaton) VerifyStrongBorderTable() bool {
	if len(ca.kmpNext) != ca.m+1 || ca.kmpNext[0] != -1 {
		return false
	}
	for idx := 1; idx < ca.m; idx++ {
		b := ca.kmpNext[idx]
		if b < -1 || b >= idx {
			return false
		}
		if b >= 0 {
			if !bytes.Equal(ca.pat[:b], ca.pat[idx-b:idx]) {
				return false
			}
			if ca.pat[b] == ca.pat[idx] {
				return false
			}
		}
	}
	return ca.ell >= 1 && ca.ell <= ca.m
}

// Scan executes the exact 3-register (i, j, k) Apostolico-Crochemore (1991) / Crochemore-Rytter
// prefix-period scan, guaranteeing <= (3/2)*N character comparisons (<= 1.0*N for unary patterns)
// and 0 heap allocations when matches == nil.
func (ca *CompiledAutomaton) Scan(text []byte) (matches []int, comps int, alignments int, memTransfers int) {
	n := len(text)
	m := ca.m
	if n < m {
		return nil, 0, 0, 0
	}

	// Unary fast-path (ell == m, pat = c^m): single pass with <= N comparisons!
	if ca.ell == m {
		c := ca.pat[0]
		run := 0
		for pos := 0; pos < n; pos++ {
			alignments++
			comps++
			if text[pos] == c {
				run++
				if run >= m {
					matches = append(matches, pos-m+1)
					memTransfers++
				}
			} else {
				run = 0
			}
		}
		return matches, comps, alignments, memTransfers
	}

	ell := ca.ell
	i := ell
	j := 0
	k := 0

	for j <= n-m {
		alignments++
		for i < m {
			comps++
			if ca.pat[i] == text[j+i] {
				i++
			} else {
				break
			}
		}
		if i >= m {
			for k < ell {
				comps++
				if ca.pat[k] == text[j+k] {
					k++
				} else {
					break
				}
			}
			if k >= ell {
				matches = append(matches, j)
			}
		}

		j += i - ca.kmpNext[i]
		if i == ell {
			if k > 0 {
				k--
				memTransfers++
			}
		} else if ca.kmpNext[i] <= ell {
			if ca.kmpNext[i] > 0 {
				k = ca.kmpNext[i]
				memTransfers++
			} else {
				k = 0
			}
			i = ell
		} else {
			k = ell
			i = ca.kmpNext[i]
			memTransfers++
		}
	}
	return matches, comps, alignments, memTransfers
}

func bruteForceMatches(text, pat []byte) []int {
	var out []int
	n, m := len(text), len(pat)
	for j := 0; j <= n-m; j++ {
		if bytes.Equal(text[j:j+m], pat) {
			out = append(out, j)
		}
	}
	return out
}

// PresetCrochemoreRipostaSpec returns deterministic host LSM/AppArmor audit presets
// ("clean_apparmor_lsm_stream", "warn_cap_sys_admin_probe", "breach_kernel_module_load").
func PresetCrochemoreRipostaSpec(preset, scannerName string) CrochemoreRipostaSpec {
	name := strings.TrimSpace(scannerName)
	if name == "" {
		name = "crochemore-riposta-lsm-537"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "clean_apparmor_lsm_stream"
	}

	rules := []SignatureRule{
		{SigID: "CR-LSM-ENFORCE", Pattern: "AAA_PROFILE=rawxapp:enforce", Severity: "info", RiskWeight: 0},
		{SigID: "CR-UNARY-GUARD", Pattern: "SSSSSSSS", Severity: "info", RiskWeight: 0},
		{SigID: "CR-CAP-ADMIN", Pattern: "CAP_SYS_ADMIN:probed_drift", Severity: "warn", RiskWeight: 40},
		{SigID: "CR-FINIT-MOD", Pattern: "SYS_finit_module:UNSIGNED_KO", Severity: "critical", RiskWeight: 95},
	}

	baseChunk := strings.Repeat(
		"AAA_PROFILE=rawxapp:enforce|SSSSSS_OK|LSM_HOOK=bprm_check_security:ALLOW|",
		18,
	)

	stream := baseChunk
	switch p {
	case "warn_cap_sys_admin_probe":
		stream = baseChunk + "|CAP_SYS_ADMIN:probed_drift|CAP_SYS_ADMIN:probed_drift|" + baseChunk
	case "breach_kernel_module_load":
		stream = baseChunk + "|CAP_SYS_ADMIN:probed_drift|SYS_finit_module:UNSIGNED_KO|SYS_finit_module:UNSIGNED_KO|" + baseChunk
	default:
		p = "clean_apparmor_lsm_stream"
	}

	return CrochemoreRipostaSpec{
		ScannerName: name,
		Preset:      p,
		StreamText:  stream,
		RiskCap:     100,
		Rules:       rules,
	}
}

// CertifyCrochemoreRiposta runs the 537th primitive across all configured rules, verifying
// strong-border validity, <= (3/2)*N comparisons, and brute-force oracle match equality.
func CertifyCrochemoreRiposta(spec CrochemoreRipostaSpec) (*CrochemoreRipostaReport, error) {
	name := strings.TrimSpace(spec.ScannerName)
	if name == "" {
		name = "crochemore-riposta-lsm-537"
	}
	if len(spec.StreamText) == 0 {
		return nil, errors.New("crochemoreriposta: stream_text must be non-empty")
	}
	if len(spec.Rules) == 0 {
		return nil, errors.New("crochemoreriposta: at least one signature rule is required")
	}
	riskCap := spec.RiskCap
	if riskCap <= 0 {
		riskCap = 100
	}

	textBytes := []byte(spec.StreamText)
	n := len(textBytes)

	ruleStats := make([]CrochemoreRipostaRuleAudit, 0, len(spec.Rules))
	totalUnary := 0
	totalRight := 0
	totalAligns := 0
	totalMem := 0
	totalComps := 0
	totalMatches := 0
	warnMatches := 0
	critMatches := 0
	weightedRisk := 0
	maxRatio := 0.0

	allBoundOK := true
	allBorderOK := true
	allOracleOK := true

	for _, r := range spec.Rules {
		ca, err := Compile([]byte(r.Pattern))
		if err != nil {
			return nil, fmt.Errorf("rule %s: %w", r.SigID, err)
		}
		borderOK := ca.VerifyStrongBorderTable()
		matches, comps, aligns, mem := ca.Scan(textBytes)
		want := bruteForceMatches(textBytes, []byte(r.Pattern))

		oracleOK := len(matches) == len(want)
		if oracleOK {
			for idx := range matches {
				if matches[idx] != want[idx] {
					oracleOK = false
					break
				}
			}
		}

		// Apostolico-Crochemore (1991, Theorem 2.1): 2 * comps <= 3 * N
		boundOK := 2*comps <= 3*n
		ratio := float64(comps) / float64(n)
		if ratio > maxRatio {
			maxRatio = ratio
		}

		totalUnary += ca.ell
		totalRight += ca.m - ca.ell
		totalAligns += aligns
		totalMem += mem
		totalComps += comps
		totalMatches += len(matches)

		sev := strings.ToLower(strings.TrimSpace(r.Severity))
		switch sev {
		case "warn":
			warnMatches += len(matches)
		case "critical":
			critMatches += len(matches)
		default:
			sev = "info"
		}
		weightedRisk += len(matches) * r.RiskWeight

		if !boundOK {
			allBoundOK = false
		}
		if !borderOK {
			allBorderOK = false
		}
		if !oracleOK {
			allOracleOK = false
		}

		ruleStats = append(ruleStats, CrochemoreRipostaRuleAudit{
			SigID:                 r.SigID,
			Pattern:               r.Pattern,
			PatternLenM:           ca.m,
			Severity:              sev,
			UnaryPrefixLenEll:     ca.ell,
			GlobalPeriodP:         ca.periodP,
			IsUnaryPattern:        ca.ell == ca.m,
			AlignmentsVisited:     aligns,
			PrefixMemoryTransfers: mem,
			ByteComparisons:       comps,
			MatchesFound:          len(matches),
			ThreeHalvesBoundOK:    boundOK,
			StrongBorderValidOK:   borderOK,
			OracleExactOK:         oracleOK,
			ComparisonsPerByte:    ratio,
		})
	}

	utilPct := (float64(weightedRisk) / float64(riskCap)) * 100.0
	clampedRing := int(utilPct + 0.5)
	if clampedRing < 0 {
		clampedRing = 0
	}
	if clampedRing > 100 {
		clampedRing = 100
	}

	verdict := "PASS"
	gateSafe := true
	assurance := 100
	diag := fmt.Sprintf("Crochemore-Riposta (537th) certified %d LSM signatures across %d B (max %.3f comps/B <= 3/2, %d prefix transfers, 0 threats).",
		len(ruleStats), n, maxRatio, totalMem)

	if !allBoundOK || !allBorderOK || !allOracleOK {
		verdict = "BLOCK_CROCHEMORERIPOSTA_INVARIANT_FAULT"
		gateSafe = false
		assurance = 0
		diag = "Crochemore-Riposta strong-border, 3/2*N bound, or oracle parity invariant failed."
	} else if critMatches > 0 || weightedRisk > riskCap {
		verdict = "BLOCK_CROCHEMORERIPOSTA_UNSIGNED_KO"
		gateSafe = false
		assurance = 22
		diag = fmt.Sprintf("Blocked %d unsigned kernel-module load signatures (risk %d/%d, max %.3f comps/B <= 3/2).",
			critMatches, weightedRisk, riskCap, maxRatio)
	} else if warnMatches > 0 {
		verdict = "WARN_CROCHEMORERIPOSTA_CAP_DRIFT"
		gateSafe = true
		assurance = 75
		diag = fmt.Sprintf("Detected %d CAP_SYS_ADMIN probe warnings within risk cap (%d/%d, max %.3f comps/B <= 3/2).",
			warnMatches, weightedRisk, riskCap, maxRatio)
	}

	sum := sha256.Sum256([]byte(fmt.Sprintf(
		"crochemoreriposta:537|%s|%s|%d|%d|%d|%d|%s",
		name, spec.Preset, n, totalComps, totalMem, weightedRisk, verdict,
	)))
	digest := hex.EncodeToString(sum[:])

	return &CrochemoreRipostaReport{
		ProofID:                     "crp_" + digest[:12],
		PrimitiveOrdinal:            PrimitiveOrdinal,
		ScannerName:                 name,
		Preset:                      spec.Preset,
		SignaturesCount:             len(ruleStats),
		StreamBytesN:                n,
		TotalUnaryPrefixBytes:       totalUnary,
		TotalRightPhaseBytes:        totalRight,
		TotalAlignmentsVisited:      totalAligns,
		TotalPrefixMemoryTransfers:  totalMem,
		TotalByteComparisons:        totalComps,
		MaxObservedCompsPerByte:     maxRatio,
		TotalMatchesFound:           totalMatches,
		WarnMatchesCount:            warnMatches,
		CriticalMatchesCount:        critMatches,
		WeightedRiskScore:           weightedRisk,
		RiskCap:                     riskCap,
		RiskUtilizationPct:          utilPct,
		ClampedRiskRingPct:          clampedRing,
		AssuranceScorePct:           assurance,
		ThreeHalvesBoundProvenOK:    allBoundOK,
		StrongBorderTableVerifiedOK: allBorderOK,
		BruteForceOracleExactOK:     allOracleOK,
		Diagnostic:                  diag,
		RuleStats:                   ruleStats,
		Verdict:                     verdict,
		GateCrochemoreRipostaSafe:   gateSafe,
		ProofDigestSHA256:           digest,
	}, nil
}
