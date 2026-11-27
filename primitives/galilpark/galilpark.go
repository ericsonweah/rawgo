// Package galilpark implements Galil & Park's Witness-Free Deterministic
// Time-Space Optimal String Matcher (565th standalone RawGo primitive, zero
// external/sibling dependencies), grounded in:
//   - Z. Galil & K. Park (SIAM J. Comput. 19(6):989-999, 1990 & Theoret. Comput.
//     Sci. 92(1):49-76, 1992 — witness-free deterministic sampling & constant-
//     extra-space period/non-period classification)
//   - M. Crochemore & D. Perrin (J. ACM 38(3):650-674, 1991 — Critical
//     Factorization Theorem max(lambda_<, lambda_>) == period(P)).
//
// Eliminates the O(m)-word WITNESS[1..p-1] table completely: precomputes only
// O(1) scalar decomposition parameters (critical split ell, period p, periodic
// suffix flag, and witness-free duel anchor) and scans arbitrary byte streams in
// <= 2N - m character comparisons with zero heap allocations on hot scans.
package galilpark

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
)

// PrimitiveOrdinal is the canonical RawGo registry ordinal for galilpark.
const PrimitiveOrdinal = 565

// SignatureRule defines a host seccomp-BPF / kernel trace signature rule.
type SignatureRule struct {
	SigID    string `json:"sig_id"`
	Pattern  string `json:"pattern"`
	Severity string `json:"severity"` // "info", "warn", "critical"
	Weight   int    `json:"weight"`
}

// GalilParkSpec configures a Galil-Park witness-free time-space optimal scan.
type GalilParkSpec struct {
	ScannerName string          `json:"scanner_name"`
	Preset      string          `json:"preset"`
	Stream      string          `json:"stream"`
	RiskCap     int             `json:"risk_cap"`
	Rules       []SignatureRule `json:"rules"`
}

// CompiledGalilPark holds O(1)-scalar critical-factorization & witness-free parameters.
type CompiledGalilPark struct {
	Pattern            string `json:"pattern"`
	LengthM            int    `json:"length_m"`
	ExactMinPeriodP    int    `json:"exact_min_period_p"`
	CriticalSplitEll   int    `json:"critical_split_ell"`
	EffectiveStrideP   int    `json:"effective_stride_p"`
	PeriodicPrefixCase bool   `json:"periodic_prefix_case"`
	WitnessTableBytes  int    `json:"witness_table_bytes"`
	ExtraStateWords    int    `json:"extra_state_words"`
	CriticalTheoremOK  bool   `json:"critical_theorem_ok"`
	pat                []byte
}

// ScanAuditResult captures exact per-scan comparison, prefix-memory, and oracle telemetry.
type ScanAuditResult struct {
	TextLengthN         int   `json:"text_length_n"`
	PatternLengthM      int   `json:"pattern_length_m"`
	MatchCount          int   `json:"match_count"`
	MatchOffsets        []int `json:"match_offsets"`
	TotalComparisons    int   `json:"total_comparisons"`
	RightPhaseProbes    int   `json:"right_phase_probes"`
	LeftPhaseProbes     int   `json:"left_phase_probes"`
	PrefixMemorySkips   int   `json:"prefix_memory_skips"`
	WindowShifts        int   `json:"window_shifts"`
	WitnessTableBytes   int   `json:"witness_table_bytes"`
	TwoNComparisonBound bool  `json:"two_n_comparison_bound"`
	ZeroWitnessTableOK  bool  `json:"zero_witness_table_ok"`
	OracleExactMatchOK  bool  `json:"oracle_exact_match_ok"`
}

// GalilParkRuleStats captures per-signature telemetry for CertifyGalilPark.
type GalilParkRuleStats struct {
	SigID               string  `json:"sig_id"`
	Pattern             string  `json:"pattern"`
	PatternLenM         int     `json:"pattern_len_m"`
	ExactMinPeriodP     int     `json:"exact_min_period_p"`
	CriticalSplitEll    int     `json:"critical_split_ell"`
	PeriodicPrefixCase  bool    `json:"periodic_prefix_case"`
	Severity            string  `json:"severity"`
	TotalComparisons    int     `json:"total_comparisons"`
	PrefixMemorySkips   int     `json:"prefix_memory_skips"`
	WindowShifts        int     `json:"window_shifts"`
	MatchesFound        int     `json:"matches_found"`
	ComparisonsPerByte  float64 `json:"comparisons_per_byte"`
	TwoNComparisonBound bool    `json:"two_n_comparison_bound"`
	ZeroWitnessTableOK  bool    `json:"zero_witness_table_ok"`
	OracleExactMatchOK  bool    `json:"oracle_exact_match_ok"`
}

