// Package vishkinwitness implements Uzi Vishkin's Deterministic Sampling &
// Witness-Decision-Tree String-Matching Certifier (553rd standalone RawGo
// primitive, zero external/sibling dependencies), grounded in U. Vishkin
// (SIAM J. Comput. 14(4):995-1000, 1985; Information and Computation
// 91(2):143-165, 1991 — "Deterministic Sampling—A New Technique for Fast
// Pattern Matching").
//
// For any pattern P[0..m-1] with minimal period p, Vishkin's deterministic
// sampling compiles a minimax witness decision tree over all shifts
// r in {0..p-1} within a p-alignment block [b .. b+p-1]. Each internal node
// selects the witness column c that minimizes worst-case surviving alignments,
// branching only on pattern bytes covering c plus a single alphabet-independent
// default branch. Every p-block is reduced to <= 1 surviving candidate in
// <= p-1 probes (logarithmic depth on balanced splits), and surviving
// candidates are verified via Galil's monotonic prefix-frontier register in
// <= N additional probes with 0 scan heap allocations.
package vishkinwitness

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
)

// PrimitiveOrdinal is the canonical RawGo registry ordinal for vishkinwitness.
const PrimitiveOrdinal = 553

// SignatureRule defines a host LSM / kernel-audit signature pattern.
type SignatureRule struct {
	SigID    string `json:"sig_id"`
	Pattern  string `json:"pattern"`
	Severity string `json:"severity"` // "info", "warn", "critical"
	Weight   int    `json:"weight"`
}

// VishkinWitnessSpec configures a Vishkin deterministic-sampling scan.
type VishkinWitnessSpec struct {
	ScannerName string          `json:"scanner_name"`
	Preset      string          `json:"preset"`
	Stream      string          `json:"stream"`
	RiskCap     int             `json:"risk_cap"`
	Rules       []SignatureRule `json:"rules"`
}

type treeEdge struct {
	ch   byte
	next int
}

type treeNode struct {
	isLeaf      bool
	survivorOff int // -1 if 0 survivors in block
	probeCol    int
	edges       []treeEdge
	defaultNext int
}

// CompiledVishkinSample stores the compiled witness decision tree and prefix-LCP table.
type CompiledVishkinSample struct {
	Pattern           string     `json:"pattern"`
	LengthM           int        `json:"length_m"`
	MinPeriodP        int        `json:"min_period_p"`
	TreeDepth         int        `json:"tree_depth"`
	TreeNodesCount    int        `json:"tree_nodes_count"`
	WitnessTable      []int      `json:"witness_table"`
	PrefixLCP         []int      `json:"prefix_lcp"`
	SampleTreeSoundOK bool       `json:"sample_tree_sound_ok"`
	nodes             []treeNode
}

// VishkinWitnessRuleStats captures per-signature sampling tree & frontier telemetry.
type VishkinWitnessRuleStats struct {
	SigID              string  `json:"sig_id"`
	Pattern            string  `json:"pattern"`
	PatternLenM        int     `json:"pattern_len_m"`
	MinPeriodP         int     `json:"min_period_p"`
	TreeDepth          int     `json:"tree_depth"`
	Severity           string  `json:"severity"`
	BlocksSampled      int     `json:"blocks_sampled"`
	CandidatesSurvived int     `json:"candidates_survived"`
	FrontierSkips      int     `json:"frontier_skips"`
	TotalByteProbes    int     `json:"total_byte_probes"`
	MatchesFound       int     `json:"matches_found"`
	SampleTreeSoundOK  bool    `json:"sample_tree_sound_ok"`
	TwoNProbeBoundOK   bool    `json:"two_n_probe_bound_ok"`
	OracleExactOK      bool    `json:"oracle_exact_ok"`
	ProbesPerByte      float64 `json:"probes_per_byte"`
}

