// Package mainlorentz implements Michael G. Main & Richard J. Lorentz's
// (Journal of Algorithms, 1984) O(N log N) Divide-and-Conquer Exact Tandem-Repeat
// (Square uu) Detector using linear-time forward/reverse Z-extensions across recursion
// midpoints for telemetry retry-storm and cyclic-loop anomaly detection (498th Primitive).
package mainlorentz

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math"
	"sort"
	"strings"
)

// MotifRule configures a telemetry motif monitored alongside Main-Lorentz tandem squares.
type MotifRule struct {
	MotifID  string `json:"motif_id"`
	Pattern  string `json:"pattern"`
	Severity string `json:"severity"` // "info", "warn", "critical"
	Weight   int    `json:"weight"`
}

// MainLorentzSpec configures a Main-Lorentz O(N log N) tandem-square scan.
type MainLorentzSpec struct {
	ScannerName     string      `json:"scanner_name"`
	Preset          string      `json:"preset"`
	Payload         string      `json:"payload"`
	Motifs          []MotifRule `json:"motifs"`
	WarnScoreAt     int         `json:"warn_score_at"`
	AnomalyScoreCap int         `json:"anomaly_score_cap"`
}

// TandemInterval represents a compact Main-Lorentz family of squares of period PeriodP
// starting at every offset s in [StartMin .. StartMax] (each having length 2*PeriodP).
type TandemInterval struct {
	StartMin int `json:"start_min"`
	StartMax int `json:"start_max"`
	PeriodP  int `json:"period_p"`
}

// MainLorentzMotifStat summarizes motif hits and whether the motif participates in a tandem square.
type MainLorentzMotifStat struct {
	MotifID            string `json:"motif_id"`
	Pattern            string `json:"pattern"`
	Severity           string `json:"severity"`
	Occurrences        int    `json:"occurrences"`
	TandemSquareCopies int    `json:"tandem_square_copies"`
	ShortestPeriodP    int    `json:"shortest_period_p"`
}

// MainLorentzReport holds the complete Main-Lorentz O(N log N) tandem-repeat scan report.
type MainLorentzReport struct {
	ScanID                      string                 `json:"scan_id"`
	ScannerName                 string                 `json:"scanner_name"`
	Preset                      string                 `json:"preset"`
	PayloadBytesN               int                    `json:"payload_bytes_n"`
	CompactIntervalsCount       int                    `json:"compact_intervals_count"`
	TotalSquareOccurrences      int                    `json:"total_square_occurrences"`
	DistinctSquareSubstrings    int                    `json:"distinct_square_substrings"`
	ShortestSquarePeriodP       int                    `json:"shortest_square_period_p"`
	LongestSquarePeriodP        int                    `json:"longest_square_period_p"`
	LongestSquarePreview        string                 `json:"longest_square_preview"`
	SquareFreeString            bool                   `json:"square_free_string"`
	ZArrayEvaluationsTotal      int                    `json:"z_array_evaluations_total"`
	NLog2NWorkBoundCap          int                    `json:"n_log2_n_work_bound_cap"`
	TotalMotifHits              int                    `json:"total_motif_hits"`
	WarnMotifHits               int                    `json:"warn_motif_hits"`
	CriticalMotifHits           int                    `json:"critical_motif_hits"`
	WeightedAnomalyScore        int                    `json:"weighted_anomaly_score"`
	AnomalyScoreCap             int                    `json:"anomaly_score_cap"`
	ScoreUtilizationPct         float64                `json:"score_utilization_pct"`
	ClampedScoreRingPct         int                    `json:"clamped_score_ring_pct"`
	DivideConquerBoundOK        bool                   `json:"divide_conquer_bound_ok"`
	SquareOracleExactMatchOK    bool                   `json:"square_oracle_exact_match_ok"`
	IntervalDecompConsistentOK  bool                   `json:"interval_decomp_consistent_ok"`
	HealthScorePct              int                    `json:"health_score_pct"`
	Diagnostic                  string                 `json:"diagnostic"`
	MotifStats                  []MainLorentzMotifStat `json:"motif_stats"`
	Verdict                     string                 `json:"verdict"`
	GateMainLorentzSafe         bool                   `json:"gate_mainlorentz_safe"`
	ProofDigestSHA256           string                 `json:"proof_digest_sha256"`
}

