// Package allauzenraffinot implements the Allauzen, Crochemore & Raffinot
// (SOFSEM 1999, LNCS 1725:291–306; J. Autom. Lang. Comb. 6(2):149–168, 2001)
// Backward Oracle Matching (BOM) Factor-Oracle string-matching certifier (597th RawGo primitive).
//
// Given a pattern P[0..m-1], BOM builds the Factor Oracle Oracle(P^R) on the reversed
// pattern P^R in O(m) time with strictly m+1 states and at most 2m-1 transitions.
// Because Fact(P^R) is a subset of L(Oracle(P^R)) and every transition strictly increases
// the state index (with only spine edges advancing by +1), scanning each alignment window
// T[pos..pos+m-1] right-to-left safely skips any suffix rejected by Oracle(P^R) and
// reaches state m after m steps if and only if T[pos..pos+m-1] == P, using 0 heap
// allocations during scanning.
package allauzenraffinot

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
)

// PrimitiveOrdinal is the canonical RawGo registry ordinal for allauzenraffinot.
const PrimitiveOrdinal = 597

// BOMAutomaton holds the compiled Factor Oracle Oracle(P^R) and KMP border shift for P.
type BOMAutomaton struct {
	pat             []byte
	m               int
	periodShift     int
	supply          []int32
	trans           [][256]int32
	transitionCount int
	externalCount   int
}

// BuildReverseFactorOracle constructs Oracle(P^R) using Allauzen-Crochemore-Raffinot's
// O(m)-time, (m+1)-state online factor-oracle construction.
func BuildReverseFactorOracle(pattern []byte) (*BOMAutomaton, error) {
	m := len(pattern)
	if m == 0 {
		return nil, errors.New("allauzenraffinot: pattern must be non-empty")
	}
	patCopy := append([]byte(nil), pattern...)

	supply := make([]int32, m+1)
	supply[0] = -1
	trans := make([][256]int32, m+1)
	for s := range trans {
		for c := 0; c < 256; c++ {
			trans[s][c] = -1
		}
	}

	totalTrans := 0
	extTrans := 0
	// Build Oracle(w) on w[i] = pattern[m-1-i]
	for i := 0; i < m; i++ {
		ch := patCopy[m-1-i]
		nextState := int32(i + 1)
		trans[i][ch] = nextState
		totalTrans++

		k := supply[i]
		for k > -1 && trans[k][ch] == -1 {
			trans[k][ch] = nextState
			totalTrans++
			extTrans++
			k = supply[k]
		}
		if k == -1 {
			supply[nextState] = 0
		} else {
			supply[nextState] = trans[k][ch]
		}
	}

	// Compute exact KMP border of P so full-window matches shift by period(P) >= 1.
	pi := make([]int, m)
	k := 0
	for i := 1; i < m; i++ {
		for k > 0 && patCopy[k] != patCopy[i] {
			k = pi[k-1]
		}
		if patCopy[k] == patCopy[i] {
			k++
		}
		pi[i] = k
	}
	period := m - pi[m-1]
	if period < 1 {
		period = 1
	}

	return &BOMAutomaton{
		pat:             patCopy,
		m:               m,
		periodShift:     period,
		supply:          supply,
		trans:           trans,
		transitionCount: totalTrans,
		externalCount:   extTrans,
	}, nil
}

// StateCount returns the exact number of states in Oracle(P^R) (always m+1).
func (b *BOMAutomaton) StateCount() int { return len(b.trans) }

// TransitionCount returns the total number of transitions in Oracle(P^R) (<= 2m-1).
func (b *BOMAutomaton) TransitionCount() int { return b.transitionCount }

// ExternalTransitionCount returns the number of non-spine supply-shortcut transitions (<= m-1).
func (b *BOMAutomaton) ExternalTransitionCount() int { return b.externalCount }

// AcceptsReversedFactor reports whether revSub (already in reversed order) is accepted by Oracle(P^R).
func (b *BOMAutomaton) AcceptsReversedFactor(revSub []byte) bool {
	q := int32(0)
	for i := 0; i < len(revSub); i++ {
		q = b.trans[q][revSub[i]]
		if q == -1 {
			return false
		}
	}
	return true
}

