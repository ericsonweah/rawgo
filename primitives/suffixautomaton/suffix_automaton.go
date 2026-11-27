// Package suffixautomaton implements Blumer et al. (1985, TCS 40:31-55) &
// Crochemore's (1986) linear-time O(N) Suffix Automaton (minimal Directed Acyclic
// Word Graph, <= 2N-1 states and <= 3N-4 transitions) with suffix-link endpos
// cardinality propagation and exact distinct-substring factor indexing.
package suffixautomaton

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
)

// SAMFactorQuery defines one telemetry factor queried in O(|P|) over the Suffix Automaton.
type SAMFactorQuery struct {
	FactorID    string `json:"factor_id"`
	Pattern     string `json:"pattern"`
	Severity    string `json:"severity"` // "STEADY_FACTOR", "REPETITIVE_WARN", "CASCADE_BREACH"
	ScoreWeight int    `json:"score_weight"`
}

// SuffixAutomatonSpec configures a Blumer-Crochemore Suffix Automaton (DAWG) scan.
type SuffixAutomatonSpec struct {
	IndexName     string           `json:"index_name"`
	Preset        string           `json:"preset"`
	FactorScoreCap int             `json:"factor_score_cap"`
	Factors       []SAMFactorQuery `json:"factors"`
	Payload       string           `json:"payload"`
}

// SAMFactorStat summarizes O(|P|) DAWG lookup and endpos occurrence counts for one factor.
type SAMFactorStat struct {
	FactorID          string `json:"factor_id"`
	Pattern           string `json:"pattern"`
	Severity          string `json:"severity"`
	EndposOccurrences int    `json:"endpos_occurrences"`
	MatchedStateID    int    `json:"matched_state_id"`
	StateMaxLen       int    `json:"state_max_len"`
	TransitionSteps   int    `json:"transition_steps"`
}

// SuffixAutomatonReport summarizes a Blumer-Crochemore Suffix Automaton telemetry scan.
type SuffixAutomatonReport struct {
	ScanID                    string          `json:"scan_id"`
	IndexName                 string          `json:"index_name"`
	Preset                    string          `json:"preset"`
	PayloadBytesN             int             `json:"payload_bytes_n"`
	StatesCount               int             `json:"states_count"`
	MaxStatesBound2NMinus1    int             `json:"max_states_bound_2n_minus_1"`
	TransitionsCount          int             `json:"transitions_count"`
	MaxEdgesBound3NMinus4     int             `json:"max_edges_bound_3n_minus_4"`
	ClonedStatesCount         int             `json:"cloned_states_count"`
	DistinctSubstringsCount   int64           `json:"distinct_substrings_count"`
	TotalFactorOccurrences    int             `json:"total_factor_occurrences"`
	WarnFactorsFound          int             `json:"warn_factors_found"`
	CriticalFactorsFound      int             `json:"critical_factors_found"`
	WeightedFactorScore       int             `json:"weighted_factor_score"`
	FactorScoreCap            int             `json:"factor_score_cap"`
	ScoreUtilizationPct       float64         `json:"score_utilization_pct"`
	ClampedScoreRingPct       int             `json:"clamped_score_ring_pct"`
	StateAndEdgeLinearBoundOK bool            `json:"state_and_edge_linear_bound_ok"`
	DistinctSubstringsExactOK bool            `json:"distinct_substrings_exact_ok"`
	FactorEndposOracleOK      bool            `json:"factor_endpos_oracle_ok"`
	HealthScorePct            int             `json:"health_score_pct"`
	Diagnostic                string          `json:"diagnostic"`
	FactorStats               []SAMFactorStat `json:"factor_stats"`
	Verdict                   string          `json:"verdict"`
	GateSAMSafe               bool            `json:"gate_sam_safe"`
	ProofDigestSHA256         string          `json:"proof_digest_sha256"`
}

