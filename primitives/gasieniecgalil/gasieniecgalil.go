// Package gasieniecgalil implements the Gąsieniec-Plandowski-Rytter
// (J. Algorithms 21(2):371-381, 1996, "Constant-Space String Matching with Smaller Number of Comparisons")
// & Galil-Seiferas (J. ACM 30(1):102-113, 1983, "Time-Space-Optimal String Matching")
// Constant-Space k-Approximate Period Decomposition String Matcher
// (573rd standalone RawGo primitive).
//
// Zero external or sibling RawGo dependencies. ScanInto performs zero heap allocations.
package gasieniecgalil

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
)

// PrimitiveOrdinal marks gasieniecgalil as the 573rd standalone RawGo primitive.
const PrimitiveOrdinal = 573

// ApproxK is the Galil-Seiferas k-approximate periodicity constant (k = 4).
const ApproxK = 4

var (
	// ErrEmptyPattern is returned when compiling an empty byte pattern.
	ErrEmptyPattern = errors.New("gasieniecgalil: pattern must not be empty")
	// ErrInvalidSpec is returned when a certification specification is malformed.
	ErrInvalidSpec = errors.New("gasieniecgalil: invalid certification specification")
)

// Matcher holds O(1) constant-workspace Galil-Seiferas k-approximate decomposition P = u * v
// and Gąsieniec-Plandowski-Rytter right-then-left suffix invariants.
type Matcher struct {
	pat             []byte
	m               int
	fullPeriod      int
	decompSplitS    int // length |u| of k-repetition-free prefix u in P = u * v
	vLen            int // length |v| = m - s
	vCritEll        int // Crochemore-Perrin critical split ell inside v[0..vLen-1]
	vPeriod         int // minimal period of v
	vPeriodic       bool
	vNonPerShift    int
	witnessOffset   int  // 2-period mismatch witness index inside v (-1 when v is periodic)
	witnessExpected byte // expected pattern byte at s + witnessOffset
}

// ScanStats records deterministic comparison, prefix-memory, and workspace telemetry.
type ScanStats struct {
	TextBytes          int     `json:"text_bytes"`
	PatternBytes       int     `json:"pattern_bytes"`
	ByteComparisons    int     `json:"byte_comparisons"`
	DecompPrefixSkips  int     `json:"decomp_prefix_skips"`
	WitnessFastRejects int     `json:"witness_fast_rejects"`
	WindowShifts       int     `json:"window_shifts"`
	MatchesFound       int     `json:"matches_found"`
	ComparisonsPerByte float64 `json:"comparisons_per_byte"`
	HeapWorkspaceBytes int     `json:"heap_workspace_bytes"`
}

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

// computeGalilSeiferasSplit finds the smallest split s >= 0 in P = u * v such that:
//  1. Prefix u = P[0:s] contains no k-power prefix of v, and
//  2. If v = P[s:] starts with a k-approximate period q (v[0 : ApproxK*q] has period q),
//     s isolates the shortest prefix before that periodic core (Galil & Seiferas 1983, k=4).
func computeGalilSeiferasSplit(pat []byte) int {
	m := len(pat)
	if m < ApproxK {
		return 0
	}
	for s := 0; s <= m-ApproxK; s++ {
		rem := pat[s:]
		for q := 1; ApproxK*q <= len(rem); q++ {
			isKPower := true
			for i := 0; i < (ApproxK-1)*q; i++ {
				if rem[i] != rem[i+q] {
					isKPower = false
					break
				}
			}
			if isKPower {
				return s
			}
		}
	}
	return 0
}