// zFunction computes the exact linear-time Z-array z[i] = LCP(s, s[i:]) in <= 2|s| comparisons.
func zFunction(s []int) []int {
	n := len(s)
	z := make([]int, n)
	if n == 0 {
		return z
	}
	z[0] = n
	l, r := 0, 0
	for i := 1; i < n; i++ {
		if i < r {
			rem := r - i
			if z[i-l] < rem {
				z[i] = z[i-l]
			} else {
				z[i] = rem
			}
		}
		for i+z[i] < n && s[z[i]] == s[i+z[i]] {
			z[i]++
		}
		if i+z[i] > r {
			l = i
			r = i + z[i]
		}
	}
	return z
}

func reverseInts(a []int) []int {
	out := make([]int, len(a))
	for i, v := range a {
		out[len(a)-1-i] = v
	}
	return out
}

// FindTandemSquares computes all tandem square intervals in O(N log N) time using Main-Lorentz (1984),
// returning compact intervals and total Z-array element evaluations.
func FindTandemSquares(text []byte) (intervals []TandemInterval, zWork int) {
	n := len(text)
	if n < 2 {
		return nil, 0
	}
	seq := make([]int, n)
	for i, b := range text {
		seq[i] = int(b)
	}

	const sep1 = -1

	var rec func(offset int, sub []int)
	rec = func(offset int, sub []int) {
		m := len(sub)
		if m < 2 {
			return
		}
		h := m / 2
		u := sub[:h]
		v := sub[h:]
		rec(offset, u)
		rec(offset+h, v)

		lenU := len(u)
		lenV := len(v)

		// 1. zRevU = Z(rev(u))
		revU := reverseInts(u)
		zRevU := zFunction(revU)
		zWork += len(revU)

		// 2. zVU = Z(v + # + u)
		vu := make([]int, 0, lenV+1+lenU)
		vu = append(vu, v...)
		vu = append(vu, sep1)
		vu = append(vu, u...)
		zVU := zFunction(vu)
		zWork += len(vu)

		// 3. zRevURV = Z(rev(u) + # + rev(v))
		revV := reverseInts(v)
		ruRv := make([]int, 0, lenU+1+lenV)
		ruRv = append(ruRv, revU...)
		ruRv = append(ruRv, sep1)
		ruRv = append(ruRv, revV...)
		zRuRv := zFunction(ruRv)
		zWork += len(ruRv)

		// 4. zV = Z(v)
		zV := zFunction(v)
		zWork += len(v)

		// Case L: midpoint of square s + p <= h < s + 2p (so 1 <= p <= lenU and h - 2p + 1 <= s <= h - p)
		for p := 1; p <= lenU; p++ {
			k1 := 0
			if p < lenU {
				k1 = zRevU[p]
			}
			k2 := zVU[lenV+1+(lenU-p)]
			if k2 > p {
				k2 = p
			}
			// Valid start positions s in sub[0..m-1]:
			//   s >= max(0, h - 2p + 1, h - p - k1)
			//   s <= min(h - p, h - 2p + k2, m - 2p)
			sLo := max(0, max(h-2*p+1, h-p-k1))
			sHi := min(h-p, min(h-2*p+k2, m-2*p))
			if sLo <= sHi {
				intervals = append(intervals, TandemInterval{
					StartMin: offset + sLo,
					StartMax: offset + sHi,
					PeriodP:  p,
				})
			}
		}

		// Case R: midpoint of square s + p > h and s < h (so 1 <= p <= lenV - 1 and h - p + 1 <= s <= h - 1)
		for p := 1; p <= lenV-1; p++ {
			k1 := zRuRv[lenU+1+(lenV-p)]
			if k1 > p-1 {
				k1 = p - 1
			}
			k2 := zV[p]
			sLo := max(0, max(h-p+1, h-k1))
			sHi := min(h-1, min(h-p+k2, m-2*p))
			if sLo <= sHi {
				intervals = append(intervals, TandemInterval{
					StartMin: offset + sLo,
					StartMax: offset + sHi,
					PeriodP:  p,
				})
			}
		}
	}

	rec(0, seq)
	return intervals, zWork
}

