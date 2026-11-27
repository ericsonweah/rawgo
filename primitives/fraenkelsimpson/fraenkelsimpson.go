// Package fraenkelsimpson implements Aviezri S. Fraenkel & Jamie Simpson's
// (J. Combin. Theory Ser. A 82(1):112-120, 1998) Distinct-Square < 2n
// Rightmost-Occurrence Enumerator & Three-Square Prefix Lemma Certifier
// (615th standalone RawGo primitive, zero external or sibling dependencies).
//
// Fraenkel & Simpson proved via the Three-Square Prefix Lemma that for every
// index i in a string S of length n >= 2, at most TWO distinct square
// substrings u^2 (u != epsilon) can have their rightmost (last) occurrence
// starting at i, yielding the global bound DistinctSquares(S) <= 2n - 2.
package fraenkelsimpson

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strings"
)

const (
	// PrimitiveOrdinal is the ecosystem-wide standalone primitive ordinal (615th).
	PrimitiveOrdinal = 615

	VerdictFraenkelSimpsonSquareFree = "FRAENKEL_SIMPSON_1998_SQUARE_FREE"
	VerdictFraenkelSimpsonDriftWarn  = "FRAENKEL_SIMPSON_1998_SQUARE_WARN"
	VerdictFraenkelSimpsonStorm      = "FRAENKEL_SIMPSON_1998_STORM_BREACH"
)

var (
	ErrEmptyTraces = errors.New("fraenkelsimpson: at least one trace string is required")
)

// DistinctSquare records one distinct non-empty square factor u^2 in a string,
// anchored at its first and rightmost starting positions.
type DistinctSquare struct {
	HalfLen      int    `json:"half_len"`
	SquareLen    int    `json:"square_len"`
	FirstPos     int    `json:"first_pos"`
	RightmostPos int    `json:"rightmost_pos"`
	Factor       string `json:"factor"`
}

func zFunction(s []byte) ([]int, int) {
	n := len(s)
	z := make([]int, n)
	if n == 0 {
		return z, 0
	}
	z[0] = n
	l, r := 0, 0
	comps := 0
	for i := 1; i < n; i++ {
		if i < r {
			rem := r - i
			if z[i-l] < rem {
				z[i] = z[i-l]
			} else {
				z[i] = rem
			}
		}
		for i+z[i] < n {
			comps++
			if s[z[i]] == s[i+z[i]] {
				z[i]++
			} else {
				break
			}
		}
		if i+z[i] > r {
			l = i
			r = i + z[i]
		}
	}
	return z, comps
}

type rawRun struct {
	l, r, p int
}

