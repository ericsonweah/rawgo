// Package mainlorentzruns implements Main & Lorentz's O(N log N) Divide-and-
// Conquer Forward/Backward Z-Array Tandem-Square & Maximal-Run Certifier
// (555th standalone RawGo primitive, zero external/sibling dependencies),
// grounded in M. G. Main & R. J. Lorentz (Journal of Algorithms 5(3):422-434,
// 1984 — "An O(n log n) Algorithm for Finding All Repetitions in a String").
//
// Recursively splits w = u · v at midpoint m = floor(|w|/2) and identifies
// every left-centered and right-centered tandem square straddling the boundary
// via four linear-time Z-arrays on u^R, v + '#' + u + v, v, and
// u^R + '#' + v^R + u^R, certifying 100% set equality of all tandem-square
// occurrences against an independent brute-force oracle.
package mainlorentzruns

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
)

// PrimitiveOrdinal is the canonical RawGo registry ordinal for mainlorentzruns.
const PrimitiveOrdinal = 555

// TandemSquare describes a square occurrence w[Pos .. Pos+2*HalfLen-1] == X·X with |X|=HalfLen.
type TandemSquare struct {
	Pos     int `json:"pos"`
	HalfLen int `json:"half_len"`
}

// TraceStreamSpec configures one observability span trace word to certify.
type TraceStreamSpec struct {
	StreamID string `json:"stream_id"`
	Trace    string `json:"trace"`
	Severity string `json:"severity"` // "info", "warn", "critical"
	Weight   int    `json:"weight"`
}

// MainLorentzRunsSpec configures a Main-Lorentz O(N log N) divide-and-conquer scan.
type MainLorentzRunsSpec struct {
	ScannerName     string            `json:"scanner_name"`
	Preset          string            `json:"preset"`
	MinHalfLen      int               `json:"min_half_len"`
	AnomalyScoreCap int               `json:"anomaly_score_cap"`
	Streams         []TraceStreamSpec `json:"streams"`
}

// MainLorentzStreamAudit captures per-stream divide-and-conquer Z-array repetition invariants.
type MainLorentzStreamAudit struct {
	StreamID              string `json:"stream_id"`
	LengthN               int    `json:"length_n"`
	Severity              string `json:"severity"`
	RecursionSplitsCount  int    `json:"recursion_splits_count"`
	TandemSquaresCount    int    `json:"tandem_squares_count"`
	PrimitiveSquaresCount int    `json:"primitive_squares_count"`
	MaxHalfLenObserved    int    `json:"max_half_len_observed"`
	SquareFreePrefixLen   int    `json:"square_free_prefix_len"`
	ZArrayBijectionOK     bool   `json:"z_array_bijection_ok"`
	TandemStormTriggered  bool   `json:"tandem_storm_triggered"`
}

// MainLorentzRunsReport is the immutable SHA-256 certificate returned by ScanMainLorentzRuns.
type MainLorentzRunsReport struct {
	ScanID                    string                   `json:"scan_id"`
	PrimitiveOrdinal          int                      `json:"primitive_ordinal"`
	ScannerName               string                   `json:"scanner_name"`
	Preset                    string                   `json:"preset"`
	StreamsCount              int                      `json:"streams_count"`
	TotalTraceBytesN          int                      `json:"total_trace_bytes_n"`
	TotalRecursionSplits      int                      `json:"total_recursion_splits"`
	TotalTandemSquaresCount   int                      `json:"total_tandem_squares_count"`
	TotalPrimitiveSquares     int                      `json:"total_primitive_squares"`
	MaxObservedHalfLen        int                      `json:"max_observed_half_len"`
	TriggeredStormStreams     int                      `json:"triggered_storm_streams"`
	WarnStreamsCount          int                      `json:"warn_streams_count"`
	CriticalStreamsCount      int                      `json:"critical_streams_count"`
	WeightedAnomalyScore      int                      `json:"weighted_anomaly_score"`
	AnomalyScoreCap           int                      `json:"anomaly_score_cap"`
	ScoreUtilizationPct       float64                  `json:"score_utilization_pct"`
	ClampedScoreRingPct       int                      `json:"clamped_score_ring_pct"`
	DivideConquerOracleExact  bool                     `json:"divide_conquer_oracle_exact"`
	HealthScorePct            int                      `json:"health_score_pct"`
	Diagnostic                string                   `json:"diagnostic"`
	StreamAudits              []MainLorentzStreamAudit `json:"stream_audits"`
	Verdict                   string                   `json:"verdict"`
	GateMainLorentzRunsSafe   bool                     `json:"gate_main_lorentz_runs_safe"`
	ProofDigestSHA256         string                   `json:"proof_digest_sha256"`
}

