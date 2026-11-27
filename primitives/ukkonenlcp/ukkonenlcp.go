// Package ukkonenlcp implements Karkkainen-Manzini-Puglisi's (CPM 2009) O(N) Permuted
// Longest-Common-Prefix (Phi-PLCP) algorithm cross-certified against an online Ukkonen
// Suffix-Link DAG to verify exact distinct-substring conservation and telemetry repeats.
package ukkonenlcp

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
)

// UkkonenLCPPatternSpec defines one telemetry repeat factor audited via SA + Suffix-Link DAG.
type UkkonenLCPPatternSpec struct {
	FactorID      string `json:"factor_id"`
	Pattern       string `json:"pattern"`
	Severity      string `json:"severity"`
	AnomalyWeight int    `json:"anomaly_weight"`
}

// UkkonenLCPSpec configures a Phi-PLCP + Ukkonen suffix-link telemetry repeat scan.
type UkkonenLCPSpec struct {
	ScannerName     string                  `json:"scanner_name"`
	Preset          string                  `json:"preset"`
	PayloadText     string                  `json:"payload_text"`
	Patterns        []UkkonenLCPPatternSpec `json:"patterns"`
	AnomalyScoreCap int                     `json:"anomaly_score_cap"`
}

// UkkonenLCPFactorStat records suffix-link state depth and Phi-PLCP interval metrics per factor.
type UkkonenLCPFactorStat struct {
	FactorID          string `json:"factor_id"`
	Pattern           string `json:"pattern"`
	Severity          string `json:"severity"`
	Occurrences       int    `json:"occurrences"`
	SuffixStateMaxLen int    `json:"suffix_state_max_len"`
	SuffixLinkMinLen  int    `json:"suffix_link_min_len"`
	MaxPLCPInSpan     int    `json:"max_plcp_in_span"`
}

// UkkonenLCPReport certifies <=2N Phi-PLCP comparisons, Ukkonen suffix-link distinct-substring parity, and repeat scoring.
type UkkonenLCPReport struct {
	ScanID                      string                 `json:"scan_id"`
	ScannerName                 string                 `json:"scanner_name"`
	Preset                      string                 `json:"preset"`
	PayloadBytesN               int                    `json:"payload_bytes_n"`
	PhiPLCPComparisons          int                    `json:"phi_plcp_comparisons"`
	LinearBound2N               int                    `json:"linear_bound_2n"`
	UkkonenStatesCount          int                    `json:"ukkonen_states_count"`
	DistinctViaPLCP             int64                  `json:"distinct_via_plcp"`
	DistinctViaSuffixLinks      int64                  `json:"distinct_via_suffix_links"`
	MaxPermutedLCP              int                    `json:"max_permuted_lcp"`
	TotalFactorHits             int                    `json:"total_factor_hits"`
	WarnFactorHits              int                    `json:"warn_factor_hits"`
	CriticalFactorHits          int                    `json:"critical_factor_hits"`
	WeightedAnomalyScore        int                    `json:"weighted_anomaly_score"`
	AnomalyScoreCap             int                    `json:"anomaly_score_cap"`
	ScoreUtilizationPct         float64                `json:"score_utilization_pct"`
	ClampedScoreRingPct         int                    `json:"clamped_score_ring_pct"`
	PhiPLCPLinearBoundOK        bool                   `json:"phi_plcp_linear_bound_ok"`
	SuffixLinkConservationOK    bool                   `json:"suffix_link_conservation_ok"`
	DualAutomatonSAOracleOK     bool                   `json:"dual_automaton_sa_oracle_ok"`
	HealthScorePct              int                    `json:"health_score_pct"`
	Diagnostic                  string                 `json:"diagnostic"`
	FactorStats                 []UkkonenLCPFactorStat `json:"factor_stats"`
	Verdict                     string                 `json:"verdict"`
	GateUkkonenLCPSafe          bool                   `json:"gate_ukkonen_lcp_safe"`
	ProofDigestSHA256           string                 `json:"proof_digest_sha256"`
}

