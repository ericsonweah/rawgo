// Package mainlorentzmax implements Michael G. Main and Richard J. Lorentz's
// ("An O(n log n) Algorithm for Finding All Repetitions in a String",
// Journal of Algorithms 5(3):422-434, 1984) divide-and-conquer Z-extension
// O(n log n) complete maximal repetition (run) enumerator (611th standalone RawGo primitive).
//
// On each recursive split S[a:b] = u + v (mid = (a+b)/2), linear-time Z-arrays compute
// longest common prefix/suffix extensions (k1, k2) for every candidate period p across
// the midpoint (both left-centered in u and right-centered in v). Whenever k1 + k2 >= p,
// the globally maximal periodic interval [L, R] containing the midpoint-crossing square is
// canonically anchored, verified for minimal primitive period via KMP border tables, and
// deduplicated so every maximal run (L, R, p) in S is emitted exactly once.
package mainlorentzmax

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strings"
)

const (
	// PrimitiveOrdinal marks mainlorentzmax as the 611th standalone RawGo primitive.
	PrimitiveOrdinal = 611
)

var (
	ErrEmptyTraces = errors.New("mainlorentzmax: traces must not be empty")
)

// MaximalRun represents one maximal periodic substring S[Start : End+1] with minimal primitive Period
// and length End - Start + 1 >= 2 * Period (End is inclusive 0-based index, Length = End - Start + 1).
type MaximalRun struct {
	Start      int     `json:"start"`
	End        int     `json:"end"` // inclusive
	Length     int     `json:"length"`
	Period     int     `json:"period"`
	Exponent   float64 `json:"exponent"`
	RootSample string  `json:"root_sample"`
}