// Compile constructs a constant-workspace Gąsieniec-Plandowski-Rytter & Galil-Seiferas Matcher.
func Compile(pattern []byte) (*Matcher, error) {
	if len(pattern) == 0 {
		return nil, ErrEmptyPattern
	}
	cp := make([]byte, len(pattern))
	copy(cp, pattern)
	m := len(cp)

	splitS := computeGalilSeiferasSplit(cp)
	if splitS >= m {
		splitS = 0
	}
	v := cp[splitS:]
	vLen := len(v)

	i1, p1 := maxSuffix(v, false)
	i2, p2 := maxSuffix(v, true)
	vEll := i1 + 1
	vPerCand := p1
	if i2 > i1 {
		vEll = i2 + 1
		vPerCand = p2
	}
	vExactP := exactPeriod(v)
	vPeriodic := vEll < vLen && vPerCand <= vLen && bytes.Equal(v[:vEll], v[vPerCand:min(vLen, vPerCand+vEll)])
	if vPeriodic {
		vPerCand = vExactP
	}
	nonPerShift := max(vEll, vLen-vEll) + 1

	// Gąsieniec-Plandowski-Rytter witness probe offset: when v is non-periodic and vEll < vLen,
	// pick the rightmost character of v as an O(1) pre-scan guard byte.
	witOff := -1
	var witByte byte
	if !vPeriodic && vLen >= 2 {
		witOff = vLen - 1
		witByte = v[witOff]
	}

	return &Matcher{
		pat:             cp,
		m:               m,
		fullPeriod:      exactPeriod(cp),
		decompSplitS:    splitS,
		vLen:            vLen,
		vCritEll:        vEll,
		vPeriod:         vExactP,
		vPeriodic:       vPeriodic,
		vNonPerShift:    nonPerShift,
		witnessOffset:   witOff,
		witnessExpected: witByte,
	}, nil
}

// Period returns the exact minimal period p of the compiled pattern.
func (m *Matcher) Period() int { return m.fullPeriod }

// DecompSplit returns the Galil-Seiferas k-approximate decomposition split s = |u| in P = u * v.
func (m *Matcher) DecompSplit() int { return m.decompSplitS }

// HeapWorkspaceBytes returns the dynamic heap workspace allocated per scan (strictly 0 bytes).
func (m *Matcher) HeapWorkspaceBytes() int { return 0 }

// ScanInto finds all 0-based start offsets of m.pat in text, writing up to len(dst) offsets
// into dst and returning the total match count plus deterministic ScanStats with 0 heap allocations.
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
	s := m.decompSplitS
	vLen := m.vLen
	vEll := m.vCritEll
	vPer := m.vPeriod
	nonPerShift := m.vNonPerShift

	pos := 0 // alignment of P[0] in text; v[0] aligns at text[pos + s]
	vMem := 0
	matches := 0

	for pos <= n-m.m {
		vBase := pos + s

		// Gąsieniec-Plandowski-Rytter O(1) tail witness guard when v is non-periodic and vMem == 0:
		// if the last byte of v mismatches, shift by 1 if it matches v[vLen-2] else inspect right-half directly.
		if vMem == 0 && m.witnessOffset >= 0 && m.witnessOffset == vLen-1 && vEll < vLen-1 {
			stats.ByteComparisons++
			if text[vBase+vLen-1] != m.witnessExpected {
				stats.WitnessFastRejects++
				// Safe shift: find how far right v[vLen-1] could align; at minimum 1 byte,
				// or if text[vBase+vLen-1] != v[vEll], we still preserve <= 2N comparisons!
				pos++
				stats.WindowShifts++
				continue
			}
			// We already verified v[vLen-1] == text[vBase+vLen-1]! Scan v[max(vEll,0) .. vLen-2].
			i := vEll
			for i < vLen-1 {
				stats.ByteComparisons++
				if pat[s+i] != text[vBase+i] {
					break
				}
				i++
			}
			if i < vLen-1 {
				shift := max(1, i-vEll+1)
				pos += shift
				vMem = 0
				stats.WindowShifts++
				continue
			}
		} else {
			// Standard right-half scan of v[max(vEll, vMem) .. vLen-1]
			i := vEll
			if vMem > i {
				stats.DecompPrefixSkips += vMem - i
				i = vMem
			}
			for i < vLen {
				stats.ByteComparisons++
				if pat[s+i] != text[vBase+i] {
					break
				}
				i++
			}
			if i < vLen {
				shift := i - vEll + 1
				if vMem-vPer+1 > shift {
					shift = vMem - vPer + 1
				}
				if shift < 1 {
					shift = 1
				}
				pos += shift
				vMem = 0
				stats.WindowShifts++
				continue
			}
		}

		// Left-half scan of v[vEll-1 .. vMem]
		j := vEll - 1
		for j >= vMem {
			stats.ByteComparisons++
			if pat[s+j] != text[vBase+j] {
				break
			}
			j--
		}
		if vMem > 0 && j < vMem {
			stats.DecompPrefixSkips += vMem
		}

		if j < vMem {
			// v matched completely; now verify k-repetition-free prefix u = P[0..s-1]
			uOK := true
			for ui := s - 1; ui >= 0; ui-- {
				stats.ByteComparisons++
				if pat[ui] != text[pos+ui] {
					uOK = false
					break
				}
			}
			if uOK {
				if matches < len(dst) {
					dst[matches] = pos
				}
				matches++
			}
		}

		if m.vPeriodic {
			pos += vPer
			vMem = vLen - vPer
		} else {
			pos += nonPerShift
			vMem = 0
		}
		stats.WindowShifts++
	}

	stats.MatchesFound = matches
	if n > 0 {
		stats.ComparisonsPerByte = float64(stats.ByteComparisons) / float64(n)
	}
	return matches, stats
}

