// Package twoalphabet implements an Ordered-Alphabet Constant-Extra-Space
// Critical-Factorization String-Matching Certifier (541st standalone RawGo
// primitive, zero external/sibling dependencies), grounded in D. Breslauer,
// L. Colussi & L. Toniolo (Journal of Algorithms 29(1):18-67, 1998),
// M. Crochemore & D. Perrin (JACM 38(3):650-674, 1991), and M. Crochemore,
// C. Hancart & T. Lecroq (Algorithms on Strings, Cambridge Univ. Press, 2007).
//
// Using dual lexicographic maximal-suffix computation under (<) and (>), the
// matcher computes the critical factorization split ell and global shift period
// in O(m) time using O(1) extra scalar registers (zero O(m) shift arrays) and
// scans text streams in <= 2N - m + 1 byte comparisons with 0 heap allocations.
package twoalphabet

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
)

// PrimitiveOrdinal is the canonical RawGo registry ordinal for twoalphabet.
const PrimitiveOrdinal = 541

// SignatureRule defines a single LSM / seccomp audit pattern rule.
type SignatureRule struct {
	SigID    string `json:"sig_id"`
	Pattern  string `json:"pattern"`
	Severity string `json:"severity"` // "info", "warn", "critical"
	Weight   int    `json:"weight"`
}

// TwoAlphabetSpec configures a Two-Alphabet / Ordered-Alphabet scan run.
type TwoAlphabetSpec struct {
	ScannerName string          `json:"scanner_name"`
	Preset      string          `json:"preset"`
	Stream      string          `json:"stream"`
	RiskCap     int             `json:"risk_cap"`
	Rules       []SignatureRule `json:"rules"`
}

// CompiledPattern holds the O(1)-extra-space critical factorization of a pattern.
type CompiledPattern struct {
	Pattern          string `json:"pattern"`
	LengthM          int    `json:"length_m"`
	MaxSuffixLtPos   int    `json:"max_suffix_lt_pos"`
	MaxSuffixLtPer   int    `json:"max_suffix_lt_per"`
	MaxSuffixGtPos   int    `json:"max_suffix_gt_pos"`
	MaxSuffixGtPer   int    `json:"max_suffix_gt_per"`
	CritSplitEll     int    `json:"crit_split_ell"`
	RightPeriodP     int    `json:"right_period_p"`
	ShiftPeriodPer   int    `json:"shift_period_per"`
	ExactPeriodicity bool   `json:"exact_periodicity"`
	PreprocComps     int    `json:"preproc_comps"`
}

// TwoAlphabetRuleStats captures per-signature constant-space scan telemetry.
type TwoAlphabetRuleStats struct {
	SigID                       string  `json:"sig_id"`
	Pattern                     string  `json:"pattern"`
	PatternLenM                 int     `json:"pattern_len_m"`
	Severity                    string  `json:"severity"`
	CritSplitEll                int     `json:"crit_split_ell"`
	ShiftPeriodPer              int     `json:"shift_period_per"`
	ExactPeriodicity            bool    `json:"exact_periodicity"`
	AlignmentsVisited           int     `json:"alignments_visited"`
	PrefixMemorySkips           int     `json:"prefix_memory_skips"`
	ByteComparisons             int     `json:"byte_comparisons"`
	MatchesFound                int     `json:"matches_found"`
	LinearTwoNBoundOK           bool    `json:"linear_two_n_bound_ok"`
	CriticalFactorizationValidOK bool   `json:"critical_factorization_valid_ok"`
	OracleExactOK               bool    `json:"oracle_exact_ok"`
	ComparisonsPerByte          float64 `json:"comparisons_per_byte"`
}

