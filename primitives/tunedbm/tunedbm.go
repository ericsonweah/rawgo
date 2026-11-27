// Package tunedbm implements Andrew Hume and Daniel Sunday's (1991) Tuned Boyer-Moore
// ("ufast.fwd.md2", Software: Practice and Experience 21(11):1221-1248) string-matching
// certifier as RawGo's 521st standalone zero-dependency primitive.
//
// Tuned Boyer-Moore replaces the classic inner character-comparison loop with a 3-unrolled
// zero-branch skip loop over bad-character table skip[0..255] where skip[P[m-1]] = 0 acts
// as an anchor sentinel, paired with m+3 trailing copies of P[m-1] appended to a bounded
// scan buffer (eliminating inner-loop end-of-buffer bounds checks) and mini-good-suffix shift
// md2 >= 1 (distance to the rightmost earlier occurrence of P[m-1] in P[0..m-2], or m if none).
package tunedbm

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
)

// PrimitiveOrdinal is the canonical RawGo ordinal for primitives/tunedbm.
const PrimitiveOrdinal = 521

// SignatureRule defines a single host binary / ELF / syscall signature scanned by Tuned Boyer-Moore.
type SignatureRule struct {
	SigID    string `json:"sig_id"`
	Pattern  string `json:"pattern"`
	Severity string `json:"severity"` // "benign", "warn", "critical"
	Weight   int    `json:"weight"`
}

// TunedBMSpec configures a Hume-Sunday (1991) Tuned Boyer-Moore certification run.
type TunedBMSpec struct {
	ScannerName string          `json:"scanner_name"`
	Preset      string          `json:"preset"`
	StreamText  string          `json:"stream_text"`
	Signatures  []SignatureRule `json:"signatures"`
	RiskCap     int             `json:"risk_cap"`
}

// CompiledTunedBM holds the precomputed Hume-Sunday ufast.fwd.md2 tables for pattern P[0..m-1].
type CompiledTunedBM struct {
	Pattern []byte
	M       int
	Anchor  byte
	MD2     int
	Skip    [256]int
}

// RuleAudit captures per-signature Tuned Boyer-Moore invariants and telemetry.
type RuleAudit struct {
	SigID                 string  `json:"sig_id"`
	Pattern               string  `json:"pattern"`
	PatternLenM           int     `json:"pattern_len_m"`
	Severity              string  `json:"severity"`
	AnchorByteHex         string  `json:"anchor_byte_hex"`
	MD2Shift              int     `json:"md2_shift"`
	FastLoopUnrollCycles  int     `json:"fast_loop_unroll_cycles"`
	AnchorZeroHits        int     `json:"anchor_zero_hits"`
	PrefixByteComparisons int     `json:"prefix_byte_comparisons"`
	MeanStrideLength      float64 `json:"mean_stride_length"`
	MatchesFound          int     `json:"matches_found"`
	MatchOffsets          []int   `json:"match_offsets"`
	NaiveWorstComps       int     `json:"naive_worst_comps"`
	SavedVsNaiveComps     int     `json:"saved_vs_naive_comps"`
	SentinelZeroOK        bool    `json:"sentinel_zero_ok"`
	MD2InvariantOK        bool    `json:"md2_invariant_ok"`
	OracleExactOK         bool    `json:"oracle_exact_ok"`
}