// BruteForceSquares returns all (start, periodP) pairs where text[s:s+p] == text[s+p:s+2p].
func BruteForceSquares(text []byte) [][2]int {
	n := len(text)
	var out [][2]int
	for s := 0; s < n; s++ {
		for p := 1; s+2*p <= n; p++ {
			if bytes.Equal(text[s:s+p], text[s+p:s+2*p]) {
				out = append(out, [2]int{s, p})
			}
		}
	}
	return out
}

// PresetMainLorentzSpec returns deterministic Main-Lorentz telemetry scan specifications.
func PresetMainLorentzSpec(preset, scannerName string) MainLorentzSpec {
	name := strings.TrimSpace(scannerName)
	if name == "" {
		name = "mainlorentz-tandem-v73"
	}
	p := strings.ToLower(strings.TrimSpace(preset))
	if p == "" {
		p = "certified_mainlorentz_trace_clean"
	}

	switch p {
	case "elevated_mainlorentz_tandem_warn":
		return MainLorentzSpec{
			ScannerName:     name,
			Preset:          "elevated_mainlorentz_tandem_warn",
			Payload:         "SPAN_INGRESS->SPAN_AUTH->SPAN_DB->RETRY_RPC|RETRY_RPC|SPAN_CACHE->RETRY_RPC|RETRY_RPC|SPAN_OK",
			WarnScoreAt:     50,
			AnomalyScoreCap: 100,
			Motifs: []MotifRule{
				{MotifID: "m-span-ok", Pattern: "SPAN_OK", Severity: "info", Weight: 2},
				{MotifID: "m-retry-rpc", Pattern: "RETRY_RPC|", Severity: "warn", Weight: 16},
				{MotifID: "m-deadlock", Pattern: "DEADLOCK_LOOP|", Severity: "critical", Weight: 45},
			},
		}
	case "critical_mainlorentz_square_storm":
		return MainLorentzSpec{
			ScannerName:     name,
			Preset:          "critical_mainlorentz_square_storm",
			Payload:         "SPAN_INGRESS->DEADLOCK_LOOP|DEADLOCK_LOOP|DEADLOCK_LOOP|RETRY_RPC|RETRY_RPC|SPAN_ABORT",
			WarnScoreAt:     50,
			AnomalyScoreCap: 100,
			Motifs: []MotifRule{
				{MotifID: "m-ingress", Pattern: "SPAN_INGRESS", Severity: "info", Weight: 2},
				{MotifID: "m-retry-rpc", Pattern: "RETRY_RPC|", Severity: "warn", Weight: 15},
				{MotifID: "m-deadlock", Pattern: "DEADLOCK_LOOP|", Severity: "critical", Weight: 42},
			},
		}
	default:
		return MainLorentzSpec{
			ScannerName:     name,
			Preset:          "certified_mainlorentz_trace_clean",
			Payload:         "SPAN_INGRESS->SPAN_AUTH_JWT->SPAN_QUOTA_OK->SPAN_STORAGE_TX->SPAN_TLS13_RESP->SPAN_COMMIT_200",
			WarnScoreAt:     50,
			AnomalyScoreCap: 100,
			Motifs: []MotifRule{
				{MotifID: "m-ingress", Pattern: "SPAN_INGRESS", Severity: "info", Weight: 3},
				{MotifID: "m-commit", Pattern: "SPAN_COMMIT_200", Severity: "info", Weight: 3},
				{MotifID: "m-retry-rpc", Pattern: "RETRY_RPC|", Severity: "warn", Weight: 16},
				{MotifID: "m-deadlock", Pattern: "DEADLOCK_LOOP|", Severity: "critical", Weight: 45},
			},
		}
	}
}

