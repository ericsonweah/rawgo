// Package larssonsadakane implements Larsson & Sadakane's (Theoretical Computer Science 2007)
// Faster Suffix Sorting via prefix-doubling, inverse group-end ranks V[], ternary split-sort,
// and negative-run sorted-singleton skipping (478th RawGo Primitive) in 100% Go stdlib.
package larssonsadakane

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

// LSPatternSpec defines one telemetry factor queried over the Larsson-Sadakane Suffix Array.
type LSPatternSpec struct {
	FactorID      string `json:"factor_id"`
	Pattern       string `json:"pattern"`
	Severity      string `json:"severity"`
	AnomalyWeight int    `json:"anomaly_weight"`
}

// LarssonSadakaneSpec configures a Larsson-Sadakane suffix-doubling telemetry scan.
type LarssonSadakaneSpec struct {
	ScannerName     string          `json:"scanner_name"`
	Preset          string          `json:"preset"`
	PayloadText     string          `json:"payload_text"`
	Patterns        []LSPatternSpec `json:"patterns"`
	AnomalyScoreCap int             `json:"anomaly_score_cap"`
}

// LSFactorStat records suffix-array interval and inverse-rank range per telemetry factor.
type LSFactorStat struct {
	FactorID    string `json:"factor_id"`
	Pattern     string `json:"pattern"`
	Severity    string `json:"severity"`
	Occurrences int    `json:"occurrences"`
	SALoIndex   int    `json:"sa_lo_index"`
	SAHiIndex   int    `json:"sa_hi_index"`
	FirstOffset int    `json:"first_offset"`
}

// LarssonSadakaneReport certifies singleton-run skipping, SA[V[i]]==i bijection, and oracle parity.
type LarssonSadakaneReport struct {
	ScanID                    string         `json:"scan_id"`
	ScannerName               string         `json:"scanner_name"`
	Preset                    string         `json:"preset"`
	PayloadBytesN             int            `json:"payload_bytes_n"`
	DoublingPhasesCount       int            `json:"doubling_phases_count"`
	TernarySplitCalls         int            `json:"ternary_split_calls"`
	SingletonRunSkips         int            `json:"singleton_run_skips"`
	TotalFactorHits           int            `json:"total_factor_hits"`
	WarnFactorHits            int            `json:"warn_factor_hits"`
	CriticalFactorHits        int            `json:"critical_factor_hits"`
	WeightedAnomalyScore      int            `json:"weighted_anomaly_score"`
	AnomalyScoreCap           int            `json:"anomaly_score_cap"`
	ScoreUtilizationPct       float64        `json:"score_utilization_pct"`
	ClampedScoreRingPct       int            `json:"clamped_score_ring_pct"`
	SingletonRunSkipValidOK   bool           `json:"singleton_run_skip_valid_ok"`
	InverseRankBijectionOK    bool           `json:"inverse_rank_bijection_ok"`
	DirectSortOracleExactOK   bool           `json:"direct_sort_oracle_exact_ok"`
	HealthScorePct            int            `json:"health_score_pct"`
	Diagnostic                string         `json:"diagnostic"`
	FactorStats               []LSFactorStat `json:"factor_stats"`
	Verdict                   string         `json:"verdict"`
	GateLarssonSadakaneSafe   bool           `json:"gate_larsson_sadakane_safe"`
	ProofDigestSHA256         string         `json:"proof_digest_sha256"`
}

type lsState struct {
	I          []int // SA / negative combined sorted-run lengths, size n+1
	V          []int // inverse group-end rank V[0..n]
	h          int
	phases     int
	splitCalls int
	runSkips   int
}

func (st *lsState) keyAt(pos int) int {
	return st.V[pos+st.h]
}

// choosePivot selects median-of-3 key in I[p..p+n-1].
func (st *lsState) choosePivot(p, n int) int {
	a := st.keyAt(st.I[p])
	b := st.keyAt(st.I[p+n/2])
	c := st.keyAt(st.I[p+n-1])
	if a > b {
		a, b = b, a
	}
	if b > c {
		b = c
		if a > b {
			b = a
		}
	}
	return b
}

func (st *lsState) updateGroup(pi, pm int) {
	g := pm
	st.V[st.I[pi]] = g
	if pi == pm {
		st.I[pi] = -1
	} else {
		for k := pi + 1; k <= pm; k++ {
			st.V[st.I[k]] = g
		}
	}
}

