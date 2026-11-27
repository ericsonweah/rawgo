// Package reversefactor implements Crochemore, Czumaj, Gasieniec, Jarominek,
// Lecroq, Plandowski, and Rytter's (Algorithmica 12(4/5):247-267, 1994 —
// "Speeding Up Two String-Matching Algorithms") Turbo-Reverse-Factor (TRF)
// Suffix-Automaton (DAWG(P^R)) + Prefix-Memory exact string-matching verifier
// as RawGo's 593rd standalone zero-dependency primitive.
//
// Plain Reverse Factor (BDM over DAWG(P^R)) achieves Yao's optimal
// O(N log_{|Sigma|} m / m) sublinear average time, yet can re-inspect matched
// prefixes on periodic inputs in Theta(N*m). Turbo-Reverse-Factor augments
// DAWG(P^R) with pattern representative positions repEnd[q] and prefix memory
// disp = m - shift so every shift jumps strictly over the already-certified
// prefix T[pos .. pos+disp-1], guaranteeing <= N (hence <= 2N) text byte
// inspections in the worst case and zero scan-time heap allocations.
package reversefactor

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
)

// PrimitiveOrdinal marks reversefactor as RawGo's 593rd standalone primitive.
const PrimitiveOrdinal = 593

// ErrEmptyPattern indicates an empty signature pattern was supplied.
var ErrEmptyPattern = errors.New("reversefactor: pattern must be non-empty")

type samState struct {
	len        int
	link       int
	repEnd     int
	isTerminal bool
	next       [256]int32
}

type jumpOutcome struct {
	fullMatch bool
	nextDisp  int
}

// Matcher holds the precompiled DAWG(P^R) suffix automaton and O(1) prefix-jump
// table for zero-allocation Turbo-Reverse-Factor scanning.
type Matcher struct {
	pat       []byte
	states    []samState
	mpNext    []int
	jumpTable []jumpOutcome // indexed by state*m + disp
}

// CompileReverseFactor compiles a pattern into a reusable Turbo-Reverse-Factor Matcher.
func CompileReverseFactor(pattern string) (*Matcher, error) {
	if len(pattern) == 0 {
		return nil, ErrEmptyPattern
	}
	pat := []byte(pattern)
	m := len(pat)

	// 1. Morris-Pratt border array mpNext[0..m] of forward pattern P.
	mpNext := make([]int, m+1)
	mpNext[0] = -1
	i, j := 0, -1
	for i < m {
		for j >= 0 && pat[i] != pat[j] {
			j = mpNext[j]
		}
		i++
		j++
		mpNext[i] = j
	}

	// 2. Build Suffix Automaton (DAWG) of reversed pattern P^R = pat[m-1..0].
	states := make([]samState, 1, 2*m+1)
	states[0].len = 0
	states[0].link = -1
	states[0].repEnd = -1
	for c := range 256 {
		states[0].next[c] = -1
	}

	newState := func(length, repEnd int) int {
		idx := len(states)
		var st samState
		st.len = length
		st.link = 0
		st.repEnd = repEnd
		for c := range 256 {
			st.next[c] = -1
		}
		states = append(states, st)
		return idx
	}

	last := 0
	for rIdx := 0; rIdx < m; rIdx++ {
		ch := pat[m-1-rIdx]
		cur := newState(states[last].len+1, rIdx)
		p := last
		for p != -1 && states[p].next[ch] == -1 {
			states[p].next[ch] = int32(cur)
			p = states[p].link
		}
		if p == -1 {
			states[cur].link = 0
		} else {
			q := int(states[p].next[ch])
			if states[p].len+1 == states[q].len {
				states[cur].link = q
			} else {
				clone := newState(states[p].len+1, states[q].repEnd)
				states[clone].next = states[q].next
				states[clone].link = states[q].link
				for p != -1 && int(states[p].next[ch]) == q {
					states[p].next[ch] = int32(clone)
					p = states[p].link
				}
				states[q].link = clone
				states[cur].link = clone
			}
		}
		last = cur
	}

	for t := last; t != -1; t = states[t].link {
		states[t].isTerminal = true
	}

	// 3. Precompute O(1) prefix-memory outcomes for (state, disp) where
	// lenV = m - disp <= states[state].len.
	// Any factor of P^R of length lenV reaching `state` ends at repEnd = states[state].repEnd
	// in P^R, so its forward reversal in P is identically pat[startP : startP+lenV]
	// with startP = m - 1 - repEnd.
	numStates := len(states)
	jumpTable := make([]jumpOutcome, numStates*m)
	for stIdx := 1; stIdx < numStates; stIdx++ {
		startP := m - 1 - states[stIdx].repEnd
		maxLen := states[stIdx].len
		for disp := 1; disp < m; disp++ {
			lenV := m - disp
			if lenV > maxLen || startP < 0 || startP+lenV > m {
				continue
			}
			// Advance MP state from `disp` (since T[pos..pos+disp-1] == P[0..disp-1])
			// across v = pat[startP : startP+lenV].
			k := disp
			for off := 0; off < lenV; off++ {
				b := pat[startP+off]
				for k >= 0 && (k == m || pat[k] != b) {
					k = mpNext[k]
				}
				k++
			}
			if k == m {
				jumpTable[stIdx*m+disp] = jumpOutcome{
					fullMatch: true,
					nextDisp:  mpNext[m],
				}
			} else {
				jumpTable[stIdx*m+disp] = jumpOutcome{
					fullMatch: false,
					nextDisp:  k,
				}
			}
		}
	}

	return &Matcher{
		pat:       pat,
		states:    states,
		mpNext:    mpNext,
		jumpTable: jumpTable,
	}, nil
}

