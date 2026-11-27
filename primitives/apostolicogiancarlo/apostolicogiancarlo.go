// Package apostolicogiancarlo implements Alberto Apostolico and Raffaele Giancarlo's
// (1986, SIAM Journal on Computing 15(1):98-105, "The Boyer-Moore-Galil String Searching
// Strategies Revisited") skip-memorizing Boyer-Moore string matcher as RawGo's 525th
// standalone zero-dependency primitive.
//
// Plain Boyer-Moore can re-examine previously matched text segments on periodic inputs and
// degrade to Theta(N*M) comparisons. Apostolico-Giancarlo augments bmBc and bmGs with the
// pattern suffix-length table suff[0..m-1] and text skip-memory array skip[0..n-1] recording
// proven suffix matches ending at each text position, jumping over known-equal regions and
// guaranteeing strictly <= 2N character comparisons in the worst case.
package apostolicogiancarlo

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
)

// PrimitiveOrdinal is the canonical RawGo ordinal for primitives/apostolicogiancarlo.
const PrimitiveOrdinal = 525

// SignatureRule defines a kernel-module / host binary signature rule.
type SignatureRule struct {
	SigID    string `json:"sig_id"`
	Pattern  string `json:"pattern"`
	Severity string `json:"severity"` // "benign", "warn", "critical"
	Weight   int    `json:"weight"`
}

// ApostolicoGiancarloSpec configures an Apostolico-Giancarlo (1986) scan.
type ApostolicoGiancarloSpec struct {
	ScannerName string          `json:"scanner_name"`
	Preset      string          `json:"preset"`
	StreamText  string          `json:"stream_text"`
	Signatures  []SignatureRule `json:"signatures"`
	RiskCap     int             `json:"risk_cap"`
}

// CompiledAG holds precomputed suff[0..m-1], bmGs[0..m-1], and bmBc[0..255] tables.
type CompiledAG struct {
	Pattern []byte
	M       int
	Suff    []int
	BmGs    []int
	BmBc    [256]int
}

// RuleAudit captures per-signature Apostolico-Giancarlo skip-memory telemetry and invariants.
type RuleAudit struct {
	SigID              string  `json:"sig_id"`
	Pattern            string  `json:"pattern"`
	PatternLenM        int     `json:"pattern_len_m"`
	Severity           string  `json:"severity"`
	AlignmentsVisited  int     `json:"alignments_visited"`
	MemorizedJumps     int     `json:"memorized_jumps"`
	MemorizedBytesSkip int     `json:"memorized_bytes_skip"`
	ByteComparisons    int     `json:"byte_comparisons"`
	MeanShiftStride    float64 `json:"mean_shift_stride"`
	MatchesFound       int     `json:"matches_found"`
	MatchOffsets       []int   `json:"match_offsets"`
	LinearBound2NOK    bool    `json:"linear_bound_2n_ok"`
	SuffTableExactOK   bool    `json:"suff_table_exact_ok"`
	OracleExactOK      bool    `json:"oracle_exact_ok"`
}

// ApostolicoGiancarloReport summarizes a complete Apostolico-Giancarlo (1986) proof.
type ApostolicoGiancarloReport struct {
	ProofID                       string      `json:"proof_id"`
	PrimitiveOrdinal              int         `json:"primitive_ordinal"`
	ScannerName                   string      `json:"scanner_name"`
	Preset                        string      `json:"preset"`
	SignaturesCount               int         `json:"signatures_count"`
	StreamBytesN                  int         `json:"stream_bytes_n"`
	TotalAlignmentsVisited        int         `json:"total_alignments_visited"`
	TotalMemorizedJumps           int         `json:"total_memorized_jumps"`
	TotalMemorizedBytesSkipped    int         `json:"total_memorized_bytes_skipped"`
	TotalByteComparisons          int         `json:"total_byte_comparisons"`
	TotalNaiveWorstComps          int         `json:"total_naive_worst_comps"`
	SavedVsNaiveComps             int         `json:"saved_vs_naive_comps"`
	OverallMeanShiftStride        float64     `json:"overall_mean_shift_stride"`
	TotalMatchesFound             int         `json:"total_matches_found"`
	WarnMatchesCount              int         `json:"warn_matches_count"`
	CriticalMatchesCount          int         `json:"critical_matches_count"`
	WeightedRiskScore             int         `json:"weighted_risk_score"`
	RiskCap                       int         `json:"risk_cap"`
	RiskUtilizationPct            float64     `json:"risk_utilization_pct"`
	ClampedRiskRingPct            int         `json:"clamped_risk_ring_pct"`
	LinearWorstCase2NOK           bool        `json:"linear_worst_case_2n_ok"`
	SuffTableVerifiedOK           bool        `json:"suff_table_verified_ok"`
	BruteForceOracleExactOK       bool        `json:"brute_force_oracle_exact_ok"`
	AssuranceScorePct             float64     `json:"assurance_score_pct"`
	Diagnostic                    string      `json:"diagnostic"`
	RuleStats                     []RuleAudit `json:"rule_stats"`
	Verdict                       string      `json:"verdict"`
	GateApostolicoGiancarloSafe   bool        `json:"gate_apostolico_giancarlo_safe"`
	ProofDigestSHA256             string      `json:"proof_digest_sha256"`
}

