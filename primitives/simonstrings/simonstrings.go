// Package simonstrings implements Imre Simon's (TCS 1994) Sparse Minimal-Transition
// String-Matching Automaton & Release-Stream Certifier (484th RawGo primitive).
//
// Zero external or sibling RawGo dependencies (100% Go standard library).
package simonstrings

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
)

// SimonRule defines one release-stream signature certified via Simon's sparse DFA.
type SimonRule struct {
	SigID    string `json:"sig_id"`
	Pattern  string `json:"pattern"`
	Severity string `json:"severity"` // "info", "warn", "critical"
	Weight   int    `json:"weight"`
}

// SimonSpec configures a Simon sparse-automaton release-stream certification run.
type SimonSpec struct {
	ScannerName string      `json:"scanner_name"`
	Preset      string      `json:"preset"`
	Stream      string      `json:"stream"`
	Signatures  []SimonRule `json:"signatures"`
	RiskCap     int         `json:"risk_cap"`
}

// SimonRuleStat records per-signature sparse transition counts and delay-bounded inspections.
type SimonRuleStat struct {
	SigID                 string  `json:"sig_id"`
	Pattern               string  `json:"pattern"`
	PatternLenM           int     `json:"pattern_len_m"`
	SpineEdgesM           int     `json:"spine_edges_m"`
	ElevatedBackEdges     int     `json:"elevated_back_edges"`
	FullByteDFATrans256   int     `json:"full_byte_dfa_trans_256"`
	Severity              string  `json:"severity"`
	MatchesFound          int     `json:"matches_found"`
	TransitionInspections int     `json:"transition_inspections"`
	DelayBoundCap2NMinus1 int     `json:"delay_bound_cap_2n_minus_1"`
	SavedDFATransitions   int     `json:"saved_dfa_transitions"`
	InspectionsPerByte    float64 `json:"inspections_per_byte"`
}

// SimonReport summarizes a Simon sparse-automaton certification proof (484th Primitive).
type SimonReport struct {
	ProofID                   string          `json:"proof_id"`
	ScannerName               string          `json:"scanner_name"`
	Preset                    string          `json:"preset"`
	SignaturesCount           int             `json:"signatures_count"`
	StreamBytesN              int             `json:"stream_bytes_n"`
	TotalSpineEdges           int             `json:"total_spine_edges"`
	TotalElevatedBackEdges    int             `json:"total_elevated_back_edges"`
	TotalFullByteDFATrans     int             `json:"total_full_byte_dfa_trans"`
	SavedSparseTransitions    int             `json:"saved_sparse_transitions"`
	TotalInspections          int             `json:"total_inspections"`
	TotalDelayBoundCap        int             `json:"total_delay_bound_cap"`
	TotalMatchesFound         int             `json:"total_matches_found"`
	BackEdgeWarnMatches       int             `json:"back_edge_warn_matches"`
	CriticalBreachMatches     int             `json:"critical_breach_matches"`
	WeightedRiskScore         int             `json:"weighted_risk_score"`
	RiskCap                   int             `json:"risk_cap"`
	RiskUtilizationPct        float64         `json:"risk_utilization_pct"`
	ClampedRiskRingPct        int             `json:"clamped_risk_ring_pct"`
	SparseBackEdgeBoundMOK    bool            `json:"sparse_back_edge_bound_m_ok"`
	HancartDelayTwoNMinus1OK  bool            `json:"hancart_delay_two_n_minus_1_ok"`
	NaiveOracleAgreementOK    bool            `json:"naive_oracle_agreement_ok"`
	AssuranceScorePct         int             `json:"assurance_score_pct"`
	Diagnostic                string          `json:"diagnostic"`
	RuleStats                 []SimonRuleStat `json:"rule_stats"`
	Verdict                   string          `json:"verdict"`
	GateSimonSafe             bool            `json:"gate_simon_safe"`
	ProofDigestSHA256         string          `json:"proof_digest_sha256"`
}

type simonBackEdge struct {
	ch     byte
	target int
}

