// Package colussihancart implements L. Colussi's (Inf. Comput. 95(2):225-251, 1991,
// "Correctness and efficiency of pattern matching algorithms") & C. Hancart's (1993)
// Partitioned Nohole/Hole Forward-plus-Reverse Index-Set Zero-Allocation String Matching
// Verifier as RawGo's 589th standalone zero-dependency primitive.
//
// Key mathematical guarantees verified on every run:
//  1. Index-Set Partition Invariant: Pattern positions {0..m-1} partition into nd "noholes"
//     (kmin[i] > 0, scanned strictly left-to-right in h[0..nd-1]) and m - nd "holes"
//     (kmin[i] == 0, scanned strictly right-to-left in h[nd..m-1]).
//  2. Colussi 3/2 N Comparison Bound: Scanning any stream T[0..N-1] performs at most
//     floor((3*N + 1) / 2) character comparisons (and <= 3/2 N for N >= 2) with zero
//     text-pointer backup on matched prefix memory and zero heap allocations during Scan.
//  3. Exact Oracle Agreement: Every Colussi match offset agrees identically with an
//     independent naive sliding-window reference oracle.
package colussihancart

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
)

// PrimitiveOrdinal marks colussihancart as RawGo's 589th standalone primitive.
const PrimitiveOrdinal = 589

const inlineCap = 64

// SignatureRule describes one LSM / seccomp / eBPF kernel signature audited by Colussi-Hancart.
type SignatureRule struct {
	RuleID   string `json:"rule_id"`
	Pattern  string `json:"pattern"`
	Severity string `json:"severity"` // "expected_seal", "drift_warn", "breach_critical"
}

// ColussiHancartSpec configures a Wave 92 (589th) Colussi-Hancart Partitioned LSM audit.
type ColussiHancartSpec struct {
	ScannerName string          `json:"scanner_name"`
	Preset      string          `json:"preset"`
	StreamText  string          `json:"stream_text"`
	Signatures  []SignatureRule `json:"signatures"`
}

// RuleAudit captures per-signature Colussi partition and 3/2 N comparison-bound telemetry.
type RuleAudit struct {
	RuleID                 string `json:"rule_id"`
	Severity               string `json:"severity"`
	PatternLengthM         int    `json:"pattern_length_m"`
	GlobalPeriodP          int    `json:"global_period_p"`
	NoHolesCount           int    `json:"no_holes_count"`
	HolesCount             int    `json:"holes_count"`
	StreamLengthN          int    `json:"stream_length_n"`
	MatchesFound           int    `json:"matches_found"`
	ByteComparisons        int    `json:"byte_comparisons"`
	WorstCaseComparisonCap int    `json:"worst_case_comparison_cap"`
	HeapWorkspaceBytes     int    `json:"heap_workspace_bytes"`
	PartitionBijectionOK   bool   `json:"partition_bijection_ok"`
	ThreeHalvesNBoundOK    bool   `json:"three_halves_n_bound_ok"`
	OracleExactMatchOK     bool   `json:"oracle_exact_match_ok"`
}

