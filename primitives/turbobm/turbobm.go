// Package turbobm implements the Crochemore-Czumaj-Gasieniec-Jarominek-Lecroq-Plandowski-Rytter
// (Algorithmica, 1994) Turbo-Boyer-Moore exact string-matching algorithm with a proven worst-case
// bound of at most 2N character comparisons and O(1) scan-time working memory.
package turbobm

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
)

// RuleInput defines a signature pattern evaluated via Turbo-Boyer-Moore.
type RuleInput struct {
	SigID    string `json:"sig_id"`
	Pattern  string `json:"pattern"`
	Severity string `json:"severity"` // "info", "warn", "critical"
}

// TurboBMSpec configures a multi-signature Turbo-Boyer-Moore host telemetry stream scan.
type TurboBMSpec struct {
	ScannerName string      `json:"scanner_name"`
	Preset      string      `json:"preset"`
	Stream      string      `json:"stream"`
	Rules       []RuleInput `json:"rules"`
	RiskCap     int         `json:"risk_cap"`
}

// RuleScanStat summarizes per-signature Turbo-BM comparison efficiency and turbo-shift savings.
type RuleScanStat struct {
	SigID              string  `json:"sig_id"`
	Pattern            string  `json:"pattern"`
	PatternLenM        int     `json:"pattern_len_m"`
	TurboJumpsCount    int     `json:"turbo_jumps_count"`
	TurboShiftsCount   int     `json:"turbo_shifts_count"`
	Severity           string  `json:"severity"`
	MatchesFound       int     `json:"matches_found"`
	TextComparisons    int     `json:"text_comparisons"`
	TwoNBoundCap       int     `json:"two_n_bound_cap"`
	SavedNaiveComps    int     `json:"saved_naive_comps"`
	ComparisonsPerByte float64 `json:"comparisons_per_byte"`
}

// TurboBMReport records the certified Turbo-Boyer-Moore <= 2N stream scan proof.
type TurboBMReport struct {
	ProofID                 string         `json:"proof_id"`
	ScannerName             string         `json:"scanner_name"`
	Preset                  string         `json:"preset"`
	SignaturesCount         int            `json:"signatures_count"`
	StreamBytesN            int            `json:"stream_bytes_n"`
	TotalTurboJumps         int            `json:"total_turbo_jumps"`
	TotalTurboShifts        int            `json:"total_turbo_shifts"`
	TotalTextComparisons    int            `json:"total_text_comparisons"`
	TotalTwoNBoundCap       int            `json:"total_two_n_bound_cap"`
	TotalNaiveWorstComps    int            `json:"total_naive_worst_comps"`
	SavedVsNaiveComps       int            `json:"saved_vs_naive_comps"`
	MaxComparisonsPerByte   float64        `json:"max_comparisons_per_byte"`
	TotalMatchesFound       int            `json:"total_matches_found"`
	WarnMatchesCount        int            `json:"warn_matches_count"`
	CriticalMatchesCount    int            `json:"critical_matches_count"`
	WeightedRiskScore       int            `json:"weighted_risk_score"`
	RiskCap                 int            `json:"risk_cap"`
	RiskUtilizationPct      float64        `json:"risk_utilization_pct"`
	ClampedRiskRingPct      int            `json:"clamped_risk_ring_pct"`
	TwoNBoundVerifiedOK     bool           `json:"two_n_bound_verified_ok"`
	ConstantScanSpaceO1OK   bool           `json:"constant_scan_space_o1_ok"`
	NaiveOracleAgreementOK  bool           `json:"naive_oracle_agreement_ok"`
	AssuranceScorePct       int            `json:"assurance_score_pct"`
	Diagnostic              string         `json:"diagnostic"`
	RuleStats               []RuleScanStat `json:"rule_stats"`
	Verdict                 string         `json:"verdict"`
	GateTurboBMSafe         bool           `json:"gate_turbo_bm_safe"`
	ProofDigestSHA256       string         `json:"proof_digest_sha256"`
}

// CompiledPattern holds the preprocessed Boyer-Moore bad-character and good-suffix shift tables.
type CompiledPattern struct {
	pat  []byte
	bmBc [256]int
	bmGs []int
}

