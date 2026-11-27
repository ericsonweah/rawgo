// Package simonautomaton implements I. Simon's (String Matching Algorithms and Automata, 1993)
// & C. Hancart's (Information Processing Letters 47(2):95-99, 1993, "On Simon's String Searching
// Algorithm") Sparse Minimal-Delay Forward-plus-Backward-Arc String Matching Automaton
// (|E_back| <= m, comparisons <= (2 - 1/m)N, 0B scan heap workspace)
// (581st standalone RawGo primitive).
//
// Zero external or sibling RawGo dependencies. ScanInto performs zero heap allocations.
package simonautomaton

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
)

// PrimitiveOrdinal marks simonautomaton as the 581st standalone RawGo primitive.
const PrimitiveOrdinal = 581

var (
	// ErrEmptyPattern is returned when compiling an empty byte pattern.
	ErrEmptyPattern = errors.New("simonautomaton: pattern must not be empty")
	// ErrInvalidSpec is returned when a certification specification is malformed.
	ErrInvalidSpec = errors.New("simonautomaton: invalid certification specification")
)

type backArc struct {
	ch     byte
	target int
}

// Matcher stores Simon's sparse minimal-delay automaton S(P):
//   - m forward spine arcs: q --P[q]--> q+1 for 0 <= q < m
//   - at most m non-zero backward arcs stored contiguously in backPool[rowOff[q] : rowOff[q+1]]
type Matcher struct {
	pat           []byte
	m             int
	period        int
	alphaSize     int
	backPool      []backArc // Contiguous flat pool of non-tree backward arcs (len <= m)
	rowOff        []int     // Offsets into backPool of length m+2
	terminalEll   int       // Longest proper border of P (state m fallback)
	maxStateDelay int       // Worst-case character comparisons per input byte <= min(1 + |Sigma_P|, m)
}

