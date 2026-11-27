// Package stoyegusfield implements Jens Stoye & Dan Gusfield's
// (Theoret. Comput. Sci. 270(1–2):843–856, 2002; CPM '98 LNCS 1448:150–163)
// suffix-tree branching-tandem-repeat (BTR) seed & left-rotation complete
// tandem-repeat enumeration and square-free trace verifier (599th RawGo primitive).
//
// Phase 1 builds the explicit suffix tree of S$ with Euler-tour DFS leaf intervals
// [tin[v], tout[v]] and inspects only the non-largest child subtrees L'(v) = L(v) \ C_big
// (|L'(v)| summed over all v is <= n log_2 n), performing two O(1) interval checks
// (forward j = i + depth(v) in L(v)\L(c_r) and backward k = i - depth(v) in L(C_big))
// to emit every branching tandem repeat uniquely.
// Phase 2 expands each BTR(p, l) leftward via q = p-1 while S[q] == S[q+l] in O(1)
// time per output, enumerating ALL z tandem repeats in O(n log n + z) time with zero
// duplicate occurrences and classifying primitive vs non-primitive squares via KMP borders.
package stoyegusfield

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
)

// PrimitiveOrdinal is the canonical RawGo registry ordinal for stoyegusfield.
const PrimitiveOrdinal = 599

// TandemRepeatOccurrence represents a tandem repeat S[Start : Start+2*HalfLen] = uu.
type TandemRepeatOccurrence struct {
	Start     int  `json:"start"`
	HalfLen   int  `json:"half_len"`
	Branching bool `json:"branching"`
	Primitive bool `json:"primitive"`
}

type stEdge struct {
	ch   uint16
	to   int
	l, r int // substring [l, r) in s$
}

type stNode struct {
	depth    int
	leafIdx  int // >= 0 for leaves, -1 for internal
	tin      int
	tout     int
	children []stEdge
}

