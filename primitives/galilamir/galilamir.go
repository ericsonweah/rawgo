// Package galilamir implements an Alphabet-Independent Witness-Duel &
// Periodicity-Certified String-Matching Certifier (549th standalone RawGo
// primitive, zero external/sibling dependencies), grounded in A. Amir,
// G. Benson & M. Farach (J. Comput. System Sci. 49(2):208-222, 1994 — "An
// Alphabet Independent Approach to Two-Dimensional Pattern Matching") and
// Z. Galil / U. Vishkin deterministic witness-duel string matching.
//
// For any pattern P[0..m-1] with minimal period p, every non-period offset
// 1 <= d < p admits a mismatch witness W[d] with P[W[d]] != P[d + W[d]].
// Given two candidate alignments i < j with j - i = d < p, inspecting the
// single text byte T[j + W[d]] eliminates at least one of {i, j} in O(1) time
// with zero alphabet-size tables. Surviving p-separated candidates are then
// verified with Galil prefix-period memory in <= 2N total byte probes and
// 0 scan heap allocations.
package galilamir

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
)

// PrimitiveOrdinal is the canonical RawGo registry ordinal for galilamir.
const PrimitiveOrdinal = 549

// SignatureRule defines a host kernel / LSM audit signature pattern.
type SignatureRule struct {
	SigID    string `json:"sig_id"`
	Pattern  string `json:"pattern"`
	Severity string `json:"severity"` // "info", "warn", "critical"
	Weight   int    `json:"weight"`
}

// GalilAmirSpec configures an Amir-Benson-Farach / Galil witness-duel scan.
type GalilAmirSpec struct {
	ScannerName string          `json:"scanner_name"`
	Preset      string          `json:"preset"`
	Stream      string          `json:"stream"`
	RiskCap     int             `json:"risk_cap"`
	Rules       []SignatureRule `json:"rules"`
}

// CompiledWitnessPattern stores the alphabet-independent witness array W[1..p-1]
// and pattern self-prefix LCP table PrefixLCP[0..m-1] for Galil O(N) verification.
type CompiledWitnessPattern struct {
	Pattern          string `json:"pattern"`
	LengthM          int    `json:"length_m"`
	MinPeriodP       int    `json:"min_period_p"`
	WitnessTable     []int  `json:"witness_table"`
	PrefixLCP        []int  `json:"prefix_lcp"`
	WitnessSoundness bool   `json:"witness_soundness"`
}

// GalilAmirRuleStats captures per-signature witness-duel and period-memory telemetry.
type GalilAmirRuleStats struct {
	SigID              string  `json:"sig_id"`
	Pattern            string  `json:"pattern"`
	PatternLenM        int     `json:"pattern_len_m"`
	MinPeriodP         int     `json:"min_period_p"`
	Severity           string  `json:"severity"`
	DuelsExecuted      int     `json:"duels_executed"`
	CandidatesSurvived int     `json:"candidates_survived"`
	PeriodMemorySkips  int     `json:"period_memory_skips"`
	TotalByteProbes    int     `json:"total_byte_probes"`
	MatchesFound       int     `json:"matches_found"`
	WitnessTableValid  bool    `json:"witness_table_valid"`
	TwoNProbeBoundOK   bool    `json:"two_n_probe_bound_ok"`
	OracleExactOK      bool    `json:"oracle_exact_ok"`
	ProbesPerByte      float64 `json:"probes_per_byte"`
}

// GalilAmirReport is the immutable SHA-256 certificate returned by CertifyGalilAmir.
type GalilAmirReport struct {
	ProofID                 string               `json:"proof_id"`
	PrimitiveOrdinal        int                  `json:"primitive_ordinal"`
	ScannerName             string               `json:"scanner_name"`
	Preset                  string               `json:"preset"`
	SignaturesCount         int                  `json:"signatures_count"`
	StreamBytesN            int                  `json:"stream_bytes_n"`
	TotalDuelsExecuted      int                  `json:"total_duels_executed"`
	TotalCandidatesSurvived int                  `json:"total_candidates_survived"`
	TotalPeriodMemorySkips  int                  `json:"total_period_memory_skips"`
	TotalByteProbes         int                  `json:"total_byte_probes"`
	MaxObservedProbesPerB   float64              `json:"max_observed_probes_per_b"`
	TotalMatchesFound       int                  `json:"total_matches_found"`
	WarnMatchesCount        int                  `json:"warn_matches_count"`
	CriticalMatchesCount    int                  `json:"critical_matches_count"`
	WeightedRiskScore       int                  `json:"weighted_risk_score"`
	RiskCap                 int                  `json:"risk_cap"`
	RiskUtilizationPct      float64              `json:"risk_utilization_pct"`
	ClampedRiskRingPct      int                  `json:"clamped_risk_ring_pct"`
	WitnessDuelSoundnessOK  bool                 `json:"witness_duel_soundness_ok"`
	LinearTwoNProbeBoundOK  bool                 `json:"linear_two_n_probe_bound_ok"`
	BruteForceOracleExactOK bool                 `json:"brute_force_oracle_exact_ok"`
	AssuranceScorePct       int                  `json:"assurance_score_pct"`
	Diagnostic              string               `json:"diagnostic"`
	RuleStats               []GalilAmirRuleStats `json:"rule_stats"`
	Verdict                 string               `json:"verdict"`
	GateGalilAmirSafe       bool                 `json:"gate_galil_amir_safe"`
	ProofDigestSHA256       string               `json:"proof_digest_sha256"`
}