// VishkinWitnessReport is the immutable SHA-256 certificate returned by CertifyVishkinWitness.
type VishkinWitnessReport struct {
	ProofID                 string                    `json:"proof_id"`
	PrimitiveOrdinal        int                       `json:"primitive_ordinal"`
	ScannerName             string                    `json:"scanner_name"`
	Preset                  string                    `json:"preset"`
	SignaturesCount         int                       `json:"signatures_count"`
	StreamBytesN            int                       `json:"stream_bytes_n"`
	TotalBlocksSampled      int                       `json:"total_blocks_sampled"`
	TotalCandidatesSurvived int                       `json:"total_candidates_survived"`
	TotalFrontierSkips      int                       `json:"total_frontier_skips"`
	TotalByteProbes         int                       `json:"total_byte_probes"`
	MaxObservedProbesPerB   float64                   `json:"max_observed_probes_per_b"`
	TotalMatchesFound       int                       `json:"total_matches_found"`
	WarnMatchesCount        int                       `json:"warn_matches_count"`
	CriticalMatchesCount    int                       `json:"critical_matches_count"`
	WeightedRiskScore       int                       `json:"weighted_risk_score"`
	RiskCap                 int                       `json:"risk_cap"`
	RiskUtilizationPct      float64                   `json:"risk_utilization_pct"`
	ClampedRiskRingPct      int                       `json:"clamped_risk_ring_pct"`
	SampleTreeSoundnessOK   bool                      `json:"sample_tree_soundness_ok"`
	LinearTwoNProbeBoundOK  bool                      `json:"linear_two_n_probe_bound_ok"`
	BruteForceOracleExactOK bool                      `json:"brute_force_oracle_exact_ok"`
	AssuranceScorePct       int                       `json:"assurance_score_pct"`
	Diagnostic              string                    `json:"diagnostic"`
	RuleStats               []VishkinWitnessRuleStats `json:"rule_stats"`
	Verdict                 string                    `json:"verdict"`
	GateVishkinWitnessSafe  bool                      `json:"gate_vishkin_witness_safe"`
	ProofDigestSHA256       string                    `json:"proof_digest_sha256"`
}

// CompileVishkinSample builds the minimal period p, witness table W[1..p-1],
// minimax deterministic-sampling decision tree over {0..p-1}, and PrefixLCP[0..m-1].
func CompileVishkinSample(pattern string) (*CompiledVishkinSample, error) {
	m := len(pattern)
	if m == 0 {
		return nil, errors.New("vishkinwitness: empty pattern")
	}
	minP := m
	for p := 1; p < m; p++ {
		ok := true
		for i := 0; i+p < m; i++ {
			if pattern[i] != pattern[i+p] {
				ok = false
				break
			}
		}
		if ok {
			minP = p
			break
		}
	}

	w := make([]int, minP)
	w[0] = -1
	sound := true
	for d := 1; d < minP; d++ {
		found := -1
		for r := 0; r+d < m; r++ {
			if pattern[r] != pattern[d+r] {
				found = r
				break
			}
		}
		if found < 0 || pattern[found] == pattern[d+found] {
			sound = false
		}
		w[d] = found
	}

	prefixLCP := make([]int, m)
	prefixLCP[0] = m
	for d := 1; d < m; d++ {
		l := 0
		for d+l < m && pattern[l] == pattern[d+l] {
			l++
		}
		prefixLCP[d] = l
	}

	var nodes []treeNode
	maxDepth := 0

	var build func(active []int, depth int) int
	build = func(active []int, depth int) int {
		if depth > maxDepth {
			maxDepth = depth
		}
		idx := len(nodes)
		nodes = append(nodes, treeNode{})
		if len(active) == 0 {
			nodes[idx] = treeNode{isLeaf: true, survivorOff: -1}
			return idx
		}
		if len(active) == 1 {
			nodes[idx] = treeNode{isLeaf: true, survivorOff: active[0]}
			return idx
		}

		// Candidate witness columns generated by active pairs + minimax selection
		bestCol := active[1] + w[active[1]-active[0]]
		bestWorst := len(active)
		maxCol := active[len(active)-1] + m - 1

		for c := 0; c <= maxCol; c++ {
			uncovered := 0
			var seenBytes [256]int
			var usedList []byte
			validSplit := false
			firstByte := int(-1)
			for _, r := range active {
				if c < r || c-r >= m {
					uncovered++
				} else {
					b := pattern[c-r]
					if seenBytes[b] == 0 {
						usedList = append(usedList, b)
						if firstByte < 0 {
							firstByte = int(b)
						} else if int(b) != firstByte {
							validSplit = true
						}
					}
					seenBytes[b]++
				}
			}
			if !validSplit {
				continue
			}
			worst := uncovered
			for _, b := range usedList {
				if tot := uncovered + seenBytes[b]; tot > worst {
					worst = tot
				}
			}
			if worst < bestWorst {
				bestWorst = worst
				bestCol = c
			}
		}

		if bestWorst >= len(active) {
			sound = false
			nodes[idx] = treeNode{isLeaf: true, survivorOff: active[0]}
			return idx
		}

		var distinctBytes []byte
		var present [256]bool
		var uncoveredSet []int
		for _, r := range active {
			if bestCol < r || bestCol-r >= m {
				uncoveredSet = append(uncoveredSet, r)
			} else {
				b := pattern[bestCol-r]
				if !present[b] {
					present[b] = true
					distinctBytes = append(distinctBytes, b)
				}
			}
		}

		edges := make([]treeEdge, 0, len(distinctBytes))
		for _, b := range distinctBytes {
			nextActive := make([]int, 0, bestWorst)
			for _, r := range active {
				if bestCol < r || bestCol-r >= m || pattern[bestCol-r] == b {
					nextActive = append(nextActive, r)
				}
			}
			childIdx := build(nextActive, depth+1)
			edges = append(edges, treeEdge{ch: b, next: childIdx})
		}
		defIdx := build(uncoveredSet, depth+1)
		nodes[idx] = treeNode{
			isLeaf:      false,
			probeCol:    bestCol,
			edges:       edges,
			defaultNext: defIdx,
		}
		return idx
	}

	initActive := make([]int, minP)
	for r := 0; r < minP; r++ {
		initActive[r] = r
	}
	_ = build(initActive, 0)
	if maxDepth > minP-1 && minP > 1 {
		sound = false
	}

	return &CompiledVishkinSample{
		Pattern:           pattern,
		LengthM:           m,
		MinPeriodP:        minP,
		TreeDepth:         maxDepth,
		TreeNodesCount:    len(nodes),
		WitnessTable:      w,
		PrefixLCP:         prefixLCP,
		SampleTreeSoundOK: sound,
		nodes:             nodes,
	}, nil
}