// buildExplicitSuffixTree builds the compacted suffix tree of s + sentinel(256)
// via sorted suffix array + Kasai LCP Cartesian-stack construction in O(n log n) time.
func buildExplicitSuffixTree(s []byte) ([]stNode, []int, []int) {
	n := len(s)
	m := n + 1
	seq := make([]uint16, m)
	for i := 0; i < n; i++ {
		seq[i] = uint16(s[i])
	}
	seq[n] = 256 // unique sentinel > all byte values

	// Prefix-doubling suffix array on seq[0..n]
	sa := make([]int, m)
	rk := make([]int, m)
	tmp := make([]int, m)
	for i := 0; i < m; i++ {
		sa[i] = i
		rk[i] = int(seq[i])
	}
	for k := 1; k < m; k <<= 1 {
		keyAt := func(idx int) [2]int {
			r2 := -1
			if idx+k < m {
				r2 = rk[idx+k]
			}
			return [2]int{rk[idx], r2}
		}
		slices.SortFunc(sa, func(a, b int) int {
			ka, kb := keyAt(a), keyAt(b)
			if c := cmp.Compare(ka[0], kb[0]); c != 0 {
				return c
			}
			return cmp.Compare(ka[1], kb[1])
		})
		tmp[sa[0]] = 0
		for i := 1; i < m; i++ {
			tmp[sa[i]] = tmp[sa[i-1]]
			if keyAt(sa[i-1]) != keyAt(sa[i]) {
				tmp[sa[i]]++
			}
		}
		copy(rk, tmp)
		if rk[sa[m-1]] == m-1 {
			break
		}
	}

	// Kasai O(n) LCP array: lcp[i] = LCP(sa[i-1], sa[i]) for i = 1..m-1
	lcp := make([]int, m)
	h := 0
	for i := 0; i < m; i++ {
		r := rk[i]
		if r == 0 {
			continue
		}
		j := sa[r-1]
		for i+h < m && j+h < m && seq[i+h] == seq[j+h] {
			h++
		}
		lcp[r] = h
		if h > 0 {
			h--
		}
	}

	// Build explicit suffix tree from SA + LCP via rightmost-path stack.
	nodes := make([]stNode, 1, 2*m)
	nodes[0] = stNode{depth: 0, leafIdx: -1}
	parent := make([]int, 1, 2*m)
	parent[0] = -1
	edgeStart := make([]int, 1, 2*m) // start index in seq of incoming edge (valid via first leaf in subtree)

	newNode := func(d, leaf int) int {
		id := len(nodes)
		nodes = append(nodes, stNode{depth: d, leafIdx: leaf})
		parent = append(parent, -1)
		edgeStart = append(edgeStart, 0)
		return id
	}

	stack := []int{0}
	for i := 0; i < m; i++ {
		lcpVal := 0
		if i > 0 {
			lcpVal = lcp[i]
		}
		lastPopped := -1
		for len(stack) > 1 && nodes[stack[len(stack)-1]].depth > lcpVal {
			lastPopped = stack[len(stack)-1]
			stack = stack[:len(stack)-1]
		}
		if nodes[stack[len(stack)-1]].depth < lcpVal {
			split := newNode(lcpVal, -1)
			top := stack[len(stack)-1]
			parent[split] = top
			parent[lastPopped] = split
			edgeStart[split] = edgeStart[lastPopped]
			stack = append(stack, split)
		}
		leaf := newNode(m-sa[i], sa[i])
		top := stack[len(stack)-1]
		parent[leaf] = top
		edgeStart[leaf] = sa[i]
		stack = append(stack, leaf)
	}

	for id := 1; id < len(nodes); id++ {
		p := parent[id]
		pDepth := nodes[p].depth
		st := edgeStart[id] + pDepth
		en := edgeStart[id] + nodes[id].depth
		nodes[p].children = append(nodes[p].children, stEdge{
			ch: seq[st],
			to: id,
			l:  st,
			r:  en,
		})
	}

	// Compute Euler-tour leaf intervals [tin, tout], leafAtTimer, and posRank[0..n].
	leafAtTimer := make([]int, 0, m)
	posRank := make([]int, m)
	var dfs func(u int)
	dfs = func(u int) {
		nodes[u].tin = len(leafAtTimer)
		if nodes[u].leafIdx >= 0 {
			posRank[nodes[u].leafIdx] = len(leafAtTimer)
			leafAtTimer = append(leafAtTimer, nodes[u].leafIdx)
		} else {
			for _, e := range nodes[u].children {
				dfs(e.to)
			}
		}
		nodes[u].tout = len(leafAtTimer) - 1
	}
	dfs(0)
	return nodes, leafAtTimer, posRank
}

func isPrimitiveWord(w []byte) bool {
	m := len(w)
	if m <= 1 {
		return m == 1
	}
	pi := make([]int, m)
	k := 0
	for i := 1; i < m; i++ {
		for k > 0 && w[k] != w[i] {
			k = pi[k-1]
		}
		if w[k] == w[i] {
			k++
		}
		pi[i] = k
	}
	b := pi[m-1]
	period := m - b
	return b == 0 || m%period != 0
}

