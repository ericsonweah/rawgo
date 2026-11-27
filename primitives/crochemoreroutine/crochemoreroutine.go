// Package crochemoreroutine implements Maxime Crochemore's (Inform. Process. Lett.
// 12(5):244-250, 1981, "An optimal algorithm for computing the repetitions in a word")
// Iterative Equivalence-Class Partition Refinement ("Smaller-Half Trick" + difference
// buckets) O(n log n) Complete Primitive Tandem-Square Enumerator.
//
// PrimitiveOrdinal = 607 (Wave 96). Zero external or sibling RawGo dependencies.
package crochemoreroutine

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
)

const (
	PrimitiveOrdinal = 607
	AlgorithmName    = "crochemore-equivalence-partition-refinement-1981"
)

// PrimitiveSquare records an exact primitive tandem square S[Offset : Offset+2*Period] = u*u.
type PrimitiveSquare struct {
	StreamIndex int    `json:"stream_index"`
	Offset      int    `json:"offset"`
	Period      int    `json:"period"`
	Length      int    `json:"length"`
	Root        string `json:"root"`
}

type adjPair struct {
	u int
	w int
}

// FindAllPrimitiveSquares enumerates every positioned primitive square in s in O(n log n)
// time via Crochemore's (1981) smaller-half equivalence-class refinement and difference buckets,
// returning zero duplicates.
func FindAllPrimitiveSquares(s string) (squares []PrimitiveSquare, refinementMoves int) {
	n := len(s)
	if n < 2 {
		return nil, 0
	}
	maxP := n / 2

	head := make([]int, 0, 2*n+4)
	tail := make([]int, 0, 2*n+4)
	size := make([]int, 0, 2*n+4)
	prev := make([]int, n)
	next := make([]int, n)
	classOf := make([]int, n)
	active := make([]bool, n)
	for i := 0; i < n; i++ {
		prev[i] = -1
		next[i] = -1
		classOf[i] = -1
		active[i] = true
	}

	newClass := func() int {
		id := len(head)
		head = append(head, -1)
		tail = append(tail, -1)
		size = append(size, 0)
		return id
	}

	diffBuckets := make([][]adjPair, maxP+1)
	pushDiff := func(u, w int) {
		if u >= 0 && w > u {
			if d := w - u; d <= maxP {
				diffBuckets[d] = append(diffBuckets[d], adjPair{u: u, w: w})
			}
		}
	}

	appendToClass := func(cid, idx int) {
		prev[idx] = tail[cid]
		next[idx] = -1
		if tail[cid] >= 0 {
			next[tail[cid]] = idx
			pushDiff(tail[cid], idx)
		} else {
			head[cid] = idx
		}
		tail[cid] = idx
		size[cid]++
		classOf[idx] = cid
	}

	removeFromClass := func(idx int) {
		cid := classOf[idx]
		if cid < 0 {
			return
		}
		u := prev[idx]
		w := next[idx]
		if u >= 0 {
			next[u] = w
		} else {
			head[cid] = w
		}
		if w >= 0 {
			prev[w] = u
		} else {
			tail[cid] = u
		}
		prev[idx] = -1
		next[idx] = -1
		size[cid]--
		classOf[idx] = -1
		pushDiff(u, w)
	}

	// Build initial partition E_1 by single byte S[i] in ascending index order 0..n-1.
	var byteClass [256]int
	for c := range byteClass {
		byteClass[c] = -1
	}
	var initClasses []int
	for i := 0; i < n; i++ {
		b := s[i]
		cid := byteClass[b]
		if cid < 0 {
			cid = newClass()
			byteClass[b] = cid
			initClasses = append(initClasses, cid)
		}
		appendToClass(cid, i)
	}

	// From E_0 = {0..n-1} -> E_1, every class except the single largest is an initial small splitter!
	largestInit := -1
	for _, cid := range initClasses {
		if largestInit < 0 || size[cid] > size[largestInit] {
			largestInit = cid
		}
	}
	smallClasses := make([]int, 0, len(initClasses))
	for _, cid := range initClasses {
		if cid != largestInit {
			smallClasses = append(smallClasses, cid)
		}
	}

	splitChildFor := make([]int, 2*n+8)
	for i := range splitChildFor {
		splitChildFor[i] = -1
	}
	ensureSplitBuf := func(minLen int) {
		for len(splitChildFor) < minLen {
			splitChildFor = append(splitChildFor, -1)
		}
	}

	emitted := make(map[[2]int]struct{})

	for p := 1; p <= maxP; p++ {
		// 1. Report all consecutive pairs in any class of E_p with difference == p!
		//    By Crochemore's (1981) Lemma, consecutive occurrences in E_p at distance p
		//    correspond 1-to-1 with PRIMITIVE tandem squares of period p!
		for _, pair := range diffBuckets[p] {
			u, w := pair.u, pair.w
			if active[u] && active[w] && classOf[u] >= 0 && classOf[u] == classOf[w] && next[u] == w {
				key := [2]int{u, p}
				if _, dup := emitted[key]; !dup {
					emitted[key] = struct{}{}
					squares = append(squares, PrimitiveSquare{
						Offset: u,
						Period: p,
						Length: 2 * p,
						Root:   s[u : u+p],
					})
				}
			}
		}
		diffBuckets[p] = nil
		if p == maxP {
			break
		}

		// 2. Snapshot current small splitter classes from E_p BEFORE retiring index n - p
		//    so j = n - p still splits i = n - p - 1 cleanly!
		splitterSlices := make([][]int, len(smallClasses))
		for k, sc := range smallClasses {
			elems := make([]int, 0, size[sc])
			for cur := head[sc]; cur >= 0; cur = next[cur] {
				elems = append(elems, cur)
			}
			splitterSlices[k] = elems
		}

		// 3. Retire position r = n - p (cannot start a factor of length p + 1).
		retireIdx := n - p
		active[retireIdx] = false
		removeFromClass(retireIdx)

		// 4. Refine E_p -> E_{p+1} using only the small splitter classes (O(n log n) total moves!).
		var touchedParents []int
		parentChildren := make(map[int][]int)

		for _, sElems := range splitterSlices {
			var splitParentsThisPass []int
			for _, j := range sElems {
				i := j - 1
				if i < 0 || !active[i] {
					continue
				}
				oldCid := classOf[i]
				if oldCid < 0 {
					continue
				}
				ensureSplitBuf(oldCid + 1)
				newCid := splitChildFor[oldCid]
				if newCid < 0 {
					newCid = newClass()
					ensureSplitBuf(newCid + 1)
					splitChildFor[oldCid] = newCid
					splitParentsThisPass = append(splitParentsThisPass, oldCid)
					if _, seen := parentChildren[oldCid]; !seen {
						touchedParents = append(touchedParents, oldCid)
					}
					parentChildren[oldCid] = append(parentChildren[oldCid], newCid)
				}
				// Since j iterates in strictly ascending order, i = j - 1 is strictly ascending,
				// so appending i to newCid preserves sorted ascending order in O(1)!
				removeFromClass(i)
				appendToClass(newCid, i)
				refinementMoves++
			}
			for _, pc := range splitParentsThisPass {
				splitChildFor[pc] = -1
			}
		}

		// 5. Collect next step's smallClasses: for every parent class C that split into >=2 non-empty
		//    classes (including remaining elements in C if size[C] > 0), keep the largest out and
		//    enqueue all others!
		smallClasses = smallClasses[:0]
		for _, pc := range touchedParents {
			cands := make([]int, 0, len(parentChildren[pc])+1)
			if size[pc] > 0 {
				cands = append(cands, pc)
			}
			for _, ch := range parentChildren[pc] {
				if size[ch] > 0 {
					cands = append(cands, ch)
				}
			}
			if len(cands) < 2 {
				continue
			}
			best := cands[0]
			for _, c := range cands[1:] {
				if size[c] > size[best] {
					best = c
				}
			}
			for _, c := range cands {
				if c != best {
					smallClasses = append(smallClasses, c)
				}
			}
		}
	}

	sort.Slice(squares, func(i, j int) bool {
		if squares[i].Offset != squares[j].Offset {
			return squares[i].Offset < squares[j].Offset
		}
		return squares[i].Period < squares[j].Period
	})
	return squares, refinementMoves
}

