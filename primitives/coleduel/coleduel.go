// Package coleduel implements Richard Cole's Tight Comparison-Bound Boyer-Moore
// & Witness-Duel Harmonic Shift Certifier (557th standalone RawGo primitive,
// zero external/sibling dependencies), grounded in R. Cole (SIAM Journal on
// Computing 23(5):1075-1095, 1994 — "Tight Bounds on the Complexity of the
// Boyer-Moore String Matching Algorithm") paired with zero-allocation witness
// duels and Galil prefix-frontier verification.
package coleduel

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
)

// PrimitiveOrdinal is the canonical RawGo registry ordinal for coleduel.
const PrimitiveOrdinal = 557

// SignatureRule defines a host kernel / LSM audit signature pattern.
type SignatureRule struct {
	SigID    string `json:"sig_id"`
	Pattern  string `json:"pattern"`
	Severity string `json:"severity"` // "info", "warn", "critical"
	Weight   int    `json:"weight"`
}

// ColeDuelSpec configures a Cole (1994) comparison-bound & witness-duel scan.
type ColeDuelSpec struct {
	ScannerName string          `json:"scanner_name"`
	Preset      string          `json:"preset"`
	Stream      string          `json:"stream"`
	RiskCap     int             `json:"risk_cap"`
	Rules       []SignatureRule `json:"rules"`
}

// CompiledColeDuel holds precomputed Boyer-Moore tables, witness duels, and prefix LCPs.
type CompiledColeDuel struct {
	Pattern        string   `json:"pattern"`
	LengthM        int      `json:"length_m"`
	MinPeriodP     int      `json:"min_period_p"`
	WitnessTable   []int    `json:"witness_table"`
	PrefixLCP      []int    `json:"prefix_lcp"`
	GoodSuffix     []int    `json:"good_suffix"`
	BadCharLast    [256]int `json:"-"`
	HarmonicCharge float64  `json:"harmonic_charge"`
	WitnessSoundOK bool     `json:"witness_sound_ok"`
}

// ColeDuelRuleStats captures per-signature Cole BM & witness-duel telemetry.
type ColeDuelRuleStats struct {
	SigID                string  `json:"sig_id"`
	Pattern              string  `json:"pattern"`
	PatternLenM          int     `json:"pattern_len_m"`
	MinPeriodP           int     `json:"min_period_p"`
	Severity             string  `json:"severity"`
	DuelEliminations     int     `json:"duel_eliminations"`
	FrontierSkips        int     `json:"frontier_skips"`
	DuelByteProbes       int     `json:"duel_byte_probes"`
	BMComparisons        int     `json:"bm_comparisons"`
	BMShiftsExecuted     int     `json:"bm_shifts_executed"`
	MatchesFound         int     `json:"matches_found"`
	ColeThreeNBoundOK    bool    `json:"cole_three_n_bound_ok"`
	DuelTwoNBoundOK      bool    `json:"duel_two_n_bound_ok"`
	BMAndOracleExactOK   bool    `json:"bm_and_oracle_exact_ok"`
	BMComparisonsPerByte float64 `json:"bm_comparisons_per_byte"`
	DuelProbesPerByte    float64 `json:"duel_probes_per_byte"`
}

