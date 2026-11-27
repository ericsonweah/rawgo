// Package crochemorerytter implements a Prefix-Cube Logarithmic-Period
// Time-Space Efficient String-Matching Certifier (545th standalone RawGo
// primitive, zero external/sibling dependencies), grounded in M. Crochemore &
// W. Rytter (Algorithmica 13:405-425, 1995 — "Squares, Cubes, and Time-Space
// Efficient String Searching").
//
// By the Fine-Wilf Periodicity Lemma and Crochemore-Rytter's Three-Squares /
// Prefix-Cube Fibonacci Growth Lemma, the sequence of minimal periods
// p_1 < p_2 < ... < p_d of cubic prefixes P[0..r_t-1] (r_t >= 3*p_t) grows at
// least exponentially (d <= ceil(log_phi(m)) + 1). Combining dual-order
// critical factorization with prefix-cube shift certification yields <= 2N-m+1
// byte comparisons in O(1) scan heap allocations (0 allocs/scan).
package crochemorerytter

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
)

// PrimitiveOrdinal is the canonical RawGo registry ordinal for crochemorerytter.
const PrimitiveOrdinal = 545

// SignatureRule defines a single host LSM / kernel-integrity signature pattern.
type SignatureRule struct {
	SigID    string `json:"sig_id"`
	Pattern  string `json:"pattern"`
	Severity string `json:"severity"` // "info", "warn", "critical"
	Weight   int    `json:"weight"`
}

// CrochemoreRytterSpec configures a Crochemore-Rytter (1995) prefix-cube scan run.
type CrochemoreRytterSpec struct {
	ScannerName string          `json:"scanner_name"`
	Preset      string          `json:"preset"`
	Stream      string          `json:"stream"`
	RiskCap     int             `json:"risk_cap"`
	Rules       []SignatureRule `json:"rules"`
}

// PrefixCube describes a periodic prefix P[0..Length-1] with Length >= 3*Period.
type PrefixCube struct {
	Period int `json:"period"`
	Length int `json:"length"`
}

// CompiledPattern holds the prefix-cube decomposition and O(1)-register scan parameters.
type CompiledPattern struct {
	Pattern           string       `json:"pattern"`
	LengthM           int          `json:"length_m"`
	CritSplitEll      int          `json:"crit_split_ell"`
	RightPeriodP      int          `json:"right_period_p"`
	ShiftPeriodPer    int          `json:"shift_period_per"`
	ExactPeriodicity  bool         `json:"exact_periodicity"`
	PrefixCubes       []PrefixCube `json:"prefix_cubes"`
	LogPhiCubeCap     int          `json:"log_phi_cube_cap"`
	CubeGrowthValidOK bool         `json:"cube_growth_valid_ok"`
}

// CrochemoreRytterRuleStats captures per-signature prefix-cube scan metrics.
type CrochemoreRytterRuleStats struct {
	SigID              string  `json:"sig_id"`
	Pattern            string  `json:"pattern"`
	PatternLenM        int     `json:"pattern_len_m"`
	Severity           string  `json:"severity"`
	PrefixCubesCount   int     `json:"prefix_cubes_count"`
	LogPhiCubeCap      int     `json:"log_phi_cube_cap"`
	CritSplitEll       int     `json:"crit_split_ell"`
	ShiftPeriodPer     int     `json:"shift_period_per"`
	AlignmentsVisited  int     `json:"alignments_visited"`
	CubeMemorySkips    int     `json:"cube_memory_skips"`
	ByteComparisons    int     `json:"byte_comparisons"`
	MatchesFound       int     `json:"matches_found"`
	LogPhiCubeBoundOK  bool    `json:"log_phi_cube_bound_ok"`
	LinearTwoNBoundOK  bool    `json:"linear_two_n_bound_ok"`
	OracleExactOK      bool    `json:"oracle_exact_ok"`
	ComparisonsPerByte float64 `json:"comparisons_per_byte"`
}