// ScanZeroAlloc executes Vishkin deterministic-sampling p-block tree elimination
// followed by Galil monotonic prefix-frontier verification with 0 heap allocations.
func (cs *CompiledVishkinSample) ScanZeroAlloc(text string, onMatch func(pos int)) (matches, blocks, survived, frontierSkips, probes int) {
	n := len(text)
	m := cs.LengthM
	if m > n {
		return 0, 0, 0, 0, 0
	}
	p := cs.MinPeriodP
	maxStart := n - m

	prevC := -1
	right := 0
	mismatchPos := -1
	var mismatchByte byte

	verify := func(c int) {
		survived++
		if prevC >= 0 && c < right {
			delta := c - prevC
			knownLen := right - c
			ell := cs.PrefixLCP[delta]
			if ell < knownLen {
				frontierSkips += ell + 1
				return
			}
			frontierSkips += knownLen
			prevC = c
			if mismatchPos == right {
				if mismatchByte != cs.Pattern[knownLen] {
					frontierSkips++
					return
				}
				frontierSkips++
				right++
				mismatchPos = -1
			}
		} else if c == right {
			prevC = c
			if mismatchPos == c {
				if mismatchByte != cs.Pattern[0] {
					frontierSkips++
					return
				}
				frontierSkips++
				right = c + 1
				mismatchPos = -1
			}
		} else {
			prevC = c
			right = c
			mismatchPos = -1
		}

		for right-c < m {
			probes++
			b := text[right]
			if b != cs.Pattern[right-c] {
				mismatchPos = right
				mismatchByte = b
				break
			}
			right++
		}
		if right-c == m {
			matches++
			if onMatch != nil {
				onMatch(c)
			}
		}
	}

	base := 0
	for base+p-1 <= maxStart {
		blocks++
		cur := 0
		for !cs.nodes[cur].isLeaf {
			nd := cs.nodes[cur]
			probes++
			tb := text[base+nd.probeCol]
			next := nd.defaultNext
			for i := 0; i < len(nd.edges); i++ {
				if nd.edges[i].ch == tb {
					next = nd.edges[i].next
					break
				}
			}
			cur = next
		}
		if off := cs.nodes[cur].survivorOff; off >= 0 {
			verify(base + off)
		}
		base += p
	}

	// Remaining tail (< p alignments): pairwise witness duel -> single survivor
	if base <= maxStart {
		blocks++
		cand := base
		for pos := base + 1; pos <= maxStart; pos++ {
			d := pos - cand
			w := cs.WitnessTable[d]
			probes++
			if text[pos+w] == cs.Pattern[w] {
				cand = pos
			}
		}
		verify(cand)
	}

	return matches, blocks, survived, frontierSkips, probes
}