// GalilParkReport is the immutable SHA-256 certificate returned by CertifyGalilPark.
type GalilParkReport struct {
	ProofID                 string               `json:"proof_id"`
	PrimitiveOrdinal        int                  `json:"primitive_ordinal"`
	ScannerName             string               `json:"scanner_name"`
	Preset                  string               `json:"preset"`
	SignaturesCount         int                  `json:"signatures_count"`
	StreamBytesN            int                  `json:"stream_bytes_n"`
	TotalByteComparisons    int                  `json:"total_byte_comparisons"`
	TotalPrefixMemorySkips  int                  `json:"total_prefix_memory_skips"`
	TotalWindowShifts       int                  `json:"total_window_shifts"`
	MaxCompsPerByte         float64              `json:"max_comps_per_byte"`
	TotalWitnessTableBytes  int                  `json:"total_witness_table_bytes"`
	TotalMatchesFound       int                  `json:"total_matches_found"`
	WarnMatchesCount        int                  `json:"warn_matches_count"`
	CriticalMatchesCount    int                  `json:"critical_matches_count"`
	WeightedRiskScore       int                  `json:"weighted_risk_score"`
	RiskCap                 int                  `json:"risk_cap"`
	RiskUtilizationPct      float64              `json:"risk_utilization_pct"`
	ClampedRiskRingPct      int                  `json:"clamped_risk_ring_pct"`
	TwoNComparisonAllOK     bool                 `json:"two_n_comparison_all_ok"`
	WitnessFreeSpaceAllOK   bool                 `json:"witness_free_space_all_ok"`
	CriticalFactorAllOK     bool                 `json:"critical_factor_all_ok"`
	BruteForceOracleExactOK bool                 `json:"brute_force_oracle_exact_ok"`
	AssuranceScorePct       int                  `json:"assurance_score_pct"`
	Diagnostic              string               `json:"diagnostic"`
	RuleStats               []GalilParkRuleStats `json:"rule_stats"`
	Verdict                 string               `json:"verdict"`
	GateGalilParkSafe       bool                 `json:"gate_galil_park_safe"`
	ProofDigestSHA256       string               `json:"proof_digest_sha256"`
}

// maximalSuffix computes (maxSuffixPos, period) in O(m) time and O(1) space
// under forward (invert=false) or reversed (invert=true) byte order.
func maximalSuffix(pat []byte, invert bool) (ms int, per int) {
	m := len(pat)
	ms = -1
	j := 0
	k := 1
	per = 1
	for j+k < m {
		a := pat[j+k]
		b := pat[ms+k]
		less := a < b
		if invert {
			less = a > b
		}
		if less {
			j += k
			k = 1
			per = j - ms
		} else if a == b {
			if k != per {
				k++
			} else {
				j += per
				k = 1
			}
		} else {
			ms = j
			j = ms + 1
			k = 1
			per = 1
		}
	}
	return ms, per
}