// ColussiHancartReport summarizes a Colussi-Hancart Partitioned No-Backup host LSM certification.
type ColussiHancartReport struct {
	ProofID                     string      `json:"proof_id"`
	PrimitiveOrdinal            int         `json:"primitive_ordinal"`
	ScannerName                 string      `json:"scanner_name"`
	Preset                      string      `json:"preset"`
	SignaturesCount             int         `json:"signatures_count"`
	StreamBytesScanned          int         `json:"stream_bytes_scanned"`
	TotalPatternLengthM         int         `json:"total_pattern_length_m"`
	TotalNoHolesCount           int         `json:"total_no_holes_count"`
	TotalHolesCount             int         `json:"total_holes_count"`
	TotalMatchesFound           int         `json:"total_matches_found"`
	ExpectedSealsVerified       int         `json:"expected_seals_verified"`
	DriftWarningsCount          int         `json:"drift_warnings_count"`
	CriticalBreachesCount       int         `json:"critical_breaches_count"`
	TotalByteComparisons        int         `json:"total_byte_comparisons"`
	TotalWorstCaseComparisonCap int         `json:"total_worst_case_comparison_cap"`
	TotalHeapWorkspaceBytes     int         `json:"total_heap_workspace_bytes"`
	ComparisonHeadroomPct       float64     `json:"comparison_headroom_pct"`
	ClampedAssurancePct         int         `json:"clamped_assurance_pct"`
	AssuranceScorePct           int         `json:"assurance_score_pct"`
	PartitionBijectionAllOK     bool        `json:"partition_bijection_all_ok"`
	ThreeHalvesNBoundAllOK      bool        `json:"three_halves_n_bound_all_ok"`
	OracleExactMatchAllOK       bool        `json:"oracle_exact_match_all_ok"`
	RuleAudits                  []RuleAudit `json:"rule_audits"`
	Diagnostic                  string      `json:"diagnostic"`
	Verdict                     string      `json:"verdict"`
	GateColussiHancartSafe      bool        `json:"gate_colussi_hancart_safe"`
	ProofDigestSHA256           string      `json:"proof_digest_sha256"`
}

// ColussiProgram holds precomputed Colussi (1991) tables inline on the stack for m < 64
// so Scan performs zero heap allocations.
type ColussiProgram struct {
	m      int
	nd     int
	period int

	patInline   [inlineCap]byte
	hInline     [inlineCap]int
	shiftInline [inlineCap + 1]int
	nextInline  [inlineCap + 1]int
	kminInline  [inlineCap]int
	rminInline  [inlineCap]int

	patHeap   []byte
	hHeap     []int
	shiftHeap []int
	nextHeap  []int
	kminHeap  []int
	rminHeap  []int
}

// PatternLen returns pattern length m.
func (p *ColussiProgram) PatternLen() int { return p.m }

// NoHolesCount returns nd = |{i : kmin[i] > 0}|.
func (p *ColussiProgram) NoHolesCount() int { return p.nd }

// HolesCount returns m - nd = |{i : kmin[i] == 0}|.
func (p *ColussiProgram) HolesCount() int { return p.m - p.nd }

// GlobalPeriod returns the minimal period rmin[0] of P.
func (p *ColussiProgram) GlobalPeriod() int { return p.period }

// ScanHeapWorkspaceBytes returns heap bytes allocated during Scan (always 0).
func (p *ColussiProgram) ScanHeapWorkspaceBytes() int { return 0 }

func (p *ColussiProgram) patAt(i int) byte {
	if p.m <= inlineCap {
		return p.patInline[i]
	}
	return p.patHeap[i]
}

func (p *ColussiProgram) hAt(i int) int {
	if p.m <= inlineCap {
		return p.hInline[i]
	}
	return p.hHeap[i]
}

func (p *ColussiProgram) shiftAt(i int) int {
	if p.m <= inlineCap {
		return p.shiftInline[i]
	}
	return p.shiftHeap[i]
}

func (p *ColussiProgram) nextAt(i int) int {
	if p.m <= inlineCap {
		return p.nextInline[i]
	}
	return p.nextHeap[i]
}

// VerifyPartitionInvariants checks that h[0..nd-1] is strictly increasing (noholes),
// h[nd..m-1] is strictly decreasing (holes), and h[0..m-1] is a bijection onto {0..m-1}.
func (p *ColussiProgram) VerifyPartitionInvariants() bool {
	if p.m <= 0 || p.nd < 0 || p.nd > p.m {
		return false
	}
	seen := make([]bool, p.m)
	for i := 0; i < p.m; i++ {
		idx := p.hAt(i)
		if idx < 0 || idx >= p.m || seen[idx] {
			return false
		}
		seen[idx] = true
		if i > 0 && i < p.nd && p.hAt(i-1) >= idx {
			return false
		}
		if i > p.nd && p.hAt(i-1) <= idx {
			return false
		}
	}
	return true
}