// ColeDuelReport is the immutable SHA-256 certificate returned by CertifyColeDuel.
type ColeDuelReport struct {
	ProofID                 string              `json:"proof_id"`
	PrimitiveOrdinal        int                 `json:"primitive_ordinal"`
	ScannerName             string              `json:"scanner_name"`
	Preset                  string              `json:"preset"`
	SignaturesCount         int                 `json:"signatures_count"`
	StreamBytesN            int                 `json:"stream_bytes_n"`
	TotalDuelEliminations   int                 `json:"total_duel_eliminations"`
	TotalFrontierSkips      int                 `json:"total_frontier_skips"`
	TotalDuelByteProbes     int                 `json:"total_duel_byte_probes"`
	TotalBMComparisons      int                 `json:"total_bm_comparisons"`
	MaxBMCompsPerByte       float64             `json:"max_bm_comps_per_byte"`
	MaxDuelProbesPerByte    float64             `json:"max_duel_probes_per_byte"`
	TotalMatchesFound       int                 `json:"total_matches_found"`
	WarnMatchesCount        int                 `json:"warn_matches_count"`
	CriticalMatchesCount    int                 `json:"critical_matches_count"`
	WeightedRiskScore       int                 `json:"weighted_risk_score"`
	RiskCap                 int                 `json:"risk_cap"`
	RiskUtilizationPct      float64             `json:"risk_utilization_pct"`
	ClampedRiskRingPct      int                 `json:"clamped_risk_ring_pct"`
	ColeThreeNBoundAllOK    bool                `json:"cole_three_n_bound_all_ok"`
	DuelTwoNBoundAllOK      bool                `json:"duel_two_n_bound_all_ok"`
	BruteForceOracleExactOK bool                `json:"brute_force_oracle_exact_ok"`
	AssuranceScorePct       int                 `json:"assurance_score_pct"`
	Diagnostic              string              `json:"diagnostic"`
	RuleStats               []ColeDuelRuleStats `json:"rule_stats"`
	Verdict                 string              `json:"verdict"`
	GateColeDuelSafe        bool                `json:"gate_cole_duel_safe"`
	ProofDigestSHA256       string              `json:"proof_digest_sha256"`
}

func computeZ(p string) []int {
	m := len(p)
	z := make([]int, m)
	if m == 0 {
		return z
	}
	z[0] = m
	l, r := 0, 0
	for i := 1; i < m; i++ {
		if i <= r {
			if z[i-l] < r-i+1 {
				z[i] = z[i-l]
			} else {
				z[i] = r - i + 1
			}
		}
		for i+z[i] < m && p[z[i]] == p[i+z[i]] {
			z[i]++
		}
		if i+z[i]-1 > r {
			l = i
			r = i + z[i] - 1
		}
	}
	return z
}

func compileStrongGoodSuffix(p string) []int {
	m := len(p)
	shift := make([]int, m+1)
	bpos := make([]int, m+1)
	i := m
	j := m + 1
	bpos[i] = j
	for i > 0 {
		for j <= m && p[i-1] != p[j-1] {
			if shift[j] == 0 {
				shift[j] = j - i
			}
			j = bpos[j]
		}
		i--
		j--
		bpos[i] = j
	}
	j = bpos[0]
	for i = 0; i <= m; i++ {
		if shift[i] == 0 {
			shift[i] = j
		}
		if i == j {
			j = bpos[j]
		}
	}
	return shift
}

// CompilePattern precomputes Cole's strong-good-suffix + bad-character tables,
// pairwise witness table W[1..p-1], and prefix-LCP table.
func CompilePattern(pattern string) (*CompiledColeDuel, error) {
	m := len(pattern)
	if m == 0 {
		return nil, errors.New("coleduel: pattern must be non-empty")
	}
	z := computeZ(pattern)
	minP := m
	for d := 1; d < m; d++ {
		if d+z[d] == m {
			minP = d
			break
		}
	}
	witness := make([]int, minP)
	soundOK := true
	for d := 1; d < minP; d++ {
		w := z[d]
		if d+w >= m || pattern[w] == pattern[d+w] {
			soundOK = false
		}
		witness[d] = w
	}

	var badLast [256]int
	for c := 0; c < 256; c++ {
		badLast[c] = -1
	}
	for idx := 0; idx < m; idx++ {
		badLast[pattern[idx]] = idx
	}

	var harm float64
	for k := 1; k <= minP; k++ {
		harm += 1.0 / float64(k)
	}

	return &CompiledColeDuel{
		Pattern:        pattern,
		LengthM:        m,
		MinPeriodP:     minP,
		WitnessTable:   witness,
		PrefixLCP:      z,
		GoodSuffix:     compileStrongGoodSuffix(pattern),
		BadCharLast:    badLast,
		HarmonicCharge: harm,
		WitnessSoundOK: soundOK,
	}, nil
}

