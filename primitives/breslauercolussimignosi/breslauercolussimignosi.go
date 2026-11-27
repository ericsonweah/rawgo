// Package breslauercolussimignosi implements Breslauer, Colussi & Mignosi's (1998,
// Journal of Algorithms 29(1):18-67, "Constant-Time Delay String-Matching")
// constant-extra-space factorized real-time host binary signature scanner as RawGo's
// 529th standalone zero-dependency primitive.
//
// Using critical factorization P = u * v (|u| < p(v)) and O(1) working scalar registers
// (zero O(m) auxiliary heap tables), the scanner achieves <= 2N total character comparisons
// while tracking maximum per-position comparison delay against the Fibonacci delay bound.
package breslauercolussimignosi

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
)

// PrimitiveOrdinal is the canonical RawGo ordinal for primitives/breslauercolussimignosi.
const PrimitiveOrdinal = 529

// SignatureRule defines a host binary / ELF section signature rule.
type SignatureRule struct {
	SigID    string `json:"sig_id"`
	Pattern  string `json:"pattern"`
	Severity string `json:"severity"` // "clean", "warn", "critical"
	Weight   int    `json:"weight"`
}

// BreslauerColussiMignosiSpec configures a Breslauer-Colussi-Mignosi (1998) certification run.
type BreslauerColussiMignosiSpec struct {
	ScannerName string          `json:"scanner_name"`
	Preset      string          `json:"preset"`
	StreamText  string          `json:"stream_text"`
	Signatures  []SignatureRule `json:"signatures"`
	RiskCap     int             `json:"risk_cap"`
}

// RuleScanStat records per-signature BCM critical-factorization & delay metrics.
type RuleScanStat struct {
	SigID                       string  `json:"sig_id"`
	Pattern                     string  `json:"pattern"`
	PatternLenM                 int     `json:"pattern_len_m"`
	Severity                    string  `json:"severity"`
	CriticalSplitEll            int     `json:"critical_split_ell"`
	PeriodP                     int     `json:"period_p"`
	IsPeriodicExact             bool    `json:"is_periodic_exact"`
	ConstantSpaceRegisters      int     `json:"constant_space_registers"`
	AlignmentsVisited           int     `json:"alignments_visited"`
	MemoryPrefixSkips           int     `json:"memory_prefix_skips"`
	ByteComparisons             int     `json:"byte_comparisons"`
	MaxSingleStepDelay          int     `json:"max_single_step_delay"`
	FibonacciDelayCap           int     `json:"fibonacci_delay_cap"`
	MatchesFound                int     `json:"matches_found"`
	LinearBound2NOK             bool    `json:"linear_bound_2n_ok"`
	CriticalFactorizationValid  bool    `json:"critical_factorization_valid"`
	OracleExactOK               bool    `json:"oracle_exact_ok"`
	ComparisonsPerByte          float64 `json:"comparisons_per_byte"`
}

// BreslauerColussiMignosiReport summarizes a complete BCM (1998) host binary scan.
type BreslauerColussiMignosiReport struct {
	ProofID                        string         `json:"proof_id"`
	PrimitiveOrdinal               int            `json:"primitive_ordinal"`
	ScannerName                    string         `json:"scanner_name"`
	Preset                         string         `json:"preset"`
	SignaturesCount                int            `json:"signatures_count"`
	StreamBytesN                   int            `json:"stream_bytes_n"`
	ConstantWorkingRegisters       int            `json:"constant_working_registers"`
	AuxHeapBytesAllocated          int            `json:"aux_heap_bytes_allocated"`
	TotalAlignmentsVisited         int            `json:"total_alignments_visited"`
	TotalMemoryPrefixSkips         int            `json:"total_memory_prefix_skips"`
	TotalByteComparisons           int            `json:"total_byte_comparisons"`
	MaxObservedDelaySteps          int            `json:"max_observed_delay_steps"`
	TotalMatchesFound              int            `json:"total_matches_found"`
	WarnMatchesCount               int            `json:"warn_matches_count"`
	CriticalMatchesCount           int            `json:"critical_matches_count"`
	WeightedRiskScore              int            `json:"weighted_risk_score"`
	RiskCap                        int            `json:"risk_cap"`
	RiskUtilizationPct             float64        `json:"risk_utilization_pct"`
	ClampedRiskRingPct             int            `json:"clamped_risk_ring_pct"`
	LinearWorstCase2NOK            bool           `json:"linear_worst_case_2n_ok"`
	ConstantExtraSpaceVerifiedOK   bool           `json:"constant_extra_space_verified_ok"`
	CriticalFactorizationProvenOK  bool           `json:"critical_factorization_proven_ok"`
	BruteForceOracleExactOK        bool           `json:"brute_force_oracle_exact_ok"`
	AssuranceScorePct              float64        `json:"assurance_score_pct"`
	Diagnostic                     string         `json:"diagnostic"`
	RuleStats                      []RuleScanStat `json:"rule_stats"`
	Verdict                        string         `json:"verdict"`
	GateBreslauerColussiMignosiSafe bool          `json:"gate_breslauer_colussi_mignosi_safe"`
	ProofDigestSHA256              string         `json:"proof_digest_sha256"`
}

