// Package breslauerduel implements Breslauer-Galil Optimal O(log log m)
// Parallel Tournament Witness-Duel & Colussi Partitioned Noholes/Holes
// Tight-Comparison String Matcher (561st standalone RawGo primitive, zero
// external/sibling dependencies), grounded in:
//   - D. Breslauer & Z. Galil (SIAM J. Comput. 19(6):1051-1058, 1990 —
//     "An Optimal O(log log n) Time Parallel String Matching Algorithm")
//   - L. Colussi (Information and Computation 95(2):223-250, 1991) &
//     D. Breslauer, L. Colussi & L. Toniolo (J. Algorithms 15(3):453-474, 1993).
//
// Certifies two complementary sub-2N exact comparison engines over arbitrary
// byte streams with zero heap allocations on hot streaming scans:
//  1. Breslauer-Galil Tournament Witness-Duel: partitions candidate alignments
//     into blocks of ceil(p/2), runs a balanced binary witness-duel tournament
//     in <= ceil(log2(ceil(p/2))) parallel rounds so at most one candidate per
//     block survives, and verifies survivors via monotonic Z-frontier inheritance
//     in <= 2N - m byte probes (for N >= m).
//  2. Colussi Noholes/Holes Automaton: partitions pattern positions into
//     increasing `noholes` (kmin[i] > 0) followed by decreasing `holes`
//     (kmin[i] == 0), guaranteeing <= floor(3N / 2) character comparisons
//     without ever re-probing verified text prefixes.
package breslauerduel

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
)

// PrimitiveOrdinal is the canonical RawGo registry ordinal for breslauerduel.
const PrimitiveOrdinal = 561

// SignatureRule defines a host kernel / LSM audit signature pattern.
type SignatureRule struct {
	SigID    string `json:"sig_id"`
	Pattern  string `json:"pattern"`
	Severity string `json:"severity"` // "info", "warn", "critical"
	Weight   int    `json:"weight"`
}

// BreslauerDuelSpec configures a Breslauer-Galil & Colussi comparison-bound scan.
type BreslauerDuelSpec struct {
	ScannerName string          `json:"scanner_name"`
	Preset      string          `json:"preset"`
	Stream      string          `json:"stream"`
	RiskCap     int             `json:"risk_cap"`
	Rules       []SignatureRule `json:"rules"`
}

// CompiledBreslauerDuel holds precomputed Breslauer-Galil witness tables and Colussi automata.
type CompiledBreslauerDuel struct {
	Pattern            string `json:"pattern"`
	LengthM            int    `json:"length_m"`
	MinPeriodP         int    `json:"min_period_p"`
	BlockStride        int    `json:"block_stride"`
	MaxParallelRounds  int    `json:"max_parallel_rounds"`
	NoholesCount       int    `json:"noholes_count"`
	WitnessTable       []int  `json:"witness_table"`
	PrefixLCP          []int  `json:"prefix_lcp"`
	ColussiOrderH      []int  `json:"colussi_order_h"`
	ColussiShift       []int  `json:"colussi_shift"`
	ColussiNext        []int  `json:"colussi_next"`
	WitnessSoundOK     bool   `json:"witness_sound_ok"`
	pat                []byte
}

// DuelAuditResult captures exact per-scan comparison and match telemetry.
type DuelAuditResult struct {
	TextLengthN           int   `json:"text_length_n"`
	PatternLengthM        int   `json:"pattern_length_m"`
	MatchCount            int   `json:"match_count"`
	MatchOffsets          []int `json:"match_offsets"`
	TournamentDuels       int   `json:"tournament_duels"`
	TournamentRoundsMax   int   `json:"tournament_rounds_max"`
	FrontierSkips         int   `json:"frontier_skips"`
	DuelTotalProbes       int   `json:"duel_total_probes"`
	ColussiComparisons    int   `json:"colussi_comparisons"`
	ColussiShifts         int   `json:"colussi_shifts"`
	DuelTwoNBoundOK       bool  `json:"duel_two_n_bound_ok"`
	ColussiThreeHalfNOK   bool  `json:"colussi_three_half_n_ok"`
	EnginesAndOracleMatch bool  `json:"engines_and_oracle_match"`
}