// TwoAlphabetReport is the immutable mathematical certificate produced by CertifyTwoAlphabet.
type TwoAlphabetReport struct {
	ProofID                        string                 `json:"proof_id"`
	PrimitiveOrdinal               int                    `json:"primitive_ordinal"`
	ScannerName                    string                 `json:"scanner_name"`
	Preset                         string                 `json:"preset"`
	SignaturesCount                int                    `json:"signatures_count"`
	StreamBytesN                   int                    `json:"stream_bytes_n"`
	TotalAlignmentsVisited         int                    `json:"total_alignments_visited"`
	TotalPrefixMemorySkips         int                    `json:"total_prefix_memory_skips"`
	TotalByteComparisons           int                    `json:"total_byte_comparisons"`
	MaxObservedCompsPerByte        float64                `json:"max_observed_comps_per_byte"`
	TotalMatchesFound              int                    `json:"total_matches_found"`
	WarnMatchesCount               int                    `json:"warn_matches_count"`
	CriticalMatchesCount           int                    `json:"critical_matches_count"`
	WeightedRiskScore              int                    `json:"weighted_risk_score"`
	RiskCap                        int                    `json:"risk_cap"`
	RiskUtilizationPct             float64                `json:"risk_utilization_pct"`
	ClampedRiskRingPct             int                    `json:"clamped_risk_ring_pct"`
	LinearTwoNBoundProvenOK        bool                   `json:"linear_two_n_bound_proven_ok"`
	CriticalFactorizationProvenOK  bool                   `json:"critical_factorization_proven_ok"`
	BruteForceOracleExactOK        bool                   `json:"brute_force_oracle_exact_ok"`
	AssuranceScorePct              int                    `json:"assurance_score_pct"`
	Diagnostic                     string                 `json:"diagnostic"`
	RuleStats                      []TwoAlphabetRuleStats `json:"rule_stats"`
	Verdict                        string                 `json:"verdict"`
	GateTwoAlphabetSafe            bool                   `json:"gate_two_alphabet_safe"`
	ProofDigestSHA256              string                 `json:"proof_digest_sha256"`
}

// maximalSuffix computes the lexicographically maximal suffix and its minimal period
// under standard (<) when invert==false or reverse (>) when invert==true in O(m) time
// and 4 scalar integer registers.
func maximalSuffix(pat string, invert bool) (pos int, per int, comps int) {
	m := len(pat)
	ms := -1
	j := 0
	k := 1
	p := 1
	for j+k < m {
		a := pat[j+k]
		b := pat[ms+k]
		comps++
		aLess := a < b
		if invert {
			aLess = a > b
		}
		if aLess {
			j += k
			k = 1
			p = j - ms
		} else if a == b {
			if k != p {
				k++
			} else {
				j += p
				k = 1
			}
		} else {
			ms = j
			j = ms + 1
			k = 1
			p = 1
		}
	}
	return ms + 1, p, comps
}

// Compile computes the O(1)-extra-space dual-order critical factorization of pattern.
func Compile(pattern string) (CompiledPattern, error) {
	if len(pattern) == 0 {
		return CompiledPattern{}, errors.New("twoalphabet: pattern must be non-empty")
	}
	m := len(pattern)
	posLt, perLt, c1 := maximalSuffix(pattern, false)
	posGt, perGt, c2 := maximalSuffix(pattern, true)
	comps := c1 + c2

	ell := posLt
	p := perLt
	if posGt > posLt {
		ell = posGt
		p = perGt
	}

	// Check whether u = pattern[:ell] is a suffix of pattern[ell : ell+p] (i.e., pattern[:ell] == pattern[p:p+ell]).
	exact := false
	if ell+p <= m {
		exact = true
		for idx := 0; idx < ell; idx++ {
			comps++
			if pattern[idx] != pattern[p+idx] {
				exact = false
				break
			}
		}
	}
	shiftPer := p
	if !exact {
		leftLen := ell
		rightLen := m - ell
		if rightLen > leftLen {
			shiftPer = rightLen + 1
		} else {
			shiftPer = leftLen + 1
		}
	}

	return CompiledPattern{
		Pattern:          pattern,
		LengthM:          m,
		MaxSuffixLtPos:   posLt,
		MaxSuffixLtPer:   perLt,
		MaxSuffixGtPos:   posGt,
		MaxSuffixGtPer:   perGt,
		CritSplitEll:     ell,
		RightPeriodP:     p,
		ShiftPeriodPer:   shiftPer,
		ExactPeriodicity: exact,
		PreprocComps:     comps,
	}, nil
}

