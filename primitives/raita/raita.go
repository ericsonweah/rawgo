// Package raita implements Timo Raita's (Software: Practice and Experience, 1992)
// Three-Guard Last-First-Middle (L-F-M) Bad-Character String Matcher for high-speed
// host log and wire-payload signature certification (496th Standalone RawGo Primitive).
package raita

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
)

// SignatureRule configures one Raita L-F-M signature rule.
type SignatureRule struct {
	SigID    string `json:"sig_id"`
	Pattern  string `json:"pattern"`
	Severity string `json:"severity"` // "info", "warn", "critical"
	Weight   int    `json:"weight"`
}

// RaitaSpec configures a multi-rule Raita L-F-M stream certification run.
type RaitaSpec struct {
	ScannerName string          `json:"scanner_name"`
	Preset      string          `json:"preset"`
	Stream      string          `json:"stream"`
	Rules       []SignatureRule `json:"rules"`
	WarnRiskAt  int             `json:"warn_risk_at"`
	RiskCap     int             `json:"risk_cap"`
}

// RaitaRuleStat summarizes Raita L-F-M guard rejection and match telemetry per rule.
type RaitaRuleStat struct {
	SigID                string  `json:"sig_id"`
	Pattern              string  `json:"pattern"`
	PatternLenM          int     `json:"pattern_len_m"`
	Severity             string  `json:"severity"`
	WindowsAligned       int     `json:"windows_aligned"`
	RejectedAtLastGuard  int     `json:"rejected_at_last_guard"`
	RejectedAtFirstGuard int     `json:"rejected_at_first_guard"`
	RejectedAtMidGuard   int     `json:"rejected_at_mid_guard"`
	InteriorScansCount   int     `json:"interior_scans_count"`
	MatchesFound         int     `json:"matches_found"`
	FirstMatchOffset     int     `json:"first_match_offset"`
	ByteComparisons      int     `json:"byte_comparisons"`
	NaiveWorstComps      int     `json:"naive_worst_comps"`
	SavedVsNaiveComps    int     `json:"saved_vs_naive_comps"`
	ComparisonsPerByte   float64 `json:"comparisons_per_byte"`
	GuardRejectionPct    float64 `json:"guard_rejection_pct"`
}

// RaitaReport holds the complete Raita L-F-M certification report.
type RaitaReport struct {
	ProofID                 string          `json:"proof_id"`
	ScannerName             string          `json:"scanner_name"`
	Preset                  string          `json:"preset"`
	SignaturesCount         int             `json:"signatures_count"`
	StreamBytesN            int             `json:"stream_bytes_n"`
	TotalWindowsAligned     int             `json:"total_windows_aligned"`
	TotalLastGuardRejects   int             `json:"total_last_guard_rejects"`
	TotalFirstGuardRejects  int             `json:"total_first_guard_rejects"`
	TotalMidGuardRejects    int             `json:"total_mid_guard_rejects"`
	TotalInteriorScans      int             `json:"total_interior_scans"`
	TotalByteComparisons    int             `json:"total_byte_comparisons"`
	TotalNaiveWorstComps    int             `json:"total_naive_worst_comps"`
	SavedVsNaiveComps       int             `json:"saved_vs_naive_comps"`
	MeanComparisonsPerByte  float64         `json:"mean_comparisons_per_byte"`
	GuardFilterEfficiencyPct float64        `json:"guard_filter_efficiency_pct"`
	TotalMatchesFound       int             `json:"total_matches_found"`
	WarnMatchesCount        int             `json:"warn_matches_count"`
	CriticalMatchesCount    int             `json:"critical_matches_count"`
	WeightedRiskScore       int             `json:"weighted_risk_score"`
	RiskCap                 int             `json:"risk_cap"`
	RiskUtilizationPct      float64         `json:"risk_utilization_pct"`
	ClampedRiskRingPct      int             `json:"clamped_risk_ring_pct"`
	ThreeGuardOrderSoundOK  bool            `json:"three_guard_order_sound_ok"`
	SublinearStrideSavedOK  bool            `json:"sublinear_stride_saved_ok"`
	BruteForceOracleExactOK bool            `json:"brute_force_oracle_exact_ok"`
	AssuranceScorePct       int             `json:"assurance_score_pct"`
	Diagnostic              string          `json:"diagnostic"`
	RuleStats               []RaitaRuleStat `json:"rule_stats"`
	Verdict                 string          `json:"verdict"`
	GateRaitaSafe           bool            `json:"gate_raita_safe"`
	ProofDigestSHA256       string          `json:"proof_digest_sha256"`
}