// enumerateRunsMainLorentz finds all maximal runs via divide-and-conquer Z-extensions
// so every square substring (primitive or non-primitive multiple k*p) can be extracted cleanly.
func enumerateRunsMainLorentz(s []byte) ([]rawRun, int) {
	n := len(s)
	if n < 2 {
		return nil, 0
	}
	totalComps := 0

	// Precompute LCP via Z-functions from every start index? No: Main-Lorentz midpoint Z-extension is O(n log n)!
	type key struct{ l, r, p int }
	seen := make(map[key]struct{})

	var rec func(a, b int)
	rec = func(a, b int) {
		length := b - a
		if length < 2 {
			return
		}
		mid := a + length/2
		rec(a, mid)
		rec(mid, b)

		uLen := mid - a
		vLen := b - mid
		w := s[a:b]

		// 1. Left-centered periods p in 1..uLen
		uRev := make([]byte, uLen)
		for i := 0; i < uLen; i++ {
			uRev[i] = s[mid-1-i]
		}
		zu, c1 := zFunction(uRev)
		totalComps += c1

		vu := make([]byte, vLen+1+length)
		copy(vu, s[mid:b])
		vu[vLen] = 0
		copy(vu[vLen+1:], w)
		zvu, c2 := zFunction(vu)
		totalComps += c2

		for p := 1; p <= uLen; p++ {
			k1 := 0
			if p < uLen {
				k1 = zu[p]
			}
			k2 := zvu[vLen+1+(uLen-p)]
			if k2 > vLen {
				k2 = vLen
			}
			L := mid - p - k1
			R := mid + k2 - 1
			if L < a {
				L = a
			}
			if R >= b {
				R = b - 1
			}
			if R >= mid && R-L+1 >= 2*p {
				// Extend maximally in global string s to deduce global run boundaries and minimal period
				for L > 0 && s[L-1] == s[L-1+p] {
					L--
				}
				for R+1 < n && s[R+1] == s[R+1-p] {
					R++
				}
				seen[key{L, R, p}] = struct{}{}
			}
		}

		// 2. Right-centered periods p in 1..vLen
		zv, c3 := zFunction(s[mid:b])
		totalComps += c3

		wRev := make([]byte, length)
		for i := 0; i < length; i++ {
			wRev[i] = s[b-1-i]
		}
		uv := make([]byte, uLen+1+length)
		copy(uv, uRev)
		uv[uLen] = 0
		copy(uv[uLen+1:], wRev)
		zuv, c4 := zFunction(uv)
		totalComps += c4

		for p := 1; p <= vLen; p++ {
			k2 := 0
			if p < vLen {
				k2 = zv[p]
			}
			k1 := zuv[uLen+1+(vLen-p)]
			if k1 > uLen {
				k1 = uLen
			}
			L := mid - k1
			R := mid + p + k2 - 1
			if L < a {
				L = a
			}
			if R >= b {
				R = b - 1
			}
			if L < mid && R-L+1 >= 2*p {
				for L > 0 && s[L-1] == s[L-1+p] {
					L--
				}
				for R+1 < n && s[R+1] == s[R+1-p] {
					R++
				}
				seen[key{L, R, p}] = struct{}{}
			}
		}
	}
	rec(0, n)

	runs := make([]rawRun, 0, len(seen))
	for k := range seen {
		runs = append(runs, rawRun{k.l, k.r, k.p})
	}
	return runs, totalComps
}

// AnalyzeDistinctSquares enumerates all distinct non-empty square substrings u^2 of s,
// locates each distinct square's first and rightmost starting indices, and verifies
// Fraenkel & Simpson's (1998) Rightmost-Two Theorem (<= 2 rightmost occurrences at any i)
// and global <= 2n - 2 bound.
func AnalyzeDistinctSquares(s string) (squares []DistinctSquare, maxRightmostAtOneIndex int, rightmostTwoHolds bool, globalBoundHolds bool, zComps int) {
	b := []byte(s)
	n := len(b)
	if n < 2 {
		return nil, 0, true, true, 0
	}

	runs, comps := enumerateRunsMainLorentz(b)

	type bounds struct {
		first, last, halfLen int
	}
	byFactor := make(map[string]bounds)

	for _, run := range runs {
		runLen := run.r - run.l + 1
		// Every square inside this run has half-length h = mult * run.p with 2*h <= runLen.
		for h := run.p; 2*h <= runLen; h += run.p {
			sqLen := 2 * h
			for pos := run.l; pos+sqLen <= run.r+1; pos++ {
				fac := string(b[pos : pos+sqLen])
				cur, ok := byFactor[fac]
				if !ok {
					byFactor[fac] = bounds{first: pos, last: pos, halfLen: h}
				} else {
					if pos < cur.first {
						cur.first = pos
					}
					if pos > cur.last {
						cur.last = pos
					}
					byFactor[fac] = cur
				}
			}
		}
	}

	rightmostCount := make([]int, n)
	squares = make([]DistinctSquare, 0, len(byFactor))
	for fac, bd := range byFactor {
		rightmostCount[bd.last]++
		squares = append(squares, DistinctSquare{
			HalfLen:      bd.halfLen,
			SquareLen:    2 * bd.halfLen,
			FirstPos:     bd.first,
			RightmostPos: bd.last,
			Factor:       fac,
		})
	}
	sort.Slice(squares, func(i, j int) bool {
		if squares[i].RightmostPos != squares[j].RightmostPos {
			return squares[i].RightmostPos < squares[j].RightmostPos
		}
		return squares[i].HalfLen < squares[j].HalfLen
	})

	maxRight := 0
	for _, c := range rightmostCount {
		if c > maxRight {
			maxRight = c
		}
	}
	rightmostOK := maxRight <= 2
	bound := 2*n - 2
	if bound < 0 {
		bound = 0
	}
	globalOK := len(squares) <= bound
	return squares, maxRight, rightmostOK, globalOK, comps
}