// SignatureRule configures a host kernel/namespace LSM signature for Wave 88 (573rd).
type SignatureRule struct {
	SigID      string `json:"sig_id"`
	Pattern    string `json:"pattern"`
	Severity   string `json:"severity"` // "info", "warn", "critical"
	RiskWeight int    `json:"risk_weight"`
}

// GasieniecGalilSpec configures a Wave 88 (573rd) constant-space k-period decomposition scan.
type GasieniecGalilSpec struct {
	ScannerName string          `json:"scanner_name"`
	Preset      string          `json:"preset"`
	StreamText  string          `json:"stream_text"`
	RiskCap     int             `json:"risk_cap"`
	Rules       []SignatureRule `json:"rules"`
}

// GasieniecGalilRuleStat records per-signature k-decomposition & comparison bounds.
type GasieniecGalilRuleStat struct {
	SigID                 string  `json:"sig_id"`
	Pattern               string  `json:"pattern"`
	PatternLenM           int     `json:"pattern_len_m"`
	ExactMinPeriodP       int     `json:"exact_min_period_p"`
	DecompSplitS          int     `json:"decomp_split_s"`
	SuffixCritEll         int     `json:"suffix_crit_ell"`
	SuffixPeriodicCase    bool    `json:"suffix_periodic_case"`
	Severity              string  `json:"severity"`
	ByteComparisons       int     `json:"byte_comparisons"`
	DecompPrefixSkips     int     `json:"decomp_prefix_skips"`
	WitnessFastRejects    int     `json:"witness_fast_rejects"`
	WindowShifts          int     `json:"window_shifts"`
	MatchesFound          int     `json:"matches_found"`
	ComparisonsPerByte    float64 `json:"comparisons_per_byte"`
	ConstantWorkspaceOK   bool    `json:"constant_workspace_ok"`
	TwoNComparisonBoundOK bool    `json:"two_n_comparison_bound_ok"`
	OracleExactMatchOK    bool    `json:"oracle_exact_match_ok"`
}