// TunedBMReport summarizes a complete Hume-Sunday (1991) Tuned Boyer-Moore scan and proof.
type TunedBMReport struct {
	ProofID                 string      `json:"proof_id"`
	PrimitiveOrdinal        int         `json:"primitive_ordinal"`
	ScannerName             string      `json:"scanner_name"`
	Preset                  string      `json:"preset"`
	SignaturesCount         int         `json:"signatures_count"`
	StreamBytesN            int         `json:"stream_bytes_n"`
	TotalFastUnrollCycles   int         `json:"total_fast_unroll_cycles"`
	TotalAnchorZeroHits     int         `json:"total_anchor_zero_hits"`
	TotalPrefixComparisons  int         `json:"total_prefix_comparisons"`
	TotalEffectiveOps       int         `json:"total_effective_ops"`
	TotalNaiveWorstComps    int         `json:"total_naive_worst_comps"`
	SavedVsNaiveComps       int         `json:"saved_vs_naive_comps"`
	OverallMeanStrideLength float64     `json:"overall_mean_stride_length"`
	MeanOpsPerByte          float64     `json:"mean_ops_per_byte"`
	TotalMatchesFound       int         `json:"total_matches_found"`
	WarnMatchesCount        int         `json:"warn_matches_count"`
	CriticalMatchesCount    int         `json:"critical_matches_count"`
	WeightedRiskScore       int         `json:"weighted_risk_score"`
	RiskCap                 int         `json:"risk_cap"`
	RiskUtilizationPct      float64     `json:"risk_utilization_pct"`
	ClampedRiskRingPct      int         `json:"clamped_risk_ring_pct"`
	SentinelZeroInvariantOK bool        `json:"sentinel_zero_invariant_ok"`
	MD2ShiftExactOK         bool        `json:"md2_shift_exact_ok"`
	BruteForceOracleExactOK bool        `json:"brute_force_oracle_exact_ok"`
	AssuranceScorePct       float64     `json:"assurance_score_pct"`
	Diagnostic              string      `json:"diagnostic"`
	RuleStats               []RuleAudit `json:"rule_stats"`
	Verdict                 string      `json:"verdict"`
	GateTunedBMSafe         bool        `json:"gate_tunedbm_safe"`
	ProofDigestSHA256       string      `json:"proof_digest_sha256"`
}

// CompilePattern precomputes skip[0..255] with skip[P[m-1]] = 0 and mini-good-suffix shift md2 >= 1.
func CompilePattern(pattern string) (*CompiledTunedBM, error) {
	if len(pattern) == 0 {
		return nil, errors.New("tunedbm: pattern must be non-empty")
	}
	pat := []byte(pattern)
	m := len(pat)
	c := &CompiledTunedBM{
		Pattern: pat,
		M:       m,
		Anchor:  pat[m-1],
		MD2:     m,
	}
	for b := 0; b < 256; b++ {
		c.Skip[b] = m
	}
	for j := 0; j < m-1; j++ {
		shift := m - 1 - j
		c.Skip[pat[j]] = shift
		if pat[j] == c.Anchor {
			c.MD2 = shift
		}
	}
	// Hume & Sunday (1991) fast-loop sentinel: force skip[anchor] = 0 so the 3-unrolled skip loop
	// halts without comparing characters or checking k < n on every probe.
	c.Skip[c.Anchor] = 0
	return c, nil
}

// VerifyInvariants checks Hume-Sunday skip sentinel and md2 mini-good-suffix exactness.
func (c *CompiledTunedBM) VerifyInvariants() (sentinelOK, md2OK bool) {
	if c == nil || c.M <= 0 {
		return false, false
	}
	sentinelOK = c.Skip[c.Anchor] == 0
	for b := 0; b < 256; b++ {
		if byte(b) == c.Anchor {
			continue
		}
		if c.Skip[b] < 1 || c.Skip[b] > c.M {
			sentinelOK = false
			break
		}
	}
	if c.MD2 < 1 || c.MD2 > c.M {
		return sentinelOK, false
	}
	expectedMD2 := c.M
	for j := c.M - 2; j >= 0; j-- {
		if c.Pattern[j] == c.Anchor {
			expectedMD2 = (c.M - 1) - j
			break
		}
	}
	return sentinelOK, c.MD2 == expectedMD2
}