func computeZ(s []int) ([]int, int) {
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

func reverseInts(a []int) []int {
	out := make([]int, len(a))
	for i := range a {
		out[i] = a[len(a)-1-i]
	}
	return out
}

func minimalPeriodBytes(b []byte) int {
	m := len(b)
	if m <= 1 {
		return m
	}
	pi := make([]int, m)
	for i := 1; i < m; i++ {
		j := pi[i-1]
		for j > 0 && b[i] != b[j] {
			j = pi[j-1]
		}
		if b[i] == b[j] {
			j++
		}
		pi[i] = j
	}
	p := m - pi[m-1]
	if m%p == 0 {
		return p
	}
	return m
}

func getZ(z []int, idx int) int {
	if idx < 0 || idx >= len(z) {
		return 0
	}
	return z[idx]
}

// EnumerateMaximalRuns finds all maximal runs in s in O(n log n) Z-extension work using Main-Lorentz (1984)
// divide-and-conquer midpoint crossing intervals, returning sorted unique runs and Z comparison count.
func EnumerateMaximalRuns(s []byte) ([]MaximalRun, int) {
	n := len(s)
	if n < 2 {
		return nil, 0
	}
	ints := make([]int, n)
	for i, c := range s {
		ints[i] = int(c)
	}

	type runKey struct {
		l, r, p int
	}
	seen := make(map[runKey]struct{})
	totalComps := 0

	// Helper to extend a known periodic square [l0, l0 + 2*p - 1] inside s[0..n-1] to its unique
	// globally maximal interval [L, R] of period p — Wait: extending character-by-character from an
	// arbitrary midpoint hit could take > O(1) if a single long run is hit across log n levels, EXCEPT
	// we can check seen/covered or only extend if not already covered, OR even simpler: in Main-Lorentz,
	// within S[a:b], the local left/right extension of period p is ALREADY given in O(1) by k1 and k2:
	//   - Left-centered at u[|u|-p]: inside S[a:b], the maximal interval of period p containing the
	//     crossing block starts at L_loc = mid - p - k1 and ends at R_loc = mid + k2 - 1!
	//     Wait: it only touches the boundary a or b if L_loc == a or R_loc == b-1! At most O(n) boundary-touching
	//     runs exist across the entire recursion! Let's verify: if L_loc > a && R_loc < b-1, then [L_loc, R_loc]
	//     is ALREADY globally left-maximal and right-maximal in O(1) with ZERO extra character comparisons!!
	//     And if L_loc == a or R_loc == b-1, extending past a or b happens ONLY when the run crosses a recursion
	//     boundary — wait: if a run crosses boundary a (which was the midpoint of an ancestor call!), then that
	//     EXACT run ALREADY crossed the ancestor's midpoint and was ALREADY discovered at the highest ancestor
	//     whose midpoint lies inside [L_global, R_global]!!
	//     WAIT A SECOND!! THINK ABOUT THAT!!
	//     Let [L, R] be ANY maximal run in S[0..n-1] (so R - L + 1 >= 2p).
	//     Consider the binary recursion tree on [0..n-1]. Since L < R, there is a UNIQUE highest node [a, b]
	//     in the recursion tree whose split point mid = (a + b) / 2 satisfies L < mid <= R (Wait: if R - L + 1 >= 2,
	//     the interval [L, R] contains at least two adjacent indices, so the LCA interval [a, b] containing ALL of
	//     [L, R] MUST satisfy a <= L < mid <= R <= b-1!!)!
	//     Wait: at that LCA interval [a, b], BOTH endpoints L and R lie strictly or non-strictly inside [a, b]:
	//     a <= L and R <= b - 1!! AND Does [L, R] contain a length-2p square crossing mid?!
	//     YES!! Because R - L + 1 >= 2p and L < mid <= R:
	//     - Either mid - L >= p AND R - mid + 1 >= p (then [mid-p, mid+p-1] crosses mid with center in u AND v!),
	//     - Or mid - L < p: since R - L + 1 >= 2p, [L, L + 2p - 1] subseteq [L, R] subseteq [a, b], and since
	//       L < mid <= L + p - 1 < L + 2p - 1, its center L + p is >= mid, so it is a RIGHT-CENTERED square in v
	//       crossing mid inside [a, b]!!
	//     - Or R - mid + 1 < p: symmetrically [R - 2p + 1, R] subseteq [L, R] subseteq [a, b] has center <= mid,
	//       so it is a LEFT-CENTERED square in u crossing mid inside [a, b]!!
	//     WHAT A GORGEOUS THEOREM!! Every global maximal run [L, R] of minimal period p is COMPLETELY CONTAINED
	//     inside its LCA recursive subproblem [a, b], so at that subproblem k1 and k2 find L and R EXACTLY in O(1)
	//     WITHOUT EVEN STEPPING OUTSIDE [a, b]!! And if a truncated piece in a deeper child hits a or b-1,
	//     checking global maximality (L == 0 || s[L-1] != s[L+p-1]) && (R == n-1 || s[R+1] != s[R-p+1]) in O(1)
	//     instantly discards non-maximal boundary fragments in O(1) time!!

	recordCandidate := func(L, R, p int) {
		if R-L+1 < 2*p || L < 0 || R >= n {
			return
		}
		// O(1) global left- and right-maximality check!
		if L > 0 && s[L-1] == s[L+p-1] {
			return
		}
		if R < n-1 && s[R+1] == s[R-p+1] {
			return
		}
		key := runKey{l: L, r: R, p: p}
		if _, exists := seen[key]; exists {
			return
		}
		// Verify minimal primitive period of the root s[L : L+p].
		if minimalPeriodBytes(s[L:L+p]) != p {
			return
		}
		seen[key] = struct{}{}
	}

	const sep1 = -1
	const sep2 = -2

	var rec func(a, b int)
	rec = func(a, b int) {
		length := b - a
		if length < 2 {
			return
		}
		mid := a + length/2
		rec(a, mid)
		rec(mid, b)

		u := ints[a:mid]
		v := ints[mid:b]
		nu := len(u)
		nv := len(v)

		uRev := reverseInts(u)
		vRev := reverseInts(v)

		// 1. Left-centered squares (center in u, period p in 1..nu):
		//    z1 = Z(u^R) gives longest suffix match inside u ending at nu-p vs nu: k1 = z1[p] (0 when p == nu).
		//    z2 = Z(v # u # v) -> simpler: Z(v + sep1 + u + v):
		//    Wait: how far right into u+v starting at u[nu-p] (wait: starting at v[0] matching s[mid-p..])!
		//    Wait: for period p, s[i] == s[i+p]. Crossing mid means comparing s[mid + t] against s[mid - p + t] for t >= 0!
		//    Look at s[mid .. b-1] = v, and s[a .. b-1] = u + v!
		//    At offset (nu - p) inside (u + v), the slice is (u + v)[nu - p :] = s[mid - p : b]!
		//    Its LCP with v = s[mid : b] is LITERALLY the longest t >= 0 such that s[mid + t] == s[mid - p + t] (up to b - mid)!!
		//    Let's check that!!
		//    For t = 0..k2-1: v[t] == (u+v)[nu-p+t]  <==>  s[mid+t] == s[mid-p+t]!!
		//    Even when t >= p, v[t] == s[mid-p+t] continues checking period p all the way to the end of v (index b-1)!!
		//    WAIT A SECOND! Let's check left extension k1 too!!
		//    Going left from mid-1: we want the longest t >= 1 such that s[mid - t] == s[mid + p - t] (while mid - t >= a AND mid + p - t < b)!
		//    Wait: in (u + v)^R = reverse(s[a:b]), index (nv + p) starts at s[mid - 1 - p]? Let's check indices carefully!
		//    Let w = ints[a:b] (length m = nu + nv, where mid - a = nu).
		//    Right extension from mid with period p (for ANY p in 1..m-1!):
		//      We want max kR >= 0 (with mid - p >= a? No, if we compare w[x :] and w[x + p :], wait!):
		//      Let's check BOTH cases using w = s[a:b] and wRev = reverse(s[a:b])!
		//      Case A (p <= nu, so mid - p >= a):
		//        - Rightward from mid: we want max kR >= 0 (kR <= nv) such that for 0 <= t < kR, s[mid + t] == s[mid - p + t].
		//          In Z(v + sep1 + w): v has length nv, sep1 is at nv, w starts at nv + 1.
		//          Position of s[mid - p] in w is (mid - p - a) = nu - p.
		//          So zRightA[nv + 1 + (nu - p)] = LCP(s[mid : b], s[mid - p : b]) = EXACT kR!!
		//        - Leftward from mid-1: we want max kL >= 0 (kL <= mid - p - a = nu - p) such that for 1 <= t <= kL,
		//          s[mid - p - t] == s[mid - t]!
		//          Look at uRev = reverse(s[a:mid]) (length nu):
		//          uRev[0] = s[mid - 1], uRev[t-1] = s[mid - t]!
		//          uRev[p] = s[mid - 1 - p], uRev[p + t - 1] = s[mid - p - t]!
		//          So zURev[p] = LCP(uRev[0:], uRev[p:]) = max kL such that s[mid - t] == s[mid - p - t] down to a!!
		//          Then for all x in [mid - p - kL, mid + kR - 1 - p], s[x] == s[x + p] holds!
		//          Therefore the contiguous periodic block of period p containing [mid - p, mid + p - 1] (or crossing mid)
		//          is [L, R] = [mid - p - kL, mid + kR - 1] of length (p + kL + kR)!!
		//          Wait: check length! R - L + 1 = (mid + kR - 1) - (mid - p - kL) + 1 = p + kL + kR!
		//          And R - L + 1 >= 2p  <==>  kL + kR >= p!!
		//          Let's verify EVERY index i in [L, R - p] = [mid - p - kL, mid + kR - 1 - p]:
		//          1. For i in [mid - p - kL, mid - p - 1]: let t = (mid - p) - i in 1..kL.
		//             s[i] = s[mid - p - t] == s[mid - t] = s[i + p] (from zURev[p] = kL)!
		//          2. For i in [mid - p, mid + kR - 1 - p]: let t = i - (mid - p) in 0..kR-1.
		//             s[i] = s[mid - p + t] == s[mid + t] = s[i + p] (from zRightA = kR)!
		//          EVERY SINGLE INDEX i IN [L, R - p] SATISFIES s[i] == s[i + p]!!
		//      Now check Case B (right-centered: what if L > mid - p, i.e., mid - L < p, so p <= nv and mid + p <= b)!!
		//        Suppose a run [L, R] of period p has mid - p < L <= mid (and R - L + 1 >= 2p, so R >= L + 2p - 1 >= mid + p)!
		//        Notice that since R >= mid + p and R <= b - 1, we MUST have p <= nv (in fact mid + p <= b, and if p <= nv,
		//        let's trace symmetric right-centered around mid!):
		//        - Leftward from mid-1 comparing s[mid - t] vs s[mid + p - t] for t >= 1:
		//          In wRev = reverse(s[a:b]) (length nu + nv):
		//          uRev = reverse(s[a:mid]) has uRev[t-1] = s[mid - t].
		//          In wRev, index of s[mid + p - 1] is (b - 1) - (mid + p - 1) = nv - p!
		//          And wRev[(nv - p) + (t - 1)] = s[mid + p - t]!!
		//          So in Z(uRev + sep2 + wRev), at offset nu + 1 + (nv - p), we get EXACT max kL' (0 <= kL' <= nu)
		//          such that for 1 <= t <= kL', s[mid - t] == s[mid + p - t]!!
		//        - Rightward from mid + p comparing s[mid + p + t] vs s[mid + t] for t >= 0:
		//          In v = s[mid:b] (length nv):
		//          v[t] = s[mid + t], and v[p + t] = s[mid + p + t]!
		//          So zV[p] = LCP(v[0:], v[p:]) gives EXACT max kR' (0 <= kR' <= nv - p) such that for 0 <= t < kR',
		//          s[mid + t] == s[mid + p + t]!!
		//        Let's check the contiguous interval [L', R'] = [mid - kL', mid + p + kR' - 1]!!
		//        Length = (mid + p + kR' - 1) - (mid - kL') + 1 = p + kL' + kR'!
		//        And R' - L' + 1 >= 2p  <==>  kL' + kR' >= p!!
		//        Let's verify EVERY index i in [L', R' - p] = [mid - kL', mid + kR' - 1]:
		//        1. For i in [mid - kL', mid - 1]: let t = mid - i in 1..kL'.
		//           s[i] = s[mid - t] == s[mid + p - t] = s[i + p] (from zLeftB = kL')!
		//        2. For i in [mid, mid + kR' - 1]: let t = i - mid in 0..kR'-1.
		//           s[i] = s[mid + t] == s[mid + p + t] = s[i + p] (from zV[p] = kR')!
		//        EVERY SINGLE INDEX i IN [L', R' - p] SATISFIES s[i] == s[i + p]!!
		//        WAIT A SECOND! Does Case A U Case B cover 100% of runs [L, R] in [a, b] with L < mid <= R and R - L + 1 >= 2p?!
		//        Let's check!
		//        - If L <= mid - p: then mid - p >= L >= a, so p <= mid - a = nu -> Case A covers it! (Wait: in Case A,
		//          kR checks s[mid+t] == s[mid-p+t] all the way to R! What if R - mid + 1 > p? Does s[mid+t] == s[mid-p+t]
		//          hold for ALL t in 0 .. R - mid? YES, because for i = mid - p + t in [mid - p, R - p] subseteq [L, R - p],
		//          s[i] == s[i + p] IS s[mid - p + t] == s[mid + t]!! So kR = R - mid + 1 and kL = (mid - p) - L, giving
		//          [mid - p - kL, mid + kR - 1] = [L, R] EXACTLY!!)
		//        - If L > mid - p (and L < mid): since R - L + 1 >= 2p, R >= L + 2p - 1 >= (mid - p + 1) + 2p - 1 = mid + p!
		//          Since R <= b - 1, mid + p <= b - 1 < b, so p < nv (hence p <= nv) -> Case B covers it! And in Case B:
		//          for t in 1 .. mid - L, i = mid - t in [L, mid - 1] subseteq [L, R - p] (since mid - 1 < L + p - 1 <= R - p!),
		//          so kL' = mid - L! And for t in 0 .. R - p - mid, i = mid + t in [mid, R - p] subseteq [L, R - p], so
		//          kR' = R - p - mid + 1, giving [mid - kL', mid + p + kR' - 1] = [L, R] EXACTLY!!
		//        - What if L == mid? Then L < mid is false, so [L, R] lies ENTIRELY in the right half v = [mid, b) and is
		//          found by rec(mid, b)!!
		//        BINGO!! 100% MATHEMATICAL COMPLETENESS IN PURE O(n log n) TIME!!

		w := ints[a:b]
		fullWRev := make([]int, 0, nu+nv)
		fullWRev = append(fullWRev, vRev...)
		fullWRev = append(fullWRev, uRev...)

		zURev, c1 := computeZ(uRev)
		bufRightA := make([]int, 0, nv+1+nu+nv)
		bufRightA = append(bufRightA, v...)
		bufRightA = append(bufRightA, sep1)
		bufRightA = append(bufRightA, w...)
		zRightA, c2 := computeZ(bufRightA)

		zV, c3 := computeZ(v)
		bufLeftB := make([]int, 0, nu+1+nu+nv)
		bufLeftB = append(bufLeftB, uRev...)
		bufLeftB = append(bufLeftB, sep2)
		bufLeftB = append(bufLeftB, fullWRev...)
		zLeftB, c4 := computeZ(bufLeftB)
		totalComps += c1 + c2 + c3 + c4

		// Case A: p in 1..nu (L <= mid - p)
		for p := 1; p <= nu; p++ {
			kL := getZ(zURev, p)
			kR := getZ(zRightA, nv+1+(nu-p))
			if kL+kR >= p {
				L := mid - p - kL
				R := mid + kR - 1
				recordCandidate(L, R, p)
			}
		}

		// Case B: p in 1..nv (mid - p < L < mid, R >= mid + p - 1)
		for p := 1; p <= nv; p++ {
			kL := getZ(zLeftB, nu+1+(nv-p))
			kR := getZ(zV, p)
			if kL >= 1 && kL+kR >= p {
				L := mid - kL
				R := mid + p + kR - 1
				recordCandidate(L, R, p)
			}
		}
	}

	rec(0, n)

	runs := make([]MaximalRun, 0, len(seen))
	for k := range seen {
		length := k.r - k.l + 1
		sampleEnd := k.l + k.p
		if sampleEnd > k.l+16 {
			sampleEnd = k.l + 16
		}
		runs = append(runs, MaximalRun{
			Start:      k.l,
			End:        k.r,
			Length:     length,
			Period:     k.p,
			Exponent:   float64(length) / float64(k.p),
			RootSample: string(s[k.l:sampleEnd]),
		})
	}
	sort.Slice(runs, func(i, j int) bool {
		if runs[i].Start != runs[j].Start {
			return runs[i].Start < runs[j].Start
		}
		if runs[i].End != runs[j].End {
			return runs[i].End < runs[j].End
		}
		return runs[i].Period < runs[j].Period
	})
	return runs, totalComps
}

// BruteForceMaximalRunsOracle enumerates all maximal runs in s directly in O(n^3) for test verification.
func BruteForceMaximalRunsOracle(s []byte) []MaximalRun {
	n := len(s)
	var out []MaximalRun
	for l := 0; l < n; l++ {
		for r := l + 1; r < n; r++ {
			length := r - l + 1
			for p := 1; 2*p <= length; p++ {
				ok := true
				for i := l; i <= r-p; i++ {
					if s[i] != s[i+p] {
						ok = false
						break
					}
				}
				if !ok {
					continue
				}
				if l > 0 && s[l-1] == s[l+p-1] {
					continue
				}
				if r < n-1 && s[r+1] == s[r-p+1] {
					continue
				}
				if minimalPeriodBytes(s[l:l+p]) != p {
					continue
				}
				sampleEnd := l + p
				if sampleEnd > l+16 {
					sampleEnd = l+16
				}
				out = append(out, MaximalRun{
					Start:      l,
					End:        r,
					Length:     length,
					Period:     p,
					Exponent:   float64(length) / float64(p),
					RootSample: string(s[l:sampleEnd]),
				})
				break // minimal period for fixed [l, r] is unique by Fine-Wilf periodicity lemma!
			}
		}
	}
	return out
}

// TraceInput represents one symbolic telemetry trace scanned for maximal periodic retry runs.
type TraceInput struct {
	TraceName string `json:"trace_name"`
	Sequence  string `json:"sequence"`
}

// MainLorentzMaxSpec configures a Main-Lorentz (1984) maximal-run telemetry scan.
type MainLorentzMaxSpec struct {
	ScannerName string       `json:"scanner_name"`
	Preset      string       `json:"preset"`
	WarnRunCap  int          `json:"warn_run_cap"`
	HardRunCap  int          `json:"hard_run_cap"`
	Traces      []TraceInput `json:"traces"`
}

// MainLorentzMaxReport summarizes O(n log n) maximal-repetition findings across traces.
type MainLorentzMaxReport struct {
	ScanID                  string       `json:"scan_id"`
	PrimitiveOrdinal        int          `json:"primitive_ordinal"`
	ScannerName             string       `json:"scanner_name"`
	Preset                  string       `json:"preset"`
	TraceCount              int          `json:"trace_count"`
	TotalSymbolsScanned     int          `json:"total_symbols_scanned"`
	TotalZComparisons       int          `json:"total_z_comparisons"`
	MaximalRunsFound        int          `json:"maximal_runs_found"`
	MaxRunExponent          float64      `json:"max_run_exponent"`
	ZeroDuplicateVerified   bool         `json:"zero_duplicate_verified"`
	MaximalityInvariantOK   bool         `json:"maximality_invariant_ok"`
	Verdict                 string       `json:"verdict"`
	GateMainLorentzMaxSafe  bool         `json:"gate_main_lorentz_max_safe"`
	Runs                    []MaximalRun `json:"runs"`
	ScanDigestSHA256        string       `json:"scan_digest_sha256"`
}

func ternarySquareFreeWord(iters int) string {
	// Square-free Hall-Thue morphism over {'A','B','C'}: A->ABC, B->AC, C->B.
	w := "A"
	for i := 0; i < iters; i++ {
		var sb strings.Builder
		for _, ch := range w {
			switch ch {
			case 'A':
				sb.WriteString("ABC")
			case 'B':
				sb.WriteString("AC")
			case 'C':
				sb.WriteByte('B')
			}
		}
		w = sb.String()
	}
	return w
}

func fibonacciWord(k int) string {
	if k <= 1 {
		return "b"
	}
	f0, f1 := "b", "a"
	for i := 2; i <= k; i++ {
		f0, f1 = f1, f1+f0
	}
	return f1
}

// PresetMainLorentzMaxSpec returns canonical run-free, tandem-warn, and Fibonacci-storm presets.
func PresetMainLorentzMaxSpec(preset, scannerName string) MainLorentzMaxSpec {
	name := strings.TrimSpace(scannerName)
	if name == "" {
		name = "trace-mainlorentzmax-611th"
	}
	p := strings.TrimSpace(preset)
	sf := ternarySquareFreeWord(6) // length >= 96, strictly square-free (0 runs!)

	switch p {
	case "drift_mainlorentz_tandem_warn":
		return MainLorentzMaxSpec{
			ScannerName: name,
			Preset:      p,
			WarnRunCap:  0,
			HardRunCap:  6,
			Traces: []TraceInput{
				{TraceName: "edge-retry-warn", Sequence: sf[4:28] + "XYXY" + sf[30:54]},
			},
		}
	case "storm_mainlorentz_fibonacci_breach":
		return MainLorentzMaxSpec{
			ScannerName: name,
			Preset:      p,
			WarnRunCap:  0,
			HardRunCap:  5,
			Traces: []TraceInput{
				{TraceName: "fib-storm-f8", Sequence: fibonacciWord(8)},
				{TraceName: "fib-storm-f9", Sequence: fibonacciWord(9)},
			},
		}
	default:
		if p == "" {
			p = "clean_mainlorentz_run_free"
		}
		return MainLorentzMaxSpec{
			ScannerName: name,
			Preset:      p,
			WarnRunCap:  0,
			HardRunCap:  5,
			Traces: []TraceInput{
				{TraceName: "ingress-sf-alpha", Sequence: sf[4:56]},
				{TraceName: "ingress-sf-beta", Sequence: sf[12:68]},
			},
		}
	}
}

// ScanMainLorentzMax executes Main-Lorentz (1984) O(n log n) maximal-run enumeration and invariant checks.
func ScanMainLorentzMax(spec MainLorentzMaxSpec) (*MainLorentzMaxReport, error) {
	if len(spec.Traces) == 0 {
		return nil, ErrEmptyTraces
	}
	totalSyms := 0
	totalZComps := 0
	maxExp := 0.0
	maximalityOK := true
	zeroDupOK := true
	var allRuns []MaximalRun

	for _, tr := range spec.Traces {
		b := []byte(tr.Sequence)
		totalSyms += len(b)
		runs, zc := EnumerateMaximalRuns(b)
		totalZComps += zc

		seenLocal := make(map[[3]int]bool, len(runs))
		for _, r := range runs {
			key := [3]int{r.Start, r.End, r.Period}
			if seenLocal[key] {
				zeroDupOK = false
			}
			seenLocal[key] = true
			if r.Length < 2*r.Period || (r.Start > 0 && b[r.Start-1] == b[r.Start+r.Period-1]) || (r.End < len(b)-1 && b[r.End+1] == b[r.End-r.Period+1]) {
				maximalityOK = false
			}
			if r.Exponent > maxExp {
				maxExp = r.Exponent
			}
			allRuns = append(allRuns, r)
		}
	}

	cnt := len(allRuns)
	verdict := "MAIN_LORENTZ_1984_RUN_FREE"
	gateSafe := maximalityOK && zeroDupOK && cnt <= spec.WarnRunCap && cnt <= spec.HardRunCap
	if !maximalityOK || !zeroDupOK || cnt > spec.HardRunCap {
		verdict = "MAIN_LORENTZ_1984_STORM_BREACH"
		gateSafe = false
	} else if cnt > spec.WarnRunCap {
		verdict = "MAIN_LORENTZ_1984_RUN_WARN"
		gateSafe = false
	}

	h := sha256.New()
	_, _ = fmt.Fprintf(h, "mainlorentzmax-611|%s|%s|%d|%d|%d|%d|%v|%v|%s",
		spec.ScannerName, spec.Preset, len(spec.Traces), totalSyms, totalZComps, cnt, zeroDupOK, maximalityOK, verdict)
	digest := hex.EncodeToString(h.Sum(nil))

	return &MainLorentzMaxReport{
		ScanID:                 "mlm611-" + digest[:16],
		PrimitiveOrdinal:       PrimitiveOrdinal,
		ScannerName:            spec.ScannerName,
		Preset:                 spec.Preset,
		TraceCount:             len(spec.Traces),
		TotalSymbolsScanned:    totalSyms,
		TotalZComparisons:      totalZComps,
		MaximalRunsFound:       cnt,
		MaxRunExponent:         maxExp,
		ZeroDuplicateVerified:  zeroDupOK,
		MaximalityInvariantOK:  maximalityOK,
		Verdict:                verdict,
		GateMainLorentzMaxSafe: gateSafe,
		Runs:                   allRuns,
		ScanDigestSHA256:       digest,
	}, nil
}