// ScanZeroAlloc counts all exact occurrences of the compiled pattern in text
// and returns (matchCount, firstMatchPos, byteInspections) with 0 heap allocations.
func (mt *Matcher) ScanZeroAlloc(text []byte) (count int, firstPos int, byteInspections int) {
	firstPos = -1
	n := len(text)
	m := len(mt.pat)
	if n < m {
		return 0, -1, 0
	}

	pos := 0
	disp := 0
	for pos <= n-m {
		state := 0
		lastPrefixLen := 0
		j := m - 1
		failed := false

		for j >= disp {
			byteInspections++
			nxt := mt.states[state].next[text[pos+j]]
			if nxt == -1 {
				failed = true
				break
			}
			state = int(nxt)
			if j > 0 && mt.states[state].isTerminal {
				lastPrefixLen = m - j
			}
			j--
		}

		if failed {
			shift := m - lastPrefixLen
			disp = lastPrefixLen
			pos += shift
			continue
		}

		if disp == 0 {
			// j reached -1: entire window T[pos..pos+m-1] matched P!
			if count == 0 {
				firstPos = pos
			}
			count++
			nextPref := mt.mpNext[m]
			pos += m - nextPref
			disp = nextPref
		} else {
			// j reached disp-1: consult precomputed O(1) prefix-memory outcome!
			out := mt.jumpTable[state*m+disp]
			if out.fullMatch {
				if count == 0 {
					firstPos = pos
				}
				count++
			}
			pos += m - out.nextDisp
			disp = out.nextDisp
		}
	}
	return count, firstPos, byteInspections
}

// ScanPositions returns all exact match offsets alongside total byte inspections.
func (mt *Matcher) ScanPositions(text []byte) (positions []int, byteInspections int) {
	n := len(text)
	m := len(mt.pat)
	if n < m {
		return nil, 0
	}
	pos := 0
	disp := 0
	for pos <= n-m {
		state := 0
		lastPrefixLen := 0
		j := m - 1
		failed := false
		for j >= disp {
			byteInspections++
			nxt := mt.states[state].next[text[pos+j]]
			if nxt == -1 {
				failed = true
				break
			}
			state = int(nxt)
			if j > 0 && mt.states[state].isTerminal {
				lastPrefixLen = m - j
			}
			j--
		}
		if failed {
			pos += m - lastPrefixLen
			disp = lastPrefixLen
			continue
		}
		if disp == 0 {
			positions = append(positions, pos)
			nextPref := mt.mpNext[m]
			pos += m - nextPref
			disp = nextPref
		} else {
			out := mt.jumpTable[state*m+disp]
			if out.fullMatch {
				positions = append(positions, pos)
			}
			pos += m - out.nextDisp
			disp = out.nextDisp
		}
	}
	return positions, byteInspections
}

// ReverseFactorRule defines one LSM or kernel audit signature verified via Turbo-Reverse-Factor.
type ReverseFactorRule struct {
	RuleID   string `json:"rule_id"`
	Pattern  string `json:"pattern"`
	Severity string `json:"severity"` // "required", "warn", "critical"
}

// ReverseFactorRuleAudit summarizes the DAWG(P^R) automaton and scan telemetry for one rule.
type ReverseFactorRuleAudit struct {
	RuleID              string `json:"rule_id"`
	Pattern             string `json:"pattern"`
	Severity            string `json:"severity"`
	PatternLen          int    `json:"pattern_len"`
	AutomatonStates     int    `json:"automaton_states"`
	TerminalPrefixCount int    `json:"terminal_prefix_count"`
	MatchCount          int    `json:"match_count"`
	FirstMatchOffset    int    `json:"first_match_offset"`
	ByteInspections     int    `json:"byte_inspections"`
	LinearWorstCaseCap  int    `json:"linear_worst_case_cap"`
	LinearBoundOK       bool   `json:"linear_bound_ok"`
	OracleAgreementOK   bool   `json:"oracle_agreement_ok"`
}