// ScanBoyerMooreCole runs classic Boyer-Moore (strong good-suffix + bad-character)
// to measure exact right-to-left character comparisons for Cole's <= 3*N theorem.
func (c *CompiledColeDuel) ScanBoyerMooreCole(text string) (matches []int, comparisons int, shifts int) {
	n := len(text)
	m := c.LengthM
	if n < m {
		return nil, 0, 0
	}
	s := 0
	for s <= n-m {
		j := m - 1
		for j >= 0 {
			comparisons++
			if c.Pattern[j] != text[s+j] {
				break
			}
			j--
		}
		if j < 0 {
			matches = append(matches, s)
			shifts++
			s += c.GoodSuffix[0]
		} else {
			bcShift := j - c.BadCharLast[text[s+j]]
			gsShift := c.GoodSuffix[j+1]
			step := gsShift
			if bcShift > step {
				step = bcShift
			}
			if step < 1 {
				step = 1
			}
			shifts++
			s += step
		}
	}
	return matches, comparisons, shifts
}

// Duel eliminates at least one of candidate alignments i < j (with j - i < MinPeriodP)
// using 1 byte probe at text[j + W[j-i]].
func (c *CompiledColeDuel) Duel(text string, i, j int) int {
	w := c.WitnessTable[j-i]
	if text[j+w] != c.Pattern[w] {
		return i
	}
	return j
}