// BuildPhiPermutedLCP computes SA[0..n-1], Phi[0..n-1], PLCP[0..n-1] in text order (PLCP[i] >= PLCP[i-1]-1),
// and LCP[k] = PLCP[SA[k]] using <= 2N character comparisons without an inverse Rank array.
func BuildPhiPermutedLCP(text []byte) (sa []int, phi []int, plcp []int, lcp []int, comps int) {
	n := len(text)
	sa = make([]int, n)
	for i := 0; i < n; i++ {
		sa[i] = i
	}
	sort.Slice(sa, func(i, j int) bool {
		return bytes.Compare(text[sa[i]:], text[sa[j]:]) < 0
	})

	phi = make([]int, n)
	if n > 0 {
		phi[sa[0]] = -1
		for k := 1; k < n; k++ {
			phi[sa[k]] = sa[k-1]
		}
	}

	plcp = make([]int, n)
	h := 0
	for i := 0; i < n; i++ {
		prev := phi[i]
		if prev == -1 {
			h = 0
			plcp[i] = 0
			continue
		}
		for i+h < n && prev+h < n {
			comps++
			if text[i+h] == text[prev+h] {
				h++
			} else {
				break
			}
		}
		plcp[i] = h
		if h > 0 {
			h--
		}
	}

	lcp = make([]int, n)
	for k := 0; k < n; k++ {
		lcp[k] = plcp[sa[k]]
	}
	return sa, phi, plcp, lcp, comps
}

type ukkState struct {
	length int
	link   int
	next   map[byte]int
	occ    int
}

