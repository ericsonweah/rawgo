// Package twoway implements the Crochemore-Perrin Critical-Factorization Two-Way
// String-Matching algorithm (JACM 38(3), 1991), achieving O(n+m) time (<= 2n - m
// comparisons) in strictly O(1) auxiliary working memory without shift tables or hashing.
// Zero third-party dependencies; zero sibling RawGo imports.
package twoway

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
)

// FactorRule defines a telemetry anomaly pattern scanned via Crochemore-Perrin Two-Way.
type FactorRule struct {
	FactorID string `json:"factor_id"`
	Pattern  string `json:"pattern"`
	Severity string `json:"severity"` // "info", "warn", "critical"
	Weight   int    `json:"weight"`
}

// TwoWaySpec configures a Crochemore-Perrin Two-Way telemetry scan.
type TwoWaySpec struct {
	ScannerName    string       `json:"scanner_name"`
	Preset         string       `json:"preset"`
	Payload        string       `json:"payload"`
	Rules          []FactorRule `json:"rules"`
	AnomalyScoreCap int         `json:"anomaly_score_cap"`
}

// TwoWayFactorStat records critical-factorization split, period, and comparison telemetry per rule.
type TwoWayFactorStat struct {
	FactorID        string `json:"factor_id"`
	Pattern         string `json:"pattern"`
	Severity        string `json:"severity"`
	CriticalSplit   int    `json:"critical_split"`
	GlobalPeriod    int    `json:"global_period"`
	IsPeriodic      bool   `json:"is_periodic"`
	MatchesFound    int    `json:"matches_found"`
	ByteComparisons int    `json:"byte_comparisons"`
	Bound2NMinusM   int    `json:"bound_2n_minus_m"`
}

// TwoWayReport summarizes a certified Crochemore-Perrin Two-Way telemetry scan.
type TwoWayReport struct {
	ScanID                    string             `json:"scan_id"`
	ScannerName               string             `json:"scanner_name"`
	Preset                    string             `json:"preset"`
	PayloadBytesN             int                `json:"payload_bytes_n"`
	PatternsScanned           int                `json:"patterns_scanned"`
	PeriodicPatternsCount     int                `json:"periodic_patterns_count"`
	TotalByteComparisons      int                `json:"total_byte_comparisons"`
	TotalLinearBound2NMinusM  int                `json:"total_linear_bound_2n_minus_m"`
	TotalMatchesFound         int                `json:"total_matches_found"`
	WarnFactorsFound          int                `json:"warn_factors_found"`
	CriticalFactorsFound      int                `json:"critical_factors_found"`
	WeightedAnomalyScore      int                `json:"weighted_anomaly_score"`
	AnomalyScoreCap           int                `json:"anomaly_score_cap"`
	ScoreUtilizationPct       float64            `json:"score_utilization_pct"`
	ClampedScoreRingPct       int                `json:"clamped_score_ring_pct"`
	CriticalSplitBoundOK      bool               `json:"critical_split_bound_ok"`
	TwoNComparisonBoundOK     bool               `json:"two_n_comparison_bound_ok"`
	NaiveOracleExactOK        bool               `json:"naive_oracle_exact_ok"`
	HealthScorePct            int                `json:"health_score_pct"`
	Diagnostic                string             `json:"diagnostic"`
	FactorStats               []TwoWayFactorStat `json:"factor_stats"`
	Verdict                   string             `json:"verdict"`
	GateTwoWaySafe            bool               `json:"gate_two_way_safe"`
	ProofDigestSHA256         string             `json:"proof_digest_sha256"`
}