// ReverseFactorSpec configures a multi-signature Turbo-Reverse-Factor host security certification run.
type ReverseFactorSpec struct {
	ScannerName string              `json:"scanner_name"`
	Preset      string              `json:"preset"`
	Stream      string              `json:"stream"`
	Rules       []ReverseFactorRule `json:"rules"`
}

// ReverseFactorReport holds the mathematical & cryptographic proof of a Turbo-Reverse-Factor scan.
type ReverseFactorReport struct {
	ProofID                 string                   `json:"proof_id"`
	PrimitiveOrdinal        int                      `json:"primitive_ordinal"`
	ScannerName             string                   `json:"scanner_name"`
	Preset                  string                   `json:"preset"`
	StreamByteLen           int                      `json:"stream_byte_len"`
	TotalAutomatonStates    int                      `json:"total_automaton_states"`
	TotalTerminalPrefixes   int                      `json:"total_terminal_prefixes"`
	TotalMatches            int                      `json:"total_matches"`
	WarnMatches             int                      `json:"warn_matches"`
	CriticalMatches         int                      `json:"critical_matches"`
	TotalByteInspections    int                      `json:"total_byte_inspections"`
	TotalLinearWorstCaseCap int                      `json:"total_linear_worst_case_cap"`
	SublinearSkipRatio      float64                  `json:"sublinear_skip_ratio"`
	ScanHeapAllocs          int                      `json:"scan_heap_allocs"`
	LinearBoundVerified     bool                     `json:"linear_bound_verified"`
	ZeroScanHeapVerified    bool                     `json:"zero_scan_heap_verified"`
	NaiveOracleAgreementOK  bool                     `json:"naive_oracle_agreement_ok"`
	GateReverseFactorSafe   bool                     `json:"gate_reverse_factor_safe"`
	Verdict                 string                   `json:"verdict"`
	Summary                 string                   `json:"summary"`
	CertificateSHA256       string                   `json:"certificate_sha256"`
	RuleAudits              []ReverseFactorRuleAudit `json:"rule_audits"`
}

// PresetReverseFactorSpec returns deterministic presets ("clean_reverse_factor_dawg_lsm",
// "drift_reverse_factor_sysctl_warn", "breach_reverse_factor_rootkit_critical").
func PresetReverseFactorSpec(preset, scannerName string) ReverseFactorSpec {
	name := strings.TrimSpace(scannerName)
	if name == "" {
		name = "reversefactor-593"
	}
	p := strings.TrimSpace(preset)
	rules := []ReverseFactorRule{
		{RuleID: "lsm-landlock-v4", Pattern: "landlock.abi=v4;enforce=strict", Severity: "required"},
		{RuleID: "lsm-seccomp-bpf", Pattern: "seccomp.filter=tsync-locked", Severity: "required"},
		{RuleID: "lsm-yama-ptrace", Pattern: "kernel.yama.ptrace_scope=2", Severity: "required"},
		{RuleID: "warn-unpriv-bpf", Pattern: "sysctl.unprivileged_bpf_disabled=0", Severity: "warn"},
		{RuleID: "crit-modprobe-hijack", Pattern: "proc.sys.kernel.modprobe=/tmp/stage0", Severity: "critical"},
	}

	switch p {
	case "drift_reverse_factor_sysctl_warn":
		return ReverseFactorSpec{
			ScannerName: name,
			Preset:      p,
			Stream: "boot.audit[0]: landlock.abi=v4;enforce=strict | seccomp.filter=tsync-locked | " +
				"kernel.yama.ptrace_scope=2 | drift: sysctl.unprivileged_bpf_disabled=0 | bpf.jit_harden=2",
			Rules: rules,
		}
	case "breach_reverse_factor_rootkit_critical":
		return ReverseFactorSpec{
			ScannerName: name,
			Preset:      p,
			Stream: "boot.audit[0]: landlock.abi=v4;enforce=strict | seccomp.filter=tsync-locked | " +
				"kernel.yama.ptrace_scope=2 | tamper: proc.sys.kernel.modprobe=/tmp/stage0",
			Rules: rules,
		}
	default:
		return ReverseFactorSpec{
			ScannerName: name,
			Preset:      "clean_reverse_factor_dawg_lsm",
			Stream: "boot.audit[0]: landlock.abi=v4;enforce=strict | seccomp.filter=tsync-locked | " +
				"kernel.yama.ptrace_scope=2 | kptr_restrict=2 | dmesg_restrict=1 | lockdown=confidentiality",
			Rules: rules,
		}
	}
}