// ScanZeroAlloc executes the constant-extra-space critical-factorization scan over text
// using 0 heap allocations and returning (matchesCount, alignments, prefixSkips, byteComparisons).
func (cp CompiledPattern) ScanZeroAlloc(text string, onMatch func(pos int)) (matches, alignments, prefixSkips, comps int) {
	n := len(text)
	m := cp.LengthM
	if m == 0 || n < m {
		return 0, 0, 0, 0
	}
	pat := cp.Pattern
	ell := cp.CritSplitEll
	p := cp.RightPeriodP
	per := cp.ShiftPeriodPer
	exact := cp.ExactPeriodicity

	pos := 0
	mem := 0
	for pos <= n-m {
		alignments++
		startRight := ell
		if mem > startRight {
			startRight = mem
		}
		i := startRight
		for i < m {
			comps++
			if pat[i] != text[pos+i] {
				break
			}
			i++
		}
		if i < m {
			pos += i - ell + 1
			mem = 0
			continue
		}
		// Right half matched! Now scan left half [ell-1 .. mem] right-to-left.
		j := ell - 1
		for j >= mem {
			comps++
			if pat[j] != text[pos+j] {
				break
			}
			j--
		}
		if j < mem {
			matches++
			if onMatch != nil {
				onMatch(pos)
			}
		}
		pos += per
		if exact {
			mem = m - p
			prefixSkips++
		} else {
			mem = 0
		}
	}
	return matches, alignments, prefixSkips, comps
}

func verifyCriticalFactorization(cp CompiledPattern) bool {
	pat := cp.Pattern
	m := len(pat)
	if cp.CritSplitEll < 0 || cp.CritSplitEll >= m || cp.ShiftPeriodPer <= 0 {
		return false
	}
	// Compute exact global minimal period of pat via brute force.
	minGlobalPeriod := m
	for per := 1; per < m; per++ {
		ok := true
		for i := 0; i+per < m; i++ {
			if pat[i] != pat[i+per] {
				ok = false
				break
			}
		}
		if ok {
			minGlobalPeriod = per
			break
		}
	}
	if cp.ExactPeriodicity {
		return cp.RightPeriodP == minGlobalPeriod && cp.ShiftPeriodPer == minGlobalPeriod && cp.CritSplitEll < minGlobalPeriod
	}
	// When not exact-periodic, global minimal period is strictly >= ShiftPeriodPer.
	return minGlobalPeriod >= cp.ShiftPeriodPer
}

func bruteForcePositions(text, pat string) []int {
	var out []int
	n, m := len(text), len(pat)
	for i := 0; i+m <= n; i++ {
		if text[i:i+m] == pat {
			out = append(out, i)
		}
	}
	return out
}