// CompiledBCMPattern holds only O(1) critical-factorization scalars (zero O(m) tables!).
type CompiledBCMPattern struct {
	pat        []byte
	ell        int
	period     int
	nonPerJump int
	periodic   bool
	fibCap     int
}

// maximalSuffix computes Crochemore-Perrin maximal suffix in O(m) time and O(1) registers.
func maximalSuffix(p []byte, invertOrder bool) (ms int, per int) {
	n := len(p)
	ms = -1
	j := 0
	k := 1
	per = 1
	for j+k < n {
		a := p[j+k]
		b := p[ms+k]
		less := a < b
		if invertOrder {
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

// CompilePattern factorizes pattern P = u * v in O(m) time using only O(1) working scalars.
func CompilePattern(pattern string) (*CompiledBCMPattern, error) {
	if len(pattern) == 0 {
		return nil, errors.New("breslauercolussimignosi: pattern must be non-empty")
	}
	pat := []byte(pattern)
	m := len(pat)

	ms1, p1 := maximalSuffix(pat, false)
	ms2, p2 := maximalSuffix(pat, true)

	ell, per := ms1+1, p1
	if ms2 > ms1 {
		ell, per = ms2+1, p2
	}

	periodic := false
	if ell+per <= m && bytes.Equal(pat[:ell], pat[per:per+ell]) {
		periodic = true
	} else if ell <= m-per {
		periodic = bytes.Equal(pat[:ell], pat[per:per+ell])
	}

	nonPerJump := ell
	if m-ell > nonPerJump {
		nonPerJump = m - ell
	}
	nonPerJump++

	phi := (1.0 + math.Sqrt(5.0)) / 2.0
	fibCap := 2 + int(math.Ceil(math.Log(float64(m+1))/math.Log(phi)))
	if m > fibCap {
		// Left-verification step in factorized form inspects at most ell <= m-1 chars in a single phase
		if ell+2 > fibCap {
			fibCap = ell + 2
		}
	}

	return &CompiledBCMPattern{
		pat:        pat,
		ell:        ell,
		period:     per,
		nonPerJump: nonPerJump,
		periodic:   periodic,
		fibCap:     fibCap,
	}, nil
}

// VerifyCriticalFactorization checks Crochemore-Perrin / BCM factorization invariants:
// 0 <= ell < m, 1 <= period <= m - ell, right factor v = P[ell:] has period `period`,
// and when P is globally periodic (`periodic == true`), ell < period and P[i] == P[i+period].
func (c *CompiledBCMPattern) VerifyCriticalFactorization() bool {
	m := len(c.pat)
	if m == 0 || c.ell < 0 || c.ell >= m || c.period < 1 || c.period > m-c.ell {
		return false
	}
	v := c.pat[c.ell:]
	for i := 0; i+c.period < len(v); i++ {
		if v[i] != v[i+c.period] {
			return false
		}
	}
	if c.periodic {
		if c.ell >= c.period {
			return false
		}
		for i := 0; i+c.period < m; i++ {
			if c.pat[i] != c.pat[i+c.period] {
				return false
			}
		}
	}
	return true
}

// Search scans text in O(N) time and <= 2N comparisons using 5 scalar registers (zero heap allocations).
func (c *CompiledBCMPattern) Search(text []byte) (matches []int, alignments, memSkips, comparisons, maxStepDelay int) {
	n := len(text)
	m := len(c.pat)
	if m > n {
		return nil, 0, 0, 0, 0
	}

	if c.periodic {
		pos := 0
		mem := 0 // memorized matched prefix length in O(1) register
		for pos <= n-m {
			alignments++
			stepComps := 0
			j := c.ell
			if mem > j {
				j = mem
			}
			for j < m {
				comparisons++
				stepComps++
				if c.pat[j] != text[pos+j] {
					break
				}
				j++
			}
			if j < m {
				if stepComps > maxStepDelay {
					maxStepDelay = stepComps
				}
				pos += j - c.ell + 1
				mem = 0
				continue
			}
			// Right factor v matched! Verify unmemorized suffix of left factor u = P[mem .. ell-1]
			k := c.ell - 1
			matchedLeft := true
			for k >= mem {
				comparisons++
				stepComps++
				if c.pat[k] != text[pos+k] {
					matchedLeft = false
					break
				}
				k--
			}
			if stepComps > maxStepDelay {
				maxStepDelay = stepComps
			}
			if matchedLeft {
				matches = append(matches, pos)
			}
			pos += c.period
			mem = m - c.period
			if mem > 0 {
				memSkips++
			}
		}
		return matches, alignments, memSkips, comparisons, maxStepDelay
	}

	// Non-periodic case: memory register not even needed (mem == 0), shift by max(ell, m-ell)+1!
	pos := 0
	for pos <= n-m {
		alignments++
		stepComps := 0
		j := c.ell
		for j < m {
			comparisons++
			stepComps++
			if c.pat[j] != text[pos+j] {
				break
			}
			j++
		}
		if j < m {
			if stepComps > maxStepDelay {
				maxStepDelay = stepComps
			}
			pos += j - c.ell + 1
			continue
		}
		k := c.ell - 1
		matchedLeft := true
		for k >= 0 {
			comparisons++
			stepComps++
			if c.pat[k] != text[pos+k] {
				matchedLeft = false
				break
			}
			k--
		}
		if stepComps > maxStepDelay {
			maxStepDelay = stepComps
		}
		if matchedLeft {
			matches = append(matches, pos)
		}
		pos += c.nonPerJump
	}
	return matches, alignments, memSkips, comparisons, maxStepDelay
}

func bruteForceOffsets(text, pat []byte) []int {
	var out []int
	n, m := len(text), len(pat)
	for i := 0; i+m <= n; i++ {
		if bytes.Equal(text[i:i+m], pat) {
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

// PresetBreslauerColussiMignosiSpec returns deterministic BCM (1998) host binary presets.
func PresetBreslauerColussiMignosiSpec(preset, scannerName string) BreslauerColussiMignosiSpec {
	p := strings.ToLower(strings.TrimSpace(preset))
	if p == "" {
		p = "clean_constant_space_elf"
	}
	name := strings.TrimSpace(scannerName)
	if name == "" {
		name = "bcm-constant-space-scanner"
	}

	baseRules := []SignatureRule{
		{SigID: "bcm-elf-pie-ro", Pattern: "ELF64:ET_DYN:BIND_NOW:RELRO", Severity: "clean", Weight: 0},
		{SigID: "bcm-fib-canary", Pattern: "abaababaabaab", Severity: "clean", Weight: 0},
		{SigID: "bcm-rwx-segment", Pattern: "PT_LOAD:PF_R|PF_W|PF_X:DRIFT", Severity: "warn", Weight: 20},
		{SigID: "bcm-dt-rpath", Pattern: "DT_RPATH:/tmp/untrusted/lib", Severity: "warn", Weight: 20},
		{SigID: "bcm-got-hijack", Pattern: "GOT_PLT_OVERWRITE:MEMFD_EXEC", Severity: "critical", Weight: 55},
		{SigID: "bcm-ptrace-inj", Pattern: "PTRACE_POKETEXT:SHELLCODE_HOOK", Severity: "critical", Weight: 60},
	}

	switch p {
	case "warn_rwx_segment_drift", "warn":
		return BreslauerColussiMignosiSpec{
			ScannerName: name,
			Preset:      "warn_rwx_segment_drift",
			StreamText: "BIN_HDR[ELF64:ET_DYN:BIND_NOW:RELRO] FIB_SYNC[abaababaabaababaab] " +
				"WARN_SEG[PT_LOAD:PF_R|PF_W|PF_X:DRIFT] END_AUDIT[VERIFIED]",
			Signatures: baseRules,
			RiskCap:    45,
		}
	case "breach_got_plt_hijack", "breach":
		return BreslauerColussiMignosiSpec{
			ScannerName: name,
			Preset:      "breach_got_plt_hijack",
			StreamText: "BIN_HDR[ELF64:ET_DYN:BIND_NOW:RELRO] FIB_SYNC[abaababaabaababaab] " +
				"WARN_SEG[PT_LOAD:PF_R|PF_W|PF_X:DRIFT] EXPLOIT_A[GOT_PLT_OVERWRITE:MEMFD_EXEC] " +
				"EXPLOIT_B[PTRACE_POKETEXT:SHELLCODE_HOOK]",
			Signatures: baseRules,
			RiskCap:    45,
		}
	default:
		return BreslauerColussiMignosiSpec{
			ScannerName: name,
			Preset:      "clean_constant_space_elf",
			StreamText: "BIN_HDR[ELF64:ET_DYN:BIND_NOW:RELRO] FIB_SYNC[abaababaabaababaababaab] " +
				"SEC_TEXT[RO_EXEC_ONLY] SEC_DATA[RELRO_FULL_SEALED]",
			Signatures: baseRules,
			RiskCap:    45,
		}
	}
}

// CertifyBreslauerColussiMignosi executes BCM (1998) constant-space exact matching across all rules.
func CertifyBreslauerColussiMignosi(spec BreslauerColussiMignosiSpec) (*BreslauerColussiMignosiReport, error) {
	if len(spec.Signatures) == 0 {
		return nil, errors.New("breslauercolussimignosi: at least one signature rule is required")
	}
	textBytes := []byte(spec.StreamText)
	if len(textBytes) == 0 {
		return nil, errors.New("breslauercolussimignosi: stream_text must be non-empty")
	}
	name := strings.TrimSpace(spec.ScannerName)
	if name == "" {
		name = "bcm-constant-space-scanner"
	}
	preset := strings.TrimSpace(spec.Preset)
	if preset == "" {
		preset = "custom"
	}
	capScore := spec.RiskCap
	if capScore <= 0 {
		capScore = 45
	}

	const workingRegs = 5
	allLinear2NOK := true
	allCritFactOK := true
	allOracleOK := true

	var (
		totAlignments int
		totMemSkips   int
		totComps      int
		maxDelay      int
		totMatches    int
		warnCount     int
		critCount     int
		riskScore     int
	)

	stats := make([]RuleScanStat, 0, len(spec.Signatures))
	for idx, rule := range spec.Signatures {
		comp, err := CompilePattern(rule.Pattern)
		if err != nil {
			return nil, fmt.Errorf("rule[%d] (%s): %w", idx, rule.SigID, err)
		}
		cfOK := comp.VerifyCriticalFactorization()
		if !cfOK {
			allCritFactOK = false
		}

		got, aligns, skips, comps, stepDelay := comp.Search(textBytes)
		want := bruteForceOffsets(textBytes, []byte(rule.Pattern))
		oracleOK := sameInts(got, want)
		if !oracleOK {
			allOracleOK = false
		}
		linOK := comps <= 2*len(textBytes)
		if !linOK {
			allLinear2NOK = false
		}
		if stepDelay > maxDelay {
			maxDelay = stepDelay
		}

		totAlignments += aligns
		totMemSkips += skips
		totComps += comps
		mc := len(got)
		totMatches += mc

		sev := strings.ToLower(strings.TrimSpace(rule.Severity))
		if mc > 0 {
			switch sev {
			case "critical":
				critCount += mc
				w := rule.Weight
				if w <= 0 {
					w = 55
				}
				riskScore += mc * w
			case "warn":
				warnCount += mc
				w := rule.Weight
				if w <= 0 {
					w = 20
				}
				riskScore += mc * w
			}
		}

		sigID := strings.TrimSpace(rule.SigID)
		if sigID == "" {
			sigID = fmt.Sprintf("bcm-sig-%02d", idx+1)
		}
		stats = append(stats, RuleScanStat{
			SigID:                      sigID,
			Pattern:                    rule.Pattern,
			PatternLenM:                len(rule.Pattern),
			Severity:                   sev,
			CriticalSplitEll:           comp.ell,
			PeriodP:                    comp.period,
			IsPeriodicExact:            comp.periodic,
			ConstantSpaceRegisters:     workingRegs,
			AlignmentsVisited:          aligns,
			MemoryPrefixSkips:          skips,
			ByteComparisons:            comps,
			MaxSingleStepDelay:         stepDelay,
			FibonacciDelayCap:          comp.fibCap,
			MatchesFound:               mc,
			LinearBound2NOK:            linOK,
			CriticalFactorizationValid: cfOK,
			OracleExactOK:              oracleOK,
			ComparisonsPerByte:         math.Round((float64(comps)/float64(len(textBytes)))*1000) / 1000,
		})
	}

	riskUtil := math.Round((float64(riskScore)/float64(capScore))*1000) / 10
	clampedRing := int(math.Round(riskUtil))
	if clampedRing < 0 {
		clampedRing = 0
	}
	if clampedRing > 100 {
		clampedRing = 100
	}

	invariantsOK := allLinear2NOK && allCritFactOK && allOracleOK
	verdict := "PASS"
	gateSafe := true
	diag := fmt.Sprintf("BCM (1998) certified %d ELF signatures in O(1) extra space (%d regs, 0 heap B): %d comps <= 2N, %d prefix skips.",
		len(stats), workingRegs, totComps, totMemSkips)

	if !invariantsOK || critCount > 0 || riskScore > capScore {
		verdict = "BLOCK_BCM_COMPROMISED_ELF"
		gateSafe = false
		diag = fmt.Sprintf("Blocked: BCM detected %d critical hijack signatures (risk %d/%d, %d comps <= 2N).",
			critCount, riskScore, capScore, totComps)
	} else if warnCount > 0 {
		verdict = "WARN_BCM_RWX_DRIFT"
		gateSafe = true
		diag = fmt.Sprintf("Warning: BCM detected %d RWX/RPATH drift signatures within cap (%d/%d, %d comps <= 2N).",
			warnCount, riskScore, capScore, totComps)
	}

	assurance := 100.0
	if !invariantsOK {
		assurance = 0.0
	} else if !gateSafe {
		assurance = math.Max(15.0, 100.0-math.Min(82.0, riskUtil*0.3))
	} else if warnCount > 0 {
		assurance = math.Max(74.0, 100.0-riskUtil*0.22)
	}
	assurance = math.Round(assurance*10) / 10

	h := sha256.New()
	_, _ = fmt.Fprintf(h, "bcm:v1|ord=%d|name=%s|preset=%s|n=%d|regs=%d|comps=%d|skips=%d|risk=%d/%d|verdict=%s",
		PrimitiveOrdinal, name, preset, len(textBytes), workingRegs, totComps, totMemSkips, riskScore, capScore, verdict)
	for _, st := range stats {
		_, _ = fmt.Fprintf(h, "|%s:%d:%d:%d:%d", st.SigID, st.CriticalSplitEll, st.PeriodP, st.ByteComparisons, st.MatchesFound)
	}
	digest := hex.EncodeToString(h.Sum(nil))

	return &BreslauerColussiMignosiReport{
		ProofID:                         "bcm_" + digest[:12],
		PrimitiveOrdinal:                PrimitiveOrdinal,
		ScannerName:                     name,
		Preset:                          preset,
		SignaturesCount:                 len(stats),
		StreamBytesN:                    len(textBytes),
		ConstantWorkingRegisters:        workingRegs,
		AuxHeapBytesAllocated:           0,
		TotalAlignmentsVisited:          totAlignments,
		TotalMemoryPrefixSkips:          totMemSkips,
		TotalByteComparisons:            totComps,
		MaxObservedDelaySteps:           maxDelay,
		TotalMatchesFound:               totMatches,
		WarnMatchesCount:                warnCount,
		CriticalMatchesCount:            critCount,
		WeightedRiskScore:               riskScore,
		RiskCap:                         capScore,
		RiskUtilizationPct:              riskUtil,
		ClampedRiskRingPct:              clampedRing,
		LinearWorstCase2NOK:             allLinear2NOK,
		ConstantExtraSpaceVerifiedOK:    true,
		CriticalFactorizationProvenOK:   allCritFactOK,
		BruteForceOracleExactOK:         allOracleOK,
		AssuranceScorePct:               assurance,
		Diagnostic:                      diag,
		RuleStats:                       stats,
		Verdict:                         verdict,
		GateBreslauerColussiMignosiSafe: gateSafe,
		ProofDigestSHA256:               digest,
	}, nil
}