// CrochemoreRoutineSpec configures a multi-trace primitive-square periodicity scan.
type CrochemoreRoutineSpec struct {
	ScannerName          string   `json:"scanner_name"`
	Traces               []string `json:"traces"`
	WarnSquaresThreshold int      `json:"warn_squares_threshold"`
	HardSquaresThreshold int      `json:"hard_squares_threshold"`
}

// CrochemoreRoutineReport certifies Crochemore (1981) partition-refinement square detection.
type CrochemoreRoutineReport struct {
	ScanID                     string            `json:"scan_id"`
	ScannerName                string            `json:"scanner_name"`
	PrimitiveOrdinal           int               `json:"primitive_ordinal"`
	Algorithm                  string            `json:"algorithm"`
	TraceCount                 int               `json:"trace_count"`
	TotalSymbolsScanned        int               `json:"total_symbols_scanned"`
	TotalRefinementMoves       int               `json:"total_refinement_moves"`
	PrimitiveSquaresFound      int               `json:"primitive_squares_found"`
	MaxSquarePeriod            int               `json:"max_square_period"`
	WarnSquaresThreshold       int               `json:"warn_squares_threshold"`
	HardSquaresThreshold       int               `json:"hard_squares_threshold"`
	ZeroDuplicateVerified      bool              `json:"zero_duplicate_verified"`
	PrimitivityInvariantOK     bool              `json:"primitivity_invariant_ok"`
	GateCrochemoreRoutineSafe  bool              `json:"gate_crochemore_routine_safe"`
	Verdict                    string            `json:"verdict"`
	Squares                    []PrimitiveSquare `json:"squares,omitempty"`
	ScanDigestSHA256           string            `json:"scan_digest_sha256"`
}