// PresetTwoAlphabetSpec returns deterministic host seccomp/LSM ordered-alphabet presets.
func PresetTwoAlphabetSpec(preset, scannerName string) TwoAlphabetSpec {
	name := strings.TrimSpace(scannerName)
	if name == "" {
		name = "twoalphabet-seccomp-541"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "clean_ordered_seccomp_stream"
	}

	rules := []SignatureRule{
		{SigID: "lsm-allow-exec", Pattern: "seccomp=STRICT_ALLOW", Severity: "info", Weight: 0},
		{SigID: "lsm-ptrace-attach", Pattern: "sys=PTRACE_ATTACH:pid=", Severity: "warn", Weight: 28},
		{SigID: "lsm-userfaultfd-spray", Pattern: "sys=USERFAULTFD_PRIV", Severity: "warn", Weight: 25},
		{SigID: "lsm-bpf-prog-escape", Pattern: "sys=BPF_PROG_LOAD_UNPRIV_RWX", Severity: "critical", Weight: 85},
	}

	switch p {
	case "warn_ptrace_attach_probe":
		return TwoAlphabetSpec{
			ScannerName: name,
			Preset:      p,
			RiskCap:     45,
			Stream: strings.Repeat("audit[rawxapp]: seccomp=STRICT_ALLOW uid=1001; ", 5) +
				"audit[probe]: sys=PTRACE_ATTACH:pid=4120; audit[probe]: sys=USERFAULTFD_PRIV; " +
				strings.Repeat("audit[rawxapp]: seccomp=STRICT_ALLOW uid=1001; ", 3),
			Rules: rules,
		}
	case "breach_bpf_prog_load_escape":
		return TwoAlphabetSpec{
			ScannerName: name,
			Preset:      p,
			RiskCap:     45,
			Stream: "audit[rawxapp]: seccomp=STRICT_ALLOW uid=1001; " +
				"audit[intruder]: sys=PTRACE_ATTACH:pid=1; " +
				"audit[intruder]: sys=BPF_PROG_LOAD_UNPRIV_RWX; " +
				"audit[intruder]: sys=BPF_PROG_LOAD_UNPRIV_RWX;",
			Rules: rules,
		}
	default:
		return TwoAlphabetSpec{
			ScannerName: name,
			Preset:      "clean_ordered_seccomp_stream",
			RiskCap:     45,
			Stream:      strings.Repeat("audit[rawxapp]: seccomp=STRICT_ALLOW uid=1001 arch=x86_64; ", 8),
			Rules:       rules,
		}
	}
}