// VerifyFactorInclusion checks Theorem 1 of Allauzen-Crochemore-Raffinot (1999):
// every factor of P^R is accepted by Oracle(P^R), state count == m+1, and transitions <= 2m-1.
func (b *BOMAutomaton) VerifyFactorInclusion() bool {
	if b.StateCount() != b.m+1 || b.transitionCount > max(1, 2*b.m-1) {
		return false
	}
	rev := make([]byte, b.m)
	for i := 0; i < b.m; i++ {
		rev[i] = b.pat[b.m-1-i]
	}
	for l := 0; l < b.m; l++ {
		for r := l + 1; r <= b.m; r++ {
			if !b.AcceptsReversedFactor(rev[l:r]) {
				return false
			}
		}
	}
	return true
}

// SearchAllInto appends all 0-based match offsets of P in text into dst with 0 heap allocations
// when dst has sufficient capacity, returning (updated dst, byteInspections, windowShifts).
func (b *BOMAutomaton) SearchAllInto(text []byte, dst []int) ([]int, int, int) {
	n := len(text)
	m := b.m
	if n < m {
		return dst, 0, 0
	}
	inspections := 0
	shifts := 0
	pos := 0
	limit := n - m
	for pos <= limit {
		q := int32(0)
		j := m - 1
		for j >= 0 {
			inspections++
			q = b.trans[q][text[pos+j]]
			if q == -1 {
				break
			}
			j--
		}
		if j < 0 && int(q) == m {
			dst = append(dst, pos)
			pos += b.periodShift
		} else {
			pos += j + 1
		}
		shifts++
	}
	return dst, inspections, shifts
}

// SearchCountAndStats scans text with 0 heap allocations and returns (matches, inspections, shifts).
func (b *BOMAutomaton) SearchCountAndStats(text []byte) (int, int, int) {
	n := len(text)
	m := b.m
	if n < m {
		return 0, 0, 0
	}
	matches := 0
	inspections := 0
	shifts := 0
	pos := 0
	limit := n - m
	for pos <= limit {
		q := int32(0)
		j := m - 1
		for j >= 0 {
			inspections++
			q = b.trans[q][text[pos+j]]
			if q == -1 {
				break
			}
			j--
		}
		if j < 0 && int(q) == m {
			matches++
			pos += b.periodShift
		} else {
			pos += j + 1
		}
		shifts++
	}
	return matches, inspections, shifts
}

// NaiveFindAll is an independent O(n*m) reference oracle returning all match positions of pattern in text.
func NaiveFindAll(text, pattern []byte) []int {
	n, m := len(text), len(pattern)
	if m == 0 || n < m {
		return nil
	}
	var out []int
	for i := 0; i <= n-m; i++ {
		if bytes.Equal(text[i:i+m], pattern) {
			out = append(out, i)
		}
	}
	return out
}

// BOMRuleSpec defines one host audit stream signature scanned via Backward Oracle Matching.
type BOMRuleSpec struct {
	RuleID       string `json:"rule_id"`
	Severity     string `json:"severity"` // "advisory" or "critical"
	PatternASCII string `json:"pattern_ascii"`
	StreamASCII  string `json:"stream_ascii"`
}

// AllauzenRaffinotSpec configures a Backward Oracle Matching host-stream certification run.
type AllauzenRaffinotSpec struct {
	ScannerName          string        `json:"scanner_name"`
	Preset               string        `json:"preset"`
	Rules                []BOMRuleSpec `json:"rules"`
	MaxAdvisoryHits      int           `json:"max_advisory_hits"`
	RequireOracleCompact bool          `json:"require_oracle_compact"`
}

// BOMRuleAudit records per-signature Factor-Oracle invariants and scan telemetry.
type BOMRuleAudit struct {
	RuleID                string  `json:"rule_id"`
	Severity              string  `json:"severity"`
	PatternLen            int     `json:"pattern_len"`
	StreamLen             int     `json:"stream_len"`
	OracleStates          int     `json:"oracle_states"`
	OracleTransitions     int     `json:"oracle_transitions"`
	ExternalShortcuts     int     `json:"external_shortcuts"`
	MatchesFound          int     `json:"matches_found"`
	ByteInspections       int     `json:"byte_inspections"`
	WindowShifts          int     `json:"window_shifts"`
	InspectionRatio       float64 `json:"inspection_ratio"`
	FactorInclusionOK     bool    `json:"factor_inclusion_ok"`
	NaiveOracleMatched    bool    `json:"naive_oracle_matched"`
}