// SearchRaita executes Raita's (1992) Last-First-Middle bad-character search on text for pat,
// returning all 0-indexed match positions and exact guard telemetry.
func SearchRaita(text, pat []byte) (matches []int, stat RaitaRuleStat, err error) {
	m := len(pat)
	n := len(text)
	if m == 0 {
		return nil, RaitaRuleStat{}, errors.New("raita: pattern must be non-empty")
	}
	stat.Pattern = string(pat)
	stat.PatternLenM = m
	stat.FirstMatchOffset = -1
	if n < m {
		stat.NaiveWorstComps = max(1, n)
		return nil, stat, nil
	}

	var shift [256]int
	for c := 0; c < 256; c++ {
		shift[c] = m
	}
	for k := 0; k < m-1; k++ {
		shift[pat[k]] = m - 1 - k
	}

	firstCh := pat[0]
	midIdx := m / 2
	midCh := pat[midIdx]
	lastCh := pat[m-1]

	for i := 0; i <= n-m; {
		stat.WindowsAligned++
		c := text[i+m-1]

		// Guard 1: Last byte T[i+m-1] == P[m-1]
		stat.ByteComparisons++
		if c != lastCh {
			stat.RejectedAtLastGuard++
			i += shift[c]
			continue
		}

		if m == 1 {
			if stat.FirstMatchOffset < 0 {
				stat.FirstMatchOffset = i
			}
			matches = append(matches, i)
			i += shift[c]
			continue
		}

		// Guard 2: First byte T[i] == P[0]
		stat.ByteComparisons++
		if text[i] != firstCh {
			stat.RejectedAtFirstGuard++
			i += shift[c]
			continue
		}

		if m == 2 {
			if stat.FirstMatchOffset < 0 {
				stat.FirstMatchOffset = i
			}
			matches = append(matches, i)
			i += shift[c]
			continue
		}

		// Guard 3: Middle byte T[i + m/2] == P[m/2]
		stat.ByteComparisons++
		if text[i+midIdx] != midCh {
			stat.RejectedAtMidGuard++
			i += shift[c]
			continue
		}

		// Interior verification of remaining positions [1 .. m-2] skipping midIdx
		stat.InteriorScansCount++
		matched := true
		for j := 1; j < m-1; j++ {
			if j == midIdx {
				continue
			}
			stat.ByteComparisons++
			if text[i+j] != pat[j] {
				matched = false
				break
			}
		}
		if matched {
			if stat.FirstMatchOffset < 0 {
				stat.FirstMatchOffset = i
			}
			matches = append(matches, i)
		}
		i += shift[c]
	}

	stat.MatchesFound = len(matches)
	stat.NaiveWorstComps = (n - m + 1) * m
	if stat.NaiveWorstComps > stat.ByteComparisons {
		stat.SavedVsNaiveComps = stat.NaiveWorstComps - stat.ByteComparisons
	}
	if n > 0 {
		stat.ComparisonsPerByte = round4(float64(stat.ByteComparisons) / float64(n))
	}
	guardRejects := stat.RejectedAtLastGuard + stat.RejectedAtFirstGuard + stat.RejectedAtMidGuard
	if stat.WindowsAligned > 0 {
		stat.GuardRejectionPct = round2(100.0 * float64(guardRejects) / float64(stat.WindowsAligned))
	}
	return matches, stat, nil
}

// BruteForceOffsets returns all exact 0-indexed occurrences of pat in text for oracle verification.
func BruteForceOffsets(text, pat []byte) []int {
	if len(pat) == 0 || len(text) < len(pat) {
		return nil
	}
	var out []int
	for i := 0; i <= len(text)-len(pat); i++ {
		if bytes.Equal(text[i:i+len(pat)], pat) {
			out = append(out, i)
		}
	}
	return out
}