// PresetSuffixAutomatonSpec returns one of three deterministic Suffix Automaton telemetry windows.
func PresetSuffixAutomatonSpec(preset, indexName string) SuffixAutomatonSpec {
	name := strings.TrimSpace(indexName)
	if name == "" {
		name = "blumer-dawg-sam-v62"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "certified_suffix_automaton_dawg_clean"
	}

	factors := []SAMFactorQuery{
		{FactorID: "sam-quorum-ok", Pattern: "sam_quorum_steady", Severity: "STEADY_FACTOR", ScoreWeight: 4},
		{FactorID: "sam-raft-ok", Pattern: "sam_raft_commit", Severity: "STEADY_FACTOR", ScoreWeight: 4},
		{FactorID: "sam-flap-w", Pattern: "sam_route_flap", Severity: "REPETITIVE_WARN", ScoreWeight: 18},
		{FactorID: "sam-stall-w", Pattern: "sam_io_backpress", Severity: "REPETITIVE_WARN", ScoreWeight: 18},
		{FactorID: "sam-split-c", Pattern: "sam_quorum_loss", Severity: "CASCADE_BREACH", ScoreWeight: 35},
		{FactorID: "sam-corrupt-c", Pattern: "sam_wal_corrupt", Severity: "CASCADE_BREACH", ScoreWeight: 35},
	}

	switch p {
	case "repetitive_factor_churn_near_cap_warn":
		return SuffixAutomatonSpec{
			IndexName:      name,
			Preset:         p,
			FactorScoreCap: 40,
			Factors:        factors,
			Payload:        "epoch=62 base=sam_quorum_steady flap=sam_route_flap stall=sam_io_backpress tail=damped",
		}

	case "critical_cascade_factor_burst_breach":
		return SuffixAutomatonSpec{
			IndexName:      name,
			Preset:         p,
			FactorScoreCap: 40,
			Factors:        factors,
			Payload:        "epoch=63 crit1=sam_quorum_loss crit2=sam_wal_corrupt flap=sam_route_flap",
		}

	default:
		return SuffixAutomatonSpec{
			IndexName:      name,
			Preset:         "certified_suffix_automaton_dawg_clean",
			FactorScoreCap: 40,
			Factors:        factors,
			Payload:        "epoch=61 a=sam_quorum_steady b=sam_raft_commit c=sam_quorum_steady_verified",
		}
	}
}

type samState struct {
	length int
	link   int
	endpos int
	cloned bool
	next   map[byte]int
}

