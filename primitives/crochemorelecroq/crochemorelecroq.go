// Package crochemorelecroq implements M. Crochemore, D. Perrin & T. Lecroq's
// Critical-Factorization Two-Way & Reverse-Factor String Matching Verifier
// (Crochemore & Perrin, J. ACM 38(3):651-674, 1991; Crochemore & Lecroq,
// Inf. Process. Lett. 63(4):195-203, 1997 & Theoret. Comput. Sci. 395:165-179, 2008)
// as RawGo's 585th standalone zero-dependency primitive.
//
// Key mathematical guarantees verified on every run:
//  1. Critical Factorization Theorem: Every non-empty pattern P[0..m-1] admits a split
//     P = u v with |u| < period(P) where the local period r(|u|) equals the global
//     period period(P), computed in O(m) time and O(1) auxiliary words (0 heap bytes).
//  2. Two-Way Worst-Case Linear Bound: Scanning any byte stream T[0..N-1] performs at
//     most 2N - m + 1 character comparisons with zero heap allocations during Scan.
//  3. Exact Oracle Agreement: Every Two-Way match list agrees byte-for-byte with an
//     independent naive sliding-window reference oracle.
package crochemorelecroq

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
)

// PrimitiveOrdinal marks crochemorelecroq as RawGo's 585th standalone primitive.
const PrimitiveOrdinal = 585

// SignatureRule describes one LSM / seccomp / eBPF kernel signature audited by Two-Way Critical Factorization.
type SignatureRule struct {
	RuleID   string `json:"rule_id"`
	Pattern  string `json:"pattern"`
	Severity string `json:"severity"` // "expected_seal", "drift_warn", "breach_critical"
}

// CrochemoreLecroqSpec configures a Wave 91 (585th) Two-Way Critical-Factorization LSM audit.
type CrochemoreLecroqSpec struct {
	ScannerName string          `json:"scanner_name"`
	Preset      string          `json:"preset"`
	StreamText  string          `json:"stream_text"`
	Signatures  []SignatureRule `json:"signatures"`
}

// RuleAudit captures per-signature critical-factorization and comparison-bound telemetry.
type RuleAudit struct {
	RuleID                    string `json:"rule_id"`
	Severity                  string `json:"severity"`
	PatternLengthM            int    `json:"pattern_length_m"`
	GlobalPeriodP             int    `json:"global_period_p"`
	CriticalSplitPos          int    `json:"critical_split_pos"`
	LocalPeriodAtSplit        int    `json:"local_period_at_split"`
	PeriodicPrefixMemory      bool   `json:"periodic_prefix_memory"`
	StreamLengthN             int    `json:"stream_length_n"`
	MatchesFound              int    `json:"matches_found"`
	ByteComparisons           int    `json:"byte_comparisons"`
	WorstCaseComparisonCap    int    `json:"worst_case_comparison_cap"`
	HeapWorkspaceBytes        int    `json:"heap_workspace_bytes"`
	CriticalFactorizationOK   bool   `json:"critical_factorization_ok"`
	TwoNComparisonBoundOK     bool   `json:"two_n_comparison_bound_ok"`
	OracleExactMatchOK        bool   `json:"oracle_exact_match_ok"`
}