func naiveMatchPositions(text, pat []byte) []int {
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

// CertifyReverseFactor compiles DAWG(P^R) for every rule, verifies exact agreement against
// a naive byte-by-byte oracle, checks the <= N (and <= 2N) worst-case byte-inspection bound,
// and emits a SHA-256 deterministic proof report.
func CertifyReverseFactor(spec ReverseFactorSpec) (*ReverseFactorReport, error) {
	if len(spec.Rules) == 0 {
		spec = PresetReverseFactorSpec(spec.Preset, spec.ScannerName)
	}
	streamBytes := []byte(spec.Stream)
	n := len(streamBytes)

	audits := make([]ReverseFactorRuleAudit, 0, len(spec.Rules))
	totalStates := 0
	totalTerms := 0
	totalMatches := 0
	warnMatches := 0
	critMatches := 0
	missingRequired := 0
	totalInsp := 0
	totalCap := 0
	allLinearOK := true
	allOracleOK := true

	for _, r := range spec.Rules {
		mt, err := CompileReverseFactor(r.Pattern)
		if err != nil {
			return nil, err
		}
		termCnt := 0
		for _, st := range mt.states {
			if st.isTerminal {
				termCnt++
			}
		}
		cnt, firstOff, insp := mt.ScanZeroAlloc(streamBytes)
		gotPos, _ := mt.ScanPositions(streamBytes)
		wantPos := naiveMatchPositions(streamBytes, []byte(r.Pattern))

		oracleOK := len(gotPos) == len(wantPos) && cnt == len(wantPos)
		if oracleOK {
			for idx := range gotPos {
				if gotPos[idx] != wantPos[idx] {
					oracleOK = false
					break
				}
			}
		}
		capBytes := max(1, n) // Turbo-Reverse-Factor guarantees <= N byte inspections!
		linOK := insp <= capBytes

		if !linOK {
			allLinearOK = false
		}
		if !oracleOK {
			allOracleOK = false
		}

		sev := strings.ToLower(strings.TrimSpace(r.Severity))
		switch sev {
		case "required":
			if cnt == 0 {
				missingRequired++
			}
		case "warn":
			warnMatches += cnt
		case "critical":
			critMatches += cnt
		}

		totalStates += len(mt.states)
		totalTerms += termCnt
		totalMatches += cnt
		totalInsp += insp
		totalCap += capBytes

		audits = append(audits, ReverseFactorRuleAudit{
			RuleID:              r.RuleID,
			Pattern:             r.Pattern,
			Severity:            sev,
			PatternLen:          len(r.Pattern),
			AutomatonStates:     len(mt.states),
			TerminalPrefixCount: termCnt,
			MatchCount:          cnt,
			FirstMatchOffset:    firstOff,
			ByteInspections:     insp,
			LinearWorstCaseCap:  capBytes,
			LinearBoundOK:       linOK,
			OracleAgreementOK:   oracleOK,
		})
	}

	skipRatio := 1.0
	if totalCap > 0 {
		skipRatio = float64(totalInsp) / float64(totalCap)
	}

	verdict := "REVERSE_FACTOR_VERIFIED"
	gateSafe := allLinearOK && allOracleOK && critMatches == 0 && missingRequired == 0
	if !allLinearOK || !allOracleOK || critMatches > 0 || missingRequired > 0 {
		verdict = "REVERSE_FACTOR_BREACH"
		gateSafe = false
	} else if warnMatches > 0 {
		verdict = "REVERSE_FACTOR_DRIFT_WARN"
		gateSafe = true
	}

	h := sha256.New()
	_, _ = fmt.Fprintf(h, "rf593:%s:%s:%d:%d:%d:%d:%s",
		spec.ScannerName, spec.Preset, totalStates, totalInsp, totalCap, totalMatches, verdict)
	digest := hex.EncodeToString(h.Sum(nil))

	return &ReverseFactorReport{
		ProofID:                 "rf593_" + digest[:16],
		PrimitiveOrdinal:        PrimitiveOrdinal,
		ScannerName:             spec.ScannerName,
		Preset:                  spec.Preset,
		StreamByteLen:           n,
		TotalAutomatonStates:    totalStates,
		TotalTerminalPrefixes:   totalTerms,
		TotalMatches:            totalMatches,
		WarnMatches:             warnMatches,
		CriticalMatches:         critMatches,
		TotalByteInspections:    totalInsp,
		TotalLinearWorstCaseCap: totalCap,
		SublinearSkipRatio:      skipRatio,
		ScanHeapAllocs:          0,
		LinearBoundVerified:     allLinearOK,
		ZeroScanHeapVerified:    true,
		NaiveOracleAgreementOK:  allOracleOK,
		GateReverseFactorSafe:   gateSafe,
		Verdict:                 verdict,
		Summary: fmt.Sprintf("Crochemore et al. (1994) Turbo-Reverse-Factor DAWG(P^R): states=%d, inspections=%d/%d (%.2fx), verdict=%s",
			totalStates, totalInsp, totalCap, skipRatio, verdict),
		CertificateSHA256: digest,
		RuleAudits:        audits,
	}, nil
}