// ScanSuffixAutomaton builds the online Blumer-Crochemore DAWG and executes O(|P|) factor queries.
func ScanSuffixAutomaton(spec SuffixAutomatonSpec) (*SuffixAutomatonReport, error) {
	name := strings.TrimSpace(spec.IndexName)
	if name == "" {
		return nil, errors.New("suffixautomaton: index_name is required")
	}
	if len(spec.Factors) < 1 {
		return nil, errors.New("suffixautomaton: at least 1 factor query is required")
	}
	if spec.FactorScoreCap < 1 {
		return nil, errors.New("suffixautomaton: factor_score_cap must be >= 1")
	}
	text := spec.Payload
	n := len(text)
	if n < 2 {
		return nil, errors.New("suffixautomaton: payload length must be >= 2")
	}

	states := make([]samState, 1, 2*n)
	states[0] = samState{length: 0, link: -1, next: make(map[byte]int)}
	last := 0
	clonedCount := 0

	for i := 0; i < n; i++ {
		c := text[i]
		cur := len(states)
		states = append(states, samState{
			length: states[last].length + 1,
			link:   0,
			endpos: 1,
			next:   make(map[byte]int),
		})
		p := last
		for p != -1 {
			if _, exists := states[p].next[c]; exists {
				break
			}
			states[p].next[c] = cur
			p = states[p].link
		}
		if p == -1 {
			states[cur].link = 0
		} else {
			q := states[p].next[c]
			if states[p].length+1 == states[q].length {
				states[cur].link = q
			} else {
				clone := len(states)
				clonedCount++
				clonedNext := make(map[byte]int, len(states[q].next))
				for k, v := range states[q].next {
					clonedNext[k] = v
				}
				states = append(states, samState{
					length: states[p].length + 1,
					link:   states[q].link,
					endpos: 0,
					cloned: true,
					next:   clonedNext,
				})
				for p != -1 && states[p].next[c] == q {
					states[p].next[c] = clone
					p = states[p].link
				}
				states[q].link = clone
				states[cur].link = clone
			}
		}
		last = cur
	}

	// Counting-sort states by length descending to propagate endpos occurrences up suffix links in O(|V|)
	cnt := make([]int, n+1)
	for i := range states {
		cnt[states[i].length]++
	}
	for l := 1; l <= n; l++ {
		cnt[l] += cnt[l-1]
	}
	order := make([]int, len(states))
	for i := len(states) - 1; i >= 0; i-- {
		l := states[i].length
		cnt[l]--
		order[cnt[l]] = i
	}
	for idx := len(order) - 1; idx > 0; idx-- {
		v := order[idx]
		lk := states[v].link
		if lk >= 0 {
			states[lk].endpos += states[v].endpos
		}
	}

	edgesCount := 0
	var distinctSAM int64
	for v := range states {
		edgesCount += len(states[v].next)
		if v > 0 {
			distinctSAM += int64(states[v].length - states[states[v].link].length)
		}
	}

	maxStatesBound := max(2, 2*n-1)
	maxEdgesBound := max(1, 3*n-4)
	linearBoundOK := len(states) <= maxStatesBound && edgesCount <= maxEdgesBound

	// Exact brute-force distinct substring verification
	subSet := make(map[string]struct{}, n*(n+1)/2)
	for i := 0; i < n; i++ {
		for j := i + 1; j <= n; j++ {
			subSet[text[i:j]] = struct{}{}
		}
	}
	distinctExactOK := distinctSAM == int64(len(subSet))

	stats := make([]SAMFactorStat, len(spec.Factors))
	totalOcc := 0
	warnFound := 0
	critFound := 0
	factorScore := 0
	oracleOK := true

	for idx, fq := range spec.Factors {
		pat := fq.Pattern
		m := len(pat)
		if m < 1 {
			return nil, fmt.Errorf("suffixautomaton: empty pattern at index %d", idx)
		}

		cur := 0
		steps := 0
		matched := true
		for i := 0; i < m; i++ {
			nxt, ok := states[cur].next[pat[i]]
			steps++
			if !ok {
				matched = false
				cur = -1
				break
			}
			cur = nxt
		}
		occ := 0
		maxLen := 0
		if matched && cur >= 0 {
			occ = states[cur].endpos
			maxLen = states[cur].length
		}

		naiveOcc := 0
		for i := 0; i+m <= n; i++ {
			if text[i:i+m] == pat {
				naiveOcc++
			}
		}
		if occ != naiveOcc {
			oracleOK = false
		}

		if occ > 0 {
			totalOcc += occ
			if fq.Severity == "REPETITIVE_WARN" {
				warnFound += occ
			} else if fq.Severity == "CASCADE_BREACH" {
				critFound += occ
			}
			factorScore += occ * fq.ScoreWeight
		}

		stats[idx] = SAMFactorStat{
			FactorID:          fq.FactorID,
			Pattern:           pat,
			Severity:          fq.Severity,
			EndposOccurrences: occ,
			MatchedStateID:    cur,
			StateMaxLen:       maxLen,
			TransitionSteps:   steps,
		}
	}

	utilPct := float64(factorScore) * 100.0 / float64(spec.FactorScoreCap)
	clampedRingPct := max(0, min(100, int(math.Round(utilPct))))

	verdict := "CERTIFIED_SUFFIX_AUTOMATON_DAWG_CLEAN"
	gateSafe := true
	score := 100
	var diag string

	if critFound > 0 || !linearBoundOK || !distinctExactOK || !oracleOK || factorScore > spec.FactorScoreCap {
		verdict = "VIOLATED_SAM_CASCADE_FACTOR_BREACH"
		gateSafe = false
		score = 22
		diag = fmt.Sprintf("Suffix Automaton cascade breach on %s: crit=%d, score=%d/%d, states=%d/%d.",
			name, critFound, factorScore, spec.FactorScoreCap, len(states), maxStatesBound)
	} else if utilPct >= 82.0 || warnFound > 0 {
		verdict = "WARN_SAM_REPETITIVE_FACTOR_NEAR_CAP"
		gateSafe = true
		score = 86
		diag = fmt.Sprintf("Suffix Automaton repetitive factor warning on %s: score=%d/%d (%.1f%%), states=%d<=%d, distinct=%d.",
			name, factorScore, spec.FactorScoreCap, utilPct, len(states), maxStatesBound, distinctSAM)
	} else {
		diag = fmt.Sprintf("Certified Blumer-Crochemore Suffix Automaton on %s: states=%d<=%d, edges=%d<=%d, distinct=%d.",
			name, len(states), maxStatesBound, edgesCount, maxEdgesBound, distinctSAM)
	}

	canon := fmt.Sprintf("suffixautomaton|v1|%s|%s|%d|%d|%d|%d|%d|%d|%t|%t|%t|%s",
		name, spec.Preset, n, len(states), edgesCount, distinctSAM,
		totalOcc, factorScore, linearBoundOK, distinctExactOK, oracleOK, verdict)
	sum := sha256.Sum256([]byte(canon))
	digest := hex.EncodeToString(sum[:])

	return &SuffixAutomatonReport{
		ScanID:                    "sam_" + digest[:12],
		IndexName:                 name,
		Preset:                    spec.Preset,
		PayloadBytesN:             n,
		StatesCount:               len(states),
		MaxStatesBound2NMinus1:    maxStatesBound,
		TransitionsCount:          edgesCount,
		MaxEdgesBound3NMinus4:     maxEdgesBound,
		ClonedStatesCount:         clonedCount,
		DistinctSubstringsCount:   distinctSAM,
		TotalFactorOccurrences:    totalOcc,
		WarnFactorsFound:          warnFound,
		CriticalFactorsFound:      critFound,
		WeightedFactorScore:       factorScore,
		FactorScoreCap:            spec.FactorScoreCap,
		ScoreUtilizationPct:       math.Round(utilPct*10) / 10,
		ClampedScoreRingPct:       clampedRingPct,
		StateAndEdgeLinearBoundOK: linearBoundOK,
		DistinctSubstringsExactOK: distinctExactOK,
		FactorEndposOracleOK:      oracleOK,
		HealthScorePct:            score,
		Diagnostic:                diag,
		FactorStats:               stats,
		Verdict:                   verdict,
		GateSAMSafe:               gateSafe,
		ProofDigestSHA256:         digest,
	}, nil
}