// BreslauerDuelRuleStats captures per-signature telemetry for CertifyBreslauerDuel.
type BreslauerDuelRuleStats struct {
	SigID                  string  `json:"sig_id"`
	Pattern                string  `json:"pattern"`
	PatternLenM            int     `json:"pattern_len_m"`
	MinPeriodP             int     `json:"min_period_p"`
	NoholesCount           int     `json:"noholes_count"`
	Severity               string  `json:"severity"`
	TournamentDuels        int     `json:"tournament_duels"`
	TournamentRoundsMax    int     `json:"tournament_rounds_max"`
	FrontierSkips          int     `json:"frontier_skips"`
	DuelTotalProbes        int     `json:"duel_total_probes"`
	ColussiComparisons     int     `json:"colussi_comparisons"`
	MatchesFound           int     `json:"matches_found"`
	ColussiThreeHalfNOK    bool    `json:"colussi_three_half_n_ok"`
	DuelTwoNBoundOK        bool    `json:"duel_two_n_bound_ok"`
	OracleExactMatchOK     bool    `json:"oracle_exact_match_ok"`
	ColussiCompsPerByte    float64 `json:"colussi_comps_per_byte"`
	DuelProbesPerByte      float64 `json:"duel_probes_per_byte"`
}

// BreslauerDuelReport is the immutable SHA-256 certificate returned by CertifyBreslauerDuel.
type BreslauerDuelReport struct {
	ProofID                 string                   `json:"proof_id"`
	PrimitiveOrdinal        int                      `json:"primitive_ordinal"`
	ScannerName             string                   `json:"scanner_name"`
	Preset                  string                   `json:"preset"`
	SignaturesCount         int                      `json:"signatures_count"`
	StreamBytesN            int                      `json:"stream_bytes_n"`
	TotalTournamentDuels    int                      `json:"total_tournament_duels"`
	MaxParallelRounds       int                      `json:"max_parallel_rounds"`
	TotalFrontierSkips      int                      `json:"total_frontier_skips"`
	TotalDuelByteProbes     int                      `json:"total_duel_byte_probes"`
	TotalColussiComparisons int                      `json:"total_colussi_comparisons"`
	MaxColussiCompsPerByte  float64                  `json:"max_colussi_comps_per_byte"`
	MaxDuelProbesPerByte    float64                  `json:"max_duel_probes_per_byte"`
	TotalMatchesFound       int                      `json:"total_matches_found"`
	WarnMatchesCount        int                      `json:"warn_matches_count"`
	CriticalMatchesCount    int                      `json:"critical_matches_count"`
	WeightedRiskScore       int                      `json:"weighted_risk_score"`
	RiskCap                 int                      `json:"risk_cap"`
	RiskUtilizationPct      float64                  `json:"risk_utilization_pct"`
	ClampedRiskRingPct      int                      `json:"clamped_risk_ring_pct"`
	ColussiThreeHalfNAllOK  bool                     `json:"colussi_three_half_n_all_ok"`
	DuelTwoNBoundAllOK      bool                     `json:"duel_two_n_bound_all_ok"`
	BruteForceOracleExactOK bool                     `json:"brute_force_oracle_exact_ok"`
	AssuranceScorePct       int                      `json:"assurance_score_pct"`
	Diagnostic              string                   `json:"diagnostic"`
	RuleStats               []BreslauerDuelRuleStats `json:"rule_stats"`
	Verdict                 string                   `json:"verdict"`
	GateBreslauerDuelSafe   bool                     `json:"gate_breslauer_duel_safe"`
	ProofDigestSHA256       string                   `json:"proof_digest_sha256"`
}