// splitSort executes Bentley-McIlroy ternary split-sort on unsorted group I[pi..pi+n-1].
func (st *lsState) splitSort(pi, n int) {
	st.splitCalls++
	if n <= 1 {
		if n == 1 {
			st.V[st.I[pi]] = pi
			st.I[pi] = -1
		}
		return
	}
	v := st.choosePivot(pi, n)
	pa, pb := pi, pi
	pc, pd := pi+n-1, pi+n-1
	for {
		for pb <= pc {
			k := st.keyAt(st.I[pb]) - v
			if k > 0 {
				break
			}
			if k == 0 {
				st.I[pa], st.I[pb] = st.I[pb], st.I[pa]
				pa++
			}
			pb++
		}
		for pb <= pc {
			k := st.keyAt(st.I[pc]) - v
			if k < 0 {
				break
			}
			if k == 0 {
				st.I[pc], st.I[pd] = st.I[pd], st.I[pc]
				pd--
			}
			pc--
		}
		if pb > pc {
			break
		}
		st.I[pb], st.I[pc] = st.I[pc], st.I[pb]
		pb++
		pc--
	}
	pn := pi + n
	s := min(pa-pi, pb-pa)
	for l, r := pi, pb-s; s > 0; s-- {
		st.I[l], st.I[r] = st.I[r], st.I[l]
		l++
		r++
	}
	s = min(pd-pc, pn-pd-1)
	for l, r := pb, pn-s; s > 0; s-- {
		st.I[l], st.I[r] = st.I[r], st.I[l]
		l++
		r++
	}

	s = pb - pa
	if s > 0 {
		st.splitSort(pi, s)
	}
	eqLo := pi + s
	eqHi := pn - (pd - pc) - 1
	st.updateGroup(eqLo, eqHi)
	s = pd - pc
	if s > 0 {
		st.splitSort(pn-s, s)
	}
}

// BuildSuffixArrayLarssonSadakane builds SA[0..n-1] and inverse rank Rank[0..n-1] via Larsson-Sadakane.
func BuildSuffixArrayLarssonSadakane(text []byte) (sa, rank []int, phases, splitCalls, runSkips int, skipCollapsedOK bool) {
	n := len(text)
	if n == 0 {
		return nil, nil, 0, 0, 0, true
	}
	m := n + 1 // append unique sentinel 0 at index n
	I := make([]int, m)
	V := make([]int, m)

	var bucket [257]int
	for _, b := range text {
		bucket[int(b)+1]++
	}
	bucket[0] = 1 // sentinel at text[n]

	var start [257]int
	sum := 0
	for c := 0; c <= 256; c++ {
		start[c] = sum
		sum += bucket[c]
	}
	pos := start
	for idx, b := range text {
		c := int(b) + 1
		I[pos[c]] = idx
		pos[c]++
	}
	I[0] = n
	V[n] = 0
	I[0] = -1

	for c := 1; c <= 256; c++ {
		cnt := bucket[c]
		if cnt == 0 {
			continue
		}
		lo := start[c]
		hi := lo + cnt - 1
		for k := lo; k <= hi; k++ {
			V[I[k]] = hi
		}
		if cnt == 1 {
			I[lo] = -1
		}
	}

	st := &lsState{I: I, V: V}
	for h := 1; st.I[0] > -m; h <<= 1 {
		st.h = h
		st.phases++
		pi := 0
		sl := 0 // accumulated negative length of contiguous sorted singletons
		for pi < m {
			s := st.I[pi]
			if s < 0 {
				st.runSkips++
				pi -= s
				sl += s
			} else {
				if sl != 0 {
					st.I[pi+sl] = sl
					sl = 0
				}
				pk := st.V[s] + 1
				st.splitSort(pi, pk-pi)
				pi = pk
			}
		}
		if sl != 0 {
			st.I[pi+sl] = sl
		}
	}

	skipCollapsedOK = st.I[0] == -m
	sa = make([]int, n)
	rank = make([]int, n)
	for idx := 0; idx < n; idx++ {
		r := st.V[idx] - 1 // exclude sentinel rank 0
		rank[idx] = r
		if r >= 0 && r < n {
			sa[r] = idx
		}
	}
	return sa, rank, st.phases, st.splitCalls, st.runSkips, skipCollapsedOK
}