// SimonAutomaton stores spine characters P[0..m-1] plus sparse backward lists for target >= 2.
type SimonAutomaton struct {
	pat               []byte
	back              [][]simonBackEdge // back[q] holds (c -> target >= 2), ordered by descending target
	elevatedBackCount int
}

// BuildSimonAutomaton constructs the minimal sparse Simon automaton for pat in O(m) space.
func BuildSimonAutomaton(pat []byte) *SimonAutomaton {
	m := len(pat)
	sa := &SimonAutomaton{
		pat:  append([]byte(nil), pat...),
		back: make([][]simonBackEdge, m+1),
	}
	if m == 0 {
		return sa
	}

	// Standard border table pi[0..m], pi[0] = -1.
	pi := make([]int, m+1)
	pi[0] = -1
	k := -1
	for i := 0; i < m; i++ {
		for k >= 0 && pat[k] != pat[i] {
			k = pi[k]
		}
		k++
		pi[i+1] = k
	}

	// At each state q in [1..m], walk proper borders b = pi[q], pi[b], ... >= 1:
	// the candidate character pat[b] transitions to b+1 >= 2 unless shadowed by
	// q's own spine char (when q < m) or an earlier longer border with the same byte!
	// Ordering from largest border b down to 1 yields descending target states (Hancart order).
	elevated := 0
	for q := 1; q <= m; q++ {
		var seen [8]uint32
		mark := func(c byte) { seen[c>>5] |= 1 << (c & 31) }
		has := func(c byte) bool { return (seen[c>>5] & (1 << (c & 31))) != 0 }
		if q < m {
			mark(pat[q]) // spine edge handles pat[q] -> q+1
		}
		for b := pi[q]; b >= 1; b = pi[b] {
			ch := pat[b]
			if !has(ch) {
				mark(ch)
				sa.back[q] = append(sa.back[q], simonBackEdge{ch: ch, target: b + 1})
				elevated++
			}
		}
	}
	sa.elevatedBackCount = elevated
	return sa
}

// Search executes Simon's sparse automaton over text, returning all match start positions
// and the number of character/transition inspections performed.
func (sa *SimonAutomaton) Search(text []byte) (matches []int, inspections int) {
	m := len(sa.pat)
	n := len(text)
	if m == 0 || n < m {
		return nil, 0
	}
	state := 0
	p0 := sa.pat[0]
	for i := 0; i < n; i++ {
		c := text[i]
		inspections++
		if state < m && c == sa.pat[state] {
			state++
		} else {
			nextState := 0
			for _, be := range sa.back[state] {
				inspections++
				if be.ch == c {
					nextState = be.target
					break
				}
			}
			if nextState == 0 && c == p0 {
				nextState = 1
			}
			state = nextState
		}
		if state == m {
			matches = append(matches, i-m+1)
		}
	}
	return matches, inspections
}

func naiveSimonPositions(text, pat []byte) []int {
	var out []int
	n, m := len(text), len(pat)
	if m == 0 || n < m {
		return out
	}
	for i := 0; i <= n-m; i++ {
		if bytes.Equal(text[i:i+m], pat) {
			out = append(out, i)
		}
	}
	return out
}