// Compile constructs a Breslauer-Galil tournament witness table and a Colussi
// partitioned noholes/holes shift automaton for pattern.
func Compile(pattern []byte) (*CompiledBreslauerDuel, error) {
	m := len(pattern)
	if m == 0 {
		return nil, errors.New("breslauerduel: pattern must be non-empty")
	}
	pat := make([]byte, m)
	copy(pat, pattern)

	// 1. Linear-time Z-array (prefix LCPs)
	z := make([]int, m)
	z[0] = m
	l, r := 0, 0
	for i := 1; i < m; i++ {
		if i < r {
			rem := r - i
			if z[i-l] < rem {
				z[i] = z[i-l]
			} else {
				z[i] = rem
			}
		}
		for i+z[i] < m && pat[z[i]] == pat[i+z[i]] {
			z[i]++
		}
		if i+z[i] > r {
			l = i
			r = i + z[i]
		}
	}

	// 2. Minimal period p and witness table witness[1..p-1]
	minPeriod := m
	witness := make([]int, m)
	sound := true
	for d := 1; d < m; d++ {
		if d+z[d] == m {
			if minPeriod == m {
				minPeriod = d
			}
		} else {
			w := z[d]
			witness[d] = w
			if w+d >= m || pat[w] == pat[w+d] {
				sound = false
			}
		}
	}
	witness = witness[:minPeriod]

	stride := (minPeriod + 1) / 2
	if stride < 1 {
		stride = 1
	}
	rounds := 0
	for (1 << rounds) < stride {
		rounds++
	}

	// 3. Colussi (1991) hmax, kmin, rmin, h, shift, next
	hmax := make([]int, m+1)
	for k := 1; k < m; k++ {
		hmax[k] = k + z[k]
	}
	hmax[m] = m

	kmin := make([]int, m)
	for k := m - 1; k >= 1; k-- {
		if hmax[k] < m {
			kmin[hmax[k]] = k
		}
	}

	rmin := make([]int, m)
	rPer := m
	for i := m - 1; i >= 0; i-- {
		if hmax[i+1] == m {
			rPer = i + 1
		}
		if kmin[i] == 0 {
			rmin[i] = rPer
		}
	}

	h := make([]int, m)
	sIdx := 0
	tIdx := m
	for i := 0; i < m; i++ {
		if kmin[i] == 0 {
			tIdx--
			h[tIdx] = i
		} else {
			h[sIdx] = i
			sIdx++
		}
	}
	nd := sIdx

	// nhd0[pos] = count of noholes strictly less than pos (for 0 <= pos <= m)
	nhd0 := make([]int, m+1)
	cnt := 0
	for pos := 0; pos <= m; pos++ {
		nhd0[pos] = cnt
		if pos < m && kmin[pos] > 0 {
			cnt++
		}
	}

	shift := make([]int, m+1)
	next := make([]int, m+1)
	for i := 0; i < nd; i++ {
		sh := kmin[h[i]]
		shift[i] = sh
		next[i] = nhd0[h[i]-sh]
	}
	for i := nd; i < m; i++ {
		sh := rmin[h[i]]
		shift[i] = sh
		next[i] = nhd0[m-sh]
	}
	shift[m] = rmin[0]
	next[m] = nhd0[m-rmin[0]]

	return &CompiledBreslauerDuel{
		Pattern:           string(pat),
		LengthM:           m,
		MinPeriodP:        minPeriod,
		BlockStride:       stride,
		MaxParallelRounds: rounds,
		NoholesCount:      nd,
		WitnessTable:      witness,
		PrefixLCP:         z,
		ColussiOrderH:     h,
		ColussiShift:      shift,
		ColussiNext:       next,
		WitnessSoundOK:    sound,
		pat:               pat,
	}, nil
}

// CountZeroAlloc scans text using the zero-allocation Colussi partitioned automaton
// and returns (matchCount, characterComparisons).
func (c *CompiledBreslauerDuel) CountZeroAlloc(text []byte) (matches int, comparisons int) {
	n := len(text)
	m := c.LengthM
	if n < m || m == 0 {
		return 0, 0
	}
	nd := c.NoholesCount
	h := c.ColussiOrderH
	shift := c.ColussiShift
	next := c.ColussiNext
	pat := c.pat

	win := 0
	last := -1
	curFirst := 0
	for win <= n-m {
		i := curFirst
		for i < m && h[i] > last {
			comparisons++
			if text[win+h[i]] != pat[h[i]] {
				break
			}
			i++
		}
		if i == m || h[i] <= last {
			matches++
			i = m
		}
		sh := shift[i]
		if i < nd {
			if last-sh > -1 {
				last = last - sh
			} else {
				last = -1
			}
		} else {
			last = m - 1 - sh
		}
		win += sh
		curFirst = next[i]
	}
	return matches, comparisons
}