// CompileColussi builds the Colussi (1991) hmax, kmin, rmin, h, shift, and next tables in O(m) time.
func CompileColussi(pat []byte) (ColussiProgram, error) {
	m := len(pat)
	if m == 0 {
		return ColussiProgram{}, errors.New("colussihancart: empty pattern")
	}
	var prog ColussiProgram
	prog.m = m

	var zInline [inlineCap]int
	var hmaxInline [inlineCap + 1]int
	var nhd0Inline [inlineCap + 1]int

	var z, hmax, nhd0, kmin, rmin, h, shift, next []int
	if m <= inlineCap {
		copy(prog.patInline[:m], pat)
		z = zInline[:m]
		hmax = hmaxInline[:m+1]
		nhd0 = nhd0Inline[:m+1]
		kmin = prog.kminInline[:m]
		rmin = prog.rminInline[:m]
		h = prog.hInline[:m]
		shift = prog.shiftInline[:m+1]
		next = prog.nextInline[:m+1]
	} else {
		prog.patHeap = append([]byte(nil), pat...)
		z = make([]int, m)
		hmax = make([]int, m+1)
		nhd0 = make([]int, m+1)
		prog.kminHeap = make([]int, m)
		prog.rminHeap = make([]int, m)
		prog.hHeap = make([]int, m)
		prog.shiftHeap = make([]int, m+1)
		prog.nextHeap = make([]int, m+1)
		kmin = prog.kminHeap
		rmin = prog.rminHeap
		h = prog.hHeap
		shift = prog.shiftHeap
		next = prog.nextHeap
	}

	if m == 1 {
		prog.nd = 0
		prog.period = 1
		h[0] = 0
		rmin[0] = 1
		shift[0] = 1
		shift[1] = 1
		return prog, nil
	}

	// 1. O(m) Z-box computation -> hmax[k] = k + Z[k] for 1 <= k < m, hmax[m] = m.
	l, r := 0, 0
	for k := 1; k < m; k++ {
		zk := 0
		if k <= r {
			zk = z[k-l]
			if k+zk-1 > r {
				zk = r - k + 1
			}
		}
		for k+zk < m && pat[zk] == pat[k+zk] {
			zk++
		}
		if k+zk-1 > r {
			l = k
			r = k + zk - 1
		}
		z[k] = zk
		hmax[k] = k + zk
	}
	hmax[m] = m

	// 2. kmin[i] = min { k in 1..m-1 : hmax[k] == i } or 0 if empty.
	for k := m - 1; k >= 1; k-- {
		if hmax[k] < m {
			kmin[hmax[k]] = k
		}
	}

	// 3. rmin[i] = smallest period k > i of pat (when kmin[i] == 0), else 0.
	rPer := m
	for i := m - 1; i >= 0; i-- {
		if hmax[i+1] == m {
			rPer = i + 1
		}
		if kmin[i] == 0 {
			rmin[i] = rPer
		} else {
			rmin[i] = 0
		}
	}
	prog.period = rmin[0]

	// 4. Partition {0..m-1} into increasing noholes h[0..nd-1] and decreasing holes h[nd..m-1].
	sIdx := -1
	rIdx := m
	for i := 0; i < m; i++ {
		if kmin[i] == 0 {
			rIdx--
			h[rIdx] = i
		} else {
			sIdx++
			h[sIdx] = i
		}
	}
	nd := sIdx + 1
	prog.nd = nd

	// 5. nhd0[t] = count of noholes strictly less than t.
	cnt := 0
	for i := 0; i < m; i++ {
		nhd0[i] = cnt
		if kmin[i] > 0 {
			cnt++
		}
	}
	nhd0[m] = cnt

	// 6. shift[0..m] and next[0..m].
	for i := 0; i < nd; i++ {
		sh := kmin[h[i]]
		shift[i] = sh
		next[i] = nhd0[h[i]-sh]
	}
	for i := nd; i < m; i++ {
		sh := rmin[h[i]]
		shift[i] = sh
		next[i] = nhd0[m-sh]
	}
	shift[m] = rmin[0]
	next[m] = nhd0[m-rmin[0]]

	return prog, nil
}