// AllauzenRaffinotReport summarizes a certified Allauzen-Crochemore-Raffinot (1999/2001) BOM scan.
type AllauzenRaffinotReport struct {
	ProofID                     string         `json:"proof_id"`
	PrimitiveOrdinal            int            `json:"primitive_ordinal"`
	ScannerName                 string         `json:"scanner_name"`
	Preset                      string         `json:"preset"`
	RuleCount                   int            `json:"rule_count"`
	TotalOracleStates           int            `json:"total_oracle_states"`
	TotalOracleTransitions      int            `json:"total_oracle_transitions"`
	TotalTransitionLinearCap    int            `json:"total_transition_linear_cap"`
	TotalStreamBytes            int            `json:"total_stream_bytes"`
	TotalByteInspections        int            `json:"total_byte_inspections"`
	AverageInspectionRatio      float64        `json:"average_inspection_ratio"`
	AdvisoryHits                int            `json:"advisory_hits"`
	CriticalHits                int            `json:"critical_hits"`
	ExactStateLinearityVerified bool           `json:"exact_state_linearity_verified"`
	TransitionCap2MMinus1OK     bool           `json:"transition_cap_2m_minus_1_ok"`
	FactorInclusionVerified     bool           `json:"factor_inclusion_verified"`
	NaiveOracleMatched          bool           `json:"naive_oracle_matched"`
	RuleAudits                  []BOMRuleAudit `json:"rule_audits"`
	Verdict                     string         `json:"verdict"`
	GateAllauzenRaffinotSafe    bool           `json:"gate_allauzen_raffinot_safe"`
	Diagnostic                  string         `json:"diagnostic"`
	ProofDigestSHA256           string         `json:"proof_digest_sha256"`
}