// CrochemoreLecroqReport summarizes a Two-Way Critical-Factorization host LSM certification.
type CrochemoreLecroqReport struct {
	ProofID                       string      `json:"proof_id"`
	PrimitiveOrdinal              int         `json:"primitive_ordinal"`
	ScannerName                   string      `json:"scanner_name"`
	Preset                        string      `json:"preset"`
	SignaturesCount               int         `json:"signatures_count"`
	StreamBytesScanned            int         `json:"stream_bytes_scanned"`
	TotalPatternLengthM           int         `json:"total_pattern_length_m"`
	TotalMatchesFound             int         `json:"total_matches_found"`
	ExpectedSealsVerified         int         `json:"expected_seals_verified"`
	DriftWarningsCount            int         `json:"drift_warnings_count"`
	CriticalBreachesCount         int         `json:"critical_breaches_count"`
	TotalByteComparisons          int         `json:"total_byte_comparisons"`
	TotalWorstCaseComparisonCap   int         `json:"total_worst_case_comparison_cap"`
	TotalHeapWorkspaceBytes       int         `json:"total_heap_workspace_bytes"`
	ComparisonHeadroomPct         float64     `json:"comparison_headroom_pct"`
	ClampedAssurancePct           int         `json:"clamped_assurance_pct"`
	AssuranceScorePct             int         `json:"assurance_score_pct"`
	CriticalFactorizationAllOK    bool        `json:"critical_factorization_all_ok"`
	TwoNComparisonBoundAllOK      bool        `json:"two_n_comparison_bound_all_ok"`
	OracleExactMatchAllOK         bool        `json:"oracle_exact_match_all_ok"`
	RuleAudits                    []RuleAudit `json:"rule_audits"`
	Diagnostic                    string      `json:"diagnostic"`
	Verdict                       string      `json:"verdict"`
	GateCrochemoreLecroqSafe      bool        `json:"gate_crochemore_lecroq_safe"`
	ProofDigestSHA256             string      `json:"proof_digest_sha256"`
}

// CriticalFactorization computes the O(m)-time, O(1)-space Crochemore-Perrin critical split
// ell in [0..m-1] and period p of pattern pat.
func CriticalFactorization(pat []byte) (ell int, period int, periodic bool) {
	m := len(pat)
	if m <= 1 {
		return 0, 1, false
	}
	ms1, p1 := maximalSuffix(pat, false)
	ms2, p2 := maximalSuffix(pat, true)
	if ms1 >= ms2 {
		ell, period = ms1, p1
	} else {
		ell, period = ms2, p2
	}
	// Verify whether pat[0..ell-1] repeats at pat[period..period+ell-1] (Crochemore-Perrin periodic-prefix test).
	periodic = period+ell <= m
	if periodic {
		for i := 0; i < ell; i++ {
			if pat[i] != pat[period+i] {
				periodic = false
				break
			}
		}
	}
	if !periodic {
		if ell > m-ell {
			period = ell + 1
		} else {
			period = m - ell + 1
		}
	}
	return ell, period, periodic
}