func countViaSA(text []byte, sa []int, pat []byte) (cnt, lo, hi int) {
	n, m := len(sa), len(pat)
	if m == 0 || n == 0 {
		return 0, 0, 0
	}
	lo = sort.Search(n, func(k int) bool {
		suf := text[sa[k]:]
		if len(suf) > m {
			suf = suf[:m]
		}
		return bytes.Compare(suf, pat) >= 0
	})
	hi = sort.Search(n, func(k int) bool {
		suf := text[sa[k]:]
		if len(suf) > m {
			suf = suf[:m]
		}
		return bytes.Compare(suf, pat) > 0
	})
	if hi < lo {
		return 0, lo, lo
	}
	return hi - lo, lo, hi
}

// PresetLarssonSadakaneSpec returns deterministic Larsson-Sadakane telemetry scenarios.
func PresetLarssonSadakaneSpec(preset, scannerName string) LarssonSadakaneSpec {
	name := strings.TrimSpace(scannerName)
	if name == "" {
		name = "larsson-sadakane-v68"
	}
	switch strings.TrimSpace(preset) {
	case "long_tie_group_doubling_near_cap_warn", "ties_warn":
		seg := "TRACE_V68::LS_SINGLETON_SKIP::LONG_TIE_GROUP_RETRY::KEEPALIVE|"
		return LarssonSadakaneSpec{
			ScannerName:     name,
			Preset:          "long_tie_group_doubling_near_cap_warn",
			PayloadText:     strings.Repeat(seg, 6),
			AnomalyScoreCap: 100,
			Patterns: []LSPatternSpec{
				{FactorID: "LSS-FAC-01", Pattern: "LS_SINGLETON_SKIP", Severity: "info", AnomalyWeight: 2},
				{FactorID: "LSS-FAC-02", Pattern: "LONG_TIE_GROUP_RETRY", Severity: "warn", AnomalyWeight: 11},
				{FactorID: "LSS-FAC-03", Pattern: "RANK_INVERSION_STORM", Severity: "critical", AnomalyWeight: 30},
			},
		}
	case "critical_larsson_cascade_storm_breach", "cascade_breach":
		seg := "TRACE_V68::LONG_TIE_GROUP_RETRY::RANK_INVERSION_STORM::ABORT|"
		return LarssonSadakaneSpec{
			ScannerName:     name,
			Preset:          "critical_larsson_cascade_storm_breach",
			PayloadText:     strings.Repeat(seg, 6),
			AnomalyScoreCap: 100,
			Patterns: []LSPatternSpec{
				{FactorID: "LSS-FAC-01", Pattern: "TRACE_V68", Severity: "info", AnomalyWeight: 1},
				{FactorID: "LSS-FAC-02", Pattern: "LONG_TIE_GROUP_RETRY", Severity: "warn", AnomalyWeight: 5},
				{FactorID: "LSS-FAC-03", Pattern: "RANK_INVERSION_STORM", Severity: "critical", AnomalyWeight: 22},
			},
		}
	default:
		seg := "SPAN_V68::LARSSON_SADAKANE_CLEAN::SINGLETON_SKIP_OK::AUDIT_200|"
		return LarssonSadakaneSpec{
			ScannerName:     name,
			Preset:          "certified_larsson_sadakane_doubling_clean",
			PayloadText:     strings.Repeat(seg, 5),
			AnomalyScoreCap: 100,
			Patterns: []LSPatternSpec{
				{FactorID: "LSS-FAC-01", Pattern: "LARSSON_SADAKANE_CLEAN", Severity: "info", AnomalyWeight: 2},
				{FactorID: "LSS-FAC-02", Pattern: "SINGLETON_SKIP_OK", Severity: "info", AnomalyWeight: 2},
				{FactorID: "LSS-FAC-03", Pattern: "LONG_TIE_GROUP_RETRY", Severity: "warn", AnomalyWeight: 10},
				{FactorID: "LSS-FAC-04", Pattern: "RANK_INVERSION_STORM", Severity: "critical", AnomalyWeight: 30},
			},
		}
	}
}