// PresetAllauzenRaffinotSpec returns deterministic equilibrium, advisory-drift, and critical-breach specs.
func PresetAllauzenRaffinotSpec(preset, scannerName string) AllauzenRaffinotSpec {
	if scannerName == "" {
		scannerName = "allauzenraffinot-597th"
	}
	cleanStreamA := "auditd: unit=rawxforge-agent.service op=stage_verify status=ok user=rawxapp euid=1001; " +
		"auditd: unit=nexos-web.service op=cutover status=healthy tls=v1.3 cipher=AES_256_GCM; " +
		"auditd: unit=rawnode-api.service op=healthz status=200 latency_ms=2;"
	cleanStreamB := "sshd[4102]: Accepted publickey for rawxapp from 10.24.0.8 port 51920 ssh2: ED25519; " +
		"systemd[1]: Started rawxforge-agent.service - RawXForge Host Supervisor; " +
		"kernel: nf_tables: table=rawx_egress policy=strict verdict=accept;"
	cleanStreamC := "oci-layer: sha256=8f4c19a2bb07 manifest=verified slsa=v1.0 zero_third_party=true; " +
		"acme-http01: domain=staging.pilot.internal cert=ecdsa-p256 sni=active;"

	switch preset {
	case "drift_bom_sysctl_warn":
		return AllauzenRaffinotSpec{
			ScannerName:          scannerName,
			Preset:               "drift_bom_sysctl_warn",
			MaxAdvisoryHits:      1,
			RequireOracleCompact: true,
			Rules: []BOMRuleSpec{
				{
					RuleID:       "bom-sysctl-tcp-tw-reuse",
					Severity:     "advisory",
					PatternASCII: "net.ipv4.tcp_tw_reuse=1",
					StreamASCII:  cleanStreamA + " sysctl: net.ipv4.tcp_tw_reuse=1; retry sysctl: net.ipv4.tcp_tw_reuse=1;",
				},
				{
					RuleID:       "bom-ld-preload-hijack",
					Severity:     "critical",
					PatternASCII: "LD_PRELOAD=/tmp/.rogue.so",
					StreamASCII:  cleanStreamB,
				},
				{
					RuleID:       "bom-ptrace-scope-zero",
					Severity:     "advisory",
					PatternASCII: "kernel.yama.ptrace_scope=0",
					StreamASCII:  cleanStreamC + " sysctl: kernel.yama.ptrace_scope=0;",
				},
			},
		}
	case "breach_bom_rootkit_critical":
		return AllauzenRaffinotSpec{
			ScannerName:          scannerName,
			Preset:               "breach_bom_rootkit_critical",
			MaxAdvisoryHits:      1,
			RequireOracleCompact: true,
			Rules: []BOMRuleSpec{
				{
					RuleID:       "bom-sysctl-tcp-tw-reuse",
					Severity:     "advisory",
					PatternASCII: "net.ipv4.tcp_tw_reuse=1",
					StreamASCII:  cleanStreamA,
				},
				{
					RuleID:       "bom-ld-preload-hijack",
					Severity:     "critical",
					PatternASCII: "LD_PRELOAD=/tmp/.rogue.so",
					StreamASCII:  cleanStreamB + " env: LD_PRELOAD=/tmp/.rogue.so exec=/bin/sh;",
				},
				{
					RuleID:       "bom-uid0- unauthorized-escalate",
					Severity:     "critical",
					PatternASCII: "uid=0(root) euid=0(root) suid_bypass",
					StreamASCII:  cleanStreamC + " audit: uid=0(root) euid=0(root) suid_bypass=1;",
				},
			},
		}
	default:
		return AllauzenRaffinotSpec{
			ScannerName:          scannerName,
			Preset:               "clean_bom_factor_oracle",
			MaxAdvisoryHits:      1,
			RequireOracleCompact: true,
			Rules: []BOMRuleSpec{
				{
					RuleID:       "bom-sysctl-tcp-tw-reuse",
					Severity:     "advisory",
					PatternASCII: "net.ipv4.tcp_tw_reuse=1",
					StreamASCII:  cleanStreamA,
				},
				{
					RuleID:       "bom-ld-preload-hijack",
					Severity:     "critical",
					PatternASCII: "LD_PRELOAD=/tmp/.rogue.so",
					StreamASCII:  cleanStreamB,
				},
				{
					RuleID:       "bom-uid0-unauthorized-escalate",
					Severity:     "critical",
					PatternASCII: "uid=0(root) euid=0(root) suid_bypass",
					StreamASCII:  cleanStreamC,
				},
			},
		}
	}
}