func computeZBytes(b []byte) []int {
	n := len(b)
	z := make([]int, n)
	if n == 0 {
		return z
	}
	z[0] = n
	l, r := 0, 0
	for i := 1; i < n; i++ {
		if i <= r {
			k := i - l
			if z[k] < r-i+1 {
				z[i] = z[k]
			} else {
				z[i] = r - i + 1
			}
		}
		for i+z[i] < n && b[z[i]] == b[i+z[i]] {
			z[i]++
		}
		if i+z[i]-1 > r {
			l = i
			r = i + z[i] - 1
		}
	}
	return z
}

func reverseBytes(s []byte) []byte {
	out := make([]byte, len(s))
	for i := range s {
		out[i] = s[len(s)-1-i]
	}
	return out
}

func zVal(z []int, idx int) int {
	if idx >= 0 && idx < len(z) {
		return z[idx]
	}
	return 0
}

func isPrimitiveWord(s string) bool {
	m := len(s)
	for p := 1; p < m; p++ {
		if m%p != 0 {
			continue
		}
		ok := true
		for i := 0; i+p < m; i++ {
			if s[i] != s[i+p] {
				ok = false
				break
			}
		}
		if ok {
			return false
		}
	}
	return true
}

// FindAllTandemSquares executes Main & Lorentz's (1984) O(N log N) divide-and-conquer Z-array
// algorithm to discover every tandem square occurrence w[pos .. pos+2*halfLen-1] == X·X.
func FindAllTandemSquares(s string) (squares []TandemSquare, splits int) {
	n := len(s)
	if n < 2 {
		return nil, 0
	}
	seen := make(map[[2]int]struct{})
	raw := []byte(s)

	// Choose a sentinel byte absent from raw; if all 256 bytes occur, use int slice Z-array fallback.
	var present [256]bool
	for _, b := range raw {
		present[b] = true
	}
	sentinel := -1
	for c := 0; c < 256; c++ {
		if !present[c] {
			sentinel = c
			break
		}
	}

	computeZJoined := func(left, right []byte) []int {
		if sentinel >= 0 {
			buf := make([]byte, 0, len(left)+1+len(right))
			buf = append(buf, left...)
			buf = append(buf, byte(sentinel))
			buf = append(buf, right...)
			return computeZBytes(buf)
		}
		m := len(left) + 1 + len(right)
		ints := make([]int, m)
		for i, b := range left {
			ints[i] = int(b)
		}
		ints[len(left)] = -1
		for i, b := range right {
			ints[len(left)+1+i] = int(b)
		}
		z := make([]int, m)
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
			for i+z[i] < m && ints[z[i]] == ints[i+z[i]] {
				z[i]++
			}
			if i+z[i]-1 > r {
				l = i
				r = i + z[i] - 1
			}
		}
		return z
	}

	var rec func(offset int, w []byte)
	rec = func(offset int, w []byte) {
		m := len(w)
		if m < 2 {
			return
		}
		splits++
		mid := m / 2
		u := w[:mid]
		v := w[mid:]
		rec(offset, u)
		rec(offset+mid, v)

		ru := reverseBytes(u)
		rv := reverseBytes(v)

		// 1. Left-centered squares: center in u, half-length cntr in 1..len(u)
		//    z1 = Z(ru), z2 = Z(v + '#' + u + v)
		z1 := computeZBytes(ru)
		uv := make([]byte, 0, len(u)+len(v))
		uv = append(uv, u...)
		uv = append(uv, v...)
		z2 := computeZJoined(v, uv)

		for cntr := 1; cntr <= len(u); cntr++ {
			l := cntr
			k1 := zVal(z1, cntr)
			k2 := zVal(z2, len(v)+1+(len(u)-cntr))
			if k1+k2 < l {
				continue
			}
			// Starting offset st in w satisfies:
			//   len(u) - cntr - k1 <= st <= len(u) - cntr
			//   st + 2*l >= len(u) + 1  (crosses or touches v so second half enters v)
			//   st + 2*l <= len(u) - cntr + l + k2 = len(u) + k2
			lo := max(0, max(len(u)-cntr-k1, len(u)-2*l+1))
			hi := min(len(u)-cntr, len(u)+k2-2*l)
			for st := lo; st <= hi; st++ {
				if st >= 0 && st+2*l <= m {
					seen[[2]int{offset + st, l}] = struct{}{}
				}
			}
		}

		// 2. Right-centered squares: center in v, half-length cntr in 1..len(v)
		//    z3 = Z(v), z4 = Z(ru + '#' + rv + ru)
		z3 := computeZBytes(v)
		rvru := make([]byte, 0, len(rv)+len(ru))
		rvru = append(rvru, rv...)
		rvru = append(rvru, ru...)
		z4 := computeZJoined(ru, rvru)

		for cntr := 1; cntr <= len(v); cntr++ {
			l := cntr
			k1 := zVal(z4, len(ru)+1+(len(v)-cntr))
			k2 := zVal(z3, cntr)
			if k1+k2 < l {
				continue
			}
			// Starting offset st in w satisfies:
			//   st < len(u) (starts in u)
			//   len(u) + cntr - l - k1 = len(u) - k1 <= st <= len(u) + cntr + k2 - 2*l
			//   and st >= len(u) + cntr - 2*l
			lo := max(0, max(len(u)-k1, len(u)+cntr-2*l))
			hi := min(len(u)-1, len(u)+cntr+k2-2*l)
			for st := lo; st <= hi; st++ {
				if st >= 0 && st+2*l <= m {
					seen[[2]int{offset + st, l}] = struct{}{}
				}
			}
		}
	}

	rec(0, raw)
	out := make([]TandemSquare, 0, len(seen))
	for k := range seen {
		out = append(out, TandemSquare{Pos: k[0], HalfLen: k[1]})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Pos != out[j].Pos {
			return out[i].Pos < out[j].Pos
		}
		return out[i].HalfLen < out[j].HalfLen
	})
	return out, splits
}