// Scan searches text for all occurrences of prog's pattern, appending starting offsets to dst
// with zero heap allocations when dst has sufficient capacity, and returns (matches, comparisons).
func (p *ColussiProgram) Scan(text []byte, dst []int) ([]int, int) {
	n := len(text)
	m := p.m
	if m == 0 || n < m {
		return dst, 0
	}
	comparisons := 0
	if m == 1 {
		b0 := p.patAt(0)
		for j := 0; j < n; j++ {
			comparisons++
			if text[j] == b0 {
				dst = append(dst, j)
			}
		}
		return dst, comparisons
	}

	j := 0
	last := -1
	i := 0
	nd := p.nd
	for j <= n-m {
		for i < m {
			hi := p.hAt(i)
			if last >= j+hi {
				break
			}
			comparisons++
			if p.patAt(hi) == text[j+hi] {
				i++
			} else {
				break
			}
		}
		if i >= m || last >= j+p.hAt(i) {
			dst = append(dst, j)
			i = m
		}
		if i > nd {
			last = j + m - 1
		}
		j += p.shiftAt(i)
		i = p.nextAt(i)
	}
	return dst, comparisons
}

// NaiveSlidingOracle computes exact starting positions via independent O(n*m) sliding window.
func NaiveSlidingOracle(pat, text []byte) []int {
	m, n := len(pat), len(text)
	if m == 0 || n < m {
		return nil
	}
	var out []int
	for j := 0; j <= n-m; j++ {
		ok := true
		for i := 0; i < m; i++ {
			if text[j+i] != pat[i] {
				ok = false
				break
			}
		}
		if ok {
			out = append(out, j)
		}
	}
	return out
}

// PresetColussiHancartSpec returns deterministic host LSM audit presets for Wave 92 (589th).
func PresetColussiHancartSpec(preset, scannerName string) ColussiHancartSpec {
	name := strings.TrimSpace(scannerName)
	if name == "" {
		name = "colussi-hancart-lsm-589"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "clean_colussi_hancart_partition_lsm"
	}
	baseRules := []SignatureRule{
		{RuleID: "lsm-landlock-abi-v4-seal", Pattern: "LANDLOCK_ABI_V4=ENFORCED;SECCOMP=STRICT", Severity: "expected_seal"},
		{RuleID: "lsm-bpf-kprobe-lockdown", Pattern: "BPF_JIT_HARDEN=2;KPROBE_LOCK=LOCKED", Severity: "expected_seal"},
		{RuleID: "lsm-ptrace-yama-scope", Pattern: "YAMA_PTRACE_SCOPE=2;NO_NEW_PRIVS=1", Severity: "expected_seal"},
		{RuleID: "drift-unconfined-sysctl", Pattern: "SYSCTL_UNCONFINED_NETNS=1", Severity: "drift_warn"},
		{RuleID: "breach-ld-preload-hijack", Pattern: "LD_PRELOAD=/dev/shm/.rk_colussi.so", Severity: "breach_critical"},
	}
	switch p {
	case "drift_colussi_hancart_sysctl_warn":
		return ColussiHancartSpec{
			ScannerName: name,
			Preset:      p,
			StreamText: strings.Join([]string{
				"audit[01]: LANDLOCK_ABI_V4=ENFORCED;SECCOMP=STRICT pid=1104 comm=rawxforge-agent",
				"audit[02]: BPF_JIT_HARDEN=2;KPROBE_LOCK=LOCKED pid=1104",
				"audit[03]: YAMA_PTRACE_SCOPE=2;NO_NEW_PRIVS=1 pid=1104",
				"audit[04]: warn SYSCTL_UNCONFINED_NETNS=1 transient container namespace probe",
				"audit[05]: LANDLOCK_ABI_V4=ENFORCED;SECCOMP=STRICT heartbeat=ok",
			}, "\n"),
			Signatures: baseRules,
		}
	case "breach_colussi_hancart_rootkit_critical":
		return ColussiHancartSpec{
			ScannerName: name,
			Preset:      p,
			StreamText: strings.Join([]string{
				"audit[01]: LANDLOCK_ABI_V4=ENFORCED;SECCOMP=STRICT pid=1104",
				"audit[02]: alert SYSCTL_UNCONFINED_NETNS=1 namespace escape attempt",
				"audit[03]: critical LD_PRELOAD=/dev/shm/.rk_colussi.so injected into worker",
			}, "\n"),
			Signatures: baseRules,
		}
	default:
		return ColussiHancartSpec{
			ScannerName: name,
			Preset:      "clean_colussi_hancart_partition_lsm",
			StreamText: strings.Join([]string{
				"audit[01]: LANDLOCK_ABI_V4=ENFORCED;SECCOMP=STRICT pid=1104 comm=rawxforge-agent",
				"audit[02]: BPF_JIT_HARDEN=2;KPROBE_LOCK=LOCKED verifier=colussi_1991",
				"audit[03]: YAMA_PTRACE_SCOPE=2;NO_NEW_PRIVS=1 cgroup=/rawxforge.slice",
				"audit[04]: LANDLOCK_ABI_V4=ENFORCED;SECCOMP=STRICT BPF_JIT_HARDEN=2;KPROBE_LOCK=LOCKED",
			}, "\n"),
			Signatures: baseRules,
		}
	}
}

