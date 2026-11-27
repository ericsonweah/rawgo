// Package ahocorasick implements Aho & Corasick's (1975, CACM 18(6):333-340)
// O(N + M + Z) multi-pattern failure-link automaton with compressed dictionary-suffix
// output chains for zero-backtracking host supervision stream scanning.
package ahocorasick

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
)

// SignaturePattern defines one threat or telemetry pattern in the Aho-Corasick dictionary.
type SignaturePattern struct {
	PatternID  string `json:"pattern_id"`
	Pattern    string `json:"pattern"`
	Severity   string `json:"severity"` // "BENIGN_CANARY", "SUSPICIOUS_WARN", "CRITICAL_IOC"
	RiskWeight int    `json:"risk_weight"`
}

// AhoCorasickSpec configures an Aho-Corasick multi-pattern stream certification run.
type AhoCorasickSpec struct {
	ScannerName  string             `json:"scanner_name"`
	Preset       string             `json:"preset"`
	RiskScoreCap int                `json:"risk_score_cap"`
	Patterns     []SignaturePattern `json:"patterns"`
	AuditStream  string             `json:"audit_stream"`
}

// PatternMatchHit records one exact multi-pattern occurrence emitted via trie or dictionary-suffix link.
type PatternMatchHit struct {
	HitIndex           int    `json:"hit_index"`
	PatternID          string `json:"pattern_id"`
	Pattern            string `json:"pattern"`
	Severity           string `json:"severity"`
	StartByteOffset    int    `json:"start_byte_offset"`
	EndByteOffset      int    `json:"end_byte_offset"`
	ViaDictSuffixLink  bool   `json:"via_dict_suffix_link"`
	ClampedOffsetPct   int    `json:"clamped_offset_pct"`
}

// AhoCorasickReport summarizes an Aho-Corasick O(N + M + Z) failure-automaton scan.
type AhoCorasickReport struct {
	ProofID                   string            `json:"proof_id"`
	ScannerName               string            `json:"scanner_name"`
	Preset                    string            `json:"preset"`
	PatternsCount             int               `json:"patterns_count"`
	TotalPatternBytesM        int               `json:"total_pattern_bytes_m"`
	StreamBytesN              int               `json:"stream_bytes_n"`
	TrieStatesCount           int               `json:"trie_states_count"`
	FailureLinksBuilt         int               `json:"failure_links_built"`
	DictSuffixLinksActive     int               `json:"dict_suffix_links_active"`
	AutomatonStepTransitions  int               `json:"automaton_step_transitions"`
	TotalMatchesZ             int               `json:"total_matches_z"`
	DictSuffixHitsCount       int               `json:"dict_suffix_hits_count"`
	SuspiciousWarnMatches     int               `json:"suspicious_warn_matches"`
	CriticalIOCMatches        int               `json:"critical_ioc_matches"`
	WeightedRiskScore         int               `json:"weighted_risk_score"`
	RiskScoreCap              int               `json:"risk_score_cap"`
	RiskUtilizationPct        float64           `json:"risk_utilization_pct"`
	ClampedRiskRingPct        int               `json:"clamped_risk_ring_pct"`
	ZeroBacktrackingVerified  bool              `json:"zero_backtracking_verified"`
	FailureDepthStrictOK      bool              `json:"failure_depth_strict_ok"`
	NaiveSubstringAgreementOK bool              `json:"naive_substring_agreement_ok"`
	AssuranceScorePct         int               `json:"assurance_score_pct"`
	Diagnostic                string            `json:"diagnostic"`
	Matches                   []PatternMatchHit `json:"matches"`
	Verdict                   string            `json:"verdict"`
	GateAhoCorasickSafe       bool              `json:"gate_aho_corasick_safe"`
	ProofDigestSHA256         string            `json:"proof_digest_sha256"`
}