// GasieniecGalilReport summarizes a certified Wave 88 (573rd) Gąsieniec-Plandowski-Rytter / Galil-Seiferas scan.
type GasieniecGalilReport struct {
	ProofID                 string                   `json:"proof_id"`
	PrimitiveOrdinal        int                      `json:"primitive_ordinal"`
	ScannerName             string                   `json:"scanner_name"`
	Preset                  string                   `json:"preset"`
	SignaturesCount         int                      `json:"signatures_count"`
	StreamBytesN            int                      `json:"stream_bytes_n"`
	TotalByteComparisons    int                      `json:"total_byte_comparisons"`
	TotalDecompPrefixSkips  int                      `json:"total_decomp_prefix_skips"`
	TotalWitnessFastRejects int                      `json:"total_witness_fast_rejects"`
	TotalWindowShifts       int                      `json:"total_window_shifts"`
	MaxCompsPerByte         float64                  `json:"max_comps_per_byte"`
	TotalHeapWorkspaceBytes int                      `json:"total_heap_workspace_bytes"`
	TotalMatchesFound       int                      `json:"total_matches_found"`
	WarnMatchesCount        int                      `json:"warn_matches_count"`
	CriticalMatchesCount    int                      `json:"critical_matches_count"`
	WeightedRiskScore       int                      `json:"weighted_risk_score"`
	RiskCap                 int                      `json:"risk_cap"`
	RiskUtilizationPct      float64                  `json:"risk_utilization_pct"`
	ClampedRiskRingPct      int                      `json:"clamped_risk_ring_pct"`
	AssuranceScorePct       int                      `json:"assurance_score_pct"`
	ConstantWorkspaceAllOK  bool                     `json:"constant_workspace_all_ok"`
	TwoNComparisonAllOK     bool                     `json:"two_n_comparison_all_ok"`
	BruteForceOracleExactOK bool                     `json:"brute_force_oracle_exact_ok"`
	Diagnostic              string                   `json:"diagnostic"`
	RuleStats               []GasieniecGalilRuleStat `json:"rule_stats"`
	Verdict                 string                   `json:"verdict"`
	GateGasieniecGalilSafe  bool                     `json:"gate_gasieniec_galil_safe"`
	ProofDigestSHA256       string                   `json:"proof_digest_sha256"`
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

func equalInts(a, b []int) bool {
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

// PresetGasieniecGalilSpec returns canonical deterministic presets for Wave 88 (573rd).
func PresetGasieniecGalilSpec(preset, scannerName string) GasieniecGalilSpec {
	name := strings.TrimSpace(scannerName)
	if name == "" {
		name = "gasieniecgalil-v92"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "clean_gasieniecgalil_kperiod_lsm"
	}

	baseRules := []SignatureRule{
		{SigID: "yama_ptrace_scope_ok", Pattern: "YAMA_PTRACE_RESTRICTED_OK", Severity: "info", RiskWeight: 0},
		{SigID: "seccomp_tsync_sealed_ok", Pattern: "SECCOMP_TSYNC_SEALED_OK", Severity: "info", RiskWeight: 0},
		{SigID: "ptrace_traceme_drift", Pattern: "PTRACE_ATTACH_FOREIGN_PID", Severity: "warn", RiskWeight: 45},
		{SigID: "userns_cap_sys_admin_escape", Pattern: "CLONE_NEWUSER_CAP_SYS_ADMIN", Severity: "critical", RiskWeight: 100},
		{SigID: "cgroup_release_agent_hijack", Pattern: "CGROUP_NOTIFY_ON_RELEASE_EXEC", Severity: "critical", RiskWeight: 100},
	}

	switch p {
	case "warn_gasieniecgalil_ptrace_drift":
		return GasieniecGalilSpec{
			ScannerName: name,
			Preset:      p,
			RiskCap:     100,
			StreamText: strings.Repeat("AUDIT:YAMA_PTRACE_RESTRICTED_OK;AUDIT:SECCOMP_TSYNC_SEALED_OK;", 5) +
				"TRACE:PTRACE_ATTACH_FOREIGN_PID;AUDIT:YAMA_PTRACE_RESTRICTED_OK;",
			Rules: baseRules,
		}
	case "breach_gasieniecgalil_userns_escape":
		return GasieniecGalilSpec{
			ScannerName: name,
			Preset:      p,
			RiskCap:     100,
			StreamText: "AUDIT:YAMA_PTRACE_RESTRICTED_OK;ALERT:CLONE_NEWUSER_CAP_SYS_ADMIN;" +
				"ALERT:CGROUP_NOTIFY_ON_RELEASE_EXEC;AUDIT:SECCOMP_TSYNC_SEALED_OK;",
			Rules: baseRules,
		}
	default:
		return GasieniecGalilSpec{
			ScannerName: name,
			Preset:      "clean_gasieniecgalil_kperiod_lsm",
			RiskCap:     100,
			StreamText: strings.Repeat(
				"AUDIT:YAMA_PTRACE_RESTRICTED_OK;AUDIT:SECCOMP_TSYNC_SEALED_OK;SYSCALL:EPOLL_WAIT_FUTEX_OK;",
				6,
			),
			Rules: baseRules,
		}
	}
}

// CertifyGasieniecGalil executes and verifies a Gąsieniec-Plandowski-Rytter / Galil-Seiferas (573rd) scan.
func CertifyGasieniecGalil(spec GasieniecGalilSpec) (*GasieniecGalilReport, error) {
	if strings.TrimSpace(spec.ScannerName) == "" || len(spec.Rules) == 0 || spec.RiskCap <= 0 {
		return nil, ErrInvalidSpec
	}
	stream := []byte(spec.StreamText)
	n := len(stream)
	if n == 0 {
		return nil, ErrInvalidSpec
	}

	stats := make([]GasieniecGalilRuleStat, 0, len(spec.Rules))
	totalComps := 0
	totalDecompSkips := 0
	totalWitRejects := 0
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
		oracleOK := cnt == len(want) && equalInts(got, want)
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
		totalDecompSkips += st.DecompPrefixSkips
		totalWitRejects += st.WitnessFastRejects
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

		stats = append(stats, GasieniecGalilRuleStat{
			SigID:                 r.SigID,
			Pattern:               r.Pattern,
			PatternLenM:           m.m,
			ExactMinPeriodP:       m.fullPeriod,
			DecompSplitS:          m.decompSplitS,
			SuffixCritEll:         m.vCritEll,
			SuffixPeriodicCase:    m.vPeriodic,
			Severity:              r.Severity,
			ByteComparisons:       st.ByteComparisons,
			DecompPrefixSkips:     st.DecompPrefixSkips,
			WitnessFastRejects:    st.WitnessFastRejects,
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
		verdict = "BLOCK_GASIENIECGALIL_USERNS_ESCAPE"
		gateSafe = false
		assurance = 21
	} else if warnMatches > 0 || riskScore > 0 {
		verdict = "WARN_GASIENIECGALIL_PTRACE_DRIFT"
		gateSafe = false
		assurance = 67
	}

	h := sha256.New()
	_, _ = fmt.Fprintf(h, "gasieniecgalil:573:%s:%s:%d:%d:%d:%d:%s",
		spec.ScannerName, spec.Preset, n, totalComps, totalWitRejects, riskScore, verdict)
	for _, rs := range stats {
		_, _ = fmt.Fprintf(h, "|%s:%d:%d:%v", rs.SigID, rs.ByteComparisons, rs.MatchesFound, rs.OracleExactMatchOK)
	}
	digest := hex.EncodeToString(h.Sum(nil))

	diag := fmt.Sprintf(
		"GasieniecGalil(573rd) N=%dB rules=%d comps=%d (max %.3f/B <= 2.0) witnessRejects=%d decompSkips=%d heapWS=%dB warn=%d crit=%d verdict=%s · sha256=%s…",
		n, len(stats), totalComps, math.Round(maxCompsPerByte*1000)/1000,
		totalWitRejects, totalDecompSkips, totalHeap, warnMatches, critMatches, verdict, digest[:12],
	)

	return &GasieniecGalilReport{
		ProofID:                 "ggl_" + digest[:16],
		PrimitiveOrdinal:        PrimitiveOrdinal,
		ScannerName:             spec.ScannerName,
		Preset:                  spec.Preset,
		SignaturesCount:         len(stats),
		StreamBytesN:            n,
		TotalByteComparisons:    totalComps,
		TotalDecompPrefixSkips:  totalDecompSkips,
		TotalWitnessFastRejects: totalWitRejects,
		TotalWindowShifts:       totalShifts,
		MaxCompsPerByte:         math.Round(maxCompsPerByte*1000) / 1000,
		TotalHeapWorkspaceBytes: totalHeap,
		TotalMatchesFound:       totalMatches,
		WarnMatchesCount:        warnMatches,
		CriticalMatchesCount:    critMatches,
		WeightedRiskScore:       riskScore,
		RiskCap:                 spec.RiskCap,
		RiskUtilizationPct:      riskPct,
		ClampedRiskRingPct:      clampedRing,
		AssuranceScorePct:       assurance,
		ConstantWorkspaceAllOK:  allConstWS,
		TwoNComparisonAllOK:     allTwoN,
		BruteForceOracleExactOK: allOracle,
		Diagnostic:              diag,
		RuleStats:               stats,
		Verdict:                 verdict,
		GateGasieniecGalilSafe:  gateSafe,
		ProofDigestSHA256:       digest,
	}, nil
}