// PresetSimonSpec returns deterministic Simon sparse-automaton certification presets.
func PresetSimonSpec(preset, scannerName string) SimonSpec {
	name := strings.TrimSpace(scannerName)
	if name == "" {
		name = "simon-sparse-v70"
	}
	switch strings.TrimSpace(preset) {
	case "back_edge_reentry_near_cap_warn":
		stream := strings.Repeat("hdr=v2;oci=sha256:484simon;abacabac_reentry=1;slsa=ok;abaababa_back=1;", 12)
		return SimonSpec{
			ScannerName: name,
			Preset:      "back_edge_reentry_near_cap_warn",
			Stream:      stream,
			RiskCap:     100,
			Signatures: []SimonRule{
				{SigID: "SIM-SIG-01", Pattern: "oci=sha256:484simon", Severity: "info", Weight: 1},
				{SigID: "SIM-SIG-02", Pattern: "abacabac_reentry=1", Severity: "warn", Weight: 4},
				{SigID: "SIM-SIG-03", Pattern: "abaababa_back=1", Severity: "warn", Weight: 2},
				{SigID: "SIM-SIG-04", Pattern: "HOST_ROOT_BREAKOUT", Severity: "critical", Weight: 30},
			},
		}
	case "critical_tamper_simon_breach":
		stream := strings.Repeat("hdr=v2;oci=sha256:484simon;HOST_ROOT_BREAKOUT=1;FORGED_ATTESTATION=1;", 10)
		return SimonSpec{
			ScannerName: name,
			Preset:      "critical_tamper_simon_breach",
			Stream:      stream,
			RiskCap:     100,
			Signatures: []SimonRule{
				{SigID: "SIM-SIG-01", Pattern: "oci=sha256:484simon", Severity: "info", Weight: 1},
				{SigID: "SIM-SIG-02", Pattern: "abacabac_reentry=1", Severity: "warn", Weight: 4},
				{SigID: "SIM-SIG-03", Pattern: "HOST_ROOT_BREAKOUT=1", Severity: "critical", Weight: 15},
				{SigID: "SIM-SIG-04", Pattern: "FORGED_ATTESTATION=1", Severity: "critical", Weight: 15},
			},
		}
	default:
		stream := strings.Repeat("hdr=v2;oci=sha256:484simon;abacaba_clean=ok;slsa_provenance=verified;svcwork=nonroot;", 11)
		return SimonSpec{
			ScannerName: name,
			Preset:      "certified_simon_sparse_automaton_clean",
			Stream:      stream,
			RiskCap:     100,
			Signatures: []SimonRule{
				{SigID: "SIM-SIG-01", Pattern: "abacaba_clean=ok", Severity: "info", Weight: 1},
				{SigID: "SIM-SIG-02", Pattern: "oci=sha256:484simon", Severity: "info", Weight: 1},
				{SigID: "SIM-SIG-03", Pattern: "abacabac_reentry=1", Severity: "warn", Weight: 5},
				{SigID: "SIM-SIG-04", Pattern: "HOST_ROOT_BREAKOUT", Severity: "critical", Weight: 30},
			},
		}
	}
}