func computeSuffixes(pat []byte) []int {
	m := len(pat)
	suff := make([]int, m)
	suff[m-1] = m
	g := m - 1
	f := m - 1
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

// CompilePattern precomputes suff[0..m-1], bmGs[0..m-1], and bmBc[0..255] in O(m + |Sigma|).
func CompilePattern(pattern string) (*CompiledAG, error) {
	if len(pattern) == 0 {
		return nil, errors.New("apostolicogiancarlo: pattern must be non-empty")
	}
	pat := []byte(pattern)
	m := len(pat)
	c := &CompiledAG{
		Pattern: pat,
		M:       m,
		Suff:    computeSuffixes(pat),
		BmGs:    make([]int, m),
	}
	for b := 0; b < 256; b++ {
		c.BmBc[b] = m
	}
	for i := 0; i < m-1; i++ {
		c.BmBc[pat[i]] = m - 1 - i
	}
	for i := 0; i < m; i++ {
		c.BmGs[i] = m
	}
	j := 0
	for i := m - 1; i >= 0; i-- {
		if c.Suff[i] == i+1 {
			for ; j < m-1-i; j++ {
				if c.BmGs[j] == m {
					c.BmGs[j] = m - 1 - i
				}
			}
		}
	}
	for i := 0; i <= m-2; i++ {
		c.BmGs[m-1-c.Suff[i]] = m - 1 - i
	}
	return c, nil
}

// VerifySuffTable checks suff[i] against direct suffix character comparisons.
func (c *CompiledAG) VerifySuffTable() bool {
	m := c.M
	for i := 0; i < m; i++ {
		L := 0
		for i-L >= 0 && c.Pattern[i-L] == c.Pattern[m-1-L] {
			L++
		}
		if c.Suff[i] != L {
			return false
		}
	}
	return true
}

// Search executes Apostolico & Giancarlo's (1986) skip-memorizing Boyer-Moore search.
func (c *CompiledAG) Search(text []byte) (matches []int, alignments, memJumps, memBytes, byteComps int) {
	n := len(text)
	m := c.M
	if m == 0 || n < m {
		return nil, 0, 0, 0, 0
	}

	skip := make([]int, n)
	j := 0
	for j <= n-m {
		alignments++
		i := m - 1
		for i >= 0 {
			k := skip[j+i]
			s := c.Suff[i]
			if k == 0 {
				byteComps++
				if c.Pattern[i] == text[j+i] {
					i--
				} else {
					break
				}
			} else if k > s {
				memJumps++
				if s == i+1 {
					memBytes += i + 1
					i = -1
				} else {
					memBytes += s
					i -= s
				}
				break
			} else if k < s {
				memJumps++
				memBytes += k
				i -= k
			} else { // k == s
				memJumps++
				if s == i+1 {
					memBytes += i + 1
					i = -1
					break
				}
				memBytes += k
				i -= k
			}
		}

		skip[j+m-1] = m - 1 - i
		if i < 0 {
			matches = append(matches, j)
			j += c.BmGs[0]
		} else {
			gs := c.BmGs[i]
			bc := c.BmBc[text[j+i]] - m + 1 + i
			if bc > gs {
				j += bc
			} else {
				j += gs
			}
		}
	}
	return matches, alignments, memJumps, memBytes, byteComps
}

func bruteForceOffsets(text, pat []byte) []int {
	if len(pat) == 0 || len(text) < len(pat) {
		return nil
	}
	var out []int
	for i := 0; i <= len(text)-len(pat); i++ {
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

func sameSlice(a, b []int) bool {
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

// PresetApostolicoGiancarloSpec returns deterministic Linux kmod / binary inspection presets.
func PresetApostolicoGiancarloSpec(preset, scannerName string) ApostolicoGiancarloSpec {
	p := strings.ToLower(strings.TrimSpace(preset))
	if p == "" {
		p = "clean_host_kmod_table"
	}
	name := strings.TrimSpace(scannerName)
	if name == "" {
		name = "ag-kmod-guard"
	}

	baseStream := strings.Repeat(
		"KMOD:overlayfs=LIVE_SIGNED;KMOD:nf_tables=LIVE_SIGNED;KMOD:tcp_bbr=LIVE_SIGNED;AAAAABAAAAAB_PERIODIC_GUARD;",
		6,
	)
	rules := []SignatureRule{
		{SigID: "sig-kmod-signed", Pattern: "LIVE_SIGNED;KMOD:nf_tables", Severity: "benign", Weight: 0},
		{SigID: "sig-periodic-guard", Pattern: "AAAAABAAAAAB", Severity: "benign", Weight: 0},
		{SigID: "sig-dkms-taint", Pattern: "TAINT_UNSIGNED_OOT_DKMS", Severity: "warn", Weight: 20},
		{SigID: "sig-kprobe-trace", Pattern: "LEGACY_KPROBE_OVERRIDE", Severity: "warn", Weight: 18},
		{SigID: "sig-hidden-lkm", Pattern: "HIDDEN_LKM_LIST_DEL_HOOK", Severity: "critical", Weight: 68},
		{SigID: "sig-cred-escalate", Pattern: "COMMIT_CREDS_ZERO_UID_SHELL", Severity: "critical", Weight: 76},
	}

	switch p {
	case "warn_unsigned_dkms_drift", "warn":
		return ApostolicoGiancarloSpec{
			ScannerName: name,
			Preset:      "warn_unsigned_dkms_drift",
			StreamText:  baseStream + "DRIFT:TAINT_UNSIGNED_OOT_DKMS;AUDIT:LEGACY_KPROBE_OVERRIDE;",
			Signatures:  rules,
			RiskCap:     80,
		}
	case "breach_hidden_lkm_hook", "breach":
		return ApostolicoGiancarloSpec{
			ScannerName: name,
			Preset:      "breach_hidden_lkm_hook",
			StreamText:  baseStream + "BREACH:HIDDEN_LKM_LIST_DEL_HOOK;EXPLOIT:COMMIT_CREDS_ZERO_UID_SHELL;TAINT_UNSIGNED_OOT_DKMS;",
			Signatures:  rules,
			RiskCap:     80,
		}
	default:
		return ApostolicoGiancarloSpec{
			ScannerName: name,
			Preset:      "clean_host_kmod_table",
			StreamText:  baseStream,
			Signatures:  rules,
			RiskCap:     80,
		}
	}
}

// CertifyApostolicoGiancarlo executes Apostolico & Giancarlo (1986) across all signature rules.
func CertifyApostolicoGiancarlo(spec ApostolicoGiancarloSpec) (*ApostolicoGiancarloReport, error) {
	if len(spec.Signatures) == 0 {
		return nil, errors.New("apostolicogiancarlo: at least one signature rule is required")
	}
	if len(spec.StreamText) == 0 {
		return nil, errors.New("apostolicogiancarlo: stream_text must be non-empty")
	}
	name := strings.TrimSpace(spec.ScannerName)
	if name == "" {
		name = "ag-kmod-guard"
	}
	preset := strings.TrimSpace(spec.Preset)
	if preset == "" {
		preset = "custom"
	}
	capVal := spec.RiskCap
	if capVal <= 0 {
		capVal = 80
	}

	text := []byte(spec.StreamText)
	n := len(text)

	all2NOK := true
	allSuffOK := true
	allOracleOK := true

	var (
		totAligns   int
		totMemJumps int
		totMemBytes int
		totComps    int
		totNaive    int
		totMatches  int
		warnMatches int
		critMatches int
		riskScore   int
		strideSum   float64
	)

	audits := make([]RuleAudit, 0, len(spec.Signatures))
	for idx, sr := range spec.Signatures {
		comp, err := CompilePattern(sr.Pattern)
		if err != nil {
			return nil, fmt.Errorf("rule[%d] (%s): %w", idx, sr.SigID, err)
		}
		suffOK := comp.VerifySuffTable()
		if !suffOK {
			allSuffOK = false
		}
		matches, aligns, memJ, memB, comps := comp.Search(text)
		boundOK := comps <= 2*n
		if !boundOK {
			all2NOK = false
		}
		oracleOK := sameSlice(matches, bruteForceOffsets(text, comp.Pattern))
		if !oracleOK {
			allOracleOK = false
		}

		stride := float64(comp.M)
		if aligns > 0 {
			stride = math.Round((float64(n)/float64(aligns))*100) / 100
		}
		strideSum += stride

		totAligns += aligns
		totMemJumps += memJ
		totMemBytes += memB
		totComps += comps
		totNaive += n * comp.M

		hits := len(matches)
		totMatches += hits
		sev := strings.ToLower(strings.TrimSpace(sr.Severity))
		if sev == "" {
			sev = "benign"
		}
		switch sev {
		case "critical":
			critMatches += hits
			riskScore += hits * maxInt(1, sr.Weight)
		case "warn":
			warnMatches += hits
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
			SigID:              sigID,
			Pattern:            sr.Pattern,
			PatternLenM:        comp.M,
			Severity:           sev,
			AlignmentsVisited:  aligns,
			MemorizedJumps:     memJ,
			MemorizedBytesSkip: memB,
			ByteComparisons:    comps,
			MeanShiftStride:    stride,
			MatchesFound:       hits,
			MatchOffsets:       matches,
			LinearBound2NOK:    boundOK,
			SuffTableExactOK:   suffOK,
			OracleExactOK:      oracleOK,
		})
	}

	saved := totNaive - totComps
	if saved < 0 {
		saved = 0
	}
	meanStride := math.Round((strideSum/float64(len(audits)))*100) / 100
	riskPct := math.Round((float64(riskScore)/float64(capVal))*1000) / 10
	clampedRing := int(math.Round(riskPct))
	if clampedRing < 0 {
		clampedRing = 0
	}
	if clampedRing > 100 {
		clampedRing = 100
	}

	invariantsOK := all2NOK && allSuffOK && allOracleOK
	verdict := "PASS"
	gateSafe := true
	diag := fmt.Sprintf("Apostolico-Giancarlo (1986) skip-memory scanner verified %d rules over %d B (comps=%d <= 2N, memSkipped=%d B).",
		len(audits), n, totComps, totMemBytes)

	if !invariantsOK || critMatches > 0 || riskScore > capVal {
		verdict = "BLOCK_AG_COMPROMISED_KMOD"
		gateSafe = false
		diag = fmt.Sprintf("Blocked: Apostolico-Giancarlo matched %d critical / %d warn host signatures (risk=%d/%d).",
			critMatches, warnMatches, riskScore, capVal)
	} else if warnMatches > 0 || riskPct >= 35.0 {
		verdict = "WARN_AG_UNSIGNED_DRIFT"
		gateSafe = true
		diag = fmt.Sprintf("Warning: Apostolico-Giancarlo flagged %d non-critical unsigned DKMS/kprobe drift markers (risk=%d/%d).",
			warnMatches, riskScore, capVal)
	}

	assurance := 100.0
	if !invariantsOK {
		assurance = 0.0
	} else if !gateSafe {
		assurance = 41.0
	} else if verdict != "PASS" {
		assurance = 87.5
	}

	h := sha256.New()
	_, _ = fmt.Fprintf(h, "apostolicogiancarlo:v1|ord=%d|name=%s|preset=%s|n=%d|comps=%d|memB=%d|matches=%d|risk=%d/%d|verdict=%s",
		PrimitiveOrdinal, name, preset, n, totComps, totMemBytes, totMatches, riskScore, capVal, verdict)
	for _, a := range audits {
		_, _ = fmt.Fprintf(h, "|%s:%d:%d:%v", a.SigID, a.ByteComparisons, a.MemorizedBytesSkip, a.MatchOffsets)
	}
	digest := hex.EncodeToString(h.Sum(nil))

	return &ApostolicoGiancarloReport{
		ProofID:                     "agc_" + digest[:12],
		PrimitiveOrdinal:            PrimitiveOrdinal,
		ScannerName:                 name,
		Preset:                      preset,
		SignaturesCount:             len(audits),
		StreamBytesN:                n,
		TotalAlignmentsVisited:      totAligns,
		TotalMemorizedJumps:         totMemJumps,
		TotalMemorizedBytesSkipped:  totMemBytes,
		TotalByteComparisons:        totComps,
		TotalNaiveWorstComps:        totNaive,
		SavedVsNaiveComps:           saved,
		OverallMeanShiftStride:      meanStride,
		TotalMatchesFound:           totMatches,
		WarnMatchesCount:            warnMatches,
		CriticalMatchesCount:        critMatches,
		WeightedRiskScore:           riskScore,
		RiskCap:                     capVal,
		RiskUtilizationPct:          riskPct,
		ClampedRiskRingPct:          clampedRing,
		LinearWorstCase2NOK:         all2NOK,
		SuffTableVerifiedOK:         allSuffOK,
		BruteForceOracleExactOK:     allOracleOK,
		AssuranceScorePct:           assurance,
		Diagnostic:                  diag,
		RuleStats:                   audits,
		Verdict:                     verdict,
		GateApostolicoGiancarloSafe: gateSafe,
		ProofDigestSHA256:           digest,
	}, nil
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
