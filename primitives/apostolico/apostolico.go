// Package apostolico implements Apostolico & Crochemore's ( Theoretical Computer Science 1991 )
// optimal O(N) string-matching algorithm guaranteeing <= ceil(3*N/2) character comparisons
// by skipping re-inspection of unary border prefixes via 100% Go standard library.
package apostolico

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
)

// ACRuleSpec defines one release-stream signature verified via Apostolico-Crochemore.
type ACRuleSpec struct {
	SigID      string `json:"sig_id"`
	Pattern    string `json:"pattern"`
	Severity   string `json:"severity"`
	RiskWeight int    `json:"risk_weight"`
}

// ApostolicoSpec configures a multi-signature 3N/2-bounded release-stream certification run.
type ApostolicoSpec struct {
	ScannerName string       `json:"scanner_name"`
	Preset      string       `json:"preset"`
	StreamText  string       `json:"stream_text"`
	Rules       []ACRuleSpec `json:"rules"`
	RiskCap     int          `json:"risk_cap"`
}

// ACRuleStat records per-signature unary prefix skip ell and 3N/2 comparison telemetry.
type ACRuleStat struct {
	SigID               string  `json:"sig_id"`
	Pattern             string  `json:"pattern"`
	PatternLenM         int     `json:"pattern_len_m"`
	PrefixSkipEll       int     `json:"prefix_skip_ell"`
	Severity            string  `json:"severity"`
	MatchesFound        int     `json:"matches_found"`
	CharComparisons     int     `json:"char_comparisons"`
	ThreeHalvesBound    int     `json:"three_halves_bound"`
	CompsPerByteRatio   float64 `json:"comps_per_byte_ratio"`
	ClampedHeadroomPct  int     `json:"clamped_headroom_pct"`
}

// ApostolicoReport certifies <= ceil(3N/2) comparisons per rule, prefix-skip validity, and oracle parity.
type ApostolicoReport struct {
	ProofID                   string       `json:"proof_id"`
	ScannerName               string       `json:"scanner_name"`
	Preset                    string       `json:"preset"`
	SignaturesCount           int          `json:"signatures_count"`
	StreamBytesN              int          `json:"stream_bytes_n"`
	TotalCharComparisons      int          `json:"total_char_comparisons"`
	TotalThreeHalvesCeiling   int          `json:"total_three_halves_ceiling"`
	TotalStandardKMP2NCeiling int          `json:"total_standard_kmp_2n_ceiling"`
	SavedVsStandardKMPCeiling int          `json:"saved_vs_standard_kmp_ceiling"`
	TotalMatchesFound         int          `json:"total_matches_found"`
	BorderWarnMatches         int          `json:"border_warn_matches"`
	CriticalBreachMatches     int          `json:"critical_breach_matches"`
	WeightedRiskScore         int          `json:"weighted_risk_score"`
	RiskCap                   int          `json:"risk_cap"`
	RiskUtilizationPct        float64      `json:"risk_utilization_pct"`
	ClampedRiskRingPct        int          `json:"clamped_risk_ring_pct"`
	ThreeHalvesNBoundOK       bool         `json:"three_halves_n_bound_ok"`
	TaggedKMPTableValidOK     bool         `json:"tagged_kmp_table_valid_ok"`
	NaiveOracleAgreementOK    bool         `json:"naive_oracle_agreement_ok"`
	AssuranceScorePct         int          `json:"assurance_score_pct"`
	Diagnostic                string       `json:"diagnostic"`
	RuleStats                 []ACRuleStat `json:"rule_stats"`
	Verdict                   string       `json:"verdict"`
	GateApostolicoSafe        bool         `json:"gate_apostolico_safe"`
	ProofDigestSHA256         string       `json:"proof_digest_sha256"`
}

// BuildTaggedKMPNext builds the (m+1)-entry tagged KMP shift table kmpNext and minimal non-unary offset ell.
func BuildTaggedKMPNext(pattern []byte) (kmpNext []int, ell int) {
	m := len(pattern)
	kmpNext = make([]int, m+1)
	if m == 0 {
		return kmpNext, 0
	}
	i := 0
	j := -1
	kmpNext[0] = -1
	for i < m {
		for j > -1 && pattern[i] != pattern[j] {
			j = kmpNext[j]
		}
		i++
		j++
		if i < m && pattern[i] == pattern[j] {
			kmpNext[i] = kmpNext[j]
		} else {
			kmpNext[i] = j
		}
	}
	ell = 1
	for ell < m && pattern[ell-1] == pattern[ell] {
		ell++
	}
	if ell == m {
		ell = 0
	}
	return kmpNext, ell
}