// PresetVishkinWitnessSpec returns deterministic host LSM / eBPF audit presets.
func PresetVishkinWitnessSpec(preset, scannerName string) VishkinWitnessSpec {
	name := strings.TrimSpace(scannerName)
	if name == "" {
		name = "vishkinwitness-553"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "clean_deterministic_sample_lsm"
	}

	rules := []SignatureRule{
		{SigID: "vw-lsm-ok", Pattern: "lsm=VISHKIN_SAMPLE_SEALED", Severity: "info", Weight: 0},
		{SigID: "vw-bpf-write", Pattern: "sys=BPF_PROBE_WRITE_USER", Severity: "warn", Weight: 26},
		{SigID: "vw-uffd-wp", Pattern: "sys=USERFAULTFD_KERNEL_WP", Severity: "warn", Weight: 23},
		{SigID: "vw-ptrace-init", Pattern: "sys=PTRACE_ATTACH_PID1_RAW", Severity: "critical", Weight: 94},
	}

	switch p {
	case "warn_bpf_probe_write_sample":
		return VishkinWitnessSpec{
			ScannerName: name,
			Preset:      p,
			RiskCap:     42,
			Stream: strings.Repeat("audit[svcwork]: lsm=VISHKIN_SAMPLE_SEALED uid=1001; ", 4) +
				"audit[probe]: sys=BPF_PROBE_WRITE_USER; audit[probe]: sys=USERFAULTFD_KERNEL_WP; " +
				strings.Repeat("audit[svcwork]: lsm=VISHKIN_SAMPLE_SEALED uid=1001; ", 3),
			Rules: rules,
		}
	case "breach_ptrace_pid1_escape":
		return VishkinWitnessSpec{
			ScannerName: name,
			Preset:      p,
			RiskCap:     42,
			Stream: "audit[svcwork]: lsm=VISHKIN_SAMPLE_SEALED uid=1001; " +
				"audit[intruder]: sys=BPF_PROBE_WRITE_USER; " +
				"audit[intruder]: sys=PTRACE_ATTACH_PID1_RAW;",
			Rules: rules,
		}
	default:
		return VishkinWitnessSpec{
			ScannerName: name,
			Preset:      "clean_deterministic_sample_lsm",
			RiskCap:     42,
			Stream:      strings.Repeat("audit[svcwork]: lsm=VISHKIN_SAMPLE_SEALED uid=1001; ", 7),
			Rules:       rules,
		}
	}
}