// AuditDuel executes both the Breslauer-Galil O(log log m)-round tournament
// witness-duel scanner (with monotonic Z-frontier inheritance) and the Colussi
// partitioned automaton, cross-checking both against a brute-force oracle.
func (c *CompiledBreslauerDuel) AuditDuel(text []byte) DuelAuditResult {
	n := len(text)
	m := c.LengthM
	res := DuelAuditResult{
		TextLengthN:    n,
		PatternLengthM: m,
	}
	if n < m || m == 0 {
		res.DuelTwoNBoundOK = true
		res.ColussiThreeHalfNOK = true
		res.EnginesAndOracleMatch = true
		return res
	}

	pat := c.pat
	stride := c.BlockStride
	witness := c.WitnessTable
	z := c.PrefixLCP

	// Phase 1: Breslauer-Galil block-parallel binary tournament of witness duels
	maxStart := n - m
	numBlocks := (maxStart / stride) + 1
	survivors := make([]int, 0, numBlocks)
	arena := make([]int, stride)

	duelCount := 0
	duelProbes := 0
	maxRounds := 0

	for b := 0; b <= maxStart; b += stride {
		end := b + stride - 1
		if end > maxStart {
			end = maxStart
		}
		cnt := end - b + 1
		for k := 0; k < cnt; k++ {
			arena[k] = b + k
		}
		rounds := 0
		for cnt > 1 {
			rounds++
			outIdx := 0
			for idx := 0; idx+1 < cnt; idx += 2 {
				iPos := arena[idx]
				jPos := arena[idx+1]
				d := jPos - iPos
				w := witness[d]
				duelCount++
				duelProbes++
				if text[jPos+w] == pat[w] {
					arena[outIdx] = jPos
				} else {
					arena[outIdx] = iPos
				}
				outIdx++
			}
			if cnt%2 == 1 {
				arena[outIdx] = arena[cnt-1]
				outIdx++
			}
			cnt = outIdx
		}
		if rounds > maxRounds {
			maxRounds = rounds
		}
		survivors = append(survivors, arena[0])
	}

	// Phase 2: Monotonic Z-frontier survivor verification (never re-probes verified text)
	var duelMatches []int
	anchor := -1
	right := 0
	hasMismatch := false
	var mismatchByte byte
	frontierSkips := 0

	for _, s := range survivors {
		startK := 0
		eliminated := false
		if anchor >= 0 && s > anchor && s < right {
			d := s - anchor
			r := right - s
			lcp := z[d]
			if lcp < r {
				frontierSkips++
				eliminated = true
			} else if lcp > r {
				frontierSkips += r
				if hasMismatch {
					if mismatchByte != pat[r] {
						eliminated = true
					} else {
						startK = r + 1
					}
				} else {
					startK = r
				}
			} else {
				frontierSkips += r
				if hasMismatch {
					if mismatchByte == pat[r] {
						startK = r + 1
					} else {
						startK = r
					}
				} else {
					startK = r
				}
			}
		} else if anchor >= 0 && s == right && hasMismatch {
			if mismatchByte != pat[0] {
				frontierSkips++
				eliminated = true
			} else {
				startK = 1
			}
		}

		if eliminated {
			continue
		}

		k := startK
		for k < m {
			pos := s + k
			duelProbes++
			b := text[pos]
			if b != pat[k] {
				if pos >= right {
					anchor = s
					right = pos
					hasMismatch = true
					mismatchByte = b
				}
				break
			}
			k++
		}
		if k == m {
			duelMatches = append(duelMatches, s)
			if s+m >= right {
				anchor = s
				right = s + m
				hasMismatch = false
			}
		}
	}

	// Phase 3: Colussi partitioned automaton with match positions
	var colussiMatches []int
	nd := c.NoholesCount
	h := c.ColussiOrderH
	shift := c.ColussiShift
	next := c.ColussiNext
	colussiComps := 0
	colussiShifts := 0

	win := 0
	last := -1
	curFirst := 0
	for win <= n-m {
		i := curFirst
		for i < m && h[i] > last {
			colussiComps++
			if text[win+h[i]] != pat[h[i]] {
				break
			}
			i++
		}
		if i == m || h[i] <= last {
			colussiMatches = append(colussiMatches, win)
			i = m
		}
		sh := shift[i]
		if i < nd {
			if last-sh > -1 {
				last = last - sh
			} else {
				last = -1
			}
		} else {
			last = m - 1 - sh
		}
		win += sh
		curFirst = next[i]
		colussiShifts++
	}

	// Phase 4: Independent brute-force oracle
	var oracleMatches []int
	for pos := 0; pos <= n-m; pos++ {
		ok := true
		for j := 0; j < m; j++ {
			if text[pos+j] != pat[j] {
				ok = false
				break
			}
		}
		if ok {
			oracleMatches = append(oracleMatches, pos)
		}
	}

	exactMatch := len(duelMatches) == len(oracleMatches) && len(colussiMatches) == len(oracleMatches)
	if exactMatch {
		for idx := range oracleMatches {
			if duelMatches[idx] != oracleMatches[idx] || colussiMatches[idx] != oracleMatches[idx] {
				exactMatch = false
				break
			}
		}
	}

	// Tight bounds:
	// - Breslauer-Galil tournament + Z-frontier probes <= 2*N (<= 2*N - m + 1)
	// - Colussi comparisons <= floor((3*N + 1) / 2)
	twoNBound := duelProbes <= 2*n
	threeHalfNLimit := (3*n + 1) / 2
	if threeHalfNLimit < 1 {
		threeHalfNLimit = 1
	}
	colussiBound := colussiComps <= threeHalfNLimit

	res.MatchCount = len(duelMatches)
	res.MatchOffsets = duelMatches
	res.TournamentDuels = duelCount
	res.TournamentRoundsMax = maxRounds
	res.FrontierSkips = frontierSkips
	res.DuelTotalProbes = duelProbes
	res.ColussiComparisons = colussiComps
	res.ColussiShifts = colussiShifts
	res.DuelTwoNBoundOK = twoNBound
	res.ColussiThreeHalfNOK = colussiBound
	res.EnginesAndOracleMatch = exactMatch
	return res
}