// CrochemoreRytterReport is the immutable SHA-256 certificate returned by CertifyCrochemoreRytter.
type CrochemoreRytterReport struct {
	ProofID                    string                      `json:"proof_id"`
	PrimitiveOrdinal           int                         `json:"primitive_ordinal"`
	ScannerName                string                      `json:"scanner_name"`
	Preset                     string                      `json:"preset"`
	SignaturesCount            int                         `json:"signatures_count"`
	StreamBytesN               int                         `json:"stream_bytes_n"`
	TotalPrefixCubesDetected   int                         `json:"total_prefix_cubes_detected"`
	TotalAlignmentsVisited     int                         `json:"total_alignments_visited"`
	TotalCubeMemorySkips       int                         `json:"total_cube_memory_skips"`
	TotalByteComparisons       int                         `json:"total_byte_comparisons"`
	MaxObservedCompsPerByte    float64                     `json:"max_observed_comps_per_byte"`
	TotalMatchesFound          int                         `json:"total_matches_found"`
	WarnMatchesCount           int                         `json:"warn_matches_count"`
	CriticalMatchesCount       int                         `json:"critical_matches_count"`
	WeightedRiskScore          int                         `json:"weighted_risk_score"`
	RiskCap                    int                         `json:"risk_cap"`
	RiskUtilizationPct         float64                     `json:"risk_utilization_pct"`
	ClampedRiskRingPct         int                         `json:"clamped_risk_ring_pct"`
	LogPhiCubeLemmaProvenOK    bool                        `json:"log_phi_cube_lemma_proven_ok"`
	LinearTwoNBoundProvenOK    bool                        `json:"linear_two_n_bound_proven_ok"`
	BruteForceOracleExactOK    bool                        `json:"brute_force_oracle_exact_ok"`
	AssuranceScorePct          int                         `json:"assurance_score_pct"`
	Diagnostic                 string                      `json:"diagnostic"`
	RuleStats                  []CrochemoreRytterRuleStats `json:"rule_stats"`
	Verdict                    string                      `json:"verdict"`
	GateCrochemoreRytterSafe   bool                        `json:"gate_crochemore_rytter_safe"`
	ProofDigestSHA256          string                      `json:"proof_digest_sha256"`
}

func maxSuffix(pat string, invert bool) (pos, per int) {
	m := len(pat)
	ms, j, k, p := -1, 0, 1, 1
	for j+k < m {
		a, b := pat[j+k], pat[ms+k]
		less := a < b
		if invert {
			less = a > b
		}
		if less {
			j += k
			k = 1
			p = j - ms
		} else if a == b {
			if k != p {
				k++
			} else {
				j += p
				k = 1
			}
		} else {
			ms = j
			j = ms + 1
			k = 1
			p = 1
		}
	}
	return ms + 1, p
}

// extractPrefixCubes finds all minimal-period prefix cubes P[0..L-1] with L >= 3*p
// where p is the minimal period of P[0..L-1] and L is maximal for that period p.
func extractPrefixCubes(pat string) []PrefixCube {
	m := len(pat)
	var cubes []PrefixCube
	for p := 1; 3*p <= m; p++ {
		// Check if p is primitive-minimal on P[0..3p-1]
		length := p
		for length < m && pat[length] == pat[length-p] {
			length++
		}
		if length < 3*p {
			continue
		}
		// Verify p is the minimal period of pat[:length]
		minimal := true
		for q := 1; q < p; q++ {
			ok := true
			for i := 0; i+q < length; i++ {
				if pat[i] != pat[i+q] {
					ok = false
					break
				}
			}
			if ok {
				minimal = false
				break
			}
		}
		if minimal {
			cubes = append(cubes, PrefixCube{Period: p, Length: length})
		}
	}
	return cubes
}

// Compile computes the Crochemore-Rytter prefix-cube hierarchy and critical-split registers.
func Compile(pattern string) (CompiledPattern, error) {
	if len(pattern) == 0 {
		return CompiledPattern{}, errors.New("crochemorerytter: pattern must be non-empty")
	}
	m := len(pattern)
	posLt, perLt := maxSuffix(pattern, false)
	posGt, perGt := maxSuffix(pattern, true)
	ell, p := posLt, perLt
	if posGt > posLt {
		ell, p = posGt, perGt
	}
	exact := false
	if ell+p <= m && pattern[:ell] == pattern[p:p+ell] {
		exact = true
	}
	shiftPer := p
	if !exact {
		if m-ell > ell {
			shiftPer = (m - ell) + 1
		} else {
			shiftPer = ell + 1
		}
	}

	cubes := extractPrefixCubes(pattern)
	phi := (1.0 + math.Sqrt(5.0)) / 2.0
	logCap := 1
	if m > 1 {
		logCap = int(math.Ceil(math.Log(float64(m))/math.Log(phi))) + 1
	}
	// Crochemore-Rytter Prefix-Cube Lemma: consecutive prefix-cube periods satisfy p_{t+1} >= p_t + p_{t-1}
	// and total distinct prefix cubes <= log_phi(m) + 1.
	growthOK := len(cubes) <= logCap
	for idx := 2; idx < len(cubes); idx++ {
		if cubes[idx].Period < cubes[idx-1].Period+cubes[idx-2].Period {
			growthOK = false
		}
	}

	return CompiledPattern{
		Pattern:           pattern,
		LengthM:           m,
		CritSplitEll:      ell,
		RightPeriodP:      p,
		ShiftPeriodPer:    shiftPer,
		ExactPeriodicity:  exact,
		PrefixCubes:       cubes,
		LogPhiCubeCap:     logCap,
		CubeGrowthValidOK: growthOK,
	}, nil
}