// Search executes Hume & Sunday's 3-unrolled zero-cost fast skip loop with appended anchor sentinels.
func (c *CompiledTunedBM) Search(text []byte) (matches []int, unrollCycles, anchorHits, prefixComps int) {
	n := len(text)
	m := c.M
	if m == 0 || n < m {
		return nil, 0, 0, 0
	}

	// Append m+3 copies of Anchor so 3-unrolled skip probes never read out of bounds and
	// are guaranteed to land on skip[buf[k]] == 0 at or after k >= n.
	padLen := m + 3
	buf := make([]byte, n+padLen)
	copy(buf, text)
	for i := n; i < n+padLen; i++ {
		buf[i] = c.Anchor
	}

	skip := &c.Skip
	pat := c.Pattern
	md2 := c.MD2

	k := m - 1
	for k < n {
		s := skip[buf[k]]
		for s != 0 {
			unrollCycles++
			k += s
			s = skip[buf[k]]
			k += s
			s = skip[buf[k]]
			k += s
			s = skip[buf[k]]
		}
		if k >= n {
			break
		}
		anchorHits++
		start := k - (m - 1)
		matched := true
		for j := m - 2; j >= 0; j-- {
			prefixComps++
			if buf[start+j] != pat[j] {
				matched = false
				break
			}
		}
		if matched {
			matches = append(matches, start)
		}
		k += md2
	}
	return matches, unrollCycles, anchorHits, prefixComps
}