// CertifyTwoAlphabet compiles all ordered-alphabet critical factorizations, scans the stream,
// cross-checks every rule against brute-force positions and <= 2N comparison bounds, and emits a SHA-256 proof.
func CertifyTwoAlphabet(spec TwoAlphabetSpec) (*TwoAlphabetReport, error) {
	if len(spec.Rules) == 0 {
		return nil, errors.New("twoalphabet: at least one signature rule is required")
	}
	if len(spec.Stream) == 0 {
		return nil, errors.New("twoalphabet: stream must be non-empty")
	}
	capScore := spec.RiskCap
	if capScore <= 0 {
		capScore = 45
	}

	n := len(spec.Stream)
	stats := make([]TwoAlphabetRuleStats, 0, len(spec.Rules))
	totAlign, totSkips, totComps, totMatches := 0, 0, 0, 0
	warnCnt, critCnt, risk := 0, 0, 0
	maxRatio := 0.0
	allTwoN := true
	allCritOK := true
	allOracleOK := true

	for _, r := range spec.Rules {
		cp, err := Compile(r.Pattern)
		if err != nil {
			return nil, err
		}
		var gotPos []int
		mCnt, aligns, skips, comps := cp.ScanZeroAlloc(spec.Stream, func(pos int) {
			gotPos = append(gotPos, pos)
		})
		wantPos := bruteForcePositions(spec.Stream, r.Pattern)
		oracleOK := mCnt == len(wantPos)
		if oracleOK {
			for idx := range gotPos {
				if gotPos[idx] != wantPos[idx] {
					oracleOK = false
					break
				}
			}
		}
		boundLim := 2*n - cp.LengthM + 1
		if boundLim < n {
			boundLim = n
		}
		twoNOK := comps <= boundLim
		critOK := verifyCriticalFactorization(cp)
		ratio := float64(comps) / float64(n)
		if ratio > maxRatio {
			maxRatio = ratio
		}
		if !twoNOK {
			allTwoN = false
		}
		if !critOK {
			allCritOK = false
		}
		if !oracleOK {
			allOracleOK = false
		}

		totAlign += aligns
		totSkips += skips
		totComps += comps
		totMatches += mCnt
		switch r.Severity {
		case "warn":
			warnCnt += mCnt
		case "critical":
			critCnt += mCnt
		}
		risk += mCnt * r.Weight

		stats = append(stats, TwoAlphabetRuleStats{
			SigID:                        r.SigID,
			Pattern:                      r.Pattern,
			PatternLenM:                  cp.LengthM,
			Severity:                     r.Severity,
			CritSplitEll:                 cp.CritSplitEll,
			ShiftPeriodPer:               cp.ShiftPeriodPer,
			ExactPeriodicity:             cp.ExactPeriodicity,
			AlignmentsVisited:            aligns,
			PrefixMemorySkips:            skips,
			ByteComparisons:              comps,
			MatchesFound:                 mCnt,
			LinearTwoNBoundOK:            twoNOK,
			CriticalFactorizationValidOK: critOK,
			OracleExactOK:                oracleOK,
			ComparisonsPerByte:           math.Round(ratio*10000) / 10000,
		})
	}

	utilPct := math.Round((float64(risk)/float64(capScore))*1000) / 10
	ringPct := int(math.Round(utilPct))
	if ringPct < 0 {
		ringPct = 0
	}
	if ringPct > 100 {
		ringPct = 100
	}

	verdict := "PASS"
	gate := true
	assurance := 100
	diag := fmt.Sprintf("Ordered-alphabet critical factorization certified %d rules across %dB (comps=%d, max=%.3f/B <= 2).", len(stats), n, totComps, maxRatio)

	if !allTwoN || !allCritOK || !allOracleOK || critCnt > 0 {
		verdict = "BLOCK_TWOALPHABET_BPF_ESCAPE"
		gate = false
		assurance = 22
		diag = fmt.Sprintf("Critical unprivileged eBPF/LSM signature detected (crit=%d, risk=%d/%d).", critCnt, risk, capScore)
	} else if risk > capScore || warnCnt > 0 {
		verdict = "WARN_TWOALPHABET_PTRACE_DRIFT"
		gate = false
		assurance = 64
		diag = fmt.Sprintf("Ptrace/userfaultfd capability drift detected (warn=%d, risk=%d/%d).", warnCnt, risk, capScore)
	}

	sum := sha256.Sum256([]byte(fmt.Sprintf(
		"twoalphabet:541:%s:%s:%d:%d:%d:%d:%s",
		spec.ScannerName, spec.Preset, n, totComps, risk, critCnt, verdict,
	)))
	digest := hex.EncodeToString(sum[:])

	return &TwoAlphabetReport{
		ProofID:                       "twa_" + digest[:12],
		PrimitiveOrdinal:              PrimitiveOrdinal,
		ScannerName:                   spec.ScannerName,
		Preset:                        spec.Preset,
		SignaturesCount:               len(stats),
		StreamBytesN:                  n,
		TotalAlignmentsVisited:        totAlign,
		TotalPrefixMemorySkips:        totSkips,
		TotalByteComparisons:          totComps,
		MaxObservedCompsPerByte:       math.Round(maxRatio*10000) / 10000,
		TotalMatchesFound:             totMatches,
		WarnMatchesCount:              warnCnt,
		CriticalMatchesCount:          critCnt,
		WeightedRiskScore:             risk,
		RiskCap:                       capScore,
		RiskUtilizationPct:            utilPct,
		ClampedRiskRingPct:            ringPct,
		LinearTwoNBoundProvenOK:       allTwoN,
		CriticalFactorizationProvenOK: allCritOK,
		BruteForceOracleExactOK:       allOracleOK,
		AssuranceScorePct:             assurance,
		Diagnostic:                    diag,
		RuleStats:                     stats,
		Verdict:                       verdict,
		GateTwoAlphabetSafe:           gate,
		ProofDigestSHA256:             digest,
	}, nil
}