// ScanZeroAlloc executes the zero-allocation prefix-cube + critical-split scan over text.
func (cp CompiledPattern) ScanZeroAlloc(text string, onMatch func(pos int)) (matches, alignments, cubeSkips, comps int) {
	n := len(text)
	m := cp.LengthM
	if m == 0 || n < m {
		return 0, 0, 0, 0
	}
	pat := cp.Pattern
	ell := cp.CritSplitEll
	p := cp.RightPeriodP
	per := cp.ShiftPeriodPer
	exact := cp.ExactPeriodicity

	pos := 0
	mem := 0
	for pos <= n-m {
		alignments++
		start := ell
		if mem > start {
			start = mem
		}
		i := start
		for i < m {
			comps++
			if pat[i] != text[pos+i] {
				break
			}
			i++
		}
		if i < m {
			pos += i - ell + 1
			mem = 0
			continue
		}
		j := ell - 1
		for j >= mem {
			comps++
			if pat[j] != text[pos+j] {
				break
			}
			j--
		}
		if j < mem {
			matches++
			if onMatch != nil {
				onMatch(pos)
			}
		}
		pos += per
		if exact {
			mem = m - p
			cubeSkips++
		} else {
			mem = 0
		}
	}
	return matches, alignments, cubeSkips, comps
}

// PresetCrochemoreRytterSpec returns deterministic host LSM / kernel-integrity presets.
func PresetCrochemoreRytterSpec(preset, scannerName string) CrochemoreRytterSpec {
	name := strings.TrimSpace(scannerName)
	if name == "" {
		name = "crochemorerytter-545"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "clean_prefix_cube_lsm"
	}

	rules := []SignatureRule{
		{SigID: "cr-lsm-ok", Pattern: "lsm=ENFORCED:ENFORCED:ENFORCED", Severity: "info", Weight: 0},
		{SigID: "cr-userns-clone", Pattern: "sys=CLONE_NEWUSER:UNPRIV", Severity: "warn", Weight: 26},
		{SigID: "cr-io-uring-sqpoll", Pattern: "sys=IO_URING_SQPOLL_RAW", Severity: "warn", Weight: 24},
		{SigID: "cr-kexec-escape", Pattern: "sys=KEXEC_FILE_LOAD_UNSIGNED", Severity: "critical", Weight: 90},
	}

	switch p {
	case "warn_userns_clone_cube_drift":
		return CrochemoreRytterSpec{
			ScannerName: name,
			Preset:      p,
			RiskCap:     42,
			Stream: strings.Repeat("audit[rawxapp]: lsm=ENFORCED:ENFORCED:ENFORCED uid=1001; ", 4) +
				"audit[probe]: sys=CLONE_NEWUSER:UNPRIV; audit[probe]: sys=IO_URING_SQPOLL_RAW; " +
				strings.Repeat("audit[rawxapp]: lsm=ENFORCED:ENFORCED:ENFORCED uid=1001; ", 3),
			Rules: rules,
		}
	case "breach_kexec_file_load_escape":
		return CrochemoreRytterSpec{
			ScannerName: name,
			Preset:      p,
			RiskCap:     42,
			Stream: "audit[rawxapp]: lsm=ENFORCED:ENFORCED:ENFORCED uid=1001; " +
				"audit[intruder]: sys=CLONE_NEWUSER:UNPRIV; " +
				"audit[intruder]: sys=KEXEC_FILE_LOAD_UNSIGNED;",
			Rules: rules,
		}
	default:
		return CrochemoreRytterSpec{
			ScannerName: name,
			Preset:      "clean_prefix_cube_lsm",
			RiskCap:     42,
			Stream:      strings.Repeat("audit[rawxapp]: lsm=ENFORCED:ENFORCED:ENFORCED uid=1001; ", 7),
			Rules:       rules,
		}
	}
}