func bruteForceOffsets(text, pat []byte) []int {
	if len(pat) == 0 || len(text) < len(pat) {
		return nil
	}
	var out []int
	limit := len(text) - len(pat)
	for i := 0; i <= limit; i++ {
		ok := true
		for j := 0; j < len(pat); j++ {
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

// PresetTunedBMSpec returns deterministic fleet ELF binary scanning presets.
func PresetTunedBMSpec(preset, scannerName string) TunedBMSpec {
	p := strings.ToLower(strings.TrimSpace(preset))
	if p == "" {
		p = "clean_elf_fleet"
	}
	name := strings.TrimSpace(scannerName)
	if name == "" {
		name = "tunedbm-elf-guard"
	}

	baseTelemetry := strings.Repeat(
		"ELF64:RAWX_BUILD_ID=go1.26.1-static;SEC=.rodata.immutable;VER=rawxforge-agent/2.75.0;ABI=SYSV_LINUX_AMD64;PIE=1;RELRO=FULL;",
		6,
	)

	rules := []SignatureRule{
		{SigID: "sig-rawx-static", Pattern: "RAWX_BUILD_ID=go1.26.1-static", Severity: "benign", Weight: 0},
		{SigID: "sig-relro-full", Pattern: "RELRO=FULL", Severity: "benign", Weight: 0},
		{SigID: "sig-rpath-tmp", Pattern: "RPATH=/tmp/untrusted_stage", Severity: "warn", Weight: 18},
		{SigID: "sig-ld-audit-drift", Pattern: "LD_AUDIT=/opt/legacy_hook.so", Severity: "warn", Weight: 20},
		{SigID: "sig-memfd-dropper", Pattern: "MEMFD_CREATE_EXEC_DROPPER", Severity: "critical", Weight: 65},
		{SigID: "sig-rootkit-kprobe", Pattern: "ROOTKIT_SYSCALL_TABLE_PATCH", Severity: "critical", Weight: 75},
	}

	switch p {
	case "warn_legacy_rpath_drift", "warn":
		return TunedBMSpec{
			ScannerName: name,
			Preset:      "warn_legacy_rpath_drift",
			StreamText:  baseTelemetry + "WARN_HEADER:RPATH=/tmp/untrusted_stage;LD_AUDIT=/opt/legacy_hook.so;TRAILER=VERIFIED;",
			Signatures:  rules,
			RiskCap:     80,
		}
	case "breach_compromised_ld_preload", "breach":
		return TunedBMSpec{
			ScannerName: name,
			Preset:      "breach_compromised_ld_preload",
			StreamText:  baseTelemetry + "ALERT:MEMFD_CREATE_EXEC_DROPPER;INJECT:ROOTKIT_SYSCALL_TABLE_PATCH;RPATH=/tmp/untrusted_stage;",
			Signatures:  rules,
			RiskCap:     80,
		}
	default:
		return TunedBMSpec{
			ScannerName: name,
			Preset:      "clean_elf_fleet",
			StreamText:  baseTelemetry,
			Signatures:  rules,
			RiskCap:     80,
		}
	}
}

// CertifyTunedBM executes Hume & Sunday's (1991) Tuned Boyer-Moore across all configured rules and verifies exactness.
func CertifyTunedBM(spec TunedBMSpec) (*TunedBMReport, error) {
	if len(spec.Signatures) == 0 {
		return nil, errors.New("tunedbm: at least one signature rule is required")
	}
	if len(spec.StreamText) == 0 {
		return nil, errors.New("tunedbm: stream_text must be non-empty")
	}
	capVal := spec.RiskCap
	if capVal <= 0 {
		capVal = 80
	}
	name := strings.TrimSpace(spec.ScannerName)
	if name == "" {
		name = "tunedbm-elf-guard"
	}
	preset := strings.TrimSpace(spec.Preset)
	if preset == "" {
		preset = "custom"
	}

	textBytes := []byte(spec.StreamText)
	n := len(textBytes)

	allSentinelOK := true
	allMD2OK := true
	allOracleOK := true

	var (
		totalUnrolls     int
		totalAnchorHits  int
		totalPrefixComps int
		totalNaive       int
		totalMatches     int
		warnMatches      int
		critMatches      int
		riskScore        int
		strideSum        float64
	)

	audits := make([]RuleAudit, 0, len(spec.Signatures))
	for idx, sr := range spec.Signatures {
		comp, err := CompilePattern(sr.Pattern)
		if err != nil {
			return nil, fmt.Errorf("rule[%d] (%s): %w", idx, sr.SigID, err)
		}
		sentOK, md2OK := comp.VerifyInvariants()
		if !sentOK {
			allSentinelOK = false
		}
		if !md2OK {
			allMD2OK = false
		}

		matches, unrolls, anchors, prefComps := comp.Search(textBytes)
		oracle := bruteForceOffsets(textBytes, comp.Pattern)
		oracleOK := sameInts(matches, oracle)
		if !oracleOK {
			allOracleOK = false
		}

		naive := n * comp.M
		effOps := unrolls*3 + anchors + prefComps
		saved := naive - effOps
		if saved < 0 {
			saved = 0
		}
		probes := unrolls*3 + anchors
		meanStride := float64(comp.M)
		if probes > 0 {
			meanStride = math.Round((float64(n)/float64(probes))*100) / 100
		}
		strideSum += meanStride

		sev := strings.ToLower(strings.TrimSpace(sr.Severity))
		if sev == "" {
			sev = "benign"
		}
		hits := len(matches)
		totalUnrolls += unrolls
		totalAnchorHits += anchors
		totalPrefixComps += prefComps
		totalNaive += naive
		totalMatches += hits

		switch sev {
		case "warn":
			warnMatches += hits
			riskScore += hits * maxInt(1, sr.Weight)
		case "critical":
			critMatches += hits
			riskScore += hits * maxInt(1, sr.Weight)
		default:
			if sr.Weight > 0 {
				riskScore += hits * sr.Weight
			}
		}

		sigID := strings.TrimSpace(sr.SigID)
		if sigID == "" {
			sigID = fmt.Sprintf("sig-%02d", idx+1)
		}
		if matches == nil {
			matches = []int{}
		}
		audits = append(audits, RuleAudit{
			SigID:                 sigID,
			Pattern:               sr.Pattern,
			PatternLenM:           comp.M,
			Severity:              sev,
			AnchorByteHex:         fmt.Sprintf("0x%02x", comp.Anchor),
			MD2Shift:              comp.MD2,
			FastLoopUnrollCycles:  unrolls,
			AnchorZeroHits:        anchors,
			PrefixByteComparisons: prefComps,
			MeanStrideLength:      meanStride,
			MatchesFound:          hits,
			MatchOffsets:          matches,
			NaiveWorstComps:       naive,
			SavedVsNaiveComps:     saved,
			SentinelZeroOK:        sentOK,
			MD2InvariantOK:        md2OK,
			OracleExactOK:         oracleOK,
		})
	}

	totalEffOps := totalUnrolls*3 + totalAnchorHits + totalPrefixComps
	totalSaved := totalNaive - totalEffOps
	if totalSaved < 0 {
		totalSaved = 0
	}
	overallStride := math.Round((strideSum/float64(len(audits)))*100) / 100
	meanOpsPerByte := math.Round((float64(totalEffOps)/float64(n*len(audits)))*1000) / 1000

	riskPct := math.Round((float64(riskScore)/float64(capVal))*1000) / 10
	clampedRing := int(math.Round(riskPct))
	if clampedRing < 0 {
		clampedRing = 0
	}
	if clampedRing > 100 {
		clampedRing = 100
	}

	invariantsAllOK := allSentinelOK && allMD2OK && allOracleOK
	verdict := "PASS"
	gateSafe := true
	diag := fmt.Sprintf("Hume-Sunday (1991) TunedBM verified %d ELF rules over %d B (stride=%.2f B, saved=%d ops, zero warn/critical hits).",
		len(audits), n, overallStride, totalSaved)

	if !invariantsAllOK || critMatches > 0 || riskScore > capVal {
		verdict = "BLOCK_TUNEDBM_COMPROMISED_BINARY"
		gateSafe = false
		diag = fmt.Sprintf("Blocked: TunedBM matched %d critical / %d warn signatures (risk=%d/%d, invariants=%v).",
			critMatches, warnMatches, riskScore, capVal, invariantsAllOK)
	} else if warnMatches > 0 || riskPct >= 35.0 {
		verdict = "WARN_TUNEDBM_SIGNATURE_DRIFT"
		gateSafe = true
		diag = fmt.Sprintf("Warning: TunedBM detected %d non-critical legacy RPATH/LD_AUDIT drift signatures (risk=%d/%d).",
			warnMatches, riskScore, capVal)
	}

	assurance := 100.0
	if !invariantsAllOK {
		assurance = 0.0
	} else if !gateSafe {
		assurance = 42.0
	} else if verdict != "PASS" {
		assurance = 86.5
	}

	h := sha256.New()
	_, _ = fmt.Fprintf(h, "tunedbm:v1|ord=%d|name=%s|preset=%s|n=%d|rules=%d|unroll=%d|anc=%d|pref=%d|matches=%d|risk=%d/%d|verdict=%s",
		PrimitiveOrdinal, name, preset, n, len(audits), totalUnrolls, totalAnchorHits, totalPrefixComps, totalMatches, riskScore, capVal, verdict)
	for _, a := range audits {
		_, _ = fmt.Fprintf(h, "|%s:%d:%d:%v", a.SigID, a.MD2Shift, a.MatchesFound, a.MatchOffsets)
	}
	digest := hex.EncodeToString(h.Sum(nil))

	return &TunedBMReport{
		ProofID:                 "tbm_" + digest[:12],
		PrimitiveOrdinal:        PrimitiveOrdinal,
		ScannerName:             name,
		Preset:                  preset,
		SignaturesCount:         len(audits),
		StreamBytesN:            n,
		TotalFastUnrollCycles:   totalUnrolls,
		TotalAnchorZeroHits:     totalAnchorHits,
		TotalPrefixComparisons:  totalPrefixComps,
		TotalEffectiveOps:       totalEffOps,
		TotalNaiveWorstComps:    totalNaive,
		SavedVsNaiveComps:       totalSaved,
		OverallMeanStrideLength: overallStride,
		MeanOpsPerByte:          meanOpsPerByte,
		TotalMatchesFound:       totalMatches,
		WarnMatchesCount:        warnMatches,
		CriticalMatchesCount:    critMatches,
		WeightedRiskScore:       riskScore,
		RiskCap:                 capVal,
		RiskUtilizationPct:      riskPct,
		ClampedRiskRingPct:      clampedRing,
		SentinelZeroInvariantOK: allSentinelOK,
		MD2ShiftExactOK:         allMD2OK,
		BruteForceOracleExactOK: allOracleOK,
		AssuranceScorePct:       assurance,
		Diagnostic:              diag,
		RuleStats:               audits,
		Verdict:                 verdict,
		GateTunedBMSafe:         gateSafe,
		ProofDigestSHA256:       digest,
	}, nil
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