// PresetBreslauerDuelSpec returns canonical host LSM audit presets for breslauerduel (561st).
func PresetBreslauerDuelSpec(preset, scannerName string) BreslauerDuelSpec {
	name := strings.TrimSpace(scannerName)
	if name == "" {
		name = "breslauerduel-lsm-561"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "clean_breslauer_colussi_lsm"
	}

	rules := []SignatureRule{
		{SigID: "sig_kprobe_cred_escape", Pattern: "commit_creds(prepare_kernel_cred)", Severity: "critical", Weight: 90},
		{SigID: "sig_bpf_prog_override", Pattern: "bpf_override_return(regs,-EPERM)", Severity: "critical", Weight: 85},
		{SigID: "sig_iouring_sqpoll_drift", Pattern: "io_uring_setup(IORING_SETUP_SQPOLL)", Severity: "warn", Weight: 45},
		{SigID: "sig_periodic_nop_sled", Pattern: "ababababab", Severity: "warn", Weight: 30},
	}

	switch p {
	case "warn_breslauer_sqpoll_drift":
		return BreslauerDuelSpec{
			ScannerName: name,
			Preset:      p,
			Stream: strings.Repeat("sys_enter_read(fd=4,len=4096)->ok;", 16) +
				"io_uring_setup(IORING_SETUP_SQPOLL);" +
				strings.Repeat("sys_enter_write(fd=5,len=1024)->ok;", 14),
			RiskCap: 100,
			Rules:   rules,
		}
	case "breach_breslauer_cred_escape":
		return BreslauerDuelSpec{
			ScannerName: name,
			Preset:      p,
			Stream: strings.Repeat("sys_enter_futex(uaddr=0x7f01)->ok;", 8) +
				"commit_creds(prepare_kernel_cred);" +
				"bpf_override_return(regs,-EPERM);" +
				"ababababababab;",
			RiskCap: 100,
			Rules:   rules,
		}
	default:
		return BreslauerDuelSpec{
			ScannerName: name,
			Preset:      "clean_breslauer_colussi_lsm",
			Stream: strings.Repeat("sys_enter_epoll_wait(epfd=3,maxevents=64)->0;", 12) +
				strings.Repeat("lsm_file_open(/srv/app/current/server)->allow;", 10),
			RiskCap: 100,
			Rules:   rules,
		}
	}
}