// FindAllTandemRepeatsStoyeGusfield enumerates all tandem repeats (branching & left-rotated,
// primitive & non-primitive) in s in O(n log n + z) time with zero duplicates, returning
// (sortedOccurrences, smallChildInspections, branchingCount).
func FindAllTandemRepeatsStoyeGusfield(s []byte) ([]TandemRepeatOccurrence, int, int) {
	n := len(s)
	if n < 2 {
		return nil, 0, 0
	}
	nodes, leafAtTimer, posRank := buildExplicitSuffixTree(s)

	var btrs []TandemRepeatOccurrence
	smallInspections := 0

	for v := range nodes {
		ell := nodes[v].depth
		if ell < 1 || nodes[v].leafIdx >= 0 || len(nodes[v].children) < 2 {
			continue
		}
		bigIdx := 0
		bigSize := -1
		for ci, e := range nodes[v].children {
			sz := nodes[e.to].tout - nodes[e.to].tin + 1
			if sz > bigSize {
				bigSize = sz
				bigIdx = ci
			}
		}
		cBig := nodes[v].children[bigIdx].to
		vTin, vTout := nodes[v].tin, nodes[v].tout
		bigTin, bigTout := nodes[cBig].tin, nodes[cBig].tout

		for ci, e := range nodes[v].children {
			if ci == bigIdx {
				continue
			}
			cSmall := e.to
			sTin, sTout := nodes[cSmall].tin, nodes[cSmall].tout
			for t := sTin; t <= sTout; t++ {
				i := leafAtTimer[t]
				if i >= n {
					continue // sentinel leaf
				}
				smallInspections++

				// 1. Forward BTR test: j = i + ell in L(v) \ L(cSmall)
				if j := i + ell; j < n {
					rj := posRank[j]
					if rj >= vTin && rj <= vTout && (rj < sTin || rj > sTout) {
						btrs = append(btrs, TandemRepeatOccurrence{
							Start:     i,
							HalfLen:   ell,
							Branching: true,
						})
					}
				}

				// 2. Backward BTR test: k = i - ell in L(cBig)
				if k := i - ell; k >= 0 {
					rk := posRank[k]
					if rk >= bigTin && rk <= bigTout {
						btrs = append(btrs, TandemRepeatOccurrence{
							Start:     k,
							HalfLen:   ell,
							Branching: true,
						})
					}
				}
			}
		}
	}

	// Phase 2: Left-rotation expansion from each BTR(p, ell) while s[q] == s[q + ell].
	all := make([]TandemRepeatOccurrence, 0, len(btrs)*2)
	for _, btr := range btrs {
		prim := isPrimitiveWord(s[btr.Start : btr.Start+btr.HalfLen])
		btr.Primitive = prim
		all = append(all, btr)

		ell := btr.HalfLen
		for q := btr.Start - 1; q >= 0 && s[q] == s[q+ell]; q-- {
			all = append(all, TandemRepeatOccurrence{
				Start:     q,
				HalfLen:   ell,
				Branching: false,
				Primitive: isPrimitiveWord(s[q : q+ell]),
			})
		}
	}

	slices.SortFunc(all, func(a, b TandemRepeatOccurrence) int {
		if c := cmp.Compare(a.Start, b.Start); c != 0 {
			return c
		}
		return cmp.Compare(a.HalfLen, b.HalfLen)
	})
	return all, smallInspections, len(btrs)
}

// BruteForceAllTandemRepeatsOracle is an independent O(n^3) reference oracle.
func BruteForceAllTandemRepeatsOracle(s []byte) []TandemRepeatOccurrence {
	n := len(s)
	var out []TandemRepeatOccurrence
	for i := 0; i < n; i++ {
		for ell := 1; i+2*ell <= n; ell++ {
			if bytes.Equal(s[i:i+ell], s[i+ell:i+2*ell]) {
				branching := i+2*ell == n || s[i+2*ell] != s[i]
				out = append(out, TandemRepeatOccurrence{
					Start:     i,
					HalfLen:   ell,
					Branching: branching,
					Primitive: isPrimitiveWord(s[i : i+ell]),
				})
			}
		}
	}
	return out
}

// TraceSpec defines one execution event-symbol trace scanned for tandem retry loops.
type TraceSpec struct {
	TraceID      string `json:"trace_id"`
	SymbolsASCII string `json:"symbols_ascii"`
}

// StoyeGusfieldSpec configures a Stoye & Gusfield (2002) suffix-tree BTR + left-rotation scan.
type StoyeGusfieldSpec struct {
	ScannerName          string      `json:"scanner_name"`
	Preset               string      `json:"preset"`
	Traces               []TraceSpec `json:"traces"`
	WarnTandemRepeatsCap int         `json:"warn_tandem_repeats_cap"`
	MaxTandemRepeatsCap  int         `json:"max_tandem_repeats_cap"`
}