// maximalSuffix computes (ms, p) in O(m) time and O(1) space where needle[ms+1:] is the
// lexicographically maximal suffix under standard (invert=false) or reverse (invert=true) byte order.
func maximalSuffix(needle []byte, invert bool) (int, int) {
	ms := -1
	j := 0
	k := 1
	p := 1
	m := len(needle)
	for j+k < m {
		a := needle[j+k]
		b := needle[ms+k]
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
	return ms, p
}

// CriticalFactorization computes the Crochemore-Perrin critical split ell (-1 <= ell < m),
// period p >= 1, and whether needle is periodic with period p on its left prefix.
func CriticalFactorization(needle []byte) (ell int, period int, periodic bool) {
	m := len(needle)
	if m == 0 {
		return -1, 1, false
	}
	ms1, p1 := maximalSuffix(needle, false)
	ms2, p2 := maximalSuffix(needle, true)
	if ms1 > ms2 {
		ell = ms1
		period = p1
	} else {
		ell = ms2
		period = p2
	}
	if ell+1 <= m-period && bytes.Equal(needle[:ell+1], needle[period:period+ell+1]) {
		return ell, period, true
	}
	period = max(ell+1, m-ell-1) + 1
	return ell, period, false
}

// SearchAll finds all exact occurrences of needle in haystack using O(1)-space Crochemore-Perrin Two-Way,
// returning match indices, critical split ell, period, periodic flag, and exact byte comparisons.
func SearchAll(haystack, needle []byte) (matches []int, ell int, period int, periodic bool, comparisons int, err error) {
	m := len(needle)
	n := len(haystack)
	if m == 0 {
		return nil, -1, 1, false, 0, errors.New("twoway: pattern must be non-empty")
	}
	ell, period, periodic = CriticalFactorization(needle)
	if n < m {
		return nil, ell, period, periodic, 0, nil
	}

	pos := 0
	mem := -1
	for pos <= n-m {
		i := max(ell, mem) + 1
		for i < m {
			comparisons++
			if needle[i] != haystack[pos+i] {
				break
			}
			i++
		}
		if i < m {
			pos += i - ell
			mem = -1
			continue
		}
		j := ell
		for j > mem {
			comparisons++
			if needle[j] != haystack[pos+j] {
				break
			}
			j--
		}
		if j <= mem {
			matches = append(matches, pos)
		}
		pos += period
		if periodic {
			mem = m - period - 1
		} else {
			mem = -1
		}
	}
	return matches, ell, period, periodic, comparisons, nil
}

func naiveOccurrences(haystack, needle []byte) []int {
	var out []int
	n, m := len(haystack), len(needle)
	for i := 0; i <= n-m; i++ {
		if bytes.Equal(haystack[i:i+m], needle) {
			out = append(out, i)
		}
	}
	return out
}

// PresetTwoWaySpec returns one of three deterministic Crochemore-Perrin Two-Way telemetry scenarios.
func PresetTwoWaySpec(preset, scannerName string) TwoWaySpec {
	name := strings.TrimSpace(scannerName)
	if name == "" {
		name = "crochemore-twoway-v63"
	}
	p := strings.ToLower(strings.TrimSpace(preset))
	switch p {
	case "periodic_telemetry_burst_near_cap_warn", "periodic_warn":
		frame := "SPAN_OK::ABABAB_RETRY_PULSE::HTTP2_STREAM_NOMINAL::"
		return TwoWaySpec{
			ScannerName:     name,
			Preset:          "periodic_telemetry_burst_near_cap_warn",
			Payload:         strings.Repeat(frame, 12),
			AnomalyScoreCap: 100,
			Rules: []FactorRule{
				{FactorID: "TW-FAC-01", Pattern: "SPAN_OK", Severity: "info", Weight: 1},
				{FactorID: "TW-FAC-02", Pattern: "ABABAB_RETRY_PULSE", Severity: "warn", Weight: 6},
				{FactorID: "TW-FAC-03", Pattern: "CASCADE_PANIC_REFLECTION", Severity: "critical", Weight: 40},
			},
		}
	case "critical_reflection_cascade_breach", "cascade_breach":
		frame := "SPAN_OK::CASCADE_PANIC_REFLECTION::ABABAB_LOOP_STORM::"
		return TwoWaySpec{
			ScannerName:     name,
			Preset:          "critical_reflection_cascade_breach",
			Payload:         strings.Repeat(frame, 9),
			AnomalyScoreCap: 100,
			Rules: []FactorRule{
				{FactorID: "TW-FAC-01", Pattern: "SPAN_OK", Severity: "info", Weight: 1},
				{FactorID: "TW-FAC-02", Pattern: "ABABAB_LOOP_STORM", Severity: "critical", Weight: 25},
				{FactorID: "TW-FAC-03", Pattern: "CASCADE_PANIC_REFLECTION", Severity: "critical", Weight: 40},
			},
		}
	default:
		frame := "TRACE_SPAN_CLEAN::TLS13_SNI_OK::ABAB_HEARTBEAT_SYNC::EDGE_PROXY_200::"
		return TwoWaySpec{
			ScannerName:     name,
			Preset:          "certified_twoway_critical_factorization_clean",
			Payload:         strings.Repeat(frame, 14),
			AnomalyScoreCap: 100,
			Rules: []FactorRule{
				{FactorID: "TW-FAC-01", Pattern: "TRACE_SPAN_CLEAN", Severity: "info", Weight: 1},
				{FactorID: "TW-FAC-02", Pattern: "ABAB_HEARTBEAT_SYNC", Severity: "info", Weight: 1},
				{FactorID: "TW-FAC-03", Pattern: "ABABAB_RETRY_PULSE", Severity: "warn", Weight: 6},
				{FactorID: "TW-FAC-04", Pattern: "CASCADE_PANIC_REFLECTION", Severity: "critical", Weight: 40},
			},
		}
	}
}

// ScanTwoWay executes Crochemore-Perrin Two-Way across all configured telemetry factors and emits a proof.
func ScanTwoWay(spec TwoWaySpec) (*TwoWayReport, error) {
	name := strings.TrimSpace(spec.ScannerName)
	if name == "" {
		return nil, errors.New("twoway: scanner_name is required")
	}
	if len(spec.Payload) < 16 {
		return nil, errors.New("twoway: payload must be at least 16 bytes")
	}
	if len(spec.Rules) == 0 {
		return nil, errors.New("twoway: at least one factor rule is required")
	}
	scoreCap := spec.AnomalyScoreCap
	if scoreCap <= 0 {
		scoreCap = 100
	}

	hay := []byte(spec.Payload)
	n := len(hay)
	splitBoundOK := true
	twoNBoundOK := true
	oracleOK := true
	periodicCnt := 0
	totalComps := 0
	totalBound := 0
	totalHits := 0
	warnHits := 0
	critHits := 0
	score := 0

	stats := make([]TwoWayFactorStat, 0, len(spec.Rules))
	for _, r := range spec.Rules {
		pat := []byte(r.Pattern)
		m := len(pat)
		if m == 0 || m > n {
			return nil, fmt.Errorf("twoway: invalid pattern length for factor %q", r.FactorID)
		}
		matches, ell, period, periodic, comps, err := SearchAll(hay, pat)
		if err != nil {
			return nil, err
		}
		if ell < -1 || ell >= m || period < 1 || period > m {
			splitBoundOK = false
		}
		bound := max(n, 2*n-m)
		if comps > bound {
			twoNBoundOK = false
		}
		oracle := naiveOccurrences(hay, pat)
		if len(matches) != len(oracle) {
			oracleOK = false
		} else {
			for i := range matches {
				if matches[i] != oracle[i] {
					oracleOK = false
					break
				}
			}
		}
		if periodic {
			periodicCnt++
		}
		totalComps += comps
		totalBound += bound
		hits := len(matches)
		totalHits += hits
		sev := strings.ToLower(strings.TrimSpace(r.Severity))
		w := max(1, r.Weight)
		switch sev {
		case "critical":
			critHits += hits
			score += hits * w
		case "warn":
			warnHits += hits
			score += hits * w
		default:
			sev = "info"
			score += hits * w
		}

		stats = append(stats, TwoWayFactorStat{
			FactorID:        r.FactorID,
			Pattern:         r.Pattern,
			Severity:        sev,
			CriticalSplit:   ell,
			GlobalPeriod:    period,
			IsPeriodic:      periodic,
			MatchesFound:    hits,
			ByteComparisons: comps,
			Bound2NMinusM:   bound,
		})
	}

	util := math.Round((float64(score)/float64(scoreCap))*1000.0) / 10.0
	clampedRing := min(100, max(0, int(math.Round(util))))

	verdict := "CERTIFIED_TWOWAY_CRITICAL_FACTOR_CLEAN"
	gateSafe := true
	health := 100
	if !splitBoundOK || !twoNBoundOK || !oracleOK || critHits > 0 || score > scoreCap {
		verdict = "BREACH_TWOWAY_CRITICAL_CASCADE"
		gateSafe = false
		health = 22
	} else if warnHits > 0 || util >= 65.0 {
		verdict = "WARN_TWOWAY_PERIODIC_BURST_NEAR_CAP"
		gateSafe = true
		health = 83
	}

	canon := fmt.Sprintf("twoway:v1|name=%s|preset=%s|n=%d|comps=%d|bound=%d|hits=%d|crit=%d|score=%d/%d|verdict=%s",
		name, spec.Preset, n, totalComps, totalBound, totalHits, critHits, score, scoreCap, verdict)
	sum := sha256.Sum256([]byte(canon))
	digestHex := hex.EncodeToString(sum[:])

	diag := fmt.Sprintf("Crochemore-Perrin Two-Way %s on %s: O(1)-space comps=%d<=%d, hits=%d (warn=%d, critical=%d), score=%d/%d.",
		verdict, name, totalComps, totalBound, totalHits, warnHits, critHits, score, scoreCap)

	return &TwoWayReport{
		ScanID:                   "tw_" + digestHex[:12],
		ScannerName:              name,
		Preset:                   spec.Preset,
		PayloadBytesN:            n,
		PatternsScanned:          len(stats),
		PeriodicPatternsCount:    periodicCnt,
		TotalByteComparisons:     totalComps,
		TotalLinearBound2NMinusM: totalBound,
		TotalMatchesFound:        totalHits,
		WarnFactorsFound:         warnHits,
		CriticalFactorsFound:     critHits,
		WeightedAnomalyScore:     score,
		AnomalyScoreCap:          scoreCap,
		ScoreUtilizationPct:      util,
		ClampedScoreRingPct:      clampedRing,
		CriticalSplitBoundOK:     splitBoundOK,
		TwoNComparisonBoundOK:    twoNBoundOK,
		NaiveOracleExactOK:       oracleOK,
		HealthScorePct:           health,
		Diagnostic:               diag,
		FactorStats:              stats,
		Verdict:                  verdict,
		GateTwoWaySafe:           gateSafe,
		ProofDigestSHA256:        digestHex,
	}, nil
}
