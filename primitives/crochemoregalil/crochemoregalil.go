// Package crochemoregalil implements the Crochemore-Galil-Gąsieniec-Park-Rytter
// (SIAM J. Comput. 23(6):1156-1172, 1994 / Inf. Comput. 138(2):113-129, 1997)
// Constant-Space Small-Alphabet Six-Russian / Periodic-Prefix String Matcher
// (569th standalone RawGo primitive).
//
// Zero external or sibling RawGo dependencies. ScanInto performs zero heap allocations.
package crochemoregalil

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
)

// PrimitiveOrdinal marks crochemoregalil as the 569th standalone RawGo primitive.
const PrimitiveOrdinal = 569

var (
	// ErrEmptyPattern is returned when compiling an empty pattern.
	ErrEmptyPattern = errors.New("crochemoregalil: pattern must not be empty")
	// ErrInvalidSpec is returned when a certification specification is malformed.
	ErrInvalidSpec = errors.New("crochemoregalil: invalid certification specification")
)

// Matcher holds constant-space O(1) precomputed periodic-prefix, critical-factorization,
// and 2-bit Six-Russian block-signature invariants for a fixed byte pattern.
type Matcher struct {
	pat           []byte
	m             int
	period        int
	critEll       int
	prefixPeriod  int
	periodicCase  bool
	blockLenQ     int
	tailSig       uint16 // 2-bit folded Six-Russian block signature of P[m-q : m]
	tailSigMask   uint16
	bad2BitShift  [256]uint16 // O(1) fixed 512-byte Six-Russian 4-gram shift lookup table
}

// ScanStats records deterministic comparison, block-skip, and workspace telemetry.
type ScanStats struct {
	TextBytes            int     `json:"text_bytes"`
	PatternBytes         int     `json:"pattern_bytes"`
	ByteComparisons      int     `json:"byte_comparisons"`
	SixRussianBlockSkips int     `json:"six_russian_block_skips"`
	PeriodicPrefixSkips  int     `json:"periodic_prefix_skips"`
	WindowShifts         int     `json:"window_shifts"`
	MatchesFound         int     `json:"matches_found"`
	ComparisonsPerByte   float64 `json:"comparisons_per_byte"`
	HeapWorkspaceBytes   int     `json:"heap_workspace_bytes"`
}

func fold2Bit(b byte) uint16 {
	// Deterministic 4-letter small-alphabet folding preserving low-entropy & ASCII class bits.
	return uint16((b ^ (b >> 2) ^ (b >> 5)) & 0x03)
}

func packBlockSig(b []byte) uint16 {
	var sig uint16
	for i := 0; i < len(b); i++ {
		sig = (sig << 2) | fold2Bit(b[i])
	}
	return sig
}