// SearchApostolicoCrochemore locates all occurrences of pattern in text using <= ceil(3*N/2) comparisons.
func SearchApostolicoCrochemore(text, pattern []byte) (matches []int, comps int, ell int, tableOK bool, err error) {
	m := len(pattern)
	n := len(text)
	if m == 0 {
		return nil, 0, 0, false, errors.New("apostolico: pattern must be non-empty")
	}
	kmpNext, ell := BuildTaggedKMPNext(pattern)
	tableOK = len(kmpNext) == m+1 && kmpNext[0] == -1 && kmpNext[m] >= 0 && kmpNext[m] < m
	if m > n {
		return nil, 0, ell, tableOK, nil
	}
	if m == 1 {
		b := pattern[0]
		for idx := 0; idx < n; idx++ {
			comps++
			if text[idx] == b {
				matches = append(matches, idx)
			}
		}
		return matches, comps, ell, tableOK, nil
	}

	i := ell
	j := 0
	k := 0
	for j <= n-m {
		for i < m {
			comps++
			if pattern[i] == text[j+i] {
				i++
			} else {
				break
			}
		}
		if i >= m {
			for k < ell {
				comps++
				if pattern[k] == text[j+k] {
					k++
				} else {
					break
				}
			}
			if k >= ell {
				matches = append(matches, j)
			}
		}
		j += i - kmpNext[i]
		if i == ell {
			k = max(0, k-1)
		} else if kmpNext[i] <= ell {
			k = max(0, kmpNext[i])
			i = ell
		} else {
			k = ell
			i = kmpNext[i]
		}
	}
	return matches, comps, ell, tableOK, nil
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

// PresetApostolicoSpec returns deterministic Apostolico-Crochemore 3N/2 stream scenarios.
func PresetApostolicoSpec(preset, scannerName string) ApostolicoSpec {
	name := strings.TrimSpace(scannerName)
	if name == "" {
		name = "apostolico-3n2-v67"
	}
	switch strings.TrimSpace(preset) {
	case "unary_border_retry_near_cap_warn", "border_warn":
		frame := "FRAME_V67::AAA_BORDER_RETRY_WARN::SLSA_SEALED::NONROOT_OK|"
		return ApostolicoSpec{
			ScannerName: name,
			Preset:      "unary_border_retry_near_cap_warn",
			StreamText:  strings.Repeat(frame, 14),
			RiskCap:     100,
			Rules: []ACRuleSpec{
				{SigID: "APC-SIG-01", Pattern: "SLSA_SEALED", Severity: "info", RiskWeight: 1},
				{SigID: "APC-SIG-02", Pattern: "AAA_BORDER_RETRY_WARN", Severity: "warn", RiskWeight: 5},
				{SigID: "APC-SIG-03", Pattern: "TAMPER_ROOT_NAMESPACE", Severity: "critical", RiskWeight: 30},
			},
		}
	case "critical_tamper_apostolico_breach", "tamper_breach":
		frame := "FRAME_V67::AAA_BORDER_RETRY_WARN::TAMPER_ROOT_NAMESPACE::ABORT|"
		return ApostolicoSpec{
			ScannerName: name,
			Preset:      "critical_tamper_apostolico_breach",
			StreamText:  strings.Repeat(frame, 8),
			RiskCap:     100,
			Rules: []ACRuleSpec{
				{SigID: "APC-SIG-01", Pattern: "FRAME_V67", Severity: "info", RiskWeight: 1},
				{SigID: "APC-SIG-02", Pattern: "AAA_BORDER_RETRY_WARN", Severity: "warn", RiskWeight: 4},
				{SigID: "APC-SIG-03", Pattern: "TAMPER_ROOT_NAMESPACE", Severity: "critical", RiskWeight: 25},
			},
		}
	default:
		frame := "BUNDLE_V67::AAAB_ATTESTED_CLEAN::OCI_DIGEST_PINNED::RAWXAPP_OK|"
		return ApostolicoSpec{
			ScannerName: name,
			Preset:      "certified_apostolico_three_halves_clean",
			StreamText:  strings.Repeat(frame, 14),
			RiskCap:     100,
			Rules: []ACRuleSpec{
				{SigID: "APC-SIG-01", Pattern: "AAAB_ATTESTED_CLEAN", Severity: "info", RiskWeight: 1},
				{SigID: "APC-SIG-02", Pattern: "OCI_DIGEST_PINNED", Severity: "info", RiskWeight: 1},
				{SigID: "APC-SIG-03", Pattern: "AAA_BORDER_RETRY_WARN", Severity: "warn", RiskWeight: 6},
				{SigID: "APC-SIG-04", Pattern: "TAMPER_ROOT_NAMESPACE", Severity: "critical", RiskWeight: 30},
			},
		}
	}
}

// CertifyApostolico executes Apostolico-Crochemore scanning and certifies <= ceil(3N/2) comparisons and oracle parity.
func CertifyApostolico(spec ApostolicoSpec) (*ApostolicoReport, error) {
	name := strings.TrimSpace(spec.ScannerName)
	if name == "" {
		name = "apostolico-3n2-v67"
	}
	text := []byte(spec.StreamText)
	if len(text) == 0 {
		return nil, errors.New("apostolico: stream_text must be non-empty")
	}
	if len(spec.Rules) == 0 {
		return nil, errors.New("apostolico: at least one rule is required")
	}
	riskCap := spec.RiskCap
	if riskCap <= 0 {
		riskCap = 100
	}

	n := len(text)
	boundPerRule := (3*n + 1) / 2
	totalComps := 0
	total3N2 := 0
	total2N := 0
	totalMatches := 0
	warnMatches := 0
	critMatches := 0
	riskScore := 0

	allBoundOK := true
	allTableOK := true
	allOracleOK := true

	stats := make([]ACRuleStat, 0, len(spec.Rules))
	for _, r := range spec.Rules {
		pat := []byte(r.Pattern)
		matches, comps, ell, tOK, err := SearchApostolicoCrochemore(text, pat)
		if err != nil {
			return nil, err
		}
		if !tOK {
			allTableOK = false
		}
		if comps > boundPerRule {
			allBoundOK = false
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

		totalComps += comps
		total3N2 += boundPerRule
		total2N += 2 * n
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

		ratio := math.Round((float64(comps)/float64(max(1, n)))*1000.0) / 1000.0
		headroom := min(100, max(10, int(math.Round((1.0-float64(comps)/float64(max(1, boundPerRule)))*100.0))))

		stats = append(stats, ACRuleStat{
			SigID:              r.SigID,
			Pattern:            r.Pattern,
			PatternLenM:        len(pat),
			PrefixSkipEll:      ell,
			Severity:           sev,
			MatchesFound:       hits,
			CharComparisons:    comps,
			ThreeHalvesBound:   boundPerRule,
			CompsPerByteRatio:  ratio,
			ClampedHeadroomPct: headroom,
		})
	}

	riskUtil := math.Round((float64(riskScore)/float64(riskCap))*1000.0) / 10.0
	clampedRing := min(100, max(0, int(math.Round(riskUtil))))

	verdict := "CERTIFIED_APOSTOLICO_3N2_BOUND_CLEAN"
	gateSafe := true
	assurance := 100
	if !allBoundOK || !allTableOK || !allOracleOK || critMatches > 0 || riskScore > riskCap {
		verdict = "BREACH_APOSTOLICO_CRITICAL_TAMPER"
		gateSafe = false
		assurance = 24
	} else if warnMatches > 0 || riskUtil >= 65.0 {
		verdict = "WARN_APOSTOLICO_BORDER_NEAR_CAP"
		gateSafe = true
		assurance = 84
	}

	canon := fmt.Sprintf("apostolico:v1|name=%s|preset=%s|n=%d|comps=%d/%d|hits=%d|crit=%d|risk=%d/%d|verdict=%s",
		name, spec.Preset, n, totalComps, total3N2, totalMatches, critMatches, riskScore, riskCap, verdict)
	sum := sha256.Sum256([]byte(canon))
	digestHex := hex.EncodeToString(sum[:])

	diag := fmt.Sprintf("Apostolico-Crochemore 3N/2 %s on %s: comps=%d<=%d (saved %d vs 2N KMP), hits=%d (warn=%d, critical=%d), risk=%d/%d.",
		verdict, name, totalComps, total3N2, max(0, total2N-totalComps), totalMatches, warnMatches, critMatches, riskScore, riskCap)

	return &ApostolicoReport{
		ProofID:                   "apc_" + digestHex[:12],
		ScannerName:               name,
		Preset:                    spec.Preset,
		SignaturesCount:           len(stats),
		StreamBytesN:              n,
		TotalCharComparisons:      totalComps,
		TotalThreeHalvesCeiling:   total3N2,
		TotalStandardKMP2NCeiling: total2N,
		SavedVsStandardKMPCeiling: max(0, total2N-totalComps),
		TotalMatchesFound:         totalMatches,
		BorderWarnMatches:         warnMatches,
		CriticalBreachMatches:     critMatches,
		WeightedRiskScore:         riskScore,
		RiskCap:                   riskCap,
		RiskUtilizationPct:        riskUtil,
		ClampedRiskRingPct:        clampedRing,
		ThreeHalvesNBoundOK:       allBoundOK,
		TaggedKMPTableValidOK:     allTableOK,
		NaiveOracleAgreementOK:    allOracleOK,
		AssuranceScorePct:         assurance,
		Diagnostic:                diag,
		RuleStats:                 stats,
		Verdict:                   verdict,
		GateApostolicoSafe:        gateSafe,
		ProofDigestSHA256:         digestHex,
	}, nil
}