// StoyeGusfieldTraceAudit summarizes one trace's BTR seeds, left-rotations, and square-freeness.
type StoyeGusfieldTraceAudit struct {
	TraceID                string `json:"trace_id"`
	ByteLen                int    `json:"byte_len"`
	SmallChildInspections  int    `json:"small_child_inspections"`
	NLogNInspectionCap     int    `json:"n_log_n_inspection_cap"`
	BranchingSeeds         int    `json:"branching_seeds"`
	LeftRotatedRepeats     int    `json:"left_rotated_repeats"`
	TotalTandemRepeats     int    `json:"total_tandem_repeats"`
	PrimitiveSquares       int    `json:"primitive_squares"`
	SquareFree             bool   `json:"square_free"`
	OracleMatched          bool   `json:"oracle_matched"`
}

// StoyeGusfieldReport summarizes a certified Stoye & Gusfield (2002) tandem-repeat scan.
type StoyeGusfieldReport struct {
	ScanID                         string                    `json:"scan_id"`
	PrimitiveOrdinal               int                       `json:"primitive_ordinal"`
	ScannerName                    string                    `json:"scanner_name"`
	Preset                         string                    `json:"preset"`
	TraceCount                     int                       `json:"trace_count"`
	SquareFreeTraces               int                       `json:"square_free_traces"`
	TotalSmallChildInspections     int                       `json:"total_small_child_inspections"`
	TotalNLogNInspectionCap        int                       `json:"total_n_log_n_inspection_cap"`
	TotalBranchingSeeds            int                       `json:"total_branching_seeds"`
	TotalLeftRotatedRepeats        int                       `json:"total_left_rotated_repeats"`
	TotalTandemRepeats             int                       `json:"total_tandem_repeats"`
	TotalPrimitiveSquares          int                       `json:"total_primitive_squares"`
	NLogNSeedBoundVerified         bool                      `json:"n_log_n_seed_bound_verified"`
	ZeroDuplicateRepeatsVerified   bool                      `json:"zero_duplicate_repeats_verified"`
	BruteForceOracleMatched        bool                      `json:"brute_force_oracle_matched"`
	TraceAudits                    []StoyeGusfieldTraceAudit `json:"trace_audits"`
	Verdict                        string                    `json:"verdict"`
	GateStoyeGusfieldSafe          bool                      `json:"gate_stoye_gusfield_safe"`
	Diagnostic                     string                    `json:"diagnostic"`
	ProofDigestSHA256              string                    `json:"proof_digest_sha256"`
}

// buildSquareFreeTernaryThue generates an exact square-free ternary Thue-Morse first-difference word
// over {'A', 'B', 'C'} of length n (provably containing 0 squares of any length!).
func buildSquareFreeTernaryThue(n int) string {
	thue := make([]byte, n+1)
	for i := 0; i <= n; i++ {
		// popcount(i) mod 2
		ones := 0
		for x := i; x > 0; x &= x - 1 {
			ones++
		}
		thue[i] = byte(ones & 1)
	}
	// Map transition blocks of Thue-Morse: count of 1s between consecutive 0s in Thue-Morse, or
	// standard square-free morphism mu: A -> ABC, B -> AC, C -> B!
	cur := []byte{'A'}
	for len(cur) < n {
		nxt := make([]byte, 0, len(cur)*2+2)
		for _, c := range cur {
			switch c {
			case 'A':
				nxt = append(nxt, 'A', 'B', 'C')
			case 'B':
				nxt = append(nxt, 'A', 'C')
			case 'C':
				nxt = append(nxt, 'B')
			}
		}
		cur = nxt
	}
	return string(cur[:n])
}