// ScanZeroAlloc executes pairwise witness-duel + monotonic Galil prefix-frontier
// verification in 0 heap allocations and <= 2*N - m byte probes.
func (c *CompiledColeDuel) ScanZeroAlloc(text string, onMatch func(pos int)) (matches, duels, frontierSkips, totalProbes int) {
	n := len(text)
	m := c.LengthM
	if m > n {
		return 0, 0, 0, 0
	}
	p := c.MinPeriodP

	prevC := -1
	right := 0
	mismatchPos := -1
	var mismatchByte byte

	verify := func(cand int) {
		if prevC >= 0 && cand < right {
			delta := cand - prevC
			knownLen := right - cand
			ell := c.PrefixLCP[delta]
			if ell < knownLen {
				frontierSkips += ell + 1
				return
			}
			frontierSkips += knownLen
			prevC = cand
			if mismatchPos == right {
				if mismatchByte != c.Pattern[knownLen] {
					frontierSkips++
					return
				}
				frontierSkips++
				right++
				mismatchPos = -1
			}
		} else if cand == right {
			prevC = cand
			if mismatchPos == cand {
				if mismatchByte != c.Pattern[0] {
					frontierSkips++
					return
				}
				frontierSkips++
				right = cand + 1
				mismatchPos = -1
			}
		} else {
			prevC = cand
			right = cand
			mismatchPos = -1
		}

		for right-cand < m {
			totalProbes++
			b := text[right]
			if b != c.Pattern[right-cand] {
				mismatchPos = right
				mismatchByte = b
				break
			}
			right++
		}
		if right-cand == m {
			matches++
			if onMatch != nil {
				onMatch(cand)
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
			totalProbes++
			cand = c.Duel(text, cand, pos)
		}
	}
	verify(cand)
	return matches, duels, frontierSkips, totalProbes
}

func bruteForceMatches(text, pattern string) []int {
	var out []int
	n, m := len(text), len(pattern)
	for i := 0; i <= n-m; i++ {
		if text[i:i+m] == pattern {
			out = append(out, i)
		}
	}
	return out
}

// CertifyColeDuel runs Cole's (1994) Boyer-Moore <= 3N comparison verifier and
// zero-allocation witness-duel <= 2N scanner across all LSM rules.
func CertifyColeDuel(spec ColeDuelSpec) (*ColeDuelReport, error) {
	if len(spec.Rules) == 0 || len(spec.Stream) == 0 {
		return nil, errors.New("coleduel: non-empty rules and stream required")
	}
	name := strings.TrimSpace(spec.ScannerName)
	if name == "" {
		name = "coleduel-v88"
	}
	capRisk := spec.RiskCap
	if capRisk <= 0 {
		capRisk = 45
	}
	n := len(spec.Stream)

	stats := make([]ColeDuelRuleStats, 0, len(spec.Rules))
	totalDuels := 0
	totalSkips := 0
	totalProbes := 0
	totalBMComps := 0
	var maxBMPerB, maxDuelPerB float64
	totalMatches := 0
	warnMatches := 0
	critMatches := 0
	riskScore := 0
	allColeOK := true
	allDuelOK := true
	allOracleOK := true

	for _, rl := range spec.Rules {
		cp, err := CompilePattern(rl.Pattern)
		if err != nil {
			return nil, err
		}
		var duelPositions []int
		cnt, duels, skips, probes := cp.ScanZeroAlloc(spec.Stream, func(pos int) {
			duelPositions = append(duelPositions, pos)
		})
		bmMatches, bmComps, bmShifts := cp.ScanBoyerMooreCole(spec.Stream)
		oracle := bruteForceMatches(spec.Stream, rl.Pattern)

		coleOK := bmComps <= 3*n
		duelOK := cp.WitnessSoundOK && probes <= 2*n
		exactOK := cnt == len(oracle) && len(bmMatches) == len(oracle)
		if exactOK {
			for i := range oracle {
				if duelPositions[i] != oracle[i] || bmMatches[i] != oracle[i] {
					exactOK = false
					break
				}
			}
		}
		if !coleOK {
			allColeOK = false
		}
		if !duelOK {
			allDuelOK = false
		}
		if !exactOK {
			allOracleOK = false
		}

		bmPerB := float64(bmComps) / float64(n)
		duelPerB := float64(probes) / float64(n)
		if bmPerB > maxBMPerB {
			maxBMPerB = bmPerB
		}
		if duelPerB > maxDuelPerB {
			maxDuelPerB = duelPerB
		}

		totalDuels += duels
		totalSkips += skips
		totalProbes += probes
		totalBMComps += bmComps
		totalMatches += cnt

		sev := strings.ToLower(strings.TrimSpace(rl.Severity))
		if cnt > 0 {
			riskScore += rl.Weight * cnt
			switch sev {
			case "critical":
				critMatches += cnt
			case "warn":
				warnMatches += cnt
			}
		}

		stats = append(stats, ColeDuelRuleStats{
			SigID:                rl.SigID,
			Pattern:              rl.Pattern,
			PatternLenM:          cp.LengthM,
			MinPeriodP:           cp.MinPeriodP,
			Severity:             sev,
			DuelEliminations:     duels,
			FrontierSkips:        skips,
			DuelByteProbes:       probes,
			BMComparisons:        bmComps,
			BMShiftsExecuted:     bmShifts,
			MatchesFound:         cnt,
			ColeThreeNBoundOK:    coleOK,
			DuelTwoNBoundOK:      duelOK,
			BMAndOracleExactOK:   exactOK,
			BMComparisonsPerByte: math.Round(bmPerB*10000) / 10000,
			DuelProbesPerByte:    math.Round(duelPerB*10000) / 10000,
		})
	}

	utilPct := (float64(riskScore) / float64(capRisk)) * 100.0
	ringPct := int(math.Round(math.Max(0, math.Min(100, utilPct))))

	verdict := "PASS"
	gateSafe := true
	assurance := 100
	diag := fmt.Sprintf("Cole (1994) <=3N BM (%.3f/B) & <=2N zero-alloc witness-duel (%.3f/B) certified clean across %d bytes.",
		maxBMPerB, maxDuelPerB, n)

	if !allColeOK || !allDuelOK || !allOracleOK || critMatches > 0 || riskScore >= capRisk {
		verdict = "BLOCK_COLEDUEL_CRED_ESCAPE"
		gateSafe = false
		assurance = 20
		diag = fmt.Sprintf("Kernel credential-escape signature blocked: %d critical hits, risk %d/%d (Cole BM %.3f/B, duel %.3f/B).",
			critMatches, riskScore, capRisk, maxBMPerB, maxDuelPerB)
	} else if warnMatches > 0 {
		verdict = "WARN_COLEDUEL_IOURING_DRIFT"
		gateSafe = true
		assurance = 73
		diag = fmt.Sprintf("io_uring SQPOLL drift warning: %d warn hits, risk %d/%d (Cole BM %.3f/B <= 3, duel %.3f/B <= 2).",
			warnMatches, riskScore, capRisk, maxBMPerB, maxDuelPerB)
	}

	digestPayload := fmt.Sprintf("coleduel:557:%s:%s:%d:%d:%d:%d:%s",
		name, spec.Preset, n, totalProbes, totalBMComps, riskScore, verdict)
	sum := sha256.Sum256([]byte(digestPayload))
	digestHex := hex.EncodeToString(sum[:])

	return &ColeDuelReport{
		ProofID:                 "cld_" + digestHex[:12],
		PrimitiveOrdinal:        PrimitiveOrdinal,
		ScannerName:             name,
		Preset:                  spec.Preset,
		SignaturesCount:         len(spec.Rules),
		StreamBytesN:            n,
		TotalDuelEliminations:   totalDuels,
		TotalFrontierSkips:      totalSkips,
		TotalDuelByteProbes:     totalProbes,
		TotalBMComparisons:      totalBMComps,
		MaxBMCompsPerByte:       math.Round(maxBMPerB*10000) / 10000,
		MaxDuelProbesPerByte:    math.Round(maxDuelPerB*10000) / 10000,
		TotalMatchesFound:       totalMatches,
		WarnMatchesCount:        warnMatches,
		CriticalMatchesCount:    critMatches,
		WeightedRiskScore:       riskScore,
		RiskCap:                 capRisk,
		RiskUtilizationPct:      math.Round(utilPct*100) / 100,
		ClampedRiskRingPct:      ringPct,
		ColeThreeNBoundAllOK:    allColeOK,
		DuelTwoNBoundAllOK:      allDuelOK,
		BruteForceOracleExactOK: allOracleOK,
		AssuranceScorePct:       assurance,
		Diagnostic:              diag,
		RuleStats:               stats,
		Verdict:                 verdict,
		GateColeDuelSafe:        gateSafe,
		ProofDigestSHA256:       digestHex,
	}, nil
}

// PresetColeDuelSpec returns deterministic Wave 84 host LSM audit suites for Cole (557th).
func PresetColeDuelSpec(preset, scannerName string) ColeDuelSpec {
	name := strings.TrimSpace(scannerName)
	if name == "" {
		name = "coleduel-lsm-v88"
	}
	rules := []SignatureRule{
		{SigID: "cld-lsm-ok", Pattern: "lsm=COLE_HARMONIC_ENFORCED", Severity: "info", Weight: 0},
		{SigID: "cld-iouring-sq", Pattern: "sys=IORING_SETUP_SQPOLL_DRIFT", Severity: "warn", Weight: 20},
		{SigID: "cld-userfaultfd", Pattern: "sys=USERFAULTFD_KERNEL_FAULT", Severity: "warn", Weight: 18},
		{SigID: "cld-kprobe-cred", Pattern: "sys=KPROBE_COMMIT_CREDS_ROOT", Severity: "critical", Weight: 95},
	}
	switch strings.TrimSpace(preset) {
	case "warn_io_uring_sqpoll_drift":
		return ColeDuelSpec{
			ScannerName: name,
			Preset:      "warn_io_uring_sqpoll_drift",
			RiskCap:     45,
			Stream: strings.Repeat("audit[svcwork]: lsm=COLE_HARMONIC_ENFORCED uid=1001; ", 4) +
				"audit[worker]: sys=IORING_SETUP_SQPOLL_DRIFT; " +
				strings.Repeat("audit[svcwork]: lsm=COLE_HARMONIC_ENFORCED uid=1001; ", 3),
			Rules: rules,
		}
	case "breach_kprobe_cred_escape":
		return ColeDuelSpec{
			ScannerName: name,
			Preset:      "breach_kprobe_cred_escape",
			RiskCap:     45,
			Stream: "audit[svcwork]: lsm=COLE_HARMONIC_ENFORCED uid=1001; " +
				"audit[intruder]: sys=IORING_SETUP_SQPOLL_DRIFT; " +
				"audit[intruder]: sys=KPROBE_COMMIT_CREDS_ROOT;",
			Rules: rules,
		}
	default:
		return ColeDuelSpec{
			ScannerName: name,
			Preset:      "clean_cole_harmonic_lsm",
			RiskCap:     45,
			Stream:      strings.Repeat("audit[svcwork]: lsm=COLE_HARMONIC_ENFORCED uid=1001; ", 7),
			Rules:       rules,
		}
	}
}