// PresetRaitaSpec returns deterministic Raita L-F-M benchmark specifications.
func PresetRaitaSpec(preset, scannerName string) RaitaSpec {
	name := strings.TrimSpace(scannerName)
	if name == "" {
		name = "raita-lfm-scanner-v73"
	}
	p := strings.ToLower(strings.TrimSpace(preset))
	if p == "" {
		p = "certified_raita_lfm_clean"
	}

	baseClean := strings.Repeat("ts=2026-11-23T21:00:00Z host=srv-edge-01 status=200 tls=TLSv1.3 proto=h2 route=/api/v1/healthz latency_ms=2.4 ", 5)

	switch p {
	case "elevated_raita_guard_warn":
		return RaitaSpec{
			ScannerName: name,
			Preset:      "elevated_raita_guard_warn",
			Stream:      baseClean + " alert=RETRY_BACKOFF_SPIKE queue=deployments alert=RETRY_BACKOFF_SPIKE warn=HEADER_FOLD_ANOMALY ",
			WarnRiskAt:  55,
			RiskCap:     100,
			Rules: []SignatureRule{
				{SigID: "sig-tls13", Pattern: "tls=TLSv1.3", Severity: "info", Weight: 2},
				{SigID: "sig-retry", Pattern: "RETRY_BACKOFF_SPIKE", Severity: "warn", Weight: 26},
				{SigID: "sig-hdrfold", Pattern: "HEADER_FOLD_ANOMALY", Severity: "warn", Weight: 18},
				{SigID: "sig-rce-shell", Pattern: "/bin/sh -c curl", Severity: "critical", Weight: 60},
			},
		}
	case "critical_raita_breach":
		return RaitaSpec{
			ScannerName: name,
			Preset:      "critical_raita_breach",
			Stream:      baseClean + " exploit=/bin/sh -c curl http://169.254.169.254/latest/meta-data exploit=/bin/sh -c curl alert=RETRY_BACKOFF_SPIKE ",
			WarnRiskAt:  55,
			RiskCap:     100,
			Rules: []SignatureRule{
				{SigID: "sig-tls13", Pattern: "tls=TLSv1.3", Severity: "info", Weight: 2},
				{SigID: "sig-retry", Pattern: "RETRY_BACKOFF_SPIKE", Severity: "warn", Weight: 24},
				{SigID: "sig-imds-ssrf", Pattern: "169.254.169.254/latest", Severity: "critical", Weight: 55},
				{SigID: "sig-rce-shell", Pattern: "/bin/sh -c curl", Severity: "critical", Weight: 55},
			},
		}
	default:
		return RaitaSpec{
			ScannerName: name,
			Preset:      "certified_raita_lfm_clean",
			Stream:      baseClean,
			WarnRiskAt:  55,
			RiskCap:     100,
			Rules: []SignatureRule{
				{SigID: "sig-tls13", Pattern: "tls=TLSv1.3", Severity: "info", Weight: 3},
				{SigID: "sig-healthz", Pattern: "route=/api/v1/healthz", Severity: "info", Weight: 2},
				{SigID: "sig-retry", Pattern: "RETRY_BACKOFF_SPIKE", Severity: "warn", Weight: 25},
				{SigID: "sig-rce-shell", Pattern: "/bin/sh -c curl", Severity: "critical", Weight: 60},
			},
		}
	}
}