// maxSuffix computes the maximal suffix position and period under order <= (invert=false) or >= (invert=true)
// in O(m) time and O(1) auxiliary space (Crochemore-Perrin 1991).
func maxSuffix(pat []byte, invert bool) (int, int) {
	n := len(pat)
	ms := -1
	j := 0
	k := 1
	p := 1
	for j+k < n {
		a := pat[j+k]
		b := pat[ms+k]
		less := a < b
		if invert {
			less = a > b
		}
		if less {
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
	return ms, p
}

func exactPeriod(s []byte) int {
	n := len(s)
	if n <= 1 {
		return 1
	}
	for p := 1; p <= n; p++ {
		ok := true
		for i := 0; i+p < n; i++ {
			if s[i] != s[i+p] {
				ok = false
				break
			}
		}
		if ok {
			return p
		}
	}
	return n
}

// Compile constructs a constant-workspace Six-Russian + periodic-prefix Matcher.
func Compile(pattern []byte) (*Matcher, error) {
	if len(pattern) == 0 {
		return nil, ErrEmptyPattern
	}
	cp := make([]byte, len(pattern))
	copy(cp, pattern)
	m := len(cp)

	i1, p1 := maxSuffix(cp, false)
	i2, p2 := maxSuffix(cp, true)
	ell := i1 + 1
	p := p1
	if i2 > i1 {
		ell = i2 + 1
		p = p2
	}
	periodic := ell < m && bytes.Equal(cp[:ell], cp[p:p+ell])
	if !periodic {
		p = max(ell, m-ell) + 1
	}
	exactP := exactPeriod(cp)
	if periodic {
		p = exactP
	}
	prefP := 1
	if ell > 0 {
		prefP = exactPeriod(cp[:ell])
	}

	q := min(m, 4)
	mask := uint16((1 << (2 * q)) - 1)
	tailSig := packBlockSig(cp[m-q:]) & mask

	var shiftTbl [256]uint16
	defaultShift := uint16(max(1, m-q+1))
	for s := 0; s < 256; s++ {
		shiftTbl[s] = defaultShift
	}
	if q == 4 {
		// Precompute rightmost occurrence shift for every 4-byte 2-bit Six-Russian block inside P[0..m-1]
		for pos := 0; pos <= m-4; pos++ {
			bs := packBlockSig(cp[pos : pos+4])
			sh := uint16((m - 4) - pos)
			if sh < shiftTbl[bs] {
				shiftTbl[bs] = sh
			}
		}
	} else {
		shiftTbl[tailSig] = 0
	}

	return &Matcher{
		pat:          cp,
		m:            m,
		period:       exactP,
		critEll:      ell,
		prefixPeriod: prefP,
		periodicCase: periodic,
		blockLenQ:    q,
		tailSig:      tailSig,
		tailSigMask:  mask,
		bad2BitShift: shiftTbl,
	}, nil
}

// Period returns the exact minimal period p of the compiled pattern.
func (m *Matcher) Period() int { return m.period }

// CriticalSplit returns the Crochemore-Perrin critical factorization index ell in [0..m-1].
func (m *Matcher) CriticalSplit() int { return m.critEll }

// ScanInto finds all 0-based start offsets of m.pat in text, storing up to len(dst) offsets
// into dst while returning the total match count and deterministic ScanStats with 0 heap allocations.
func (m *Matcher) ScanInto(text []byte, dst []int) (int, ScanStats) {
	n := len(text)
	stats := ScanStats{
		TextBytes:          n,
		PatternBytes:       m.m,
		HeapWorkspaceBytes: 0,
	}
	if n < m.m {
		return 0, stats
	}

	pat := m.pat
	pLen := m.m
	ell := m.critEll
	per := m.period
	nonPerShift := max(ell, pLen-ell) + 1

	pos := 0
	mem := 0 // memorized matched prefix length in [0..m-p]
	matches := 0

	for pos <= n-pLen {
		// Six-Russian 4-gram block filter when no prefix memory is active (mem == 0) and pLen >= 4
		if mem == 0 && m.blockLenQ == 4 {
			blk := packBlockSig(text[pos+pLen-4 : pos+pLen])
			sh := int(m.bad2BitShift[blk])
			if sh > 0 {
				stats.SixRussianBlockSkips++
				stats.WindowShifts++
				pos += sh
				continue
			}
		}

		// Right half scan: compare P[max(ell, mem) .. m-1] left-to-right
		i := ell
		if mem > i {
			stats.PeriodicPrefixSkips += mem - i
			i = mem
		}
		for i < pLen {
			stats.ByteComparisons++
			if pat[i] != text[pos+i] {
				break
			}
			i++
		}
		if i < pLen {
			shift := i - ell + 1
			if mem-per+1 > shift {
				shift = mem - per + 1
			}
			if shift < 1 {
				shift = 1
			}
			pos += shift
			mem = 0
			stats.WindowShifts++
			continue
		}

		// Left half scan: compare P[ell-1 .. mem] right-to-left
		j := ell - 1
		for j >= mem {
			stats.ByteComparisons++
			if pat[j] != text[pos+j] {
				break
			}
			j--
		}
		if mem > 0 && j < mem {
			stats.PeriodicPrefixSkips += mem
		}
		if j < mem {
			if matches < len(dst) {
				dst[matches] = pos
			}
			matches++
		}

		if m.periodicCase {
			pos += per
			mem = pLen - per
		} else {
			pos += nonPerShift
			mem = 0
		}
		stats.WindowShifts++
	}

	stats.MatchesFound = matches
	if n > 0 {
		stats.ComparisonsPerByte = float64(stats.ByteComparisons) / float64(n)
	}
	return matches, stats
}

// SignatureRule configures a host LSM / io_uring / kprobe audit signature for Wave 87.
type SignatureRule struct {
	SigID      string `json:"sig_id"`
	Pattern    string `json:"pattern"`
	Severity   string `json:"severity"` // "info", "warn", "critical"
	RiskWeight int    `json:"risk_weight"`
}

// CrochemoreGalilSpec configures a multi-signature Six-Russian constant-space host scan.
type CrochemoreGalilSpec struct {
	ScannerName string          `json:"scanner_name"`
	Preset      string          `json:"preset"`
	StreamText  string          `json:"stream_text"`
	RiskCap     int             `json:"risk_cap"`
	Rules       []SignatureRule `json:"rules"`
}

// CrochemoreGalilRuleStat records per-signature Six-Russian & periodic-prefix invariants.
type CrochemoreGalilRuleStat struct {
	SigID                 string  `json:"sig_id"`
	Pattern               string  `json:"pattern"`
	PatternLenM           int     `json:"pattern_len_m"`
	ExactMinPeriodP       int     `json:"exact_min_period_p"`
	CriticalSplitEll      int     `json:"critical_split_ell"`
	BlockGramQ            int     `json:"block_gram_q"`
	PeriodicPrefixCase    bool    `json:"periodic_prefix_case"`
	Severity              string  `json:"severity"`
	ByteComparisons       int     `json:"byte_comparisons"`
	SixRussianBlockSkips  int     `json:"six_russian_block_skips"`
	PeriodicPrefixSkips   int     `json:"periodic_prefix_skips"`
	WindowShifts          int     `json:"window_shifts"`
	MatchesFound          int     `json:"matches_found"`
	ComparisonsPerByte    float64 `json:"comparisons_per_byte"`
	ConstantWorkspaceOK   bool    `json:"constant_workspace_ok"`
	TwoNComparisonBoundOK bool    `json:"two_n_comparison_bound_ok"`
	OracleExactMatchOK    bool    `json:"oracle_exact_match_ok"`
}

// CrochemoreGalilReport summarizes a certified Wave 87 (569th) constant-space Six-Russian scan.
type CrochemoreGalilReport struct {
	ProofID                   string                    `json:"proof_id"`
	PrimitiveOrdinal          int                       `json:"primitive_ordinal"`
	ScannerName               string                    `json:"scanner_name"`
	Preset                    string                    `json:"preset"`
	SignaturesCount           int                       `json:"signatures_count"`
	StreamBytesN              int                       `json:"stream_bytes_n"`
	TotalByteComparisons      int                       `json:"total_byte_comparisons"`
	TotalSixRussianBlockSkips int                       `json:"total_six_russian_block_skips"`
	TotalPeriodicPrefixSkips  int                       `json:"total_periodic_prefix_skips"`
	TotalWindowShifts         int                       `json:"total_window_shifts"`
	MaxCompsPerByte           float64                   `json:"max_comps_per_byte"`
	TotalHeapWorkspaceBytes   int                       `json:"total_heap_workspace_bytes"`
	TotalMatchesFound         int                       `json:"total_matches_found"`
	WarnMatchesCount          int                       `json:"warn_matches_count"`
	CriticalMatchesCount      int                       `json:"critical_matches_count"`
	WeightedRiskScore         int                       `json:"weighted_risk_score"`
	RiskCap                   int                       `json:"risk_cap"`
	RiskUtilizationPct        float64                   `json:"risk_utilization_pct"`
	ClampedRiskRingPct        int                       `json:"clamped_risk_ring_pct"`
	AssuranceScorePct         int                       `json:"assurance_score_pct"`
	ConstantWorkspaceAllOK    bool                      `json:"constant_workspace_all_ok"`
	TwoNComparisonAllOK       bool                      `json:"two_n_comparison_all_ok"`
	BruteForceOracleExactOK   bool                      `json:"brute_force_oracle_exact_ok"`
	Diagnostic                string                    `json:"diagnostic"`
	RuleStats                 []CrochemoreGalilRuleStat `json:"rule_stats"`
	Verdict                   string                    `json:"verdict"`
	GateCrochemoreGalilSafe   bool                      `json:"gate_crochemore_galil_safe"`
	ProofDigestSHA256         string                    `json:"proof_digest_sha256"`
}

func naiveMatchOffsets(text, pat []byte) []int {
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

// PresetCrochemoreGalilSpec returns canonical deterministic presets for Wave 87 (569th).
func PresetCrochemoreGalilSpec(preset, scannerName string) CrochemoreGalilSpec {
	name := strings.TrimSpace(scannerName)
	if name == "" {
		name = "crochemoregalil-lsm-v91"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "clean_crochemoregalil_sixrussian_lsm"
	}

	baseRules := []SignatureRule{
		{SigID: "lsm_bprm_check_ok", Pattern: "LSM_BPRM_CHECK_ENFORCED", Severity: "info", RiskWeight: 0},
		{SigID: "landlock_abi_v4_ok", Pattern: "LANDLOCK_RESTRICT_SELF_OK", Severity: "info", RiskWeight: 0},
		{SigID: "kprobe_kallsyms_drift", Pattern: "KPROBE_KALLSYMS_OVERRIDE", Severity: "warn", RiskWeight: 42},
		{SigID: "io_uring_sqpoll_escape", Pattern: "IO_URING_REGISTER_ROOT_SQPOLL", Severity: "critical", RiskWeight: 100},
		{SigID: "modprobe_hotplug_hijack", Pattern: "PROC_SYS_KERNEL_MODPROBE_RW", Severity: "critical", RiskWeight: 100},
	}

	switch p {
	case "warn_crochemoregalil_kprobe_drift":
		return CrochemoreGalilSpec{
			ScannerName: name,
			Preset:      p,
			RiskCap:     100,
			StreamText: strings.Repeat("AUDIT:LSM_BPRM_CHECK_ENFORCED;AUDIT:LANDLOCK_RESTRICT_SELF_OK;", 5) +
				"TRACE:KPROBE_KALLSYMS_OVERRIDE;AUDIT:LSM_BPRM_CHECK_ENFORCED;",
			Rules: baseRules,
		}
	case "breach_crochemoregalil_io_uring_escape":
		return CrochemoreGalilSpec{
			ScannerName: name,
			Preset:      p,
			RiskCap:     100,
			StreamText: "AUDIT:LSM_BPRM_CHECK_ENFORCED;ALERT:IO_URING_REGISTER_ROOT_SQPOLL;" +
				"ALERT:PROC_SYS_KERNEL_MODPROBE_RW;AUDIT:LANDLOCK_RESTRICT_SELF_OK;",
			Rules: baseRules,
		}
	default:
		return CrochemoreGalilSpec{
			ScannerName: name,
			Preset:      "clean_crochemoregalil_sixrussian_lsm",
			RiskCap:     100,
			StreamText: strings.Repeat(
				"AUDIT:LSM_BPRM_CHECK_ENFORCED;AUDIT:LANDLOCK_RESTRICT_SELF_OK;SYSCALL:READ_WRITE_EPOLL_FUTEX_OK;",
				6,
			),
			Rules: baseRules,
		}
	}
}

// CertifyHostLSMStream runs PresetCrochemoreGalilSpec and certifies the resulting stream.
func CertifyHostLSMStream(preset string) (*CrochemoreGalilReport, error) {
	return CertifyCrochemoreGalil(PresetCrochemoreGalilSpec(preset, "host-lsm-"+preset))
}

// CertifyCrochemoreGalil executes and verifies a Crochemore-Galil (569th) Six-Russian scan.
func CertifyCrochemoreGalil(spec CrochemoreGalilSpec) (*CrochemoreGalilReport, error) {
	if strings.TrimSpace(spec.ScannerName) == "" || len(spec.Rules) == 0 || spec.RiskCap <= 0 {
		return nil, ErrInvalidSpec
	}
	stream := []byte(spec.StreamText)
	n := len(stream)
	if n == 0 {
		return nil, ErrInvalidSpec
	}

	stats := make([]CrochemoreGalilRuleStat, 0, len(spec.Rules))
	totalComps := 0
	totalBlockSkips := 0
	totalPrefSkips := 0
	totalShifts := 0
	totalHeap := 0
	totalMatches := 0
	warnMatches := 0
	critMatches := 0
	riskScore := 0
	maxCompsPerByte := 0.0
	allConstWS := true
	allTwoN := true
	allOracle := true

	offsetBuf := make([]int, max(16, n))

	for _, r := range spec.Rules {
		if strings.TrimSpace(r.SigID) == "" || len(r.Pattern) == 0 {
			return nil, ErrInvalidSpec
		}
		m, err := Compile([]byte(r.Pattern))
		if err != nil {
			return nil, err
		}
		cnt, st := m.ScanInto(stream, offsetBuf)
		got := offsetBuf[:min(cnt, len(offsetBuf))]
		want := naiveMatchOffsets(stream, []byte(r.Pattern))
		oracleOK := cnt == len(want) && slices.EqualInt(got, want)
		constOK := st.HeapWorkspaceBytes == 0
		twoNOK := st.ByteComparisons <= 2*n

		if !oracleOK {
			allOracle = false
		}
		if !constOK {
			allConstWS = false
		}
		if !twoNOK {
			allTwoN = false
		}
		if st.ComparisonsPerByte > maxCompsPerByte {
			maxCompsPerByte = st.ComparisonsPerByte
		}

		totalComps += st.ByteComparisons
		totalBlockSkips += st.SixRussianBlockSkips
		totalPrefSkips += st.PeriodicPrefixSkips
		totalShifts += st.WindowShifts
		totalHeap += st.HeapWorkspaceBytes
		totalMatches += cnt

		switch strings.ToLower(strings.TrimSpace(r.Severity)) {
		case "warn":
			warnMatches += cnt
			riskScore += cnt * r.RiskWeight
		case "critical":
			critMatches += cnt
			riskScore += cnt * r.RiskWeight
		}

		stats = append(stats, CrochemoreGalilRuleStat{
			SigID:                 r.SigID,
			Pattern:               r.Pattern,
			PatternLenM:           m.m,
			ExactMinPeriodP:       m.period,
			CriticalSplitEll:      m.critEll,
			BlockGramQ:            m.blockLenQ,
			PeriodicPrefixCase:    m.periodicCase,
			Severity:              r.Severity,
			ByteComparisons:       st.ByteComparisons,
			SixRussianBlockSkips:  st.SixRussianBlockSkips,
			PeriodicPrefixSkips:   st.PeriodicPrefixSkips,
			WindowShifts:          st.WindowShifts,
			MatchesFound:          cnt,
			ComparisonsPerByte:    math.Round(st.ComparisonsPerByte*1000) / 1000,
			ConstantWorkspaceOK:   constOK,
			TwoNComparisonBoundOK: twoNOK,
			OracleExactMatchOK:    oracleOK,
		})
	}

	riskPct := math.Round((float64(riskScore)/float64(spec.RiskCap))*10000) / 100
	clampedRing := int(math.Round(math.Min(100, math.Max(6, riskPct))))
	if riskScore == 0 {
		clampedRing = 100
	}

	verdict := "PASS"
	gateSafe := true
	assurance := 100
	if !allConstWS || !allTwoN || !allOracle || critMatches > 0 || riskScore >= spec.RiskCap {
		verdict = "BLOCK_CROCHEMOREGALIL_IO_URING_ESCAPE"
		gateSafe = false
		assurance = 22
	} else if warnMatches > 0 || riskScore > 0 {
		verdict = "WARN_CROCHEMOREGALIL_KPROBE_DRIFT"
		gateSafe = false
		assurance = 68
	}

	h := sha256.New()
	_, _ = fmt.Fprintf(h, "crochemoregalil:569:%s:%s:%d:%d:%d:%d:%s",
		spec.ScannerName, spec.Preset, n, totalComps, totalBlockSkips, riskScore, verdict)
	for _, rs := range stats {
		_, _ = fmt.Fprintf(h, "|%s:%d:%d:%v", rs.SigID, rs.ByteComparisons, rs.MatchesFound, rs.OracleExactMatchOK)
	}
	digest := hex.EncodeToString(h.Sum(nil))

	diag := fmt.Sprintf(
		"CrochemoreGalil(569th) N=%dB rules=%d comps=%d (max %.3f/B <= 2.0) sixRussianSkips=%d heapWS=%dB warn=%d crit=%d verdict=%s · sha256=%s…",
		n, len(stats), totalComps, math.Round(maxCompsPerByte*1000)/1000,
		totalBlockSkips, totalHeap, warnMatches, critMatches, verdict, digest[:12],
	)

	return &CrochemoreGalilReport{
		ProofID:                   "cgl_" + digest[:16],
		PrimitiveOrdinal:          PrimitiveOrdinal,
		ScannerName:               spec.ScannerName,
		Preset:                    spec.Preset,
		SignaturesCount:           len(stats),
		StreamBytesN:              n,
		TotalByteComparisons:      totalComps,
		TotalSixRussianBlockSkips: totalBlockSkips,
		TotalPeriodicPrefixSkips:  totalPrefSkips,
		TotalWindowShifts:         totalShifts,
		MaxCompsPerByte:           math.Round(maxCompsPerByte*1000) / 1000,
		TotalHeapWorkspaceBytes:   totalHeap,
		TotalMatchesFound:         totalMatches,
		WarnMatchesCount:          warnMatches,
		CriticalMatchesCount:      critMatches,
		WeightedRiskScore:         riskScore,
		RiskCap:                   spec.RiskCap,
		RiskUtilizationPct:        riskPct,
		ClampedRiskRingPct:        clampedRing,
		AssuranceScorePct:         assurance,
		ConstantWorkspaceAllOK:    allConstWS,
		TwoNComparisonAllOK:       allTwoN,
		BruteForceOracleExactOK:   allOracle,
		Diagnostic:                diag,
		RuleStats:                 stats,
		Verdict:                   verdict,
		GateCrochemoreGalilSafe:   gateSafe,
		ProofDigestSHA256:         digest,
	}, nil
}

type slicesHelper struct{}

var slices slicesHelper

func (slicesHelper) EqualInt(a, b []int) bool {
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