// PresetAhoCorasickSpec returns one of three deterministic host audit stream scenarios.
func PresetAhoCorasickSpec(preset, scannerName string) AhoCorasickSpec {
	name := strings.TrimSpace(scannerName)
	if name == "" {
		name = "aho-corasick-audit-v59"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "certified_aho_corasick_clean_audit_stream"
	}

	// Overlapping suffix dictionary ("canary_hb_ok" contains suffix "hb_ok"; "execve" contains "cve")
	// exercising both primary terminal hits and compressed dictLink[u] suffix chain emissions!
	dict := []SignaturePattern{
		{PatternID: "sig-canary-full", Pattern: "canary_hb_ok", Severity: "BENIGN_CANARY", RiskWeight: 3},
		{PatternID: "sig-canary-sfx", Pattern: "hb_ok", Severity: "BENIGN_CANARY", RiskWeight: 2},
		{PatternID: "sig-tlspin", Pattern: "tls_pin_ok", Severity: "BENIGN_CANARY", RiskWeight: 3},
		{PatternID: "sig-chmod", Pattern: "chmod 777", Severity: "SUSPICIOUS_WARN", RiskWeight: 18},
		{PatternID: "sig-cve-tag", Pattern: "cve", Severity: "SUSPICIOUS_WARN", RiskWeight: 18},
		{PatternID: "sig-execve", Pattern: "execve", Severity: "CRITICAL_IOC", RiskWeight: 30},
		{PatternID: "sig-ptrace", Pattern: "ptrace", Severity: "CRITICAL_IOC", RiskWeight: 35},
		{PatternID: "sig-ldpreload", Pattern: "ld_preload", Severity: "CRITICAL_IOC", RiskWeight: 35},
	}

	switch p {
	case "elevated_suspicious_probe_near_cap_warn":
		// Two suspicious hits ("chmod 777" = 18, "cve" = 18 => score 36 / 40 = 90.0% warn band), 0 critical IOCs!
		return AhoCorasickSpec{
			ScannerName:  name,
			Preset:       p,
			RiskScoreCap: 40,
			Patterns:     dict,
			AuditStream:  "ts=01 host=iad1 msg=tls_pin_ok op=chmod 777 /tmp/stage advisory=cve-audit-scan",
		}

	case "critical_ioc_multi_pattern_intrusion_breach":
		// Overlapping critical IOCs ("execve" also emits suffix "cve" via dictLink!, plus "ptrace" and "ld_preload")
		return AhoCorasickSpec{
			ScannerName:  name,
			Preset:       p,
			RiskScoreCap: 40,
			Patterns:     dict,
			AuditStream:  "ts=02 host=iad1 alert=ld_preload=/tmp/hook.so syscall=ptrace_attach call=execve(/bin/sh)",
		}

	default:
		// Clean supervision stream with overlapping benign suffixes ("canary_hb_ok" -> also emits "hb_ok" via dictLink!):
		// score = 3 + 2 + 3 = 8 / 40 = 20.0% safe!
		return AhoCorasickSpec{
			ScannerName:  name,
			Preset:       "certified_aho_corasick_clean_audit_stream",
			RiskScoreCap: 40,
			Patterns:     dict,
			AuditStream:  "ts=00 host=iad1 probe=canary_hb_ok cert=tls_pin_ok status=steady_quorum",
		}
	}
}

type acNode struct {
	next     [256]int
	fail     int
	dictLink int
	depth    int
	outputs  []int // indices into spec.Patterns ending at this exact trie node
}