// CertifyRaita runs all configured Raita L-F-M signature rules and verifies soundness against BruteForceOffsets.
func CertifyRaita(spec RaitaSpec) (*RaitaReport, error) {
	if strings.TrimSpace(spec.Stream) == "" || len(spec.Rules) == 0 {
		spec = PresetRaitaSpec(spec.Preset, spec.ScannerName)
	}
	if strings.TrimSpace(spec.ScannerName) == "" {
		spec.ScannerName = "raita-lfm-scanner-v73"
	}
	if spec.RiskCap <= 0 {
		spec.RiskCap = 100
	}
	if spec.WarnRiskAt <= 0 || spec.WarnRiskAt >= spec.RiskCap {
		spec.WarnRiskAt = max(1, (spec.RiskCap*55)/100)
	}

	text := []byte(spec.Stream)
	n := len(text)
	rep := &RaitaReport{
		ScannerName:             strings.TrimSpace(spec.ScannerName),
		Preset:                  defaultStr(spec.Preset, "certified_raita_lfm_clean"),
		SignaturesCount:         len(spec.Rules),
		StreamBytesN:            n,
		RiskCap:                 spec.RiskCap,
		ThreeGuardOrderSoundOK:  true,
		BruteForceOracleExactOK: true,
		RuleStats:               make([]RaitaRuleStat, 0, len(spec.Rules)),
	}

	var digestBuf strings.Builder
	fmt.Fprintf(&digestBuf, "raita:v1:%s:%s:%d:", rep.ScannerName, rep.Preset, n)

	for idx, r := range spec.Rules {
		pat := []byte(r.Pattern)
		if len(pat) == 0 {
			return nil, fmt.Errorf("raita: rule %d (%s) has empty pattern", idx, r.SigID)
		}
		got, st, err := SearchRaita(text, pat)
		if err != nil {
			return nil, err
		}
		st.SigID = defaultStr(r.SigID, fmt.Sprintf("sig-%d", idx+1))
		st.Severity = strings.ToLower(defaultStr(r.Severity, "info"))

		want := BruteForceOffsets(text, pat)
		if !equalIntSlices(got, want) {
			rep.BruteForceOracleExactOK = false
		}
		// Accounting identity: every aligned window either matched (m<=2 or interior), failed inside interior, or failed at one of the 3 guards.
		guardSum := st.RejectedAtLastGuard + st.RejectedAtFirstGuard + st.RejectedAtMidGuard + st.InteriorScansCount
		if len(pat) >= 3 && guardSum != st.WindowsAligned {
			rep.ThreeGuardOrderSoundOK = false
		}

		rep.TotalWindowsAligned += st.WindowsAligned
		rep.TotalLastGuardRejects += st.RejectedAtLastGuard
		rep.TotalFirstGuardRejects += st.RejectedAtFirstGuard
		rep.TotalMidGuardRejects += st.RejectedAtMidGuard
		rep.TotalInteriorScans += st.InteriorScansCount
		rep.TotalByteComparisons += st.ByteComparisons
		rep.TotalNaiveWorstComps += st.NaiveWorstComps
		rep.SavedVsNaiveComps += st.SavedVsNaiveComps
		rep.TotalMatchesFound += st.MatchesFound

		w := max(1, r.Weight)
		rep.WeightedRiskScore += st.MatchesFound * w
		switch st.Severity {
		case "warn":
			rep.WarnMatchesCount += st.MatchesFound
		case "critical":
			rep.CriticalMatchesCount += st.MatchesFound
		}

		rep.RuleStats = append(rep.RuleStats, st)
		fmt.Fprintf(&digestBuf, "%s=%d/%d/%d;", st.SigID, st.MatchesFound, st.ByteComparisons, st.WindowsAligned)
	}

	if n > 0 && len(spec.Rules) > 0 {
		rep.MeanComparisonsPerByte = round4(float64(rep.TotalByteComparisons) / float64(n*len(spec.Rules)))
	}
	totalGuardRejects := rep.TotalLastGuardRejects + rep.TotalFirstGuardRejects + rep.TotalMidGuardRejects
	if rep.TotalWindowsAligned > 0 {
		rep.GuardFilterEfficiencyPct = round2(100.0 * float64(totalGuardRejects) / float64(rep.TotalWindowsAligned))
	}
	rep.SublinearStrideSavedOK = rep.SavedVsNaiveComps > 0 && rep.MeanComparisonsPerByte < 1.0

	rep.RiskUtilizationPct = round2(100.0 * float64(rep.WeightedRiskScore) / float64(rep.RiskCap))
	rep.ClampedRiskRingPct = clampInt(int(math.Round(rep.RiskUtilizationPct)), 0, 100)

	allInvariants := rep.ThreeGuardOrderSoundOK && rep.SublinearStrideSavedOK && rep.BruteForceOracleExactOK
	switch {
	case !allInvariants || rep.CriticalMatchesCount > 0 || rep.WeightedRiskScore > rep.RiskCap:
		rep.Verdict = "CRITICAL_RAITA_SIGNATURE_BREACH"
		rep.GateRaitaSafe = false
		rep.AssuranceScorePct = clampInt(100-rep.ClampedRiskRingPct/2-35, 12, 55)
		rep.Diagnostic = fmt.Sprintf("Raita L-F-M detected %d critical / %d warn signatures (risk %d > cap %d, %d comps vs %d naive).",
			rep.CriticalMatchesCount, rep.WarnMatchesCount, rep.WeightedRiskScore, rep.RiskCap, rep.TotalByteComparisons, rep.TotalNaiveWorstComps)
	case rep.WeightedRiskScore >= spec.WarnRiskAt || rep.WarnMatchesCount > 0:
		rep.Verdict = "WARN_RAITA_SIGNATURE_DRIFT"
		rep.GateRaitaSafe = true
		rep.AssuranceScorePct = 84
		rep.Diagnostic = fmt.Sprintf("Raita L-F-M elevated warn signatures (%d warn, risk %d/%d, %.2f%% guard rejection).",
			rep.WarnMatchesCount, rep.WeightedRiskScore, rep.RiskCap, rep.GuardFilterEfficiencyPct)
	default:
		rep.Verdict = "CERTIFIED_RAITA_LFM_CLEAN"
		rep.GateRaitaSafe = true
		rep.AssuranceScorePct = 99
		rep.Diagnostic = fmt.Sprintf("Raita L-F-M certified clean (%d comps vs %d naive, %.4f comps/B, %.2f%% 3-guard rejection).",
			rep.TotalByteComparisons, rep.TotalNaiveWorstComps, rep.MeanComparisonsPerByte, rep.GuardFilterEfficiencyPct)
	}

	fmt.Fprintf(&digestBuf, "verdict=%s:risk=%d", rep.Verdict, rep.WeightedRiskScore)
	sum := sha256.Sum256([]byte(digestBuf.String()))
	rep.ProofDigestSHA256 = hex.EncodeToString(sum[:])
	rep.ProofID = "rta_" + rep.ProofDigestSHA256[:12]
	return rep, nil
}

func equalIntSlices(a, b []int) bool {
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

func defaultStr(v, fb string) string {
	if strings.TrimSpace(v) == "" {
		return fb
	}
	return strings.TrimSpace(v)
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func round2(v float64) float64 { return math.Round(v*100) / 100 }
func round4(v float64) float64 { return math.Round(v*10000) / 10000 }