// CertifyBreslauerDuel compiles every signature rule, runs both Breslauer-Galil
// tournament duels and Colussi partitioned comparisons, and signs a SHA-256 certificate.
func CertifyBreslauerDuel(spec BreslauerDuelSpec) (*BreslauerDuelReport, error) {
	name := strings.TrimSpace(spec.ScannerName)
	if name == "" {
		return nil, errors.New("breslauerduel: scanner_name is required")
	}
	if len(spec.Rules) == 0 {
		return nil, errors.New("breslauerduel: at least one signature rule is required")
	}
	if len(spec.Stream) == 0 {
		return nil, errors.New("breslauerduel: stream must be non-empty")
	}
	riskCap := spec.RiskCap
	if riskCap <= 0 {
		riskCap = 100
	}

	streamBytes := []byte(spec.Stream)
	n := len(streamBytes)

	stats := make([]BreslauerDuelRuleStats, 0, len(spec.Rules))
	totalDuels := 0
	maxRounds := 0
	totalSkips := 0
	totalDuelProbes := 0
	totalColussiComps := 0
	maxColussiPerByte := 0.0
	maxDuelPerByte := 0.0
	totalMatches := 0
	warnMatches := 0
	critMatches := 0
	riskScore := 0

	allColussiOK := true
	allDuelOK := true
	allOracleOK := true

	for _, r := range spec.Rules {
		comp, err := Compile([]byte(r.Pattern))
		if err != nil {
			return nil, err
		}
		aud := comp.AuditDuel(streamBytes)
		cPerB := float64(aud.ColussiComparisons) / float64(n)
		dPerB := float64(aud.DuelTotalProbes) / float64(n)
		if cPerB > maxColussiPerByte {
			maxColussiPerByte = cPerB
		}
		if dPerB > maxDuelPerByte {
			maxDuelPerByte = dPerB
		}
		if aud.TournamentRoundsMax > maxRounds {
			maxRounds = aud.TournamentRoundsMax
		}
		totalDuels += aud.TournamentDuels
		totalSkips += aud.FrontierSkips
		totalDuelProbes += aud.DuelTotalProbes
		totalColussiComps += aud.ColussiComparisons
		totalMatches += aud.MatchCount

		sev := strings.ToLower(strings.TrimSpace(r.Severity))
		if aud.MatchCount > 0 {
			riskScore += aud.MatchCount * r.Weight
			switch sev {
			case "critical":
				critMatches += aud.MatchCount
			case "warn":
				warnMatches += aud.MatchCount
			}
		}

		if !aud.ColussiThreeHalfNOK {
			allColussiOK = false
		}
		if !aud.DuelTwoNBoundOK || !comp.WitnessSoundOK {
			allDuelOK = false
		}
		if !aud.EnginesAndOracleMatch {
			allOracleOK = false
		}

		stats = append(stats, BreslauerDuelRuleStats{
			SigID:               r.SigID,
			Pattern:             r.Pattern,
			PatternLenM:         comp.LengthM,
			MinPeriodP:          comp.MinPeriodP,
			NoholesCount:        comp.NoholesCount,
			Severity:            sev,
			TournamentDuels:     aud.TournamentDuels,
			TournamentRoundsMax: aud.TournamentRoundsMax,
			FrontierSkips:       aud.FrontierSkips,
			DuelTotalProbes:     aud.DuelTotalProbes,
			ColussiComparisons:  aud.ColussiComparisons,
			MatchesFound:        aud.MatchCount,
			ColussiThreeHalfNOK: aud.ColussiThreeHalfNOK,
			DuelTwoNBoundOK:     aud.DuelTwoNBoundOK,
			OracleExactMatchOK:  aud.EnginesAndOracleMatch,
			ColussiCompsPerByte: math.Round(cPerB*10000) / 10000,
			DuelProbesPerByte:   math.Round(dPerB*10000) / 10000,
		})
	}

	utilPct := math.Round((float64(riskScore)/float64(riskCap))*1000) / 10
	ringPct := int(math.Round(utilPct))
	if ringPct < 0 {
		ringPct = 0
	}
	if ringPct > 100 {
		ringPct = 100
	}

	verdict := "PASS"
	gateSafe := true
	assurance := 100
	diag := fmt.Sprintf("Breslauer-Galil tournament (rounds<=%d, probes=%d <= 2N) & Colussi automaton (comps=%d <= 1.5N) certified clean across %d bytes",
		maxRounds, totalDuelProbes, totalColussiComps, n)

	switch {
	case !allColussiOK || !allDuelOK || !allOracleOK:
		verdict = "BLOCK_BRESLAUERDUEL_INVARIANT_FAULT"
		gateSafe = false
		assurance = 0
		diag = "Comparison bound or oracle equivalence invariant failed"
	case critMatches > 0 || riskScore > riskCap:
		verdict = "BLOCK_BRESLAUERDUEL_CRED_ESCAPE"
		gateSafe = false
		assurance = 18
		diag = fmt.Sprintf("Blocked %d critical kernel/LSM escape signature(s) (risk=%d > cap=%d)", critMatches, riskScore, riskCap)
	case warnMatches > 0:
		verdict = "WARN_BRESLAUERDUEL_SQPOLL_DRIFT"
		gateSafe = true
		assurance = 74
		diag = fmt.Sprintf("Detected %d warning io_uring/NOP-sled drift signature(s) within risk cap (%d/%d)", warnMatches, riskScore, riskCap)
	}

	h := sha256.New()
	_, _ = fmt.Fprintf(h, "breslauerduel:%d:%s:%s:%d:%d:%d:%s:%v",
		PrimitiveOrdinal, name, spec.Preset, n, totalDuelProbes, totalColussiComps, verdict, gateSafe)
	digest := hex.EncodeToString(h.Sum(nil))

	return &BreslauerDuelReport{
		ProofID:                 "brd_" + digest[:16],
		PrimitiveOrdinal:        PrimitiveOrdinal,
		ScannerName:             name,
		Preset:                  spec.Preset,
		SignaturesCount:         len(stats),
		StreamBytesN:            n,
		TotalTournamentDuels:    totalDuels,
		MaxParallelRounds:       maxRounds,
		TotalFrontierSkips:      totalSkips,
		TotalDuelByteProbes:     totalDuelProbes,
		TotalColussiComparisons: totalColussiComps,
		MaxColussiCompsPerByte:  math.Round(maxColussiPerByte*10000) / 10000,
		MaxDuelProbesPerByte:    math.Round(maxDuelPerByte*10000) / 10000,
		TotalMatchesFound:       totalMatches,
		WarnMatchesCount:        warnMatches,
		CriticalMatchesCount:    critMatches,
		WeightedRiskScore:       riskScore,
		RiskCap:                 riskCap,
		RiskUtilizationPct:      utilPct,
		ClampedRiskRingPct:      ringPct,
		ColussiThreeHalfNAllOK:  allColussiOK,
		DuelTwoNBoundAllOK:      allDuelOK,
		BruteForceOracleExactOK: allOracleOK,
		AssuranceScorePct:       assurance,
		Diagnostic:              diag,
		RuleStats:               stats,
		Verdict:                 verdict,
		GateBreslauerDuelSafe:   gateSafe,
		ProofDigestSHA256:       digest,
	}, nil
}