func bruteForceSquares(s string) []TandemSquare {
	n := len(s)
	var out []TandemSquare
	for i := 0; i < n; i++ {
		for l := 1; i+2*l <= n; l++ {
			if s[i:i+l] == s[i+l:i+2*l] {
				out = append(out, TandemSquare{Pos: i, HalfLen: l})
			}
		}
	}
	return out
}

// PresetMainLorentzRunsSpec returns deterministic observability tandem-square presets.
func PresetMainLorentzRunsSpec(preset, scannerName string) MainLorentzRunsSpec {
	name := strings.TrimSpace(scannerName)
	if name == "" {
		name = "mainlorentzruns-555"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "clean_squarefree_thuemorse"
	}

	switch p {
	case "warn_tandem_retry_square":
		return MainLorentzRunsSpec{
			ScannerName:     name,
			Preset:          p,
			MinHalfLen:      3,
			AnomalyScoreCap: 42,
			Streams: []TraceStreamSpec{
				{StreamID: "span-thuemorse-ok", Trace: "abcacbabcba", Severity: "info", Weight: 0},
				{StreamID: "span-tandem-warn", Trace: "ok12retry88retry88end", Severity: "warn", Weight: 48},
			},
		}
	case "storm_cascading_square_burst":
		return MainLorentzRunsSpec{
			ScannerName:     name,
			Preset:          p,
			MinHalfLen:      3,
			AnomalyScoreCap: 42,
			Streams: []TraceStreamSpec{
				{StreamID: "span-thuemorse-ok", Trace: "abcacbabcba", Severity: "info", Weight: 0},
				{StreamID: "span-tandem-storm", Trace: "storm99storm99storm99storm99", Severity: "critical", Weight: 96},
			},
		}
	default:
		return MainLorentzRunsSpec{
			ScannerName:     name,
			Preset:          "clean_squarefree_thuemorse",
			MinHalfLen:      3,
			AnomalyScoreCap: 42,
			Streams: []TraceStreamSpec{
				{StreamID: "span-thuemorse-a", Trace: "abcacbabcba", Severity: "info", Weight: 0},
				{StreamID: "span-thuemorse-b", Trace: "cabcbacbcab", Severity: "info", Weight: 0},
			}, // Hall-Thue square-free ternary words -> 0 tandem squares!
		}
	}
}