// ScanMainLorentz runs Main-Lorentz O(N log N) tandem-repeat discovery and cross-checks BruteForceSquares.
func ScanMainLorentz(spec MainLorentzSpec) (*MainLorentzReport, error) {
	if strings.TrimSpace(spec.Payload) == "" || len(spec.Motifs) == 0 {
		spec = PresetMainLorentzSpec(spec.Preset, spec.ScannerName)
	}
	if strings.TrimSpace(spec.ScannerName) == "" {
		spec.ScannerName = "mainlorentz-tandem-v73"
	}
	if spec.AnomalyScoreCap <= 0 {
		spec.AnomalyScoreCap = 100
	}
	if spec.WarnScoreAt <= 0 || spec.WarnScoreAt >= spec.AnomalyScoreCap {
		spec.WarnScoreAt = max(1, (spec.AnomalyScoreCap*50)/100)
	}

	text := []byte(spec.Payload)
	n := len(text)
	intervals, zWork := FindTandemSquares(text)

	// Expand intervals into unique (start, periodP) set and verify no duplicate/missing squares vs BruteForceSquares!
	pairSet := make(map[[2]int]bool)
	distinctSub := make(map[string]bool)
	intervalConsistent := true
	shortestP := 0
	longestP := 0
	longestSq := ""

	for _, iv := range intervals {
		if iv.StartMin > iv.StartMax || iv.PeriodP <= 0 || iv.StartMax+2*iv.PeriodP > n {
			intervalConsistent = false
			continue
		}
		for s := iv.StartMin; s <= iv.StartMax; s++ {
			key := [2]int{s, iv.PeriodP}
			if pairSet[key] {
				// Main-Lorentz partition (strictly inside u, strictly inside v, Case L, Case R) is mutually disjoint!
				intervalConsistent = false
			}
			pairSet[key] = true
			sqStr := string(text[s : s+2*iv.PeriodP])
			distinctSub[sqStr] = true
			if shortestP == 0 || iv.PeriodP < shortestP {
				shortestP = iv.PeriodP
			}
			if iv.PeriodP > longestP || (iv.PeriodP == longestP && sqStr < longestSq) {
				longestP = iv.PeriodP
				longestSq = sqStr
			}
		}
	}

	oracle := BruteForceSquares(text)
	oracleExact := len(oracle) == len(pairSet)
	if oracleExact {
		for _, op := range oracle {
			if !pairSet[op] {
				oracleExact = false
				break
			}
		}
	}

	lg := 1
	for (1 << lg) < max(2, n) {
		lg++
	}
	// Each recursion level evaluates 4 Z-arrays of total length 2*m + 2, so <= (3*n + 4*lg)*lg
	workCap := (3*n + 8) * (lg + 1)
	longestPreview := longestSq
	if len(longestPreview) > 36 {
		longestPreview = longestPreview[:36] + "..."
	}
	if longestPreview == "" {
		longestPreview = "(square-free)"
	}

	rep := &MainLorentzReport{
		ScannerName:                strings.TrimSpace(spec.ScannerName),
		Preset:                     defaultStr(spec.Preset, "certified_mainlorentz_trace_clean"),
		PayloadBytesN:              n,
		CompactIntervalsCount:      len(intervals),
		TotalSquareOccurrences:     len(pairSet),
		DistinctSquareSubstrings:   len(distinctSub),
		ShortestSquarePeriodP:      shortestP,
		LongestSquarePeriodP:       longestP,
		LongestSquarePreview:       longestPreview,
		SquareFreeString:           len(pairSet) == 0,
		ZArrayEvaluationsTotal:     zWork,
		NLog2NWorkBoundCap:         workCap,
		AnomalyScoreCap:            spec.AnomalyScoreCap,
		DivideConquerBoundOK:       zWork <= workCap,
		SquareOracleExactMatchOK:   oracleExact,
		IntervalDecompConsistentOK: intervalConsistent,
		MotifStats:                 make([]MainLorentzMotifStat, 0, len(spec.Motifs)),
	}

	for idx, m := range spec.Motifs {
		pat := []byte(m.Pattern)
		sev := strings.ToLower(defaultStr(m.Severity, "info"))
		occ := 0
		tandemHits := 0
		minMotifP := 0
		if len(pat) > 0 && len(pat) <= n {
			for i := 0; i <= n-len(pat); i++ {
				if bytes.Equal(text[i:i+len(pat)], pat) {
					occ++
					if pairSet[[2]int{i, len(pat)}] || (i >= len(pat) && pairSet[[2]int{i - len(pat), len(pat)}]) {
						tandemHits++
						if minMotifP == 0 || len(pat) < minMotifP {
							minMotifP = len(pat)
						}
					}
				}
			}
		}
		rep.MotifStats = append(rep.MotifStats, MainLorentzMotifStat{
			MotifID:            defaultStr(m.MotifID, fmt.Sprintf("motif-%d", idx+1)),
			Pattern:            m.Pattern,
			Severity:           sev,
			Occurrences:        occ,
			TandemSquareCopies: tandemHits,
			ShortestPeriodP:    minMotifP,
		})
		rep.TotalMotifHits += occ
		w := max(1, m.Weight)
		rep.WeightedAnomalyScore += occ*w + tandemHits*(w/2)
		switch sev {
		case "warn":
			rep.WarnMotifHits += occ
		case "critical":
			rep.CriticalMotifHits += occ
		}
	}

	rep.ScoreUtilizationPct = round2(100.0 * float64(rep.WeightedAnomalyScore) / float64(rep.AnomalyScoreCap))
	rep.ClampedScoreRingPct = clampInt(int(math.Round(rep.ScoreUtilizationPct)), 0, 100)

	invariantsOK := rep.DivideConquerBoundOK && rep.SquareOracleExactMatchOK && rep.IntervalDecompConsistentOK
	switch {
	case !invariantsOK || rep.CriticalMotifHits > 0 || rep.WeightedAnomalyScore > rep.AnomalyScoreCap:
		rep.Verdict = "CRITICAL_MAINLORENTZ_SQUARE_STORM"
		rep.GateMainLorentzSafe = false
		rep.HealthScorePct = clampInt(100-rep.ClampedScoreRingPct/2-35, 12, 55)
		rep.Diagnostic = fmt.Sprintf("Main-Lorentz detected critical tandem retry/deadlock square storm (%d squares, %d critical motifs, score %d > %d).",
			rep.TotalSquareOccurrences, rep.CriticalMotifHits, rep.WeightedAnomalyScore, rep.AnomalyScoreCap)
	case rep.WeightedAnomalyScore >= spec.WarnScoreAt || rep.WarnMotifHits > 0:
		rep.Verdict = "WARN_MAINLORENTZ_RETRY_TANDEM"
		rep.GateMainLorentzSafe = true
		rep.HealthScorePct = 84
		rep.Diagnostic = fmt.Sprintf("Main-Lorentz detected elevated tandem retry repeats (%d squares, max_p=%d, score %d/%d).",
			rep.TotalSquareOccurrences, rep.LongestSquarePeriodP, rep.WeightedAnomalyScore, rep.AnomalyScoreCap)
	default:
		rep.Verdict = "CERTIFIED_MAINLORENTZ_TANDEM_CLEAN"
		rep.GateMainLorentzSafe = true
		rep.HealthScorePct = 99
		rep.Diagnostic = fmt.Sprintf("Main-Lorentz O(N log N) trace certified clean (N=%d, %d compact intervals, %d/%d Z-work).",
			n, rep.CompactIntervalsCount, rep.ZArrayEvaluationsTotal, rep.NLog2NWorkBoundCap)
	}

	var sqList []string
	for k := range distinctSub {
		sqList = append(sqList, k)
	}
	sort.Strings(sqList)
	var digestBuf strings.Builder
	fmt.Fprintf(&digestBuf, "mainlorentz:v1:%s:%s:N=%d:sq=%d:distinct=%d:z=%d:verdict=%s:%s",
		rep.ScannerName, rep.Preset, n, rep.TotalSquareOccurrences, rep.DistinctSquareSubstrings, zWork, rep.Verdict, strings.Join(sqList, "|"))
	sum := sha256.Sum256([]byte(digestBuf.String()))
	rep.ProofDigestSHA256 = hex.EncodeToString(sum[:])
	rep.ScanID = "mlz_" + rep.ProofDigestSHA256[:12]
	return rep, nil
}

func defaultStr(v, fb string) string {
	if strings.TrimSpace(v) == "" {
		return fb
	}
	return strings.TrimSpace(v)
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func round2(v float64) float64 { return math.Round(v*100) / 100 }