func isPrimitiveWord(w string) bool {
	m := len(w)
	if m == 0 {
		return false
	}
	for d := 1; d <= m/2; d++ {
		if m%d != 0 {
			continue
		}
		periodic := true
		for i := d; i < m; i++ {
			if w[i] != w[i-d] {
				periodic = false
				break
			}
		}
		if periodic {
			return false
		}
	}
	return true
}

// PresetCrochemoreRoutineSpec returns canonical square-free, tandem-warn, and retry-storm presets.
func PresetCrochemoreRoutineSpec(preset, scannerName string) CrochemoreRoutineSpec {
	if scannerName == "" {
		scannerName = "trace-crochemore-607th"
	}
	// Ternary Thue-Morse (Arshon/Leech square-free morphism on {'A','B','C'}):
	// A -> ABC, B -> AC, C -> B produces provably square-free words!
	word := "A"
	for step := 0; step < 6; step++ {
		var next []byte
		for i := 0; i < len(word); i++ {
			switch word[i] {
			case 'A':
				next = append(next, 'A', 'B', 'C')
			case 'B':
				next = append(next, 'A', 'C')
			case 'C':
				next = append(next, 'B')
			}
		}
		word = string(next)
	}
	traces := []string{word[:48], word[12:64]}
	switch preset {
	case "drift_crochemore_tandem_warn":
		traces = []string{word[:24] + "XYZWXYZW" + word[24:44]}
	case "storm_crochemore_retry_breach":
		traces = []string{"abaababaabaababaababa", "011010011001011010010110"}
	}
	return CrochemoreRoutineSpec{
		ScannerName:          scannerName,
		Traces:               traces,
		WarnSquaresThreshold: 1,
		HardSquaresThreshold: 6,
	}
}

// ScanCrochemoreRoutine runs Crochemore's (1981) O(n log n) equivalence-class partition refinement
// across all traces and verifies primitivity and uniqueness on every reported square.
func ScanCrochemoreRoutine(spec CrochemoreRoutineSpec) (*CrochemoreRoutineReport, error) {
	name := spec.ScannerName
	if name == "" {
		name = "trace-crochemore-607th"
	}
	warnThr := spec.WarnSquaresThreshold
	if warnThr <= 0 {
		warnThr = 1
	}
	hardThr := spec.HardSquaresThreshold
	if hardThr <= 0 {
		hardThr = 6
	}

	var all []PrimitiveSquare
	totalSyms := 0
	totalMoves := 0
	maxPer := 0
	primOK := true
	dupOK := true

	for idx, tr := range spec.Traces {
		totalSyms += len(tr)
		sqs, moves := FindAllPrimitiveSquares(tr)
		totalMoves += moves
		seen := make(map[[2]int]bool, len(sqs))
		for _, sq := range sqs {
			sq.StreamIndex = idx
			if seen[[2]int{sq.Offset, sq.Period}] {
				dupOK = false
			}
			seen[[2]int{sq.Offset, sq.Period}] = true
			if sq.Offset+2*sq.Period > len(tr) || tr[sq.Offset:sq.Offset+sq.Period] != tr[sq.Offset+sq.Period:sq.Offset+2*sq.Period] || !isPrimitiveWord(sq.Root) {
				primOK = false
			}
			if sq.Period > maxPer {
				maxPer = sq.Period
			}
			all = append(all, sq)
		}
	}

	cnt := len(all)
	verdict := "CROCHEMORE_1981_SQUARE_FREE"
	safe := primOK && dupOK && cnt < warnThr
	if !primOK || !dupOK || cnt >= hardThr {
		verdict = "CROCHEMORE_1981_STORM_BREACH"
		safe = false
	} else if cnt >= warnThr {
		verdict = "CROCHEMORE_1981_TANDEM_WARN"
		safe = false
	}

	h := sha256.New()
	_, _ = fmt.Fprintf(h, "%s|%d|%d|%d|%d|%d|%t|%t|%s",
		name, PrimitiveOrdinal, len(spec.Traces), totalSyms, totalMoves, cnt, primOK, dupOK, verdict)
	digest := hex.EncodeToString(h.Sum(nil))

	return &CrochemoreRoutineReport{
		ScanID:                    "cmr_" + digest[:16],
		ScannerName:               name,
		PrimitiveOrdinal:          PrimitiveOrdinal,
		Algorithm:                 AlgorithmName,
		TraceCount:                len(spec.Traces),
		TotalSymbolsScanned:       totalSyms,
		TotalRefinementMoves:      totalMoves,
		PrimitiveSquaresFound:     cnt,
		MaxSquarePeriod:           maxPer,
		WarnSquaresThreshold:      warnThr,
		HardSquaresThreshold:      hardThr,
		ZeroDuplicateVerified:     dupOK,
		PrimitivityInvariantOK:    primOK,
		GateCrochemoreRoutineSafe: safe,
		Verdict:                   verdict,
		Squares:                   all,
		ScanDigestSHA256:          digest,
	}, nil
}