func buildOnlineUkkonenDAG(text []byte) []ukkState {
	states := make([]ukkState, 1, 2*len(text)+1)
	states[0] = ukkState{length: 0, link: -1, next: make(map[byte]int)}
	last := 0

	for _, c := range text {
		cur := len(states)
		states = append(states, ukkState{
			length: states[last].length + 1,
			link:   0,
			next:   make(map[byte]int),
			occ:    1,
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
				clonedNext := make(map[byte]int, len(states[q].next))
				for k, v := range states[q].next {
					clonedNext[k] = v
				}
				states = append(states, ukkState{
					length: states[p].length + 1,
					link:   states[q].link,
					next:   clonedNext,
					occ:    0,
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

	// Propagate endpos occurrence counts down topological length order
	order := make([]int, len(states))
	for i := range order {
		order[i] = i
	}
	sort.Slice(order, func(i, j int) bool {
		return states[order[i]].length > states[order[j]].length
	})
	for _, u := range order {
		if lk := states[u].link; lk >= 0 {
			states[lk].occ += states[u].occ
		}
	}
	return states
}

func queryUkkonenDAG(states []ukkState, pat []byte) (occ int, maxLen int, minLen int) {
	cur := 0
	for _, c := range pat {
		nx, ok := states[cur].next[c]
		if !ok {
			return 0, 0, 0
		}
		cur = nx
	}
	lk := states[cur].link
	minL := 1
	if lk >= 0 {
		minL = states[lk].length + 1
	}
	return states[cur].occ, states[cur].length, minL
}

func countViaSA(text []byte, sa []int, pat []byte) (cnt, lo, hi int) {
	n, m := len(sa), len(pat)
	if m == 0 || n == 0 {
		return 0, 0, 0
	}
	lo = sort.Search(n, func(k int) bool {
		s := text[sa[k]:]
		if len(s) > m {
			s = s[:m]
		}
		return bytes.Compare(s, pat) >= 0
	})
	hi = sort.Search(n, func(k int) bool {
		s := text[sa[k]:]
		if len(s) > m {
			s = s[:m]
		}
		return bytes.Compare(s, pat) > 0
	})
	if hi < lo {
		return 0, lo, lo
	}
	return hi - lo, lo, hi
}

// PresetUkkonenLCPSpec returns deterministic Phi-PLCP + Ukkonen suffix-link telemetry scenarios.
func PresetUkkonenLCPSpec(preset, scannerName string) UkkonenLCPSpec {
	name := strings.TrimSpace(scannerName)
	if name == "" {
		name = "ukkonenlcp-phi-v66"
	}
	switch strings.TrimSpace(preset) {
	case "branching_repeat_burst_near_cap_warn", "repeat_warn":
		seg := "TRACE_V66::EDGE_200_OK::SUFFIX_RETRY_SPIKE::AUDIT_HEARTBEAT|"
		return UkkonenLCPSpec{
			ScannerName:     name,
			Preset:          "branching_repeat_burst_near_cap_warn",
			PayloadText:     strings.Repeat(seg, 6),
			AnomalyScoreCap: 100,
			Patterns: []UkkonenLCPPatternSpec{
				{FactorID: "UKK-FAC-01", Pattern: "EDGE_200_OK", Severity: "info", AnomalyWeight: 2},
				{FactorID: "UKK-FAC-02", Pattern: "SUFFIX_RETRY_SPIKE", Severity: "warn", AnomalyWeight: 11},
				{FactorID: "UKK-FAC-03", Pattern: "QUORUM_FENCE_BREACH", Severity: "critical", AnomalyWeight: 30},
			},
		}
	case "supermaximal_cascade_storm_breach", "cascade_breach":
		seg := "TRACE_V66::SUFFIX_RETRY_SPIKE::QUORUM_FENCE_BREACH::ABORT|"
		return UkkonenLCPSpec{
			ScannerName:     name,
			Preset:          "supermaximal_cascade_storm_breach",
			PayloadText:     strings.Repeat(seg, 6),
			AnomalyScoreCap: 100,
			Patterns: []UkkonenLCPPatternSpec{
				{FactorID: "UKK-FAC-01", Pattern: "TRACE_V66", Severity: "info", AnomalyWeight: 1},
				{FactorID: "UKK-FAC-02", Pattern: "SUFFIX_RETRY_SPIKE", Severity: "warn", AnomalyWeight: 5},
				{FactorID: "UKK-FAC-03", Pattern: "QUORUM_FENCE_BREACH", Severity: "critical", AnomalyWeight: 22},
			},
		}
	default:
		seg := "TELEMETRY_V66::MILESTONE_470_OK::PHI_PLCP_LINEAR::SUFFIX_LINK_SYNC|"
		return UkkonenLCPSpec{
			ScannerName:     name,
			Preset:          "certified_ukkonenlcp_phi_conservation_clean",
			PayloadText:     strings.Repeat(seg, 5),
			AnomalyScoreCap: 100,
			Patterns: []UkkonenLCPPatternSpec{
				{FactorID: "UKK-FAC-01", Pattern: "MILESTONE_470_OK", Severity: "info", AnomalyWeight: 2},
				{FactorID: "UKK-FAC-02", Pattern: "PHI_PLCP_LINEAR", Severity: "info", AnomalyWeight: 2},
				{FactorID: "UKK-FAC-03", Pattern: "SUFFIX_RETRY_SPIKE", Severity: "warn", AnomalyWeight: 10},
				{FactorID: "UKK-FAC-04", Pattern: "QUORUM_FENCE_BREACH", Severity: "critical", AnomalyWeight: 30},
			},
		}
	}
}

// ScanUkkonenLCP executes Phi-PLCP + online Ukkonen suffix-link construction and cross-certifies both structures.
func ScanUkkonenLCP(spec UkkonenLCPSpec) (*UkkonenLCPReport, error) {
	name := strings.TrimSpace(spec.ScannerName)
	if name == "" {
		name = "ukkonenlcp-phi-v66"
	}
	text := []byte(spec.PayloadText)
	if len(text) == 0 {
		return nil, errors.New("ukkonenlcp: payload_text must be non-empty")
	}
	if len(spec.Patterns) == 0 {
		return nil, errors.New("ukkonenlcp: at least one pattern is required")
	}
	scoreCap := spec.AnomalyScoreCap
	if scoreCap <= 0 {
		scoreCap = 100
	}

	n := len(text)
	sa, _, plcp, lcp, comps := BuildPhiPermutedLCP(text)
	bound2N := 2 * n
	linearOK := comps <= bound2N

	var sumPLCP int64
	maxPLCP := 0
	for i := 0; i < n; i++ {
		sumPLCP += int64(plcp[i])
		if plcp[i] > maxPLCP {
			maxPLCP = plcp[i]
		}
		if i > 0 && plcp[i] < plcp[i-1]-1 {
			linearOK = false
		}
	}

	distinctPLCP := int64(n)*int64(n+1)/2 - sumPLCP

	states := buildOnlineUkkonenDAG(text)
	var distinctLinks int64
	for idx := 1; idx < len(states); idx++ {
		lk := states[idx].link
		distinctLinks += int64(states[idx].length - states[lk].length)
	}
	conservationOK := distinctPLCP == distinctLinks && len(states) <= max(2, 2*n)

	dualOracleOK := true
	totalHits := 0
	warnHits := 0
	critHits := 0
	score := 0

	stats := make([]UkkonenLCPFactorStat, 0, len(spec.Patterns))
	for _, p := range spec.Patterns {
		pat := []byte(p.Pattern)
		occDAG, maxL, minL := queryUkkonenDAG(states, pat)
		occSA, lo, hi := countViaSA(text, sa, pat)
		if occDAG != occSA {
			dualOracleOK = false
		}
		spanMaxPLCP := 0
		for k := lo + 1; k < hi && k < n; k++ {
			if lcp[k] > spanMaxPLCP {
				spanMaxPLCP = lcp[k]
			}
		}

		sev := strings.ToLower(strings.TrimSpace(p.Severity))
		if sev == "" {
			sev = "info"
		}
		w := max(1, p.AnomalyWeight)
		switch sev {
		case "critical":
			critHits += occDAG
			score += occDAG * w
		case "warn":
			warnHits += occDAG
			score += occDAG * w
		default:
			sev = "info"
			score += occDAG * w
		}
		totalHits += occDAG

		stats = append(stats, UkkonenLCPFactorStat{
			FactorID:          p.FactorID,
			Pattern:           p.Pattern,
			Severity:          sev,
			Occurrences:       occDAG,
			SuffixStateMaxLen: maxL,
			SuffixLinkMinLen:  minL,
			MaxPLCPInSpan:     spanMaxPLCP,
		})
	}

	util := math.Round((float64(score)/float64(scoreCap))*1000.0) / 10.0
	clampedRing := min(100, max(0, int(math.Round(util))))

	verdict := "CERTIFIED_UKKONEN_PLCP_CONSERVATION_CLEAN"
	gateSafe := true
	health := 100
	if !linearOK || !conservationOK || !dualOracleOK || critHits > 0 || score > scoreCap {
		verdict = "BREACH_UKKONEN_PLCP_CASCADE_CAP"
		gateSafe = false
		health = 22
	} else if warnHits > 0 || util >= 65.0 {
		verdict = "WARN_UKKONEN_PLCP_REPEAT_NEAR_CAP"
		gateSafe = true
		health = 84
	}

	canon := fmt.Sprintf("ukkonenlcp:v1|name=%s|preset=%s|n=%d|comps=%d|states=%d|dist=%d/%d|hits=%d|crit=%d|score=%d/%d|verdict=%s",
		name, spec.Preset, n, comps, len(states), distinctPLCP, distinctLinks, totalHits, critHits, score, scoreCap, verdict)
	sum := sha256.Sum256([]byte(canon))
	digestHex := hex.EncodeToString(sum[:])

	diag := fmt.Sprintf("Phi-PLCP + Ukkonen Suffix-Link %s on %s: comps=%d<=%d, states=%d, distinct=%d (conservationOK=%v), hits=%d, score=%d/%d.",
		verdict, name, comps, bound2N, len(states), distinctPLCP, conservationOK, totalHits, score, scoreCap)

	return &UkkonenLCPReport{
		ScanID:                   "ukl_" + digestHex[:12],
		ScannerName:              name,
		Preset:                   spec.Preset,
		PayloadBytesN:            n,
		PhiPLCPComparisons:       comps,
		LinearBound2N:            bound2N,
		UkkonenStatesCount:       len(states),
		DistinctViaPLCP:          distinctPLCP,
		DistinctViaSuffixLinks:   distinctLinks,
		MaxPermutedLCP:           maxPLCP,
		TotalFactorHits:          totalHits,
		WarnFactorHits:           warnHits,
		CriticalFactorHits:       critHits,
		WeightedAnomalyScore:     score,
		AnomalyScoreCap:          scoreCap,
		ScoreUtilizationPct:      util,
		ClampedScoreRingPct:      clampedRing,
		PhiPLCPLinearBoundOK:     linearOK,
		SuffixLinkConservationOK: conservationOK,
		DualAutomatonSAOracleOK:  dualOracleOK,
		HealthScorePct:           health,
		Diagnostic:               diag,
		FactorStats:              stats,
		Verdict:                  verdict,
		GateUkkonenLCPSafe:       gateSafe,
		ProofDigestSHA256:        digestHex,
	}, nil
}