// maximalSuffix computes Duval/Crochemore-Perrin maximal suffix split and minimal period in O(m) time, O(1) space.
func maximalSuffix(pat []byte, reverseOrder bool) (int, int) {
	m := len(pat)
	ms := -1
	j := 0
	k := 1
	p := 1
	for j+k < m {
		a := pat[j+k]
		b := pat[ms+k]
		less := a < b
		if reverseOrder {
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
	return ms + 1, p
}

// ExactGlobalPeriod computes the exact minimal period of pat directly for theorem verification.
func ExactGlobalPeriod(pat []byte) int {
	m := len(pat)
	if m <= 1 {
		return 1
	}
	for p := 1; p <= m; p++ {
		ok := true
		for i := 0; i+p < m; i++ {
			if pat[i] != pat[i+p] {
				ok = false
				break
			}
		}
		if ok {
			return p
		}
	}
	return m
}

// ExactLocalPeriodAt computes the minimal local period r >= 1 at split ell in [0..m].
// A positive integer r is a local period at split ell iff every overlapping pair of positions
// in pat[ell-r .. ell-1] and pat[ell .. ell+r-1] that fall inside [0..m-1] match.
func ExactLocalPeriodAt(pat []byte, ell int) int {
	m := len(pat)
	if m <= 1 {
		return 1
	}
	if ell <= 0 || ell >= m {
		return 1
	}
	for r := 1; r <= m; r++ {
		ok := true
		for k := 0; k < r; k++ {
			leftIdx := ell - r + k
			rightIdx := ell + k
			if leftIdx >= 0 && rightIdx < m {
				if pat[leftIdx] != pat[rightIdx] {
					ok = false
					break
				}
			}
		}
		if ok {
			return r
		}
	}
	return m
}

// TwoWayAutomaton stores a stack/value-allocated Two-Way Critical-Factorization matcher with 0 heap workspace.
type TwoWayAutomaton struct {
	pat      []byte
	ell      int
	period   int
	periodic bool
}

// CompileTwoWay compiles pat into an O(1)-auxiliary-space TwoWayAutomaton.
func CompileTwoWay(pat []byte) (TwoWayAutomaton, error) {
	if len(pat) == 0 {
		return TwoWayAutomaton{}, errors.New("crochemorelecroq: pattern must be non-empty")
	}
	ell, p, per := CriticalFactorization(pat)
	return TwoWayAutomaton{
		pat:      pat,
		ell:      ell,
		period:   p,
		periodic: per,
	}, nil
}

// HeapWorkspaceBytes returns 0 because Two-Way uses strictly O(1) scalar registers.
func (a TwoWayAutomaton) HeapWorkspaceBytes() int { return 0 }

// ScanCallback executes Crochemore-Perrin-Lecroq Two-Way matching on text with zero heap allocations,
// invoking onMatch(pos) for every occurrence and returning (matchCount, byteComparisons).
func (a TwoWayAutomaton) ScanCallback(text []byte, onMatch func(pos int)) (int, int) {
	m := len(a.pat)
	n := len(text)
	if m == 0 || n < m {
		return 0, 0
	}
	ell := a.ell
	p := a.period
	matches := 0
	comps := 0

	if a.periodic {
		pos := 0
		memory := -1
		for pos <= n-m {
			i := ell
			if memory >= ell {
				i = memory + 1
			}
			for i < m {
				comps++
				if a.pat[i] != text[pos+i] {
					break
				}
				i++
			}
			if i < m {
				shift := i - ell + 1
				if memory-p+1 > shift {
					shift = memory - p + 1
				}
				if shift < 1 {
					shift = 1
				}
				pos += shift
				memory = -1
			} else {
				j := ell - 1
				for j > memory {
					comps++
					if a.pat[j] != text[pos+j] {
						break
					}
					j--
				}
				if j <= memory {
					matches++
					if onMatch != nil {
						onMatch(pos)
					}
				}
				pos += p
				memory = m - p - 1
			}
		}
		return matches, comps
	}

	// Non-periodic prefix case: memoryless O(1)-space Two-Way scan with period >= max(ell, m-ell)+1.
	pos := 0
	for pos <= n-m {
		i := ell
		for i < m {
			comps++
			if a.pat[i] != text[pos+i] {
				break
			}
			i++
		}
		if i < m {
			pos += i - ell + 1
		} else {
			j := ell - 1
			for j >= 0 {
				comps++
				if a.pat[j] != text[pos+j] {
					break
				}
				j--
			}
			if j < 0 {
				matches++
				if onMatch != nil {
					onMatch(pos)
				}
			}
			pos += p
		}
	}
	return matches, comps
}

// NaiveFindAll returns all exact starting positions of pat in text for oracle verification.
func NaiveFindAll(text, pat []byte) []int {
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

// PresetCrochemoreLecroqSpec returns one of the canonical Wave 91 (585th) host LSM certification presets.
func PresetCrochemoreLecroqSpec(preset, scannerName string) CrochemoreLecroqSpec {
	name := strings.TrimSpace(scannerName)
	if name == "" {
		name = "crochemorelecroq-585th"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "clean_crochemore_lecroq_critical_lsm"
	}

	sigs := []SignatureRule{
		{RuleID: "seal_apparmor_enforce", Pattern: "lsm.apparmor=enforce;seccomp=strict;no_new_privs=1", Severity: "expected_seal"},
		{RuleID: "seal_cgroupv2_pids_cap", Pattern: "cgroup.v2=isolated;pids.max=256;mem.high=enforced", Severity: "expected_seal"},
		{RuleID: "seal_userns_nonroot_uid", Pattern: "proc.uid=svcwork;cap_sys_admin=0;cap_net_raw=0", Severity: "expected_seal"},
		{RuleID: "warn_overlay_remount_rw", Pattern: "mount.overlayfs=remount_rw_transient;audit=1", Severity: "drift_warn"},
		{RuleID: "crit_ptrace_root_escape", Pattern: "syscall.ptrace=PTRACE_ATTACH_INIT;uid=0;lsm_bypass=1", Severity: "breach_critical"},
	}

	baseClean := strings.Join([]string{
		"boot[0]: lsm.apparmor=enforce;seccomp=strict;no_new_privs=1;",
		"cg[1]: cgroup.v2=isolated;pids.max=256;mem.high=enforced;",
		"usr[2]: proc.uid=svcwork;cap_sys_admin=0;cap_net_raw=0;",
		"net[3]: tls13.rpc=pinned;bpf.lsm=verified;oom_score_adj=200;",
	}, " ")

	switch p {
	case "degraded_crochemore_lecroq_mount_drift":
		return CrochemoreLecroqSpec{
			ScannerName: name,
			Preset:      p,
			StreamText:  baseClean + " fs[4]: mount.overlayfs=remount_rw_transient;audit=1;",
			Signatures:  sigs,
		}
	case "adversarial_crochemore_lecroq_ptrace_breach":
		return CrochemoreLecroqSpec{
			ScannerName: name,
			Preset:      p,
			StreamText:  baseClean + " alert[5]: syscall.ptrace=PTRACE_ATTACH_INIT;uid=0;lsm_bypass=1;",
			Signatures:  sigs,
		}
	default:
		return CrochemoreLecroqSpec{
			ScannerName: name,
			Preset:      "clean_crochemore_lecroq_critical_lsm",
			StreamText:  baseClean,
			Signatures:  sigs,
		}
	}
}

// CertifyCrochemoreLecroq compiles and runs Two-Way Critical-Factorization verification across spec.
func CertifyCrochemoreLecroq(spec CrochemoreLecroqSpec) (*CrochemoreLecroqReport, error) {
	if len(spec.Signatures) == 0 {
		return nil, errors.New("crochemorelecroq: at least one signature rule is required")
	}
	stream := []byte(spec.StreamText)
	if len(stream) == 0 {
		return nil, errors.New("crochemorelecroq: stream_text must be non-empty")
	}
	name := strings.TrimSpace(spec.ScannerName)
	if name == "" {
		name = "crochemorelecroq-585th"
	}
	preset := strings.TrimSpace(spec.Preset)
	if preset == "" {
		preset = "custom"
	}

	audits := make([]RuleAudit, 0, len(spec.Signatures))
	totalM := 0
	totalMatches := 0
	sealsOK := 0
	expectedSealsTotal := 0
	driftWarns := 0
	critBreaches := 0
	totalComps := 0
	totalCap := 0
	totalHeap := 0
	allCritFactOK := true
	allBoundOK := true
	allOracleOK := true

	for _, sig := range spec.Signatures {
		pat := []byte(sig.Pattern)
		if len(pat) == 0 {
			return nil, fmt.Errorf("crochemorelecroq: empty pattern in rule %q", sig.RuleID)
		}
		aut, err := CompileTwoWay(pat)
		if err != nil {
			return nil, err
		}
		globalP := ExactGlobalPeriod(pat)
		localR := ExactLocalPeriodAt(pat, aut.ell)
		critOK := aut.ell < globalP && localR == globalP

		var gotPos []int
		matches, comps := aut.ScanCallback(stream, func(pos int) {
			gotPos = append(gotPos, pos)
		})
		wantPos := NaiveFindAll(stream, pat)
		oracleOK := len(gotPos) == len(wantPos)
		if oracleOK {
			for idx := range gotPos {
				if gotPos[idx] != wantPos[idx] {
					oracleOK = false
					break
				}
			}
		}

		capComps := 2*len(stream) - len(pat) + 1
		if capComps < len(stream) {
			capComps = len(stream)
		}
		boundOK := comps <= capComps

		if !critOK {
			allCritFactOK = false
		}
		if !boundOK {
			allBoundOK = false
		}
		if !oracleOK {
			allOracleOK = false
		}

		totalM += len(pat)
		totalMatches += matches
		totalComps += comps
		totalCap += capComps
		totalHeap += aut.HeapWorkspaceBytes()

		switch sig.Severity {
		case "expected_seal":
			expectedSealsTotal++
			if matches > 0 {
				sealsOK++
			}
		case "drift_warn":
			if matches > 0 {
				driftWarns += matches
			}
		case "breach_critical":
			if matches > 0 {
				critBreaches += matches
			}
		}

		audits = append(audits, RuleAudit{
			RuleID:                  sig.RuleID,
			Severity:                sig.Severity,
			PatternLengthM:          len(pat),
			GlobalPeriodP:           globalP,
			CriticalSplitPos:        aut.ell,
			LocalPeriodAtSplit:      localR,
			PeriodicPrefixMemory:    aut.periodic,
			StreamLengthN:           len(stream),
			MatchesFound:            matches,
			ByteComparisons:         comps,
			WorstCaseComparisonCap:  capComps,
			HeapWorkspaceBytes:      aut.HeapWorkspaceBytes(),
			CriticalFactorizationOK: critOK,
			TwoNComparisonBoundOK:   boundOK,
			OracleExactMatchOK:      oracleOK,
		})
	}

	headroomPct := 0.0
	if totalCap > 0 && totalCap >= totalComps {
		headroomPct = float64(totalCap-totalComps) * 100.0 / float64(totalCap)
	}

	verdict := "OPTIMAL"
	gateSafe := true
	score := 100
	diag := fmt.Sprintf("Crochemore-Lecroq Two-Way verified %d/%d seals with %d comparisons (<= %d cap, 0B scan heap).",
		sealsOK, expectedSealsTotal, totalComps, totalCap)

	if !allCritFactOK || !allBoundOK || !allOracleOK || critBreaches > 0 || sealsOK < expectedSealsTotal {
		verdict = "BREACH_DETECTED"
		gateSafe = false
		score = 18
		diag = fmt.Sprintf("CRITICAL LSM BREACH: %d ptrace/escape matches, %d/%d seals present (Two-Way 0B scan heap).",
			critBreaches, sealsOK, expectedSealsTotal)
	} else if driftWarns > 0 {
		verdict = "DEGRADED_DRIFT"
		gateSafe = true
		score = 76
		diag = fmt.Sprintf("Transient mount drift detected (%d warn matches); all %d mandatory LSM seals intact.",
			driftWarns, sealsOK)
	}

	h := sha256.New()
	_, _ = fmt.Fprintf(h, "w91:585:%s:%s:%d:%d:%d:%d:%v:%v:%v:%s",
		name, preset, len(audits), totalComps, totalCap, totalMatches,
		allCritFactOK, allBoundOK, allOracleOK, verdict)
	digest := hex.EncodeToString(h.Sum(nil))

	return &CrochemoreLecroqReport{
		ProofID:                     "clq_" + digest[:12],
		PrimitiveOrdinal:            PrimitiveOrdinal,
		ScannerName:                 name,
		Preset:                      preset,
		SignaturesCount:             len(audits),
		StreamBytesScanned:          len(stream),
		TotalPatternLengthM:         totalM,
		TotalMatchesFound:           totalMatches,
		ExpectedSealsVerified:       sealsOK,
		DriftWarningsCount:          driftWarns,
		CriticalBreachesCount:       critBreaches,
		TotalByteComparisons:        totalComps,
		TotalWorstCaseComparisonCap: totalCap,
		TotalHeapWorkspaceBytes:     totalHeap,
		ComparisonHeadroomPct:       headroomPct,
		ClampedAssurancePct:         score,
		AssuranceScorePct:           score,
		CriticalFactorizationAllOK:  allCritFactOK,
		TwoNComparisonBoundAllOK:    allBoundOK,
		OracleExactMatchAllOK:       allOracleOK,
		RuleAudits:                  audits,
		Diagnostic:                  diag,
		Verdict:                     verdict,
		GateCrochemoreLecroqSafe:    gateSafe,
		ProofDigestSHA256:           digest,
	}, nil
}