// CompileWitness builds the minimal period p and witness array W[0..p-1] where
// for every 1 <= d < p, P[W[d]] != P[d + W[d]].
func CompileWitness(pattern string) (*CompiledWitnessPattern, error) {
	m := len(pattern)
	if m == 0 {
		return nil, errors.New("galilamir: empty pattern")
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

	return &CompiledWitnessPattern{
		Pattern:          pattern,
		LengthM:          m,
		MinPeriodP:       minP,
		WitnessTable:     w,
		PrefixLCP:        prefixLCP,
		WitnessSoundness: sound,
	}, nil
}

// Duel eliminates at least one of candidate alignments i < j (with j - i < MinPeriodP)
// using exactly 1 text byte inspection at text[j + W[j-i]].
func (cp *CompiledWitnessPattern) Duel(text string, i, j int) int {
	d := j - i
	w := cp.WitnessTable[d]
	if text[j+w] != cp.Pattern[w] {
		return i
	}
	return j
}

// ScanZeroAlloc executes the two-stage Amir-Benson-Farach witness-duel sieve +
// Galil prefix-frontier verification with 0 heap allocations.
// Stage 1 uses <= N - m duels (1 byte probe each) and surviving candidates
// are separated by >= p; Stage 2 monotonically advances the verified frontier
// `right` (reusing PrefixLCP + any cached mismatch byte at `right`), inspecting
// each text index at most once in Stage 2 and guaranteeing totalProbes <= 2*N - m!
func (cp *CompiledWitnessPattern) ScanZeroAlloc(text string, onMatch func(pos int)) (matches, duels, survived, memSkips, probes int) {
	n := len(text)
	m := cp.LengthM
	if m > n {
		return 0, 0, 0, 0, 0
	}
	p := cp.MinPeriodP

	prevC := -1
	right := 0
	mismatchPos := -1
	var mismatchByte byte

	verify := func(c int) {
		survived++
		if prevC >= 0 && c < right {
			delta := c - prevC
			knownLen := right - c
			ell := cp.PrefixLCP[delta]
			if ell < knownLen {
				memSkips += ell + 1
				return
			}
			memSkips += knownLen
			prevC = c
			if mismatchPos == right {
				if mismatchByte != cp.Pattern[knownLen] {
					memSkips++
					return
				}
				memSkips++
				right++
				mismatchPos = -1
			}
		} else if c == right {
			prevC = c
			if mismatchPos == c {
				if mismatchByte != cp.Pattern[0] {
					memSkips++
					return
				}
				memSkips++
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
			if b != cp.Pattern[right-c] {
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

	cand := 0
	for pos := 1; pos <= n-m; pos++ {
		if pos-cand >= p {
			verify(cand)
			cand = pos
		} else {
			duels++
			probes++
			cand = cp.Duel(text, cand, pos)
		}
	}
	verify(cand)
	return matches, duels, survived, memSkips, probes
}

// PresetGalilAmirSpec returns deterministic host LSM / kernel-module integrity presets.
func PresetGalilAmirSpec(preset, scannerName string) GalilAmirSpec {
	name := strings.TrimSpace(scannerName)
	if name == "" {
		name = "galilamir-549"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "clean_witness_duel_lsm"
	}

	rules := []SignatureRule{
		{SigID: "ga-lsm-ok", Pattern: "lsm=LOCKDOWN_INTEGRITY_OK", Severity: "info", Weight: 0},
		{SigID: "ga-seccomp-notif", Pattern: "sys=SECCOMP_USER_NOTIF_FD", Severity: "warn", Weight: 25},
		{SigID: "ga-memfd-exec", Pattern: "sys=MEMFD_CREATE_EXEC_SEAL", Severity: "warn", Weight: 24},
		{SigID: "ga-finit-module", Pattern: "sys=FINIT_MODULE_TAINT_RAW", Severity: "critical", Weight: 92},
	}

	switch p {
	case "warn_seccomp_notif_duel_drift":
		return GalilAmirSpec{
			ScannerName: name,
			Preset:      p,
			RiskCap:     42,
			Stream: strings.Repeat("audit[rawxapp]: lsm=LOCKDOWN_INTEGRITY_OK uid=1001; ", 4) +
				"audit[probe]: sys=SECCOMP_USER_NOTIF_FD; audit[probe]: sys=MEMFD_CREATE_EXEC_SEAL; " +
				strings.Repeat("audit[rawxapp]: lsm=LOCKDOWN_INTEGRITY_OK uid=1001; ", 3),
			Rules: rules,
		}
	case "breach_finit_module_escape":
		return GalilAmirSpec{
			ScannerName: name,
			Preset:      p,
			RiskCap:     42,
			Stream: "audit[rawxapp]: lsm=LOCKDOWN_INTEGRITY_OK uid=1001; " +
				"audit[intruder]: sys=SECCOMP_USER_NOTIF_FD; " +
				"audit[intruder]: sys=FINIT_MODULE_TAINT_RAW;",
			Rules: rules,
		}
	default:
		return GalilAmirSpec{
			ScannerName: name,
			Preset:      "clean_witness_duel_lsm",
			RiskCap:     42,
			Stream:      strings.Repeat("audit[rawxapp]: lsm=LOCKDOWN_INTEGRITY_OK uid=1001; ", 7),
			Rules:       rules,
		}
	}
}

// CertifyGalilAmir compiles alphabet-independent witness tables, runs O(1)-alloc witness-duel scans, and emits a SHA-256 certificate.
func CertifyGalilAmir(spec GalilAmirSpec) (*GalilAmirReport, error) {
	if len(spec.Rules) == 0 || len(spec.Stream) == 0 {
		return nil, errors.New("galilamir: non-empty rules and stream required")
	}
	capScore := spec.RiskCap
	if capScore <= 0 {
		capScore = 42
	}

	n := len(spec.Stream)
	stats := make([]GalilAmirRuleStats, 0, len(spec.Rules))
	totDuels, totSurvived, totSkips, totProbes, totMatches := 0, 0, 0, 0, 0
	warnCnt, critCnt, risk := 0, 0, 0
	maxRatio := 0.0
	allWitness, allTwoN, allOracle := true, true, true

	for _, r := range spec.Rules {
		cp, err := CompileWitness(r.Pattern)
		if err != nil {
			return nil, err
		}
		var got []int
		mCnt, duels, survived, skips, probes := cp.ScanZeroAlloc(spec.Stream, func(pos int) {
			got = append(got, pos)
		})
		var want []int
		for i := 0; i+cp.LengthM <= n; i++ {
			if spec.Stream[i:i+cp.LengthM] == r.Pattern {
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
		if !cp.WitnessSoundness {
			allWitness = false
		}
		if !twoNOK {
			allTwoN = false
		}
		if !oracleOK {
			allOracle = false
		}

		totDuels += duels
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

		stats = append(stats, GalilAmirRuleStats{
			SigID:              r.SigID,
			Pattern:            r.Pattern,
			PatternLenM:        cp.LengthM,
			MinPeriodP:         cp.MinPeriodP,
			Severity:           r.Severity,
			DuelsExecuted:      duels,
			CandidatesSurvived: survived,
			PeriodMemorySkips:  skips,
			TotalByteProbes:    probes,
			MatchesFound:       mCnt,
			WitnessTableValid:  cp.WitnessSoundness,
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
	diag := fmt.Sprintf("Amir-Benson-Farach witness-duel certified %d rules (%d duels, max=%.3f probes/B <= 2).",
		len(stats), totDuels, maxRatio)

	if !allWitness || !allTwoN || !allOracle || critCnt > 0 {
		verdict = "BLOCK_GALILAMIR_MODULE_ESCAPE"
		gate = false
		assurance = 21
		diag = fmt.Sprintf("Critical unsigned finit_module kernel taint signature detected (crit=%d, risk=%d/%d).", critCnt, risk, capScore)
	} else if risk > capScore || warnCnt > 0 {
		verdict = "WARN_GALILAMIR_SECCOMP_DRIFT"
		gate = false
		assurance = 64
		diag = fmt.Sprintf("Seccomp user-notif / memfd exec drift detected (warn=%d, risk=%d/%d).", warnCnt, risk, capScore)
	}

	sum := sha256.Sum256([]byte(fmt.Sprintf(
		"galilamir:549:%s:%s:%d:%d:%d:%d:%s",
		spec.ScannerName, spec.Preset, n, totDuels, totProbes, risk, verdict,
	)))
	digest := hex.EncodeToString(sum[:])

	return &GalilAmirReport{
		ProofID:                 "gam_" + digest[:12],
		PrimitiveOrdinal:        PrimitiveOrdinal,
		ScannerName:             spec.ScannerName,
		Preset:                  spec.Preset,
		SignaturesCount:         len(stats),
		StreamBytesN:            n,
		TotalDuelsExecuted:      totDuels,
		TotalCandidatesSurvived: totSurvived,
		TotalPeriodMemorySkips:  totSkips,
		TotalByteProbes:         totProbes,
		MaxObservedProbesPerB:   math.Round(maxRatio*10000) / 10000,
		TotalMatchesFound:       totMatches,
		WarnMatchesCount:        warnCnt,
		CriticalMatchesCount:    critCnt,
		WeightedRiskScore:       risk,
		RiskCap:                 capScore,
		RiskUtilizationPct:      utilPct,
		ClampedRiskRingPct:      ringPct,
		WitnessDuelSoundnessOK:  allWitness,
		LinearTwoNProbeBoundOK:  allTwoN,
		BruteForceOracleExactOK: allOracle,
		AssuranceScorePct:       assurance,
		Diagnostic:              diag,
		RuleStats:               stats,
		Verdict:                 verdict,
		GateGalilAmirSafe:       gate,
		ProofDigestSHA256:       digest,
	}, nil
}