// ScanLarssonSadakane builds SA via Larsson-Sadakane prefix-doubling and certifies bijection and oracle parity.
func ScanLarssonSadakane(spec LarssonSadakaneSpec) (*LarssonSadakaneReport, error) {
	name := strings.TrimSpace(spec.ScannerName)
	if name == "" {
		name = "larsson-sadakane-v68"
	}
	text := []byte(spec.PayloadText)
	if len(text) == 0 {
		return nil, errors.New("larssonsadakane: payload_text must be non-empty")
	}
	if len(spec.Patterns) == 0 {
		return nil, errors.New("larssonsadakane: at least one pattern is required")
	}
	scoreCap := spec.AnomalyScoreCap
	if scoreCap <= 0 {
		scoreCap = 100
	}

	n := len(text)
	sa, rank, phases, splitCalls, runSkips, skipOK := BuildSuffixArrayLarssonSadakane(text)

	bijectionOK := len(sa) == n && len(rank) == n
	for idx := 0; idx < n && bijectionOK; idx++ {
		r := rank[idx]
		if r < 0 || r >= n || sa[r] != idx {
			bijectionOK = false
		}
	}

	oracleSA := make([]int, n)
	for i := 0; i < n; i++ {
		oracleSA[i] = i
	}
	sort.Slice(oracleSA, func(i, j int) bool {
		return bytes.Compare(text[oracleSA[i]:], text[oracleSA[j]:]) < 0
	})
	oracleOK := bijectionOK
	for k := 0; k < n && oracleOK; k++ {
		if sa[k] != oracleSA[k] {
			oracleOK = false
		}
	}

	totalHits := 0
	warnHits := 0
	critHits := 0
	score := 0
	stats := make([]LSFactorStat, 0, len(spec.Patterns))
	for _, p := range spec.Patterns {
		pat := []byte(p.Pattern)
		cnt, lo, hi := countViaSA(text, sa, pat)
		firstOff := -1
		if cnt > 0 && lo < n {
			firstOff = sa[lo]
		}
		sev := strings.ToLower(strings.TrimSpace(p.Severity))
		if sev == "" {
			sev = "info"
		}
		w := max(1, p.AnomalyWeight)
		switch sev {
		case "critical":
			critHits += cnt
			score += cnt * w
		case "warn":
			warnHits += cnt
			score += cnt * w
		default:
			sev = "info"
			score += cnt * w
		}
		totalHits += cnt
		stats = append(stats, LSFactorStat{
			FactorID:    p.FactorID,
			Pattern:     p.Pattern,
			Severity:    sev,
			Occurrences: cnt,
			SALoIndex:   lo,
			SAHiIndex:   hi,
			FirstOffset: firstOff,
		})
	}

	util := math.Round((float64(score)/float64(scoreCap))*1000.0) / 10.0
	clampedRing := min(100, max(0, int(math.Round(util))))

	verdict := "CERTIFIED_LARSSON_SADAKANE_DOUBLING_CLEAN"
	gateSafe := true
	health := 100
	if !skipOK || !bijectionOK || !oracleOK || critHits > 0 || score > scoreCap {
		verdict = "BREACH_LARSSON_SADAKANE_CASCADE_CAP"
		gateSafe = false
		health = 22
	} else if warnHits > 0 || util >= 65.0 {
		verdict = "WARN_LARSSON_SADAKANE_TIES_NEAR_CAP"
		gateSafe = true
		health = 84
	}

	canon := fmt.Sprintf("larssonsadakane:v1|name=%s|preset=%s|n=%d|ph=%d|splits=%d|skips=%d|hits=%d|score=%d/%d|verdict=%s",
		name, spec.Preset, n, phases, splitCalls, runSkips, totalHits, score, scoreCap, verdict)
	sum := sha256.Sum256([]byte(canon))
	digestHex := hex.EncodeToString(sum[:])

	diag := fmt.Sprintf("Larsson-Sadakane %s on %s: N=%d, phases=%d, splits=%d, singletonSkips=%d, score=%d/%d.",
		verdict, name, n, phases, splitCalls, runSkips, score, scoreCap)

	return &LarssonSadakaneReport{
		ScanID:                  "lss_" + digestHex[:12],
		ScannerName:             name,
		Preset:                  spec.Preset,
		PayloadBytesN:           n,
		DoublingPhasesCount:     phases,
		TernarySplitCalls:       splitCalls,
		SingletonRunSkips:       runSkips,
		TotalFactorHits:         totalHits,
		WarnFactorHits:          warnHits,
		CriticalFactorHits:      critHits,
		WeightedAnomalyScore:    score,
		AnomalyScoreCap:         scoreCap,
		ScoreUtilizationPct:     util,
		ClampedScoreRingPct:     clampedRing,
		SingletonRunSkipValidOK: skipOK,
		InverseRankBijectionOK:  bijectionOK,
		DirectSortOracleExactOK: oracleOK,
		HealthScorePct:          health,
		Diagnostic:              diag,
		FactorStats:             stats,
		Verdict:                 verdict,
		GateLarssonSadakaneSafe: gateSafe,
		ProofDigestSHA256:       digestHex,
	}, nil
}