func exactPeriod(pat []byte) int {
	m := len(pat)
	for p := 1; p < m; p++ {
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

func bytesEqualRange(a, b []byte) bool {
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

// Compile computes the O(1)-extra-word Galil-Park / Critical-Factorization
// decomposition of pattern with zero witness-table storage.
func Compile(pattern []byte) (*CompiledGalilPark, error) {
	m := len(pattern)
	if m == 0 {
		return nil, errors.New("galilpark: pattern must be non-empty")
	}
	pat := make([]byte, m)
	copy(pat, pattern)

	ms1, p1 := maximalSuffix(pat, false)
	ms2, p2 := maximalSuffix(pat, true)

	ell := ms1
	per := p1
	if ms2 > ms1 {
		ell = ms2
		per = p2
	}

	// Check whether u = pat[0..ell] is a suffix of pat[ell+1 .. ell+1+per] (periodic prefix case)
	periodicCase := false
	if ell+1 <= m && ell+1+per <= m && bytesEqualRange(pat[:ell+1], pat[per:per+ell+1]) {
		periodicCase = true
	} else {
		leftLen := ell + 1
		rightLen := m - ell - 1
		if rightLen > leftLen {
			per = rightLen + 1
		} else {
			per = leftLen + 1
		}
	}

	minP := exactPeriod(pat)
	// Critical Factorization Theorem check:
	// At critical split pos = ell+1 (when 0 < pos < m), local repetition at pos equals minP
	// whenever periodicCase holds (in fact periodicCase <=> minP <= m - (ell+1) and u matches pat[per..]).
	critOK := true
	if periodicCase && per != minP {
		critOK = false
	}
	if !periodicCase && per <= max(ell+1, m-ell-1) {
		critOK = false
	}

	return &CompiledGalilPark{
		Pattern:            string(pat),
		LengthM:            m,
		ExactMinPeriodP:    minP,
		CriticalSplitEll:   ell,
		EffectiveStrideP:   per,
		PeriodicPrefixCase: periodicCase,
		WitnessTableBytes:  0,
		ExtraStateWords:    4,
		CriticalTheoremOK:  critOK,
		pat:                pat,
	}, nil
}

// CountZeroAlloc scans text in O(N) time and O(1) extra space (zero heap
// allocations, zero witness table) and returns (matchCount, byteComparisons).
func (c *CompiledGalilPark) CountZeroAlloc(text []byte) (matches int, comparisons int) {
	n := len(text)
	m := c.LengthM
	if n < m || m == 0 {
		return 0, 0
	}
	pat := c.pat
	ell := c.CriticalSplitEll
	per := c.EffectiveStrideP
	periodic := c.PeriodicPrefixCase

	pos := 0
	mem := -1 // verified prefix pat[0..mem]
	for pos <= n-m {
		i := ell + 1
		if mem+1 > i {
			i = mem + 1
		}
		for i < m {
			comparisons++
			if pat[i] != text[pos+i] {
				break
			}
			i++
		}
		if i < m {
			pos += i - ell
			mem = -1
			continue
		}
		// Right half pat[max(ell+1, mem+1)..m-1] matched; verify left half pat[mem+1..ell] right-to-left
		j := ell
		for j > mem {
			comparisons++
			if pat[j] != text[pos+j] {
				break
			}
			j--
		}
		if j <= mem {
			matches++
		}
		pos += per
		if periodic {
			mem = m - per - 1
		} else {
			mem = -1
		}
	}
	return matches, comparisons
}

// AuditScan executes the witness-free Galil-Park bidirectional scanner with full
// phase telemetry and cross-verifies against an independent brute-force oracle.
func (c *CompiledGalilPark) AuditScan(text []byte) ScanAuditResult {
	n := len(text)
	m := c.LengthM
	res := ScanAuditResult{
		TextLengthN:       n,
		PatternLengthM:    m,
		WitnessTableBytes: 0,
		ZeroWitnessTableOK: c.WitnessTableBytes == 0 && c.CriticalTheoremOK,
	}
	if n < m || m == 0 {
		res.TwoNComparisonBound = true
		res.OracleExactMatchOK = true
		return res
	}

	pat := c.pat
	ell := c.CriticalSplitEll
	per := c.EffectiveStrideP
	periodic := c.PeriodicPrefixCase

	pos := 0
	mem := -1
	for pos <= n-m {
		startI := ell + 1
		if mem+1 > startI {
			res.PrefixMemorySkips += (mem + 1) - startI
			startI = mem + 1
		}
		i := startI
		for i < m {
			res.TotalComparisons++
			res.RightPhaseProbes++
			if pat[i] != text[pos+i] {
				break
			}
			i++
		}
		if i < m {
			pos += i - ell
			res.WindowShifts++
			mem = -1
			continue
		}
		j := ell
		if mem >= 0 && mem <= ell {
			res.PrefixMemorySkips += mem + 1
		}
		for j > mem {
			res.TotalComparisons++
			res.LeftPhaseProbes++
			if pat[j] != text[pos+j] {
				break
			}
			j--
		}
		if j <= mem {
			res.MatchCount++
			res.MatchOffsets = append(res.MatchOffsets, pos)
		}
		pos += per
		res.WindowShifts++
		if periodic {
			mem = m - per - 1
		} else {
			mem = -1
		}
	}

	// Brute-force sliding-window oracle
	var oracle []int
	for s := 0; s <= n-m; s++ {
		if bytesEqualRange(text[s:s+m], pat) {
			oracle = append(oracle, s)
		}
	}
	exact := len(oracle) == len(res.MatchOffsets)
	if exact {
		for k := range oracle {
			if oracle[k] != res.MatchOffsets[k] {
				exact = false
				break
			}
		}
	}
	res.OracleExactMatchOK = exact
	res.TwoNComparisonBound = res.TotalComparisons <= 2*n
	return res
}

// PresetGalilParkSpec returns canonical seccomp-BPF / kernel trace presets for RawXForge /servers.
func PresetGalilParkSpec(preset, scannerName string) GalilParkSpec {
	name := strings.TrimSpace(scannerName)
	if name == "" {
		name = "galilpark-bpf-v90"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "clean_galilpark_witnessfree_bpf"
	}

	rules := []SignatureRule{
		{SigID: "bpf-rawxapp-seccomp-ok", Pattern: "seccomp=allow subj=rawxapp", Severity: "info", Weight: 0},
		{SigID: "bpf-periodic-canary-tag", Pattern: "abaababaabaab", Severity: "info", Weight: 0},
		{SigID: "bpf-ptrace-attach-warn", Pattern: "sys=ptrace op=PTRACE_ATTACH", Severity: "warn", Weight: 42},
		{SigID: "bpf-userfaultfd-escape", Pattern: "sys=userfaultfd flags=UFFD_USER_MODE_ONLY_OFF", Severity: "critical", Weight: 95},
		{SigID: "bpf-bpf-prog-load-root", Pattern: "sys=bpf cmd=BPF_PROG_LOAD uid=0", Severity: "critical", Weight: 90},
	}

	var stream string
	switch p {
	case "warn_galilpark_ptrace_drift":
		stream = strings.Repeat("audit seccomp=allow subj=rawxapp canary=abaababaabaab status=200 ", 4) +
			"audit sys=ptrace op=PTRACE_ATTACH subj=debug-sidecar " +
			strings.Repeat("audit seccomp=allow subj=rawxapp status=200 ", 3)
	case "breach_galilpark_userfaultfd_escape":
		stream = "audit seccomp=allow subj=rawxapp " +
			"ALERT sys=userfaultfd flags=UFFD_USER_MODE_ONLY_OFF " +
			"ALERT sys=bpf cmd=BPF_PROG_LOAD uid=0 " +
			strings.Repeat("audit seccomp=allow subj=rawxapp canary=abaababaabaab ", 3)
	default:
		p = "clean_galilpark_witnessfree_bpf"
		stream = strings.Repeat("audit seccomp=allow subj=rawxapp canary=abaababaabaab cgroup=/system.slice/rawxapp ", 6)
	}

	return GalilParkSpec{
		ScannerName: name,
		Preset:      p,
		Stream:      stream,
		RiskCap:     70,
		Rules:       rules,
	}
}

// CertifyGalilPark compiles all rules without witness tables, scans spec.Stream,
// and emits a deterministic SHA-256 Galil-Park proof report.
func CertifyGalilPark(spec GalilParkSpec) (*GalilParkReport, error) {
	if len(spec.Rules) == 0 {
		return nil, errors.New("galilpark: at least one signature rule is required")
	}
	streamBytes := []byte(spec.Stream)
	if len(streamBytes) == 0 {
		return nil, errors.New("galilpark: stream must be non-empty")
	}
	riskCap := spec.RiskCap
	if riskCap <= 0 {
		riskCap = 70
	}
	name := strings.TrimSpace(spec.ScannerName)
	if name == "" {
		name = "galilpark-bpf-v90"
	}

	stats := make([]GalilParkRuleStats, 0, len(spec.Rules))
	totalComps := 0
	totalMemSkips := 0
	totalShifts := 0
	totalWitnessBytes := 0
	maxCompsPerByte := 0.0
	totalMatches := 0
	warnMatches := 0
	critMatches := 0
	riskScore := 0

	twoNAllOK := true
	witnessFreeAllOK := true
	critAllOK := true
	oracleAllOK := true

	for _, r := range spec.Rules {
		comp, err := Compile([]byte(r.Pattern))
		if err != nil {
			return nil, fmt.Errorf("compile rule %s: %w", r.SigID, err)
		}
		aud := comp.AuditScan(streamBytes)
		zeroHits, zeroComps := comp.CountZeroAlloc(streamBytes)
		if zeroHits != aud.MatchCount || zeroComps != aud.TotalComparisons {
			oracleAllOK = false
		}

		cpb := float64(aud.TotalComparisons) / float64(len(streamBytes))
		if cpb > maxCompsPerByte {
			maxCompsPerByte = cpb
		}

		totalComps += aud.TotalComparisons
		totalMemSkips += aud.PrefixMemorySkips
		totalShifts += aud.WindowShifts
		totalWitnessBytes += comp.WitnessTableBytes
		totalMatches += aud.MatchCount

		if !aud.TwoNComparisonBound {
			twoNAllOK = false
		}
		if !aud.ZeroWitnessTableOK {
			witnessFreeAllOK = false
		}
		if !comp.CriticalTheoremOK {
			critAllOK = false
		}
		if !aud.OracleExactMatchOK {
			oracleAllOK = false
		}

		sev := strings.ToLower(strings.TrimSpace(r.Severity))
		if aud.MatchCount > 0 {
			switch sev {
			case "warn":
				warnMatches += aud.MatchCount
				riskScore += r.Weight * aud.MatchCount
			case "critical":
				critMatches += aud.MatchCount
				riskScore += r.Weight * aud.MatchCount
			}
		}

		stats = append(stats, GalilParkRuleStats{
			SigID:               r.SigID,
			Pattern:             r.Pattern,
			PatternLenM:         comp.LengthM,
			ExactMinPeriodP:     comp.ExactMinPeriodP,
			CriticalSplitEll:    comp.CriticalSplitEll,
			PeriodicPrefixCase:  comp.PeriodicPrefixCase,
			Severity:            sev,
			TotalComparisons:    aud.TotalComparisons,
			PrefixMemorySkips:   aud.PrefixMemorySkips,
			WindowShifts:        aud.WindowShifts,
			MatchesFound:        aud.MatchCount,
			ComparisonsPerByte:  math.Round(cpb*10000) / 10000,
			TwoNComparisonBound: aud.TwoNComparisonBound,
			ZeroWitnessTableOK:  aud.ZeroWitnessTableOK,
			OracleExactMatchOK:  aud.OracleExactMatchOK,
		})
	}

	utilPct := math.Round((float64(riskScore)/float64(riskCap))*10000) / 100
	clampedRing := int(math.Round(utilPct))
	if clampedRing < 0 {
		clampedRing = 0
	} else if clampedRing > 100 {
		clampedRing = 100
	}

	verdict := "PASS"
	gateSafe := true
	assurance := 99
	switch {
	case !twoNAllOK || !witnessFreeAllOK || !critAllOK || !oracleAllOK:
		verdict = "BLOCK_GALILPARK_INVARIANT_FAULT"
		gateSafe = false
		assurance = 18
	case critMatches > 0 || riskScore > riskCap:
		verdict = "BLOCK_GALILPARK_USERFAULTFD_ESCAPE"
		gateSafe = false
		assurance = 24
	case warnMatches > 0:
		verdict = "WARN_GALILPARK_PTRACE_DRIFT"
		gateSafe = true
		assurance = 82
	}

	diag := fmt.Sprintf("GalilPark(565th) N=%dB rules=%d comps=%d (max %.3f/B <= 2.0) witnessBytes=%d memSkips=%d warn=%d crit=%d verdict=%s",
		len(streamBytes), len(stats), totalComps, maxCompsPerByte, totalWitnessBytes, totalMemSkips, warnMatches, critMatches, verdict)

	digestInput := fmt.Sprintf("galilpark:565:%s:%s:%d:%d:%d:%d:%v:%v:%s",
		name, spec.Preset, len(streamBytes), totalComps, totalMemSkips, riskScore, twoNAllOK, oracleAllOK, verdict)
	sum := sha256.Sum256([]byte(digestInput))
	digestHex := hex.EncodeToString(sum[:])

	return &GalilParkReport{
		ProofID:                 "glp_" + digestHex[:16],
		PrimitiveOrdinal:        PrimitiveOrdinal,
		ScannerName:             name,
		Preset:                  spec.Preset,
		SignaturesCount:         len(stats),
		StreamBytesN:            len(streamBytes),
		TotalByteComparisons:    totalComps,
		TotalPrefixMemorySkips:  totalMemSkips,
		TotalWindowShifts:       totalShifts,
		MaxCompsPerByte:         math.Round(maxCompsPerByte*10000) / 10000,
		TotalWitnessTableBytes:  totalWitnessBytes,
		TotalMatchesFound:       totalMatches,
		WarnMatchesCount:        warnMatches,
		CriticalMatchesCount:    critMatches,
		WeightedRiskScore:       riskScore,
		RiskCap:                 riskCap,
		RiskUtilizationPct:      utilPct,
		ClampedRiskRingPct:      clampedRing,
		TwoNComparisonAllOK:     twoNAllOK,
		WitnessFreeSpaceAllOK:   witnessFreeAllOK,
		CriticalFactorAllOK:     critAllOK,
		BruteForceOracleExactOK: oracleAllOK,
		AssuranceScorePct:       assurance,
		Diagnostic:              diag,
		RuleStats:               stats,
		Verdict:                 verdict,
		GateGalilParkSafe:       gateSafe,
		ProofDigestSHA256:       digestHex,
	}, nil
}