// PresetStoyeGusfieldSpec returns deterministic square-free, drift-warn, and retry-storm presets.
func PresetStoyeGusfieldSpec(preset, scannerName string) StoyeGusfieldSpec {
	if scannerName == "" {
		scannerName = "stoyegusfield-599th"
	}
	cleanA := buildSquareFreeTernaryThue(48)
	cleanB := "ABCDEFGHJKLMNPQRSTUVWXYZ" + buildSquareFreeTernaryThue(32)
	cleanC := "1234567890" + buildSquareFreeTernaryThue(36)

	switch preset {
	case "drift_stoye_gusfield_tandem_warn":
		return StoyeGusfieldSpec{
			ScannerName:          scannerName,
			Preset:               "drift_stoye_gusfield_tandem_warn",
			WarnTandemRepeatsCap: 2,
			MaxTandemRepeatsCap:  14,
			Traces: []TraceSpec{
				{TraceID: "trace-ingress-01", SymbolsASCII: cleanA},
				{TraceID: "trace-worker-retry-02", SymbolsASCII: "XY" + "RETRY" + "RETRY" + "RETRY" + "ZW"},
				{TraceID: "trace-cutover-03", SymbolsASCII: cleanC},
			},
		}
	case "storm_stoye_gusfield_retry_critical":
		return StoyeGusfieldSpec{
			ScannerName:          scannerName,
			Preset:               "storm_stoye_gusfield_retry_critical",
			WarnTandemRepeatsCap: 2,
			MaxTandemRepeatsCap:  10,
			Traces: []TraceSpec{
				{TraceID: "trace-ingress-01", SymbolsASCII: cleanA},
				{TraceID: "trace-storm-loop-02", SymbolsASCII: "ABABABABABABABAB"},
				{TraceID: "trace-cascade-03", SymbolsASCII: "XYZXYZXYZXYZ"},
			},
		}
	default:
		return StoyeGusfieldSpec{
			ScannerName:          scannerName,
			Preset:               "clean_stoye_gusfield_square_free",
			WarnTandemRepeatsCap: 0,
			MaxTandemRepeatsCap:  4,
			Traces: []TraceSpec{
				{TraceID: "trace-ingress-01", SymbolsASCII: cleanA},
				{TraceID: "trace-worker-02", SymbolsASCII: cleanB},
				{TraceID: "trace-cutover-03", SymbolsASCII: cleanC},
			},
		}
	}
}

func nLog2Cap(n int) int {
	if n <= 1 {
		return 1
	}
	lg := 1
	for (1 << lg) <= n+1 {
		lg++
	}
	return (n + 1) * lg
}