func hallSquareFreeMorphism(iters int) string {
	cur := []byte{'a'}
	for it := 0; it < iters; it++ {
		next := make([]byte, 0, len(cur)*3)
		for _, ch := range cur {
			switch ch {
			case 'a':
				next = append(next, 'a', 'b', 'c')
			case 'b':
				next = append(next, 'a', 'c')
			case 'c':
				next = append(next, 'b')
			}
		}
		cur = next
	}
	return string(cur)
}

func fibonacciWord(k int) string {
	if k <= 1 {
		return "b"
	}
	if k == 2 {
		return "a"
	}
	prev2, prev1 := "b", "a"
	for i := 3; i <= k; i++ {
		prev2, prev1 = prev1, prev1+prev2
	}
	return prev1
}

// FraenkelSimpsonSpec configures a telemetry trace distinct-square & Three-Square Lemma scan (615th).
type FraenkelSimpsonSpec struct {
	ScannerName          string   `json:"scanner_name"`
	Preset               string   `json:"preset"`
	WarnDistinctSqCap    int      `json:"warn_distinct_sq_cap"`
	HardDistinctSqCap    int      `json:"hard_distinct_sq_cap"`
	Traces               []string `json:"traces"`
}

// FraenkelSimpsonReport records distinct-square counts and Fraenkel-Simpson (1998) invariants.
type FraenkelSimpsonReport struct {
	ScanID                    string           `json:"scan_id"`
	PrimitiveOrdinal          int              `json:"primitive_ordinal"`
	ScannerName               string           `json:"scanner_name"`
	Preset                    string           `json:"preset"`
	TraceCount                int              `json:"trace_count"`
	TotalSymbolsScanned       int              `json:"total_symbols_scanned"`
	TotalZComparisons         int              `json:"total_z_comparisons"`
	DistinctSquaresFound      int              `json:"distinct_squares_found"`
	MaxRightmostPerIndex      int              `json:"max_rightmost_per_index"`
	RightmostTwoLemmaVerified bool             `json:"rightmost_two_lemma_verified"`
	TwoNMinusTwoBoundVerified bool             `json:"two_n_minus_two_bound_verified"`
	SampleSquares             []DistinctSquare `json:"sample_squares,omitempty"`
	Verdict                   string           `json:"verdict"`
	GateFraenkelSimpsonSafe   bool             `json:"gate_fraenkel_simpson_safe"`
	Diagnostic                string           `json:"diagnostic"`
	ProofDigestSHA256         string           `json:"proof_digest_sha256"`
}

// PresetFraenkelSimpsonSpec returns deterministic square-free, warn, and storm presets for Wave 98 (615th).
func PresetFraenkelSimpsonSpec(preset, scannerName string) FraenkelSimpsonSpec {
	name := strings.TrimSpace(scannerName)
	if name == "" {
		name = "trace-fraenkelsimpson-615th"
	}
	p := strings.ToLower(strings.TrimSpace(preset))
	if p == "" {
		p = "clean_fraenkelsimpson_square_free"
	}

	sqFree := hallSquareFreeMorphism(6) // ternary Hall-Thue square-free word (0 distinct squares!)
	switch p {
	case "drift_fraenkelsimpson_warn":
		return FraenkelSimpsonSpec{
			ScannerName:       name,
			Preset:            p,
			WarnDistinctSqCap: 0,
			HardDistinctSqCap: 8,
			Traces:            []string{sqFree[:32] + "xyxy" + sqFree[32:64]},
		}
	case "storm_fraenkelsimpson_fibonacci_breach":
		return FraenkelSimpsonSpec{
			ScannerName:       name,
			Preset:            p,
			WarnDistinctSqCap: 0,
			HardDistinctSqCap: 5,
			Traces:            []string{fibonacciWord(9)},
		}
	default:
		return FraenkelSimpsonSpec{
			ScannerName:       name,
			Preset:            "clean_fraenkelsimpson_square_free",
			WarnDistinctSqCap: 0,
			HardDistinctSqCap: 4,
			Traces:            []string{sqFree, sqFree[5:60]},
		}
	}
}