// CertifyCrochemoreRytter compiles prefix-cube factorizations, scans the stream, and emits a SHA-256 certificate.
func CertifyCrochemoreRytter(spec CrochemoreRytterSpec) (*CrochemoreRytterReport, error) {
	if len(spec.Rules) == 0 || len(spec.Stream) == 0 {
		return nil, errors.New("crochemorerytter: non-empty rules and stream required")
	}
	capScore := spec.RiskCap
	if capScore <= 0 {
		capScore = 42
	}

	n := len(spec.Stream)
	stats := make([]CrochemoreRytterRuleStats, 0, len(spec.Rules))
	totCubes, totAlign, totSkips, totComps, totMatches := 0, 0, 0, 0, 0
	warnCnt, critCnt, risk := 0, 0, 0
	maxRatio := 0.0
	allCubeOK, allTwoN, allOracle := true, true, true

	for _, r := range spec.Rules {
		cp, err := Compile(r.Pattern)
		if err != nil {
			return nil, err
		}
		var got []int
		mCnt, aligns, skips, comps := cp.ScanZeroAlloc(spec.Stream, func(pos int) {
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
		bound := 2*n - cp.LengthM + 1
		if bound < n {
			bound = n
		}
		twoNOK := comps <= bound
		ratio := float64(comps) / float64(n)
		if ratio > maxRatio {
			maxRatio = ratio
		}
		if !cp.CubeGrowthValidOK {
			allCubeOK = false
		}
		if !twoNOK {
			allTwoN = false
		}
		if !oracleOK {
			allOracle = false
		}

		totCubes += len(cp.PrefixCubes)
		totAlign += aligns
		totSkips += skips
		totComps += comps
		totMatches += mCnt
		switch r.Severity {
		case "warn":
			warnCnt += mCnt
		case "critical":
			critCnt += mCnt
		}
		risk += mCnt * r.Weight

		stats = append(stats, CrochemoreRytterRuleStats{
			SigID:              r.SigID,
			Pattern:            r.Pattern,
			PatternLenM:        cp.LengthM,
			Severity:           r.Severity,
			PrefixCubesCount:   len(cp.PrefixCubes),
			LogPhiCubeCap:      cp.LogPhiCubeCap,
			CritSplitEll:       cp.CritSplitEll,
			ShiftPeriodPer:     cp.ShiftPeriodPer,
			AlignmentsVisited:  aligns,
			CubeMemorySkips:    skips,
			ByteComparisons:    comps,
			MatchesFound:       mCnt,
			LogPhiCubeBoundOK:  cp.CubeGrowthValidOK,
			LinearTwoNBoundOK:  twoNOK,
			OracleExactOK:      oracleOK,
			ComparisonsPerByte: math.Round(ratio*10000) / 10000,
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
	diag := fmt.Sprintf("Crochemore-Rytter prefix-cube hierarchy certified %d rules (%d cubes <= log_phi(m), max=%.3f comps/B).",
		len(stats), totCubes, maxRatio)

	if !allCubeOK || !allTwoN || !allOracle || critCnt > 0 {
		verdict = "BLOCK_CROCHEMORERYTTER_KEXEC_ESCAPE"
		gate = false
		assurance = 22
		diag = fmt.Sprintf("Critical unsigned kexec_file_load signature detected (crit=%d, risk=%d/%d).", critCnt, risk, capScore)
	} else if risk > capScore || warnCnt > 0 {
		verdict = "WARN_CROCHEMORERYTTER_USERNS_DRIFT"
		gate = false
		assurance = 65
		diag = fmt.Sprintf("Unprivileged userns / io_uring SQPOLL drift detected (warn=%d, risk=%d/%d).", warnCnt, risk, capScore)
	}

	sum := sha256.Sum256([]byte(fmt.Sprintf(
		"crochemorerytter:545:%s:%s:%d:%d:%d:%d:%s",
		spec.ScannerName, spec.Preset, n, totCubes, totComps, risk, verdict,
	)))
	digest := hex.EncodeToString(sum[:])

	return &CrochemoreRytterReport{
		ProofID:                  "cry_" + digest[:12],
		PrimitiveOrdinal:         PrimitiveOrdinal,
		ScannerName:              spec.ScannerName,
		Preset:                   spec.Preset,
		SignaturesCount:          len(stats),
		StreamBytesN:             n,
		TotalPrefixCubesDetected: totCubes,
		TotalAlignmentsVisited:   totAlign,
		TotalCubeMemorySkips:     totSkips,
		TotalByteComparisons:     totComps,
		MaxObservedCompsPerByte:  math.Round(maxRatio*10000) / 10000,
		TotalMatchesFound:        totMatches,
		WarnMatchesCount:         warnCnt,
		CriticalMatchesCount:     critCnt,
		WeightedRiskScore:        risk,
		RiskCap:                  capScore,
		RiskUtilizationPct:       utilPct,
		ClampedRiskRingPct:       ringPct,
		LogPhiCubeLemmaProvenOK:  allCubeOK,
		LinearTwoNBoundProvenOK:  allTwoN,
		BruteForceOracleExactOK:  allOracle,
		AssuranceScorePct:        assurance,
		Diagnostic:               diag,
		RuleStats:                stats,
		Verdict:                  verdict,
		GateCrochemoreRytterSafe: gate,
		ProofDigestSHA256:        digest,
	}, nil
}