// ScanMainLorentzRuns executes Main & Lorentz's O(N log N) divide-and-conquer Z-array certifier across all streams.
func ScanMainLorentzRuns(spec MainLorentzRunsSpec) (*MainLorentzRunsReport, error) {
	if len(spec.Streams) == 0 {
		return nil, errors.New("mainlorentzruns: at least one stream required")
	}
	minHalf := spec.MinHalfLen
	if minHalf < 1 {
		minHalf = 3
	}
	capScore := spec.AnomalyScoreCap
	if capScore <= 0 {
		capScore = 42
	}

	audits := make([]MainLorentzStreamAudit, 0, len(spec.Streams))
	totBytes, totSplits, totSquares, totPrim, maxHalf := 0, 0, 0, 0, 0
	storms, warnCnt, critCnt, score := 0, 0, 0, 0
	allOracle := true

	for _, st := range spec.Streams {
		n := len(st.Trace)
		if n < 2 {
			return nil, errors.New("mainlorentzruns: trace length must be >= 2")
		}
		sqs, splits := FindAllTandemSquares(st.Trace)
		oracle := bruteForceSquares(st.Trace)
		oracleOK := len(sqs) == len(oracle)
		if oracleOK {
			for i := range sqs {
				if sqs[i] != oracle[i] {
					oracleOK = false
					break
				}
			}
		}
		if !oracleOK {
			allOracle = false
		}

		primCnt := 0
		localMax := 0
		sfPrefix := n
		longSquares := 0
		for _, sq := range sqs {
			if sq.Pos+2*sq.HalfLen-1 < sfPrefix {
				sfPrefix = sq.Pos + 2*sq.HalfLen - 1
			}
			if sq.HalfLen > localMax {
				localMax = sq.HalfLen
			}
			if sq.HalfLen >= minHalf {
				longSquares++
			}
			if isPrimitiveWord(st.Trace[sq.Pos : sq.Pos+sq.HalfLen]) {
				primCnt++
			}
		}
		if localMax > maxHalf {
			maxHalf = localMax
		}

		triggered := longSquares >= 1
		totBytes += n
		totSplits += splits
		totSquares += len(sqs)
		totPrim += primCnt

		if triggered {
			storms++
			score += st.Weight
			switch st.Severity {
			case "warn":
				warnCnt++
			case "critical":
				critCnt++
			}
		}

		audits = append(audits, MainLorentzStreamAudit{
			StreamID:              st.StreamID,
			LengthN:               n,
			Severity:              st.Severity,
			RecursionSplitsCount:  splits,
			TandemSquaresCount:    len(sqs),
			PrimitiveSquaresCount: primCnt,
			MaxHalfLenObserved:    localMax,
			SquareFreePrefixLen:   sfPrefix,
			ZArrayBijectionOK:     oracleOK,
			TandemStormTriggered:  triggered,
		})
	}

	utilPct := math.Round((float64(score)/float64(capScore))*1000) / 10
	ringPct := int(math.Round(utilPct))
	if ringPct < 0 {
		ringPct = 0
	}
	if ringPct > 100 {
		ringPct = 100
	}

	verdict := "PASS"
	gate := true
	health := 100
	diag := fmt.Sprintf("Main-Lorentz O(N log N) Z-array certified %d streams (%d splits, squares=%d, prim=%d).",
		len(audits), totSplits, totSquares, totPrim)

	if !allOracle || critCnt > 0 {
		verdict = "BLOCK_MAINLORENTZ_TANDEM_STORM"
		gate = false
		health = 21
		diag = fmt.Sprintf("Critical cascading tandem-square storm detected (squares=%d, maxHalf=%d, score=%d/%d).", totSquares, maxHalf, score, capScore)
	} else if score > capScore || warnCnt > 0 {
		verdict = "WARN_MAINLORENTZ_TANDEM_SQUARE"
		gate = false
		health = 66
		diag = fmt.Sprintf("Tandem retry square detected (squares=%d, maxHalf=%d, score=%d/%d).", totSquares, maxHalf, score, capScore)
	}

	sum := sha256.Sum256([]byte(fmt.Sprintf(
		"mainlorentzruns:555:%s:%s:%d:%d:%d:%d:%s",
		spec.ScannerName, spec.Preset, totBytes, totSplits, totSquares, score, verdict,
	)))
	digest := hex.EncodeToString(sum[:])

	return &MainLorentzRunsReport{
		ScanID:                   "mlr_" + digest[:12],
		PrimitiveOrdinal:         PrimitiveOrdinal,
		ScannerName:              spec.ScannerName,
		Preset:                   spec.Preset,
		StreamsCount:             len(audits),
		TotalTraceBytesN:         totBytes,
		TotalRecursionSplits:     totSplits,
		TotalTandemSquaresCount:  totSquares,
		TotalPrimitiveSquares:    totPrim,
		MaxObservedHalfLen:       maxHalf,
		TriggeredStormStreams:    storms,
		WarnStreamsCount:         warnCnt,
		CriticalStreamsCount:     critCnt,
		WeightedAnomalyScore:     score,
		AnomalyScoreCap:          capScore,
		ScoreUtilizationPct:      utilPct,
		ClampedScoreRingPct:      ringPct,
		DivideConquerOracleExact: allOracle,
		HealthScorePct:           health,
		Diagnostic:               diag,
		StreamAudits:             audits,
		Verdict:                  verdict,
		GateMainLorentzRunsSafe:  gate,
		ProofDigestSHA256:        digest,
	}, nil
}