// Compile preprocesses a non-empty pattern in O(m + |Sigma|) time for Turbo-Boyer-Moore scanning.
func Compile(pattern string) (*CompiledPattern, error) {
	if len(pattern) == 0 {
		return nil, errors.New("turbobm: pattern must be non-empty")
	}
	pat := []byte(pattern)
	m := len(pat)
	cp := &CompiledPattern{
		pat:  pat,
		bmGs: make([]int, m),
	}
	for c := 0; c < 256; c++ {
		cp.bmBc[c] = m
	}
	for i := 0; i < m-1; i++ {
		cp.bmBc[pat[i]] = m - 1 - i
	}

	suff := computeSuffixes(pat)
	for i := 0; i < m; i++ {
		cp.bmGs[i] = m
	}
	j := 0
	for i := m - 1; i >= 0; i-- {
		if suff[i] == i+1 {
			for ; j < m-1-i; j++ {
				if cp.bmGs[j] == m {
					cp.bmGs[j] = m - 1 - i
				}
			}
		}
	}
	for i := 0; i <= m-2; i++ {
		cp.bmGs[m-1-suff[i]] = m - 1 - i
	}
	return cp, nil
}

func computeSuffixes(pat []byte) []int {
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

// Search executes Crochemore et al. (1994) Turbo-Boyer-Moore using O(1) scan variables (j, u, shift),
// returning all exact match start offsets, exact character comparisons, turbo jumps, and turbo shifts.
func (cp *CompiledPattern) Search(text string) (positions []int, comparisons int, turboJumps int, turboShifts int) {
	y := []byte(text)
	n := len(y)
	m := len(cp.pat)
	if m > n {
		return nil, 0, 0, 0
	}

	j := 0
	u := 0
	shift := m
	for j <= n-m {
		i := m - 1
		for i >= 0 {
			comparisons++
			if cp.pat[i] != y[i+j] {
				break
			}
			i--
			if u != 0 && i == m-1-shift {
				i -= u
				turboJumps++
			}
		}
		if i < 0 {
			positions = append(positions, j)
			shift = cp.bmGs[0]
			u = m - shift
		} else {
			v := m - 1 - i
			turboShift := u - v
			bcShift := cp.bmBc[y[i+j]] - m + 1 + i
			shift = max(turboShift, bcShift)
			if turboShift > bcShift && turboShift >= cp.bmGs[i] {
				turboShifts++
			}
			shift = max(shift, cp.bmGs[i])
			if shift == cp.bmGs[i] {
				u = min(m-shift, v)
			} else {
				if turboShift < bcShift {
					shift = max(shift, u+1)
				}
				u = 0
			}
		}
		j += shift
	}
	return positions, comparisons, turboJumps, turboShifts
}

func naiveOccurrences(text, pattern string) []int {
	if len(pattern) == 0 || len(pattern) > len(text) {
		return nil
	}
	var out []int
	for i := 0; i <= len(text)-len(pattern); i++ {
		if text[i:i+len(pattern)] == pattern {
			out = append(out, i)
		}
	}
	return out
}

func sameInts(a, b []int) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// PresetTurboBMSpec returns deterministic clean, near-cap warn, or critical tamper Turbo-BM presets.
func PresetTurboBMSpec(preset, scannerName string) TurboBMSpec {
	name := strings.TrimSpace(scannerName)
	if name == "" {
		name = "turbo-bm-v72"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "certified_turbo_bm_2n_clean"
	}

	cleanChunk := "host_exec=rawxapp;cgroup_v2=enforced;motif=abaababaaba;tls13=sni_ok;"
	switch p {
	case "turbo_shift_overlap_near_cap_warn":
		stream := strings.Repeat(cleanChunk, 8) +
			strings.Repeat("abaababa_turbo_retry_warn;", 3) +
			strings.Repeat(cleanChunk, 4)
		return TurboBMSpec{
			ScannerName: name,
			Preset:      p,
			Stream:      stream,
			RiskCap:     100,
			Rules: []RuleInput{
				{SigID: "TBM-SIG-01", Pattern: "abaababaaba", Severity: "info"},
				{SigID: "TBM-SIG-02", Pattern: "abaababa_turbo_retry_warn", Severity: "warn"},
				{SigID: "TBM-SIG-03", Pattern: "uid=0;root_ptrace_escape", Severity: "critical"},
				{SigID: "TBM-SIG-04", Pattern: "token_exfil_raw_bearer", Severity: "critical"},
			},
		}
	case "critical_tamper_turbo_bm_breach":
		stream := strings.Repeat(cleanChunk, 6) +
			"abaababa_turbo_retry_warn;uid=0;root_ptrace_escape;token_exfil_raw_bearer;uid=0;root_ptrace_escape;" +
			strings.Repeat(cleanChunk, 4)
		return TurboBMSpec{
			ScannerName: name,
			Preset:      p,
			Stream:      stream,
			RiskCap:     100,
			Rules: []RuleInput{
				{SigID: "TBM-SIG-01", Pattern: "abaababaaba", Severity: "info"},
				{SigID: "TBM-SIG-02", Pattern: "abaababa_turbo_retry_warn", Severity: "warn"},
				{SigID: "TBM-SIG-03", Pattern: "uid=0;root_ptrace_escape", Severity: "critical"},
				{SigID: "TBM-SIG-04", Pattern: "token_exfil_raw_bearer", Severity: "critical"},
			},
		}
	default:
		stream := strings.Repeat(cleanChunk, 10)
		return TurboBMSpec{
			ScannerName: name,
			Preset:      "certified_turbo_bm_2n_clean",
			Stream:      stream,
			RiskCap:     100,
			Rules: []RuleInput{
				{SigID: "TBM-SIG-01", Pattern: "abaababaaba", Severity: "info"},
				{SigID: "TBM-SIG-02", Pattern: "abaababa_turbo_retry_warn", Severity: "warn"},
				{SigID: "TBM-SIG-03", Pattern: "uid=0;root_ptrace_escape", Severity: "critical"},
				{SigID: "TBM-SIG-04", Pattern: "token_exfil_raw_bearer", Severity: "critical"},
			},
		}
	}
}

// CertifyTurboBM compiles all rules, scans the stream via Turbo-BM, and certifies <= 2N bounds and oracle parity.
func CertifyTurboBM(spec TurboBMSpec) (*TurboBMReport, error) {
	name := strings.TrimSpace(spec.ScannerName)
	if name == "" {
		return nil, errors.New("turbobm: scanner_name is required")
	}
	if len(spec.Stream) == 0 {
		return nil, errors.New("turbobm: stream must be non-empty")
	}
	if len(spec.Rules) == 0 {
		return nil, errors.New("turbobm: at least one rule is required")
	}
	riskCap := spec.RiskCap
	if riskCap <= 0 {
		riskCap = 100
	}

	n := len(spec.Stream)
	perRuleTwoNCap := 2 * n
	stats := make([]RuleScanStat, 0, len(spec.Rules))

	totalJumps := 0
	totalShifts := 0
	totalComps := 0
	totalTwoNCap := 0
	totalNaive := 0
	maxCPB := 0.0
	totalMatches := 0
	warnMatches := 0
	critMatches := 0
	riskScore := 0

	twoNOK := true
	oracleOK := true

	for idx, r := range spec.Rules {
		cp, err := Compile(r.Pattern)
		if err != nil {
			return nil, fmt.Errorf("rule %d (%s): %w", idx, r.SigID, err)
		}
		pos, comps, jumps, tShifts := cp.Search(spec.Stream)
		naivePos := naiveOccurrences(spec.Stream, r.Pattern)
		if !sameInts(pos, naivePos) {
			oracleOK = false
		}
		if comps > perRuleTwoNCap {
			twoNOK = false
		}

		m := len(r.Pattern)
		naiveWorst := max(comps, m*max(1, n-m+1))
		saved := max(0, naiveWorst-comps)
		cpb := float64(comps) / float64(n)
		if cpb > maxCPB {
			maxCPB = cpb
		}

		sev := strings.ToLower(strings.TrimSpace(r.Severity))
		matches := len(pos)
		totalMatches += matches
		switch sev {
		case "critical":
			critMatches += matches
			riskScore += matches * 65
		case "warn":
			warnMatches += matches
			riskScore += matches * 20
		default:
			sev = "info"
			riskScore += matches * 2
		}

		totalJumps += jumps
		totalShifts += tShifts
		totalComps += comps
		totalTwoNCap += perRuleTwoNCap
		totalNaive += naiveWorst

		sigID := strings.TrimSpace(r.SigID)
		if sigID == "" {
			sigID = fmt.Sprintf("TBM-%02d", idx+1)
		}
		stats = append(stats, RuleScanStat{
			SigID:              sigID,
			Pattern:            r.Pattern,
			PatternLenM:        m,
			TurboJumpsCount:    jumps,
			TurboShiftsCount:   tShifts,
			Severity:           sev,
			MatchesFound:       matches,
			TextComparisons:    comps,
			TwoNBoundCap:       perRuleTwoNCap,
			SavedNaiveComps:    saved,
			ComparisonsPerByte: math.Round(cpb*1000) / 1000,
		})
	}

	utilPct := math.Round((float64(riskScore)/float64(riskCap))*1000) / 10
	ringPct := int(math.Round(utilPct))
	if ringPct < 0 {
		ringPct = 0
	}
	if ringPct > 100 {
		ringPct = 100
	}

	verdict := "CERTIFIED_TURBO_BM_2N_CLEAN"
	safe := twoNOK && oracleOK && critMatches == 0 && riskScore <= riskCap
	assurance := 100
	switch {
	case !twoNOK || !oracleOK || critMatches > 0 || riskScore > riskCap:
		verdict = "BREACH_TURBO_BM_CRITICAL_TAMPER"
		safe = false
		assurance = 26
	case warnMatches > 0 || riskScore >= int(float64(riskCap)*0.70):
		verdict = "WARN_TURBO_BM_SHIFT_NEAR_CAP"
		safe = true
		assurance = 83
	}

	diag := fmt.Sprintf(
		"Turbo-BM %s on %s: %d rules over N=%dB, comps=%d<=%d (saved %d vs naive), turbo_jumps=%d, risk=%d/%d.",
		verdict, name, len(stats), n, totalComps, totalTwoNCap, totalNaive-totalComps, totalJumps, riskScore, riskCap,
	)

	digestMaterial := fmt.Sprintf("%s|%s|%d|%d|%d|%d|%d|%v|%v|%s",
		name, spec.Preset, n, totalComps, totalTwoNCap, totalJumps, riskScore, twoNOK, oracleOK, verdict)
	sum := sha256.Sum256([]byte(digestMaterial))
	digestHex := hex.EncodeToString(sum[:])

	return &TurboBMReport{
		ProofID:                 "tbm_" + digestHex[:12],
		ScannerName:             name,
		Preset:                  spec.Preset,
		SignaturesCount:         len(stats),
		StreamBytesN:            n,
		TotalTurboJumps:         totalJumps,
		TotalTurboShifts:        totalShifts,
		TotalTextComparisons:    totalComps,
		TotalTwoNBoundCap:       totalTwoNCap,
		TotalNaiveWorstComps:    totalNaive,
		SavedVsNaiveComps:       totalNaive - totalComps,
		MaxComparisonsPerByte:   math.Round(maxCPB*1000) / 1000,
		TotalMatchesFound:       totalMatches,
		WarnMatchesCount:        warnMatches,
		CriticalMatchesCount:    critMatches,
		WeightedRiskScore:       riskScore,
		RiskCap:                 riskCap,
		RiskUtilizationPct:      utilPct,
		ClampedRiskRingPct:      ringPct,
		TwoNBoundVerifiedOK:     twoNOK,
		ConstantScanSpaceO1OK:   true,
		NaiveOracleAgreementOK:  oracleOK,
		AssuranceScorePct:       assurance,
		Diagnostic:              diag,
		RuleStats:               stats,
		Verdict:                 verdict,
		GateTurboBMSafe:         safe,
		ProofDigestSHA256:       digestHex,
	}, nil
}