// CertifyAllauzenRaffinot executes Backward Oracle Matching across all configured host stream rules.
func CertifyAllauzenRaffinot(spec AllauzenRaffinotSpec) (*AllauzenRaffinotReport, error) {
	if len(spec.Rules) == 0 {
		return nil, errors.New("allauzenraffinot: at least one BOM rule is required")
	}
	if spec.ScannerName == "" {
		spec.ScannerName = "allauzenraffinot-597th"
	}
	if spec.Preset == "" {
		spec.Preset = "clean_bom_factor_oracle"
	}

	audits := make([]BOMRuleAudit, 0, len(spec.Rules))
	totalStates := 0
	totalTrans := 0
	totalTransCap := 0
	totalBytes := 0
	totalInsp := 0
	advisoryHits := 0
	criticalHits := 0
	stateLinOK := true
	transCapOK := true
	inclusionAllOK := true
	oracleAllOK := true

	var matchScratch []int
	for _, r := range spec.Rules {
		pat := []byte(r.PatternASCII)
		txt := []byte(r.StreamASCII)
		bom, err := BuildReverseFactorOracle(pat)
		if err != nil {
			return nil, fmt.Errorf("rule %s: %w", r.RuleID, err)
		}
		incOK := bom.VerifyFactorInclusion()
		if !incOK {
			inclusionAllOK = false
		}
		if bom.StateCount() != len(pat)+1 {
			stateLinOK = false
		}
		capTrans := max(1, 2*len(pat)-1)
		if bom.TransitionCount() > capTrans {
			transCapOK = false
		}

		matchScratch = matchScratch[:0]
		var insp, shifts int
		matchScratch, insp, shifts = bom.SearchAllInto(txt, matchScratch)
		want := NaiveFindAll(txt, pat)
		matchedOracle := len(matchScratch) == len(want)
		if matchedOracle {
			for idx := range want {
				if matchScratch[idx] != want[idx] {
					matchedOracle = false
					break
				}
			}
		}
		if !matchedOracle {
			oracleAllOK = false
		}

		hits := len(matchScratch)
		if r.Severity == "critical" {
			criticalHits += hits
		} else {
			advisoryHits += hits
		}

		ratio := 0.0
		if len(txt) > 0 {
			ratio = float64(insp) / float64(len(txt))
		}
		totalStates += bom.StateCount()
		totalTrans += bom.TransitionCount()
		totalTransCap += capTrans
		totalBytes += len(txt)
		totalInsp += insp

		audits = append(audits, BOMRuleAudit{
			RuleID:             r.RuleID,
			Severity:           r.Severity,
			PatternLen:         len(pat),
			StreamLen:          len(txt),
			OracleStates:       bom.StateCount(),
			OracleTransitions:  bom.TransitionCount(),
			ExternalShortcuts:  bom.ExternalTransitionCount(),
			MatchesFound:       hits,
			ByteInspections:    insp,
			WindowShifts:       shifts,
			InspectionRatio:    ratio,
			FactorInclusionOK:  incOK,
			NaiveOracleMatched: matchedOracle,
		})
	}

	avgRatio := 0.0
	if totalBytes > 0 {
		avgRatio = float64(totalInsp) / float64(totalBytes)
	}

	invariantsOK := stateLinOK && transCapOK && inclusionAllOK && oracleAllOK
	verdict := "BOM_ORACLE_VERIFIED"
	gateSafe := true
	diag := fmt.Sprintf("Allauzen-Crochemore-Raffinot BOM Factor-Oracle verified (%d states, %d/%d transitions, ratio=%.3f, 0 critical hits).",
		totalStates, totalTrans, totalTransCap, avgRatio)

	switch {
	case !invariantsOK || criticalHits > 0:
		verdict = "BOM_CRITICAL_BREACH"
		gateSafe = false
		diag = fmt.Sprintf("BOM critical signature or invariant breach detected (critical_hits=%d, invariants_ok=%v).", criticalHits, invariantsOK)
	case advisoryHits > spec.MaxAdvisoryHits:
		verdict = "BOM_ADVISORY_WARN"
		gateSafe = false
		diag = fmt.Sprintf("BOM advisory drift threshold exceeded (%d advisory hits > cap %d).", advisoryHits, spec.MaxAdvisoryHits)
	}

	h := sha256.New()
	_, _ = fmt.Fprintf(h, "allauzenraffinot-597|%s|%s|%d|%d|%d|%d|%d|%s",
		spec.ScannerName, spec.Preset, totalStates, totalTrans, totalInsp, advisoryHits, criticalHits, verdict)
	digest := hex.EncodeToString(h.Sum(nil))

	return &AllauzenRaffinotReport{
		ProofID:                     "bom_" + digest[:16],
		PrimitiveOrdinal:            PrimitiveOrdinal,
		ScannerName:                 spec.ScannerName,
		Preset:                      spec.Preset,
		RuleCount:                   len(audits),
		TotalOracleStates:           totalStates,
		TotalOracleTransitions:      totalTrans,
		TotalTransitionLinearCap:    totalTransCap,
		TotalStreamBytes:            totalBytes,
		TotalByteInspections:        totalInsp,
		AverageInspectionRatio:      avgRatio,
		AdvisoryHits:                advisoryHits,
		CriticalHits:                criticalHits,
		ExactStateLinearityVerified: stateLinOK,
		TransitionCap2MMinus1OK:     transCapOK,
		FactorInclusionVerified:     inclusionAllOK,
		NaiveOracleMatched:          oracleAllOK,
		RuleAudits:                  audits,
		Verdict:                     verdict,
		GateAllauzenRaffinotSafe:    gateSafe,
		Diagnostic:                  diag,
		ProofDigestSHA256:           digest,
	}, nil
}