// CertifySimonStrings executes Simon sparse-automaton certification and verifies TCS 1994 bounds.
func CertifySimonStrings(spec SimonSpec) (*SimonReport, error) {
	name := strings.TrimSpace(spec.ScannerName)
	if name == "" {
		return nil, errors.New("simonstrings: scanner_name is required")
	}
	if len(spec.Stream) == 0 {
		return nil, errors.New("simonstrings: non-empty stream is required")
	}
	if len(spec.Signatures) == 0 {
		return nil, errors.New("simonstrings: at least one signature is required")
	}
	riskCap := spec.RiskCap
	if riskCap <= 0 {
		riskCap = 100
	}

	text := []byte(spec.Stream)
	n := len(text)
	sparseOK := true
	delayOK := true
	oracleOK := true

	stats := make([]SimonRuleStat, 0, len(spec.Signatures))
	totSpine := 0
	totElevated := 0
	totFullDFA := 0
	totInsp := 0
	totDelayCap := 0
	totMatches := 0
	warnMatches := 0
	critMatches := 0
	weightedRisk := 0

	for _, sig := range spec.Signatures {
		pat := []byte(sig.Pattern)
		m := len(pat)
		if m == 0 {
			return nil, fmt.Errorf("simonstrings: empty pattern in %s", sig.SigID)
		}
		aut := BuildSimonAutomaton(pat)
		matches, insp := aut.Search(text)
		naive := naiveSimonPositions(text, pat)

		// Simon Theorem 1 (TCS 1994): total elevated backward transitions (r >= 2) <= m - 1.
		if aut.elevatedBackCount > m-1 {
			sparseOK = false
		}
		delayCap := 2*n - 1
		if delayCap < 1 {
			delayCap = 1
		}
		if insp > delayCap {
			delayOK = false
		}
		if len(matches) != len(naive) {
			oracleOK = false
		} else {
			for idx := range matches {
				if matches[idx] != naive[idx] {
					oracleOK = false
					break
				}
			}
		}

		fullDFA := (m + 1) * 256
		savedTrans := fullDFA - (m + aut.elevatedBackCount)
		totSpine += m
		totElevated += aut.elevatedBackCount
		totFullDFA += fullDFA
		totInsp += insp
		totDelayCap += delayCap
		mc := len(matches)
		totMatches += mc
		switch sig.Severity {
		case "critical":
			critMatches += mc
		case "warn":
			warnMatches += mc
		}
		w := sig.Weight
		if w <= 0 {
			w = 1
		}
		weightedRisk += mc * w

		stats = append(stats, SimonRuleStat{
			SigID:                 sig.SigID,
			Pattern:               sig.Pattern,
			PatternLenM:           m,
			SpineEdgesM:           m,
			ElevatedBackEdges:     aut.elevatedBackCount,
			FullByteDFATrans256:   fullDFA,
			Severity:              sig.Severity,
			MatchesFound:          mc,
			TransitionInspections: insp,
			DelayBoundCap2NMinus1: delayCap,
			SavedDFATransitions:   savedTrans,
			InspectionsPerByte:    float64(insp) / float64(n),
		})
	}

	utilPct := (float64(weightedRisk) * 100.0) / float64(riskCap)
	ringPct := int(utilPct + 0.5)
	if ringPct < 0 {
		ringPct = 0
	} else if ringPct > 100 {
		ringPct = 100
	}

	verdict := "CERTIFIED_SIMON_SPARSE_AUTOMATON_CLEAN"
	safe := true
	if !sparseOK || !delayOK || !oracleOK || critMatches > 0 || weightedRisk > riskCap {
		verdict = "BREACH_SIMON_CRITICAL_TAMPER"
		safe = false
	} else if warnMatches > 0 || utilPct >= 75.0 {
		verdict = "WARN_SIMON_BACK_EDGE_NEAR_CAP"
		safe = true
	}

	assurance := 100
	if !safe {
		assurance = 24
	} else if verdict == "WARN_SIMON_BACK_EDGE_NEAR_CAP" {
		assurance = 84
	}

	savedTotal := totFullDFA - (totSpine + totElevated)
	diag := fmt.Sprintf("Simon Sparse Automaton %s on %s: N=%dB, spine=%d, elevatedBack=%d (saved %d vs full DFA), insp=%d<=%d, risk=%d/%d.",
		verdict, name, n, totSpine, totElevated, savedTotal, totInsp, totDelayCap, weightedRisk, riskCap)

	sum := sha256.Sum256([]byte(fmt.Sprintf("%s|%s|%d|%d|%d|%d|%v|%v|%v|%s",
		name, spec.Preset, n, totElevated, totInsp, weightedRisk, sparseOK, delayOK, oracleOK, verdict)))
	digest := hex.EncodeToString(sum[:])

	return &SimonReport{
		ProofID:                  "sim_" + digest[:12],
		ScannerName:              name,
		Preset:                   spec.Preset,
		SignaturesCount:          len(stats),
		StreamBytesN:             n,
		TotalSpineEdges:          totSpine,
		TotalElevatedBackEdges:   totElevated,
		TotalFullByteDFATrans:    totFullDFA,
		SavedSparseTransitions:   savedTotal,
		TotalInspections:         totInsp,
		TotalDelayBoundCap:       totDelayCap,
		TotalMatchesFound:        totMatches,
		BackEdgeWarnMatches:      warnMatches,
		CriticalBreachMatches:    critMatches,
		WeightedRiskScore:        weightedRisk,
		RiskCap:                  riskCap,
		RiskUtilizationPct:       utilPct,
		ClampedRiskRingPct:       ringPct,
		SparseBackEdgeBoundMOK:   sparseOK,
		HancartDelayTwoNMinus1OK: delayOK,
		NaiveOracleAgreementOK:   oracleOK,
		AssuranceScorePct:        assurance,
		Diagnostic:               diag,
		RuleStats:                stats,
		Verdict:                  verdict,
		GateSimonSafe:            safe,
		ProofDigestSHA256:        digest,
	}, nil
}