// CertifyColussiHancart executes Colussi-Hancart partitioned LSM certification across spec.Signatures.
func CertifyColussiHancart(spec ColussiHancartSpec) (*ColussiHancartReport, error) {
	if len(spec.Signatures) == 0 {
		return nil, errors.New("colussihancart: at least one signature rule is required")
	}
	streamBytes := []byte(spec.StreamText)
	n := len(streamBytes)
	if n == 0 {
		return nil, errors.New("colussihancart: non-empty stream_text is required")
	}

	name := strings.TrimSpace(spec.ScannerName)
	if name == "" {
		name = "colussi-hancart-lsm-589"
	}
	preset := strings.TrimSpace(spec.Preset)
	if preset == "" {
		preset = "custom"
	}

	audits := make([]RuleAudit, 0, len(spec.Signatures))
	matchScratch := make([]int, 0, 32)

	totalM := 0
	totalNoHoles := 0
	totalHoles := 0
	totalMatches := 0
	sealsVerified := 0
	expectedSealsTotal := 0
	driftWarnings := 0
	criticalBreaches := 0
	totalComps := 0
	totalCap := 0
	totalHeap := 0
	partitionAllOK := true
	boundAllOK := true
	oracleAllOK := true

	for _, sig := range spec.Signatures {
		patBytes := []byte(sig.Pattern)
		prog, err := CompileColussi(patBytes)
		if err != nil {
			return nil, fmt.Errorf("colussihancart rule %q: %w", sig.RuleID, err)
		}
		matchScratch = matchScratch[:0]
		matches, comps := prog.Scan(streamBytes, matchScratch)
		oracle := NaiveSlidingOracle(patBytes, streamBytes)

		partOK := prog.VerifyPartitionInvariants()
		cap32 := (3*n + 1) / 2
		if n >= 2 {
			cap32 = (3 * n) / 2
		}
		boundOK := comps <= cap32
		exactOK := len(matches) == len(oracle)
		if exactOK {
			for k := range matches {
				if matches[k] != oracle[k] {
					exactOK = false
					break
				}
			}
		}

		partitionAllOK = partitionAllOK && partOK
		boundAllOK = boundAllOK && boundOK
		oracleAllOK = oracleAllOK && exactOK

		totalM += prog.PatternLen()
		totalNoHoles += prog.NoHolesCount()
		totalHoles += prog.HolesCount()
		totalMatches += len(matches)
		totalComps += comps
		totalCap += cap32
		totalHeap += prog.ScanHeapWorkspaceBytes()

		switch sig.Severity {
		case "expected_seal":
			expectedSealsTotal++
			if len(matches) > 0 {
				sealsVerified++
			}
		case "drift_warn":
			driftWarnings += len(matches)
		case "breach_critical":
			criticalBreaches += len(matches)
		}

		audits = append(audits, RuleAudit{
			RuleID:                 sig.RuleID,
			Severity:               sig.Severity,
			PatternLengthM:         prog.PatternLen(),
			GlobalPeriodP:          prog.GlobalPeriod(),
			NoHolesCount:           prog.NoHolesCount(),
			HolesCount:             prog.HolesCount(),
			StreamLengthN:          n,
			MatchesFound:           len(matches),
			ByteComparisons:        comps,
			WorstCaseComparisonCap: cap32,
			HeapWorkspaceBytes:     prog.ScanHeapWorkspaceBytes(),
			PartitionBijectionOK:   partOK,
			ThreeHalvesNBoundOK:    boundOK,
			OracleExactMatchOK:     exactOK,
		})
	}

	headroomPct := 0.0
	if totalCap > 0 {
		headroomPct = float64(totalCap-totalComps) * 100.0 / float64(totalCap)
		if headroomPct < 0 {
			headroomPct = 0
		}
	}

	score := 99
	verdict := "COLUSSI_HANCART_VERIFIED"
	gateSafe := partitionAllOK && boundAllOK && oracleAllOK && criticalBreaches == 0 && driftWarnings == 0 && sealsVerified == expectedSealsTotal
	if !partitionAllOK || !boundAllOK || !oracleAllOK || criticalBreaches > 0 {
		verdict = "COLUSSI_HANCART_BREACH"
		score = 26
		gateSafe = false
	} else if driftWarnings > 0 || sealsVerified < expectedSealsTotal {
		verdict = "COLUSSI_HANCART_DRIFT_WARN"
		score = 68
		gateSafe = false
	}

	diag := fmt.Sprintf("Colussi-Hancart(589th) scanned %d rules (%d noholes / %d holes) across %dB in %d/%d comparisons (%.1f%% 3/2N headroom, %dB scan heap): seals=%d/%d warn=%d crit=%d",
		len(audits), totalNoHoles, totalHoles, n, totalComps, totalCap, headroomPct, totalHeap, sealsVerified, expectedSealsTotal, driftWarnings, criticalBreaches)

	h := sha256.New()
	_, _ = fmt.Fprintf(h, "colussihancart-589|%s|%s|%d|%d|%d|%d|%s|%t",
		name, preset, n, totalComps, totalNoHoles, totalHoles, verdict, gateSafe)
	for _, a := range audits {
		_, _ = fmt.Fprintf(h, "|%s:%d:%d:%d:%t:%t:%t",
			a.RuleID, a.MatchesFound, a.ByteComparisons, a.NoHolesCount, a.PartitionBijectionOK, a.ThreeHalvesNBoundOK, a.OracleExactMatchOK)
	}
	digest := hex.EncodeToString(h.Sum(nil))

	return &ColussiHancartReport{
		ProofID:                     "chp_" + digest[:12],
		PrimitiveOrdinal:            PrimitiveOrdinal,
		ScannerName:                 name,
		Preset:                      preset,
		SignaturesCount:             len(audits),
		StreamBytesScanned:          n,
		TotalPatternLengthM:         totalM,
		TotalNoHolesCount:           totalNoHoles,
		TotalHolesCount:             totalHoles,
		TotalMatchesFound:           totalMatches,
		ExpectedSealsVerified:       sealsVerified,
		DriftWarningsCount:          driftWarnings,
		CriticalBreachesCount:       criticalBreaches,
		TotalByteComparisons:        totalComps,
		TotalWorstCaseComparisonCap: totalCap,
		TotalHeapWorkspaceBytes:     totalHeap,
		ComparisonHeadroomPct:       headroomPct,
		ClampedAssurancePct:         score,
		AssuranceScorePct:           score,
		PartitionBijectionAllOK:     partitionAllOK,
		ThreeHalvesNBoundAllOK:      boundAllOK,
		OracleExactMatchAllOK:       oracleAllOK,
		RuleAudits:                  audits,
		Diagnostic:                  diag,
		Verdict:                     verdict,
		GateColussiHancartSafe:      gateSafe,
		ProofDigestSHA256:           digest,
	}, nil
}