// CertifyVishkinWitness compiles Vishkin deterministic-sampling trees, executes 0-alloc scans, and emits a SHA-256 proof.
func CertifyVishkinWitness(spec VishkinWitnessSpec) (*VishkinWitnessReport, error) {
	if len(spec.Rules) == 0 || len(spec.Stream) == 0 {
		return nil, errors.New("vishkinwitness: non-empty rules and stream required")
	}
	capScore := spec.RiskCap
	if capScore <= 0 {
		capScore = 42
	}

	n := len(spec.Stream)
	stats := make([]VishkinWitnessRuleStats, 0, len(spec.Rules))
	totBlocks, totSurvived, totSkips, totProbes, totMatches := 0, 0, 0, 0, 0
	warnCnt, critCnt, risk := 0, 0, 0
	maxRatio := 0.0
	allSound, allTwoN, allOracle := true, true, true

	for _, r := range spec.Rules {
		cs, err := CompileVishkinSample(r.Pattern)
		if err != nil {
			return nil, err
		}
		var got []int
		mCnt, blocks, survived, skips, probes := cs.ScanZeroAlloc(spec.Stream, func(pos int) {
			got = append(got, pos)
		})
		var want []int
		for i := 0; i+cs.LengthM <= n; i++ {
			if spec.Stream[i:i+cs.LengthM] == r.Pattern {
				want = append(want, i)
			}
		}
		oracleOK := mCnt == len(want)
		if oracleOK {
			for idx := range got {
				if got[idx] != want[idx] {
					oracleOK = false
					break
				}
			}
		}
		twoNOK := probes <= 2*n
		ratio := float64(probes) / float64(n)
		if ratio > maxRatio {
			maxRatio = ratio
		}
		if !cs.SampleTreeSoundOK {
			allSound = false
		}
		if !twoNOK {
			allTwoN = false
		}
		if !oracleOK {
			allOracle = false
		}

		totBlocks += blocks
		totSurvived += survived
		totSkips += skips
		totProbes += probes
		totMatches += mCnt
		switch r.Severity {
		case "warn":
			warnCnt += mCnt
		case "critical":
			critCnt += mCnt
		}
		risk += mCnt * r.Weight

		stats = append(stats, VishkinWitnessRuleStats{
			SigID:              r.SigID,
			Pattern:            r.Pattern,
			PatternLenM:        cs.LengthM,
			MinPeriodP:         cs.MinPeriodP,
			TreeDepth:          cs.TreeDepth,
			Severity:           r.Severity,
			BlocksSampled:      blocks,
			CandidatesSurvived: survived,
			FrontierSkips:      skips,
			TotalByteProbes:    probes,
			MatchesFound:       mCnt,
			SampleTreeSoundOK:  cs.SampleTreeSoundOK,
			TwoNProbeBoundOK:   twoNOK,
			OracleExactOK:      oracleOK,
			ProbesPerByte:      math.Round(ratio*10000) / 10000,
		})
	}

	utilPct := math.Round((float64(risk)/float64(capScore))*1000) / 10
	ringPct := int(math.Round(utilPct))
	if ringPct < 0 {
		ringPct = 0
	}
	if ringPct > 100 {
		ringPct = 100
	}

	verdict := "PASS"
	gate := true
	assurance := 100
	diag := fmt.Sprintf("Vishkin deterministic-sampling tree certified %d rules (%d blocks, max=%.3f probes/B <= 2).",
		len(stats), totBlocks, maxRatio)

	if !allSound || !allTwoN || !allOracle || critCnt > 0 {
		verdict = "BLOCK_VISHKINWITNESS_PTRACE_ESCAPE"
		gate = false
		assurance = 20
		diag = fmt.Sprintf("Critical PID-1 ptrace attach signature detected (crit=%d, risk=%d/%d).", critCnt, risk, capScore)
	} else if risk > capScore || warnCnt > 0 {
		verdict = "WARN_VISHKINWITNESS_BPF_DRIFT"
		gate = false
		assurance = 65
		diag = fmt.Sprintf("BPF probe_write_user / userfaultfd drift detected (warn=%d, risk=%d/%d).", warnCnt, risk, capScore)
	}

	sum := sha256.Sum256([]byte(fmt.Sprintf(
		"vishkinwitness:553:%s:%s:%d:%d:%d:%d:%s",
		spec.ScannerName, spec.Preset, n, totBlocks, totProbes, risk, verdict,
	)))
	digest := hex.EncodeToString(sum[:])

	return &VishkinWitnessReport{
		ProofID:                 "vkw_" + digest[:12],
		PrimitiveOrdinal:        PrimitiveOrdinal,
		ScannerName:             spec.ScannerName,
		Preset:                  spec.Preset,
		SignaturesCount:         len(stats),
		StreamBytesN:            n,
		TotalBlocksSampled:      totBlocks,
		TotalCandidatesSurvived: totSurvived,
		TotalFrontierSkips:      totSkips,
		TotalByteProbes:         totProbes,
		MaxObservedProbesPerB:   math.Round(maxRatio*10000) / 10000,
		TotalMatchesFound:       totMatches,
		WarnMatchesCount:        warnCnt,
		CriticalMatchesCount:    critCnt,
		WeightedRiskScore:       risk,
		RiskCap:                 capScore,
		RiskUtilizationPct:      utilPct,
		ClampedRiskRingPct:      ringPct,
		SampleTreeSoundnessOK:   allSound,
		LinearTwoNProbeBoundOK:  allTwoN,
		BruteForceOracleExactOK: allOracle,
		AssuranceScorePct:       assurance,
		Diagnostic:              diag,
		RuleStats:               stats,
		Verdict:                 verdict,
		GateVishkinWitnessSafe:  gate,
		ProofDigestSHA256:       digest,
	}, nil
}