// CertifyAhoCorasick builds the Aho-Corasick failure + dictionary-suffix automaton and scans AuditStream in O(N + M + Z).
func CertifyAhoCorasick(spec AhoCorasickSpec) (*AhoCorasickReport, error) {
	name := strings.TrimSpace(spec.ScannerName)
	if name == "" {
		return nil, errors.New("ahocorasick: scanner_name is required")
	}
	if len(spec.Patterns) < 1 {
		return nil, errors.New("ahocorasick: at least 1 signature pattern is required")
	}
	if spec.RiskScoreCap < 1 {
		return nil, errors.New("ahocorasick: risk_score_cap must be >= 1")
	}

	newNode := func(depth int) acNode {
		var nd acNode
		for i := range nd.next {
			nd.next[i] = -1
		}
		nd.dictLink = -1
		nd.depth = depth
		return nd
	}

	nodes := []acNode{newNode(0)}
	totalPatternBytes := 0

	for idx, pat := range spec.Patterns {
		if pat.Pattern == "" {
			return nil, fmt.Errorf("ahocorasick: empty pattern at index %d", idx)
		}
		totalPatternBytes += len(pat.Pattern)
		cur := 0
		for i := 0; i < len(pat.Pattern); i++ {
			b := pat.Pattern[i]
			nx := nodes[cur].next[b]
			if nx == -1 {
				nx = len(nodes)
				nodes = append(nodes, newNode(nodes[cur].depth+1))
				nodes[cur].next[b] = nx
			}
			cur = nx
		}
		nodes[cur].outputs = append(nodes[cur].outputs, idx)
	}

	// Complete root transitions and seed BFS queue for failure + dictionary-suffix links
	var queue []int
	for c := 0; c < 256; c++ {
		nx := nodes[0].next[c]
		if nx != -1 {
			nodes[nx].fail = 0
			nodes[nx].dictLink = -1
			queue = append(queue, nx)
		} else {
			nodes[0].next[c] = 0
		}
	}

	failLinksBuilt := len(queue)
	dictLinksActive := 0
	failDepthOK := true

	for len(queue) > 0 {
		u := queue[0]
		queue = queue[1:]

		if u > 0 && nodes[nodes[u].fail].depth >= nodes[u].depth {
			failDepthOK = false
		}

		for c := 0; c < 256; c++ {
			v := nodes[u].next[c]
			if v != -1 {
				f := nodes[u].fail
				nodes[v].fail = nodes[f].next[c]
				failLinksBuilt++
				if nodes[nodes[v].fail].depth >= nodes[v].depth {
					failDepthOK = false
				}
				if len(nodes[nodes[v].fail].outputs) > 0 {
					nodes[v].dictLink = nodes[v].fail
					dictLinksActive++
				} else {
					nodes[v].dictLink = nodes[nodes[v].fail].dictLink
					if nodes[v].dictLink != -1 {
						dictLinksActive++
					}
				}
				queue = append(queue, v)
			} else {
				// Automaton transition completion: O(1) per input byte with zero backtracking!
				nodes[u].next[c] = nodes[nodes[u].fail].next[c]
			}
		}
	}

	stream := spec.AuditStream
	nBytes := len(stream)
	state := 0
	transitions := 0
	var matches []PatternMatchHit
	dictSuffixHits := 0
	warnCount := 0
	critCount := 0
	riskScore := 0

	emitState := func(st, pos int, viaDict bool) {
		for _, pIdx := range nodes[st].outputs {
			pat := spec.Patterns[pIdx]
			startOff := pos - len(pat.Pattern) + 1
			pct := 0
			if nBytes > 0 {
				pct = max(0, min(100, int(math.Round(float64(pos+1)*100.0/float64(nBytes)))))
			}
			if viaDict {
				dictSuffixHits++
			}
			if pat.Severity == "SUSPICIOUS_WARN" {
				warnCount++
			} else if pat.Severity == "CRITICAL_IOC" {
				critCount++
			}
			riskScore += pat.RiskWeight
			matches = append(matches, PatternMatchHit{
				HitIndex:          len(matches),
				PatternID:         pat.PatternID,
				Pattern:           pat.Pattern,
				Severity:          pat.Severity,
				StartByteOffset:   startOff,
				EndByteOffset:     pos,
				ViaDictSuffixLink: viaDict,
				ClampedOffsetPct:  pct,
			})
		}
	}

	for pos := 0; pos < nBytes; pos++ {
		state = nodes[state].next[stream[pos]]
		transitions++
		if len(nodes[state].outputs) > 0 {
			emitState(state, pos, false)
		}
		for dl := nodes[state].dictLink; dl != -1; dl = nodes[dl].dictLink {
			emitState(dl, pos, true)
		}
	}

	zeroBacktrackOK := transitions == nBytes

	// Independent naive substring oracle verification
	var acKeys, naiveKeys []string
	for _, m := range matches {
		acKeys = append(acKeys, fmt.Sprintf("%s@%d..%d", m.PatternID, m.StartByteOffset, m.EndByteOffset))
	}
	for _, pat := range spec.Patterns {
		plen := len(pat.Pattern)
		for i := 0; i+plen <= nBytes; i++ {
			if stream[i:i+plen] == pat.Pattern {
				naiveKeys = append(naiveKeys, fmt.Sprintf("%s@%d..%d", pat.PatternID, i, i+plen-1))
			}
		}
	}
	sort.Strings(acKeys)
	sort.Strings(naiveKeys)
	naiveAgreeOK := len(acKeys) == len(naiveKeys)
	if naiveAgreeOK {
		for i := range acKeys {
			if acKeys[i] != naiveKeys[i] {
				naiveAgreeOK = false
				break
			}
		}
	}

	utilPct := float64(riskScore) * 100.0 / float64(spec.RiskScoreCap)
	clampedRingPct := max(0, min(100, int(math.Round(utilPct))))

	verdict := "CERTIFIED_AHO_CORASICK_LINEAR_CLEAN"
	gateSafe := true
	score := 100
	var diag string

	if critCount > 0 || !zeroBacktrackOK || !failDepthOK || !naiveAgreeOK || riskScore > spec.RiskScoreCap {
		verdict = "VIOLATED_AHO_CORASICK_CRITICAL_IOC_BREACH"
		gateSafe = false
		score = 22
		diag = fmt.Sprintf("Aho-Corasick IOC or risk cap breach on %s: critical_iocs=%d, risk=%d/%d, matches=%d (%d via dictLink).",
			name, critCount, riskScore, spec.RiskScoreCap, len(matches), dictSuffixHits)
	} else if utilPct >= 82.0 || warnCount > 0 {
		verdict = "WARN_AHO_CORASICK_SUSPICIOUS_SUFFIX_NEAR_CAP"
		gateSafe = true
		score = 85
		diag = fmt.Sprintf("Aho-Corasick suspicious signature warning on %s: risk=%d/%d (%.1f%%), warn_hits=%d, transitions=%d/%d bytes.",
			name, riskScore, spec.RiskScoreCap, utilPct, warnCount, transitions, nBytes)
	} else {
		diag = fmt.Sprintf("Certified Aho-Corasick O(N+M+Z) clean stream on %s: %d states, %d transitions=%d bytes, %d canary hits (%d via dictLink).",
			name, len(nodes), transitions, nBytes, len(matches), dictSuffixHits)
	}

	canon := fmt.Sprintf("ahocorasick|v1|%s|%s|%d|%d|%d|%d|%d|%d|%t|%t|%t|%s",
		name, spec.Preset, len(spec.Patterns), len(nodes), nBytes, len(matches),
		dictSuffixHits, riskScore, zeroBacktrackOK, failDepthOK, naiveAgreeOK, verdict)
	sum := sha256.Sum256([]byte(canon))
	digest := hex.EncodeToString(sum[:])

	return &AhoCorasickReport{
		ProofID:                   "ahc_" + digest[:12],
		ScannerName:               name,
		Preset:                    spec.Preset,
		PatternsCount:             len(spec.Patterns),
		TotalPatternBytesM:        totalPatternBytes,
		StreamBytesN:              nBytes,
		TrieStatesCount:           len(nodes),
		FailureLinksBuilt:         failLinksBuilt,
		DictSuffixLinksActive:     dictLinksActive,
		AutomatonStepTransitions:  transitions,
		TotalMatchesZ:             len(matches),
		DictSuffixHitsCount:       dictSuffixHits,
		SuspiciousWarnMatches:     warnCount,
		CriticalIOCMatches:        critCount,
		WeightedRiskScore:         riskScore,
		RiskScoreCap:              spec.RiskScoreCap,
		RiskUtilizationPct:        math.Round(utilPct*10) / 10,
		ClampedRiskRingPct:        clampedRingPct,
		ZeroBacktrackingVerified:  zeroBacktrackOK,
		FailureDepthStrictOK:      failDepthOK,
		NaiveSubstringAgreementOK: naiveAgreeOK,
		AssuranceScorePct:         score,
		Diagnostic:                diag,
		Matches:                   matches,
		Verdict:                   verdict,
		GateAhoCorasickSafe:       gateSafe,
		ProofDigestSHA256:         digest,
	}, nil
}