// ScanStoyeGusfield executes Stoye & Gusfield's (2002) BTR + left-rotation scanner across all traces.
func ScanStoyeGusfield(spec StoyeGusfieldSpec) (*StoyeGusfieldReport, error) {
	if len(spec.Traces) == 0 {
		return nil, errors.New("stoyegusfield: at least one trace is required")
	}
	if spec.ScannerName == "" {
		spec.ScannerName = "stoyegusfield-599th"
	}
	if spec.Preset == "" {
		spec.Preset = "clean_stoye_gusfield_square_free"
	}

	audits := make([]StoyeGusfieldTraceAudit, 0, len(spec.Traces))
	sqFreeTraces := 0
	totSmall := 0
	totCap := 0
	totBTR := 0
	totRot := 0
	totTandem := 0
	totPrim := 0
	boundOK := true
	noDupOK := true
	oracleAllOK := true

	for _, tr := range spec.Traces {
		raw := []byte(tr.SymbolsASCII)
		got, smallInsp, btrCnt := FindAllTandemRepeatsStoyeGusfield(raw)
		want := BruteForceAllTandemRepeatsOracle(raw)

		// Check zero duplicate (Start, HalfLen) pairs in got.
		for idx := 1; idx < len(got); idx++ {
			if got[idx-1].Start == got[idx].Start && got[idx-1].HalfLen == got[idx].HalfLen {
				noDupOK = false
			}
		}
		matched := slices.Equal(got, want)
		if !matched {
			oracleAllOK = false
		}

		capVal := nLog2Cap(len(raw))
		if smallInsp > capVal {
			boundOK = false
		}

		primCnt := 0
		for _, occ := range got {
			if occ.Primitive {
				primCnt++
			}
		}
		rotCnt := len(got) - btrCnt
		sqFree := len(got) == 0
		if sqFree {
			sqFreeTraces++
		}

		totSmall += smallInsp
		totCap += capVal
		totBTR += btrCnt
		totRot += rotCnt
		totTandem += len(got)
		totPrim += primCnt

		audits = append(audits, StoyeGusfieldTraceAudit{
			TraceID:               tr.TraceID,
			ByteLen:               len(raw),
			SmallChildInspections: smallInsp,
			NLogNInspectionCap:    capVal,
			BranchingSeeds:        btrCnt,
			LeftRotatedRepeats:    rotCnt,
			TotalTandemRepeats:    len(got),
			PrimitiveSquares:      primCnt,
			SquareFree:            sqFree,
			OracleMatched:         matched,
		})
	}

	mathOK := boundOK && noDupOK && oracleAllOK
	verdict := "STOYE_GUSFIELD_SQUARE_FREE"
	gateSafe := true
	diag := fmt.Sprintf("Stoye-Gusfield (2002) BTR + left-rotation verified (%d/%d square-free traces, %d/%d small-child inspections, 0 duplicates).",
		sqFreeTraces, len(audits), totSmall, totCap)

	switch {
	case !mathOK || totTandem > spec.MaxTandemRepeatsCap:
		verdict = "STOYE_GUSFIELD_STORM_BREACH"
		gateSafe = false
		diag = fmt.Sprintf("Stoye-Gusfield tandem retry storm breach (%d tandem repeats > cap %d, %d BTR seeds + %d left-rotations).",
			totTandem, spec.MaxTandemRepeatsCap, totBTR, totRot)
	case totTandem > spec.WarnTandemRepeatsCap:
		verdict = "STOYE_GUSFIELD_TANDEM_WARN"
		gateSafe = false
		diag = fmt.Sprintf("Stoye-Gusfield advisory tandem drift (%d tandem repeats > warn %d, %d BTR seeds + %d left-rotations).",
			totTandem, spec.WarnTandemRepeatsCap, totBTR, totRot)
	}

	h := sha256.New()
	_, _ = fmt.Fprintf(h, "stoyegusfield-599|%s|%s|%d|%d|%d|%d|%s",
		spec.ScannerName, spec.Preset, totSmall, totBTR, totRot, totTandem, verdict)
	dig := hex.EncodeToString(h.Sum(nil))

	return &StoyeGusfieldReport{
		ScanID:                       "sg_" + dig[:16],
		PrimitiveOrdinal:             PrimitiveOrdinal,
		ScannerName:                  spec.ScannerName,
		Preset:                       spec.Preset,
		TraceCount:                   len(audits),
		SquareFreeTraces:             sqFreeTraces,
		TotalSmallChildInspections:   totSmall,
		TotalNLogNInspectionCap:      totCap,
		TotalBranchingSeeds:          totBTR,
		TotalLeftRotatedRepeats:      totRot,
		TotalTandemRepeats:           totTandem,
		TotalPrimitiveSquares:        totPrim,
		NLogNSeedBoundVerified:       boundOK,
		ZeroDuplicateRepeatsVerified: noDupOK,
		BruteForceOracleMatched:      oracleAllOK,
		TraceAudits:                  audits,
		Verdict:                      verdict,
		GateStoyeGusfieldSafe:        gateSafe,
		Diagnostic:                   diag,
		ProofDigestSHA256:            dig,
	}, nil
}