// ScanFraenkelSimpson executes distinct-square enumeration and certifies Fraenkel & Simpson's
// (1998) Rightmost-Two Lemma (<= 2 rightmost occurrences at any index) and <= 2n - 2 bound.
func ScanFraenkelSimpson(spec FraenkelSimpsonSpec) (*FraenkelSimpsonReport, error) {
	if len(spec.Traces) == 0 {
		return nil, ErrEmptyTraces
	}
	name := strings.TrimSpace(spec.ScannerName)
	if name == "" {
		name = "trace-fraenkelsimpson-615th"
	}

	totSyms := 0
	totComps := 0
	totSq := 0
	maxRight := 0
	lemmaOK := true
	boundOK := true
	var samples []DistinctSquare

	for _, tr := range spec.Traces {
		totSyms += len(tr)
		sqs, mr, rOK, bOK, comps := AnalyzeDistinctSquares(tr)
		totComps += comps
		totSq += len(sqs)
		if mr > maxRight {
			maxRight = mr
		}
		if !rOK {
			lemmaOK = false
		}
		if !bOK {
			boundOK = false
		}
		for _, sq := range sqs {
			if len(samples) < 24 {
				samples = append(samples, sq)
			}
		}
	}

	verdict := VerdictFraenkelSimpsonSquareFree
	gateSafe := lemmaOK && boundOK && totSq <= spec.WarnDistinctSqCap
	switch {
	case !lemmaOK || !boundOK || totSq > spec.HardDistinctSqCap:
		verdict = VerdictFraenkelSimpsonStorm
		gateSafe = false
	case totSq > spec.WarnDistinctSqCap:
		verdict = VerdictFraenkelSimpsonDriftWarn
		gateSafe = false
	}

	diag := fmt.Sprintf("Fraenkel-Simpson (1998) distinct-square scan across %d symbols (%d Z-comparisons): distinct_squares=%d, max_rightmost_at_i=%d (<=2=%v), bound_2n_2=%v -> %s",
		totSyms, totComps, totSq, maxRight, lemmaOK, boundOK, verdict)

	sum := sha256.Sum256([]byte(fmt.Sprintf("fraenkelsimpson:615:%s:%s:%d:%d:%d:%d:%v:%v:%s",
		name, spec.Preset, len(spec.Traces), totSyms, totComps, totSq, lemmaOK, boundOK, verdict)))
	digest := hex.EncodeToString(sum[:])

	return &FraenkelSimpsonReport{
		ScanID:                    "fsp_" + digest[:16],
		PrimitiveOrdinal:          PrimitiveOrdinal,
		ScannerName:               name,
		Preset:                    spec.Preset,
		TraceCount:                len(spec.Traces),
		TotalSymbolsScanned:       totSyms,
		TotalZComparisons:         totComps,
		DistinctSquaresFound:      totSq,
		MaxRightmostPerIndex:      maxRight,
		RightmostTwoLemmaVerified: lemmaOK,
		TwoNMinusTwoBoundVerified: boundOK,
		SampleSquares:             samples,
		Verdict:                   verdict,
		GateFraenkelSimpsonSafe:   gateSafe,
		Diagnostic:                diag,
		ProofDigestSHA256:         digest,
	}, nil
}