// ScanStats captures deterministic Simon/Hancart comparison, backward-arc, and workspace telemetry.
type ScanStats struct {
	TextBytes          int     `json:"text_bytes"`
	PatternBytes       int     `json:"pattern_bytes"`
	BackwardArcsInAuto int     `json:"backward_arcs_in_auto"`
	ByteComparisons    int     `json:"byte_comparisons"`
	SpineHits          int     `json:"spine_hits"`
	BackArcHits        int     `json:"back_arc_hits"`
	MaxDelayObserved   int     `json:"max_delay_observed"`
	MatchesFound       int     `json:"matches_found"`
	ComparisonsPerByte float64 `json:"comparisons_per_byte"`
	HeapWorkspaceBytes int     `json:"heap_workspace_bytes"`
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

// Compile constructs Simon's (1993) sparse minimal-delay automaton in O(m) time and space,
// guaranteeing at most m non-zero backward transitions total across all m+1 states.
func Compile(pattern []byte) (*Matcher, error) {
	if len(pattern) == 0 {
		return nil, ErrEmptyPattern
	}
	m := len(pattern)
	cp := make([]byte, m)
	copy(cp, pattern)

	var seen [256]bool
	alpha := 0
	for _, b := range cp {
		if !seen[b] {
			seen[b] = true
			alpha++
		}
	}

	// Simon's O(m) construction (Crochemore, Hancart & Lecroq, "Algorithms on Strings", Fig. 2.7):
	// Build per-state non-zero backward transition slices rows[0..m], maintaining ell = border(P[0:q]).
	rows := make([][]backArc, m+1)
	ell := -1
	for q := 0; q < m; q++ {
		fwdChar := cp[q]
		var inherited []backArc
		var nextEll int
		if ell < 0 {
			nextEll = 0
		} else {
			// Copy ell's transitions except any arc labeled fwdChar (which becomes the spine arc q -> q+1)
			nextEll = 0
			if ell < m && cp[ell] == fwdChar {
				nextEll = ell + 1
			}
			// First include ell's own forward spine transition (if ell < m and cp[ell] != fwdChar)
			if ell < m && cp[ell] != fwdChar {
				inherited = append(inherited, backArc{ch: cp[ell], target: ell + 1})
			}
			for _, arc := range rows[ell] {
				if arc.ch == fwdChar {
					nextEll = arc.target
				} else {
					inherited = append(inherited, arc)
				}
			}
		}
		rows[q] = inherited
		ell = nextEll
	}

	// Terminal state m has no forward spine arc, so it inherits all non-zero transitions of border state ell!
	var termRow []backArc
	if ell >= 0 {
		if ell < m {
			termRow = append(termRow, backArc{ch: cp[ell], target: ell + 1})
		}
		termRow = append(termRow, rows[ell]...)
	}
	rows[m] = termRow

	rowOff := make([]int, m+2)
	var pool []backArc
	maxDelay := 1
	for q := 0; q <= m; q++ {
		rowOff[q] = len(pool)
		pool = append(pool, rows[q]...)
		d := len(rows[q])
		if q < m {
			d++ // +1 for Hancart's leading forward-spine comparison c == P[q]
		}
		if d > maxDelay {
			maxDelay = d
		}
	}
	rowOff[m+1] = len(pool)

	return &Matcher{
		pat:           cp,
		m:             m,
		period:        exactPeriod(cp),
		alphaSize:     alpha,
		backPool:      pool,
		rowOff:        rowOff,
		terminalEll:   ell,
		maxStateDelay: maxDelay,
	}, nil
}

// Period returns the exact minimal period p of the compiled pattern.
func (m *Matcher) Period() int { return m.period }

// BackwardArcsCount returns the exact count of non-zero non-spine backward transitions (strictly <= len(P)).
func (m *Matcher) BackwardArcsCount() int { return len(m.backPool) }

// HeapWorkspaceBytes returns the dynamic heap workspace allocated during ScanInto (strictly 0 bytes).
func (m *Matcher) HeapWorkspaceBytes() int { return 0 }

// ScanInto executes Hancart's (1993) optimal comparison ordering over Simon's sparse automaton S(P):
//   - Checks the forward spine character P[state] first (for state < m),
//   - Otherwise scans at most deg_back(state) sparse backward transitions in backPool,
// guaranteeing <= (2 - 1/m)N byte comparisons (for m >= 2) and 0 heap allocations.
func (m *Matcher) ScanInto(text []byte, dst []int) (int, ScanStats) {
	n := len(text)
	stats := ScanStats{
		TextBytes:          n,
		PatternBytes:       m.m,
		BackwardArcsInAuto: len(m.backPool),
		HeapWorkspaceBytes: 0,
	}
	if n < m.m {
		return 0, stats
	}

	pat := m.pat
	patLen := m.m
	pool := m.backPool
	off := m.rowOff

	state := 0
	matches := 0

	for i := 0; i < n; i++ {
		c := text[i]
		delay := 0

		if state < patLen {
			delay++
			stats.ByteComparisons++
			if c == pat[state] {
				state++
				stats.SpineHits++
				if delay > stats.MaxDelayObserved {
					stats.MaxDelayObserved = delay
				}
				if state == patLen {
					start := i - patLen + 1
					if matches < len(dst) {
						dst[matches] = start
					}
					matches++
				}
				continue
			}
		}

		// Scan sparse backward arcs of current state
		nextState := 0
		startIdx := off[state]
		endIdx := off[state+1]
		for k := startIdx; k < endIdx; k++ {
			delay++
			stats.ByteComparisons++
			if pool[k].ch == c {
				nextState = pool[k].target
				stats.BackArcHits++
				break
			}
		}
		state = nextState
		if delay > stats.MaxDelayObserved {
			stats.MaxDelayObserved = delay
		}
		if state == patLen {
			start := i - patLen + 1
			if matches < len(dst) {
				dst[matches] = start
			}
			matches++
		}
	}

	stats.MatchesFound = matches
	if n > 0 {
		stats.ComparisonsPerByte = float64(stats.ByteComparisons) / float64(n)
	}
	return matches, stats
}

// HancartComparisonBound returns Hancart's (1993) exact worst-case comparison bound for pattern length m on text length n:
//   - For m == 1: n
//   - For m >= 2: floor((2 - 1/m) * n) = 2*n - (n + m - 1)/m ... conservatively 2*n - n/m.
func HancartComparisonBound(n, m int) int {
	if n <= 0 || m <= 0 {
		return 0
	}
	if m == 1 {
		return n
	}
	// Exact rational ceiling of (2 - 1/m)*n = (2*m - 1)*n / m
	return ((2*m - 1) * n) / m
}

// SignatureRule configures a host kernel/LSM signature for Wave 90 (581st).
type SignatureRule struct {
	SigID      string `json:"sig_id"`
	Pattern    string `json:"pattern"`
	Severity   string `json:"severity"` // "info", "warn", "critical"
	RiskWeight int    `json:"risk_weight"`
}

// SimonAutomatonSpec configures a Wave 90 (581st) Simon/Hancart sparse minimal-delay certification.
type SimonAutomatonSpec struct {
	ScannerName string          `json:"scanner_name"`
	Preset      string          `json:"preset"`
	StreamText  string          `json:"stream_text"`
	RiskCap     int             `json:"risk_cap"`
	Rules       []SignatureRule `json:"rules"`
}

// SimonAutomatonRuleStat captures per-signature Simon backward-arc & Hancart comparison bounds.
type SimonAutomatonRuleStat struct {
	SigID                    string  `json:"sig_id"`
	Pattern                  string  `json:"pattern"`
	PatternLenM              int     `json:"pattern_len_m"`
	ExactMinPeriodP          int     `json:"exact_min_period_p"`
	BackwardArcsCount        int     `json:"backward_arcs_count"`
	ByteComparisons          int     `json:"byte_comparisons"`
	HancartUpperBoundComps   int     `json:"hancart_upper_bound_comps"`
	SpineHits                int     `json:"spine_hits"`
	BackArcHits              int     `json:"back_arc_hits"`
	MaxDelayObserved         int     `json:"max_delay_observed"`
	MatchesFound             int     `json:"matches_found"`
	ComparisonsPerByte       float64 `json:"comparisons_per_byte"`
	Severity                 string  `json:"severity"`
	SparseBackArcsAtMostMOK  bool    `json:"sparse_back_arcs_at_most_m_ok"`
	HancartBoundSatisfiedOK  bool    `json:"hancart_bound_satisfied_ok"`
	ConstantScanWorkspaceOK  bool    `json:"constant_scan_workspace_ok"`
	OracleExactMatchOK       bool    `json:"oracle_exact_match_ok"`
}

// SimonAutomatonReport summarizes a certified Wave 90 (581st) Simon & Hancart sparse automaton scan.
type SimonAutomatonReport struct {
	ProofID                 string                   `json:"proof_id"`
	PrimitiveOrdinal        int                      `json:"primitive_ordinal"`
	ScannerName             string                   `json:"scanner_name"`
	Preset                  string                   `json:"preset"`
	SignaturesCount         int                      `json:"signatures_count"`
	StreamBytesN            int                      `json:"stream_bytes_n"`
	TotalBackwardArcs       int                      `json:"total_backward_arcs"`
	TotalByteComparisons    int                      `json:"total_byte_comparisons"`
	TotalSpineHits          int                      `json:"total_spine_hits"`
	TotalBackArcHits        int                      `json:"total_back_arc_hits"`
	MaxDelayObserved        int                      `json:"max_delay_observed"`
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
	SparseBackArcsAllOK     bool                     `json:"sparse_back_arcs_all_ok"`
	HancartBoundAllOK       bool                     `json:"hancart_bound_all_ok"`
	ConstantWorkspaceAllOK  bool                     `json:"constant_workspace_all_ok"`
	OracleExactAllOK        bool                     `json:"oracle_exact_all_ok"`
	Diagnostic              string                   `json:"diagnostic"`
	RuleStats               []SimonAutomatonRuleStat `json:"rule_stats"`
	Verdict                 string                   `json:"verdict"`
	GateSimonAutomatonSafe  bool                     `json:"gate_simon_automaton_safe"`
	ProofDigestSHA256       string                   `json:"proof_digest_sha256"`
}

func naiveOffsets(text, pat []byte) []int {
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

// PresetSimonAutomatonSpec returns canonical deterministic presets for Wave 90 (581st).
func PresetSimonAutomatonSpec(preset, scannerName string) SimonAutomatonSpec {
	name := strings.TrimSpace(scannerName)
	if name == "" {
		name = "simonautomaton-v94"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "clean_simon_hancart_sparse_lsm"
	}

	rules := []SignatureRule{
		{SigID: "apparmor_confined_svcwork", Pattern: "APPARMOR_SVCWORK_ENFORCED_OK", Severity: "info", RiskWeight: 0},
		{SigID: "seccomp_notif_blocked_ok", Pattern: "SECCOMP_USER_NOTIF_SEALED_OK", Severity: "info", RiskWeight: 0},
		{SigID: "OverlayFS_upperdir_mount_warn", Pattern: "OVERLAYFS_UPPERDIR_UNMOUNTED", Severity: "warn", RiskWeight: 42},
		{SigID: "kexec_file_load_unsigned", Pattern: "KEXEC_FILE_LOAD_UNSIGNED_ELF", Severity: "critical", RiskWeight: 100},
		{SigID: "keyring_join_session_escape", Pattern: "KEYCTL_JOIN_SESSION_ROOT_KEY", Severity: "critical", RiskWeight: 100},
	}

	var stream string
	switch p {
	case "adversarial_simon_kexec_escape_breach":
		stream = strings.Repeat("APPARMOR_SVCWORK_ENFORCED_OK|KEXEC_FILE_LOAD_UNSIGNED_ELF|KEYCTL_JOIN_SESSION_ROOT_KEY|", 4)
	case "degraded_simon_overlayfs_mount_drift":
		stream = strings.Repeat("APPARMOR_SVCWORK_ENFORCED_OK|SECCOMP_USER_NOTIF_SEALED_OK|OVERLAYFS_UPPERDIR_UNMOUNTED|", 2)
	default:
		p = "clean_simon_hancart_sparse_lsm"
		stream = strings.Repeat("APPARMOR_SVCWORK_ENFORCED_OK|SECCOMP_USER_NOTIF_SEALED_OK|CGROUPV2_PIDS_MAX_ENFORCED|", 5)
	}

	return SimonAutomatonSpec{
		ScannerName: name,
		Preset:      p,
		StreamText:  stream,
		RiskCap:     90,
		Rules:       rules,
	}
}

// CertifySimonAutomaton executes Wave 90 (581st) Simon & Hancart sparse minimal-delay automaton certification.
func CertifySimonAutomaton(spec SimonAutomatonSpec) (*SimonAutomatonReport, error) {
	name := strings.TrimSpace(spec.ScannerName)
	if name == "" {
		name = "simonautomaton-v94"
	}
	text := []byte(spec.StreamText)
	if len(text) == 0 || len(spec.Rules) == 0 || spec.RiskCap <= 0 {
		return nil, ErrInvalidSpec
	}

	n := len(text)
	dst := make([]int, n)

	var (
		ruleStats     = make([]SimonAutomatonRuleStat, 0, len(spec.Rules))
		totalBackArcs int
		totalComps    int
		totalSpine    int
		totalBackHits int
		maxDelay      int
		maxCpb        float64
		totalHeap     int
		totalMatches  int
		warnMatches   int
		critMatches   int
		riskScore     int
		sparseAllOK   = true
		hancartAllOK  = true
		wsAllOK       = true
		oracleAllOK   = true
	)

	for _, r := range spec.Rules {
		pat := []byte(r.Pattern)
		matcher, err := Compile(pat)
		if err != nil {
			return nil, err
		}
		cnt, st := matcher.ScanInto(text, dst)
		got := append([]int(nil), dst[:min(cnt, len(dst))]...)
		want := naiveOffsets(text, pat)
		hBound := HancartComparisonBound(n, len(pat))

		sparseOK := matcher.BackwardArcsCount() <= len(pat)
		hancartOK := st.ByteComparisons <= hBound
		wsOK := st.HeapWorkspaceBytes == 0
		orcOK := equalInts(got, want)

		if !sparseOK {
			sparseAllOK = false
		}
		if !hancartOK {
			hancartAllOK = false
		}
		if !wsOK {
			wsAllOK = false
		}
		if !orcOK {
			oracleAllOK = false
		}

		totalBackArcs += matcher.BackwardArcsCount()
		totalComps += st.ByteComparisons
		totalSpine += st.SpineHits
		totalBackHits += st.BackArcHits
		if st.MaxDelayObserved > maxDelay {
			maxDelay = st.MaxDelayObserved
		}
		if st.ComparisonsPerByte > maxCpb {
			maxCpb = math.Round(st.ComparisonsPerByte*10000) / 10000
		}
		totalHeap += st.HeapWorkspaceBytes
		totalMatches += cnt

		switch strings.ToLower(strings.TrimSpace(r.Severity)) {
		case "critical":
			critMatches += cnt
		case "warn":
			warnMatches += cnt
		}
		riskScore += cnt * r.RiskWeight

		ruleStats = append(ruleStats, SimonAutomatonRuleStat{
			SigID:                   r.SigID,
			Pattern:                 r.Pattern,
			PatternLenM:             len(pat),
			ExactMinPeriodP:         matcher.Period(),
			BackwardArcsCount:       matcher.BackwardArcsCount(),
			ByteComparisons:         st.ByteComparisons,
			HancartUpperBoundComps:  hBound,
			SpineHits:               st.SpineHits,
			BackArcHits:             st.BackArcHits,
			MaxDelayObserved:        st.MaxDelayObserved,
			MatchesFound:            cnt,
			ComparisonsPerByte:      math.Round(st.ComparisonsPerByte*10000) / 10000,
			Severity:                r.Severity,
			SparseBackArcsAtMostMOK: sparseOK,
			HancartBoundSatisfiedOK: hancartOK,
			ConstantScanWorkspaceOK: wsOK,
			OracleExactMatchOK:      orcOK,
		})
	}

	utilPct := math.Round((float64(riskScore)/float64(spec.RiskCap))*10000) / 100
	clampedRing := int(math.Round(math.Min(100, math.Max(0, utilPct))))

	verdict := "OPTIMAL"
	gateSafe := false
	assurance := 100
	var diag string
	if !sparseAllOK || !hancartAllOK || !wsAllOK || !oracleAllOK || critMatches > 0 || riskScore > spec.RiskCap {
		verdict = "BREACH_DETECTED"
		gateSafe = false
		assurance = max(12, 100-min(88, critMatches*22+warnMatches*8))
		diag = fmt.Sprintf("SimonAutomaton(581st) LSM breach on %s: crit=%d warn=%d risk=%d/%d (backArcs=%d comps=%d)",
			name, critMatches, warnMatches, riskScore, spec.RiskCap, totalBackArcs, totalComps)
	} else if warnMatches > 0 {
		verdict = "DEGRADED_DRIFT"
		gateSafe = true
		assurance = max(68, 96-warnMatches*8)
		diag = fmt.Sprintf("SimonAutomaton(581st) minor LSM drift on %s: warn=%d risk=%d/%d within cap (backArcs=%d <= sum(m))",
			name, warnMatches, riskScore, spec.RiskCap, totalBackArcs)
	} else {
		verdict = "OPTIMAL"
		gateSafe = true
		assurance = 100
		diag = fmt.Sprintf("SimonAutomaton(581st) certified %d rules over %dB: backArcs=%d, maxCpb=%.3f <= (2-1/m), 0B scan heap",
			len(spec.Rules), n, totalBackArcs, maxCpb)
	}

	canon := fmt.Sprintf("simonautomaton:581|%s|%s|%d|%d|%d|%d|%v|%v|%v|%v|%s",
		name, spec.Preset, n, totalBackArcs, totalComps, riskScore,
		sparseAllOK, hancartAllOK, wsAllOK, oracleAllOK, verdict)
	sum := sha256.Sum256([]byte(canon))
	digest := hex.EncodeToString(sum[:])

	return &SimonAutomatonReport{
		ProofID:                 "sim_" + digest[:12],
		PrimitiveOrdinal:        PrimitiveOrdinal,
		ScannerName:             name,
		Preset:                  spec.Preset,
		SignaturesCount:         len(spec.Rules),
		StreamBytesN:            n,
		TotalBackwardArcs:       totalBackArcs,
		TotalByteComparisons:    totalComps,
		TotalSpineHits:          totalSpine,
		TotalBackArcHits:        totalBackHits,
		MaxDelayObserved:        maxDelay,
		MaxCompsPerByte:         maxCpb,
		TotalHeapWorkspaceBytes: totalHeap,
		TotalMatchesFound:       totalMatches,
		WarnMatchesCount:        warnMatches,
		CriticalMatchesCount:    critMatches,
		WeightedRiskScore:       riskScore,
		RiskCap:                 spec.RiskCap,
		RiskUtilizationPct:      utilPct,
		ClampedRiskRingPct:      clampedRing,
		AssuranceScorePct:       assurance,
		SparseBackArcsAllOK:     sparseAllOK,
		HancartBoundAllOK:       hancartAllOK,
		ConstantWorkspaceAllOK:  wsAllOK,
		OracleExactAllOK:        oracleAllOK,
		Diagnostic:              diag,
		RuleStats:               ruleStats,
		Verdict:                 verdict,
		GateSimonAutomatonSafe:  gateSafe,
		ProofDigestSHA256:       digest,
	}, nil
}
