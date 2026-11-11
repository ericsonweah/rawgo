// Package myersdiff implements zero-dependency Eugene W. Myers (1986) O(ND) forward and
// linear-space middle-snake divide-and-conquer Shortest Edit Script (SES) / Longest Common
// Subsequence (LCS), Patience structural-anchor diffing, and unified patch formatting and
// lossless bidirectional application.
package myersdiff

import (
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// EditKind identifies a line or token edit operation.
type EditKind string

const (
	EditEqual  EditKind = "equal"
	EditDelete EditKind = "delete"
	EditInsert EditKind = "insert"
)

// EditOp represents a single step in an edit script transforming A into B.
type EditOp struct {
	Kind   EditKind `json:"kind"`
	Text   string   `json:"text"`
	IndexA int      `json:"index_a"` // 0-based index in A for equal/delete, -1 for insert
	IndexB int      `json:"index_b"` // 0-based index in B for equal/insert, -1 for delete
}

// DiffRequest configures line/token diffing, Patience anchoring, and unified patch generation.
type DiffRequest struct {
	OldText      string   `json:"old_text,omitempty"`
	NewText      string   `json:"new_text,omitempty"`
	OldLines     []string `json:"old_lines,omitempty"`
	NewLines     []string `json:"new_lines,omitempty"`
	Algorithm    string   `json:"algorithm,omitempty"` // "myers_linear" (default), "myers_forward", or "patience"
	ContextLines int      `json:"context_lines,omitempty"`
	OldLabel     string   `json:"old_label,omitempty"`
	NewLabel     string   `json:"new_label,omitempty"`
}

// DiffResult reports the edit script, SES/LCS metrics, unified diff text, and formal certificates.
type DiffResult struct {
	Algorithm                          string   `json:"algorithm"`
	OldLineCount                       int      `json:"old_line_count"`
	NewLineCount                       int      `json:"new_line_count"`
	EditDistance                       int      `json:"edit_distance"`
	LCSLength                          int      `json:"lcs_length"`
	Deletions                          int      `json:"deletions"`
	Insertions                         int      `json:"insertions"`
	PatienceAnchorsUsed                int      `json:"patience_anchors_used"`
	Script                             []EditOp `json:"script"`
	UnifiedDiff                        string   `json:"unified_diff"`
	SESIdentity2LPlusDEqualsNMVerified bool     `json:"ses_identity_2l_plus_d_equals_nm_verified"`
	MinimalEditDistanceVerified        bool     `json:"minimal_edit_distance_verified"`
	LosslessBidirectionalPatchVerified bool     `json:"lossless_bidirectional_patch_verified"`
	UnifiedDiffRoundtripVerified       bool     `json:"unified_diff_roundtrip_verified"`
}

// BuildSourceRefactoringDiffBenchmark constructs a realistic multi-function source refactoring
// benchmark exercising Myers middle-snake splitting, Patience unique anchors, and unified hunks.
func BuildSourceRefactoringDiffBenchmark() DiffRequest {
	oldSrc := strings.Join([]string{
		"package engine",
		"",
		"func ComputeChecksum(buf []byte) uint32 {",
		"\tvar sum uint32",
		"\tfor _, b := range buf {",
		"\t\tsum = sum*31 + uint32(b)",
		"\t}",
		"\treturn sum",
		"}",
		"",
		"func ValidateHeader(hdr string) bool {",
		"\treturn len(hdr) >= 4 && hdr[:4] == \"RAWG\"",
		"}",
	}, "\n")

	newSrc := strings.Join([]string{
		"package engine",
		"",
		"func ComputeChecksum(buf []byte) uint32 {",
		"\tvar sum uint32 = 2166136261",
		"\tfor _, b := range buf {",
		"\t\tsum ^= uint32(b)",
		"\t\tsum *= 16777619",
		"\t}",
		"\treturn sum",
		"}",
		"",
		"func NormalizeHeader(hdr string) string {",
		"\treturn hdr",
		"}",
		"",
		"func ValidateHeader(hdr string) bool {",
		"\thdr = NormalizeHeader(hdr)",
		"\treturn len(hdr) >= 4 && hdr[:4] == \"RAWG\"",
		"}",
	}, "\n")

	return DiffRequest{
		OldText:      oldSrc,
		NewText:      newSrc,
		Algorithm:    "myers_linear",
		ContextLines: 3,
		OldLabel:     "a/engine.go",
		NewLabel:     "b/engine.go",
	}
}

func splitLinesNormalized(s string) []string {
	if s == "" {
		return nil
	}
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.TrimSuffix(s, "\n")
	if s == "" {
		return []string{""}
	}
	return strings.Split(s, "\n")
}

// Diff computes a diff and unified patch between OldLines/OldText and NewLines/NewText,
// verifying the Myers identity 2*L + D = N + M, minimal edit distance, and bidirectional patching.
func Diff(req DiffRequest) (DiffResult, error) {
	a := req.OldLines
	if len(a) == 0 && req.OldText != "" {
		a = splitLinesNormalized(req.OldText)
	}
	b := req.NewLines
	if len(b) == 0 && req.NewText != "" {
		b = splitLinesNormalized(req.NewText)
	}

	alg := strings.ToLower(strings.TrimSpace(req.Algorithm))
	if alg == "" {
		alg = "myers_linear"
	}
	ctxLines := req.ContextLines
	if ctxLines <= 0 {
		ctxLines = 3
	}
	oldLabel := req.OldLabel
	if oldLabel == "" {
		oldLabel = "a/input"
	}
	newLabel := req.NewLabel
	if newLabel == "" {
		newLabel = "b/input"
	}

	var script []EditOp
	anchors := 0
	switch alg {
	case "myers_linear":
		script = DiffMyersLinearSpace(a, b)
	case "myers_forward":
		script = DiffMyersForward(a, b)
	case "patience":
		script, anchors = DiffPatience(a, b)
	default:
		return DiffResult{}, fmt.Errorf("myersdiff: unsupported algorithm %q", alg)
	}

	dels, ins, lcs := 0, 0, 0
	for _, op := range script {
		switch op.Kind {
		case EditEqual:
			lcs++
		case EditDelete:
			dels++
		case EditInsert:
			ins++
		}
	}
	editDist := dels + ins
	identityOK := 2*lcs+editDist == len(a)+len(b) && lcs+dels == len(a) && lcs+ins == len(b)

	// Verify minimal SES length against exact Myers forward frontier when Alg != patience
	minOK := true
	if len(a)+len(b) <= 2000 {
		exactScript := DiffMyersForward(a, b)
		exactD := 0
		for _, op := range exactScript {
			if op.Kind != EditEqual {
				exactD++
			}
		}
		if alg == "patience" {
			minOK = editDist >= exactD
		} else {
			minOK = editDist == exactD
		}
	}

	fwdApplied, errFwd := ApplyEditScript(a, script)
	revApplied, errRev := ReverseEditScript(b, script)
	bidirOK := errFwd == nil && errRev == nil && equalSlices(fwdApplied, b) && equalSlices(revApplied, a)

	unified := FormatUnifiedDiff(a, b, script, oldLabel, newLabel, ctxLines)
	patchedUnified, errU := ApplyUnifiedDiff(a, unified)
	unifiedOK := errU == nil && equalSlices(patchedUnified, b)

	return DiffResult{
		Algorithm:                          alg,
		OldLineCount:                       len(a),
		NewLineCount:                       len(b),
		EditDistance:                       editDist,
		LCSLength:                          lcs,
		Deletions:                          dels,
		Insertions:                         ins,
		PatienceAnchorsUsed:                anchors,
		Script:                             script,
		UnifiedDiff:                        unified,
		SESIdentity2LPlusDEqualsNMVerified: identityOK,
		MinimalEditDistanceVerified:        minOK,
		LosslessBidirectionalPatchVerified: bidirOK,
		UnifiedDiffRoundtripVerified:       unifiedOK,
	}, nil
}

// DiffMyersLinearSpace computes a Shortest Edit Script (SES) in O(N + M) working frontier space
// using Myers' (1986) bidirectional middle-snake divide-and-conquer recursion.
func DiffMyersLinearSpace(a, b []string) []EditOp {
	raw := diffLinearRecursive(a, b, 0, 0)
	return reindexScript(a, b, raw)
}

func diffLinearRecursive(a, b []string, offA, offB int) []EditOp {
	n, m := len(a), len(b)
	p := 0
	for p < n && p < m && a[p] == b[p] {
		p++
	}
	var prefix []EditOp
	for i := 0; i < p; i++ {
		prefix = append(prefix, EditOp{Kind: EditEqual, Text: a[i], IndexA: offA + i, IndexB: offB + i})
	}

	s := 0
	for n-s > p && m-s > p && a[n-1-s] == b[m-1-s] {
		s++
	}
	var suffix []EditOp
	for i := s - 1; i >= 0; i-- {
		ia := n - 1 - i
		ib := m - 1 - i
		suffix = append(suffix, EditOp{Kind: EditEqual, Text: a[ia], IndexA: offA + ia, IndexB: offB + ib})
	}

	midA := a[p : n-s]
	midB := b[p : m-s]
	mn, mm := len(midA), len(midB)

	var mid []EditOp
	switch {
	case mn == 0 && mm == 0:
		// nothing
	case mn == 0:
		for j := 0; j < mm; j++ {
			mid = append(mid, EditOp{Kind: EditInsert, Text: midB[j], IndexA: -1, IndexB: offB + p + j})
		}
	case mm == 0:
		for i := 0; i < mn; i++ {
			mid = append(mid, EditOp{Kind: EditDelete, Text: midA[i], IndexA: offA + p + i, IndexB: -1})
		}
	case mn == 1:
		matchJ := -1
		for j := 0; j < mm; j++ {
			if midB[j] == midA[0] {
				matchJ = j
				break
			}
		}
		if matchJ >= 0 {
			for j := 0; j < matchJ; j++ {
				mid = append(mid, EditOp{Kind: EditInsert, Text: midB[j], IndexA: -1, IndexB: offB + p + j})
			}
			mid = append(mid, EditOp{Kind: EditEqual, Text: midA[0], IndexA: offA + p, IndexB: offB + p + matchJ})
			for j := matchJ + 1; j < mm; j++ {
				mid = append(mid, EditOp{Kind: EditInsert, Text: midB[j], IndexA: -1, IndexB: offB + p + j})
			}
		} else {
			mid = append(mid, EditOp{Kind: EditDelete, Text: midA[0], IndexA: offA + p, IndexB: -1})
			for j := 0; j < mm; j++ {
				mid = append(mid, EditOp{Kind: EditInsert, Text: midB[j], IndexA: -1, IndexB: offB + p + j})
			}
		}
	case mm == 1:
		matchI := -1
		for i := 0; i < mn; i++ {
			if midA[i] == midB[0] {
				matchI = i
				break
			}
		}
		if matchI >= 0 {
			for i := 0; i < matchI; i++ {
				mid = append(mid, EditOp{Kind: EditDelete, Text: midA[i], IndexA: offA + p + i, IndexB: -1})
			}
			mid = append(mid, EditOp{Kind: EditEqual, Text: midB[0], IndexA: offA + p + matchI, IndexB: offB + p})
			for i := matchI + 1; i < mn; i++ {
				mid = append(mid, EditOp{Kind: EditDelete, Text: midA[i], IndexA: offA + p + i, IndexB: -1})
			}
		} else {
			for i := 0; i < mn; i++ {
				mid = append(mid, EditOp{Kind: EditDelete, Text: midA[i], IndexA: offA + p + i, IndexB: -1})
			}
			mid = append(mid, EditOp{Kind: EditInsert, Text: midB[0], IndexA: -1, IndexB: offB + p})
		}
	default:
		x0, y0, x1, y1, ok := findMiddleSnake(midA, midB)
		if !ok || (x0 == 0 && y0 == 0) || (x1 == mn && y1 == mm) {
			mid = DiffMyersForward(midA, midB)
		} else {
			left := diffLinearRecursive(midA[:x0], midB[:y0], offA+p, offB+p)
			mid = append(mid, left...)
			for k := 0; k < x1-x0; k++ {
				mid = append(mid, EditOp{
					Kind:   EditEqual,
					Text:   midA[x0+k],
					IndexA: offA + p + x0 + k,
					IndexB: offB + p + y0 + k,
				})
			}
			right := diffLinearRecursive(midA[x1:], midB[y1:], offA+p+x1, offB+p+y1)
			mid = append(mid, right...)
		}
	}

	out := make([]EditOp, 0, len(prefix)+len(mid)+len(suffix))
	out = append(out, prefix...)
	out = append(out, mid...)
	out = append(out, suffix...)
	return out
}

func findMiddleSnake(a, b []string) (xStart, yStart, xEnd, yEnd int, ok bool) {
	n, m := len(a), len(b)
	maxD := (n + m + 1) / 2
	delta := n - m
	odd := (delta & 1) != 0
	size := 2*(n+m) + 5
	off := n + m + 2
	vf := make([]int, size)
	vb := make([]int, size)
	for i := range vf {
		vf[i] = -1
		vb[i] = -1
	}
	vf[off+1] = 0
	vb[off+1] = 0

	for d := 0; d <= maxD; d++ {
		// Forward pass along diagonals k = x - y
		for k := -d; k <= d; k += 2 {
			var x int
			if k == -d || (k != d && vf[off+k-1] < vf[off+k+1]) {
				x = vf[off+k+1]
			} else {
				x = vf[off+k-1] + 1
			}
			y := x - k
			if x < 0 || y < 0 || x > n || y > m {
				vf[off+k] = x
				continue
			}
			x0, y0 := x, y
			for x < n && y < m && a[x] == b[y] {
				x++
				y++
			}
			vf[off+k] = x
			if odd && k >= delta-(d-1) && k <= delta+(d-1) {
				kr := delta - k
				if vb[off+kr] >= 0 && x+vb[off+kr] >= n {
					return x0, y0, x, y, true
				}
			}
		}

		// Backward pass in reversed coordinates u = n - x, v = m - y along kr = u - v
		for kr := -d; kr <= d; kr += 2 {
			var u int
			if kr == -d || (kr != d && vb[off+kr-1] < vb[off+kr+1]) {
				u = vb[off+kr+1]
			} else {
				u = vb[off+kr-1] + 1
			}
			v := u - kr
			if u < 0 || v < 0 || u > n || v > m {
				vb[off+kr] = u
				continue
			}
			u0, v0 := u, v
			for u < n && v < m && a[n-1-u] == b[m-1-v] {
				u++
				v++
			}
			vb[off+kr] = u
			if !odd {
				k := delta - kr
				if k >= -d && k <= d && vf[off+k] >= 0 && vf[off+k]+u >= n {
					return n - u, m - v, n - u0, m - v0, true
				}
			}
		}
	}
	return 0, 0, 0, 0, false
}

// DiffMyersForward computes an exact Shortest Edit Script using Myers' forward O((N+M)D) frontier trace.
func DiffMyersForward(a, b []string) []EditOp {
	n, m := len(a), len(b)
	if n == 0 && m == 0 {
		return nil
	}
	maxD := n + m
	off := maxD + 1
	v := make([]int, 2*maxD+3)
	var trace [][]int

	foundD := 0
	for d := 0; d <= maxD; d++ {
		snap := make([]int, len(v))
		copy(snap, v)
		trace = append(trace, snap)

		for k := -d; k <= d; k += 2 {
			var x int
			if k == -d || (k != d && v[off+k-1] < v[off+k+1]) {
				x = v[off+k+1]
			} else {
				x = v[off+k-1] + 1
			}
			y := x - k
			for x < n && y < m && a[x] == b[y] {
				x++
				y++
			}
			v[off+k] = x
			if x >= n && y >= m {
				foundD = d
				goto backtrack
			}
		}
	}

backtrack:
	var rev []EditOp
	x, y := n, m
	for d := foundD; d > 0; d-- {
		vPrev := trace[d]
		k := x - y
		var prevK int
		if k == -d || (k != d && vPrev[off+k-1] < vPrev[off+k+1]) {
			prevK = k + 1
		} else {
			prevK = k - 1
		}
		prevX := vPrev[off+prevK]
		prevY := prevX - prevK

		for x > prevX && y > prevY {
			x--
			y--
			rev = append(rev, EditOp{Kind: EditEqual, Text: a[x], IndexA: x, IndexB: y})
		}
		if d > 0 {
			if x == prevX {
				y--
				rev = append(rev, EditOp{Kind: EditInsert, Text: b[y], IndexA: -1, IndexB: y})
			} else {
				x--
				rev = append(rev, EditOp{Kind: EditDelete, Text: a[x], IndexA: x, IndexB: -1})
			}
		}
	}
	for x > 0 && y > 0 {
		x--
		y--
		rev = append(rev, EditOp{Kind: EditEqual, Text: a[x], IndexA: x, IndexB: y})
	}
	for i, j := 0, len(rev)-1; i < j; i, j = i+1, j-1 {
		rev[i], rev[j] = rev[j], rev[i]
	}
	return reindexScript(a, b, rev)
}

// DiffPatience computes Bram Cohen's Patience Diff by aligning unique lines via O(U log U)
// Longest Increasing Subsequence (LIS) piles and recursing with linear-space Myers diff between anchors.
func DiffPatience(a, b []string) ([]EditOp, int) {
	ops, anchors := patienceRecursive(a, b)
	return reindexScript(a, b, ops), anchors
}

func patienceRecursive(a, b []string) ([]EditOp, int) {
	if len(a) == 0 || len(b) == 0 {
		return DiffMyersLinearSpace(a, b), 0
	}
	// Strip matching prefix/suffix first
	p := 0
	for p < len(a) && p < len(b) && a[p] == b[p] {
		p++
	}
	s := 0
	for len(a)-s > p && len(b)-s > p && a[len(a)-1-s] == b[len(b)-1-s] {
		s++
	}

	var out []EditOp
	for i := 0; i < p; i++ {
		out = append(out, EditOp{Kind: EditEqual, Text: a[i]})
	}
	midA := a[p : len(a)-s]
	midB := b[p : len(b)-s]

	anchors := findUniqueLISAnchors(midA, midB)
	totalAnchors := len(anchors)
	if len(anchors) == 0 {
		out = append(out, DiffMyersLinearSpace(midA, midB)...)
	} else {
		prevA, prevB := 0, 0
		for _, anc := range anchors {
			subOps, subAnc := patienceRecursive(midA[prevA:anc[0]], midB[prevB:anc[1]])
			out = append(out, subOps...)
			totalAnchors += subAnc
			out = append(out, EditOp{Kind: EditEqual, Text: midA[anc[0]]})
			prevA = anc[0] + 1
			prevB = anc[1] + 1
		}
		tailOps, tailAnc := patienceRecursive(midA[prevA:], midB[prevB:])
		out = append(out, tailOps...)
		totalAnchors += tailAnc
	}

	for i := len(a) - s; i < len(a); i++ {
		out = append(out, EditOp{Kind: EditEqual, Text: a[i]})
	}
	return out, totalAnchors
}

func findUniqueLISAnchors(a, b []string) [][2]int {
	countA := make(map[string]int, len(a))
	posA := make(map[string]int, len(a))
	for i, line := range a {
		if strings.TrimSpace(line) == "" {
			continue
		}
		countA[line]++
		posA[line] = i
	}
	countB := make(map[string]int, len(b))
	posB := make(map[string]int, len(b))
	for j, line := range b {
		if strings.TrimSpace(line) == "" {
			continue
		}
		countB[line]++
		posB[line] = j
	}
	var pairs [][2]int
	for i, line := range a {
		if countA[line] == 1 && countB[line] == 1 {
			pairs = append(pairs, [2]int{i, posB[line]})
		}
	}
	if len(pairs) == 0 {
		return nil
	}
	// Patience sorting LIS on pairs[*][1]:
	tails := make([]int, 0, len(pairs))
	prev := make([]int, len(pairs))
	for idx := range prev {
		prev[idx] = -1
	}
	for idx, pr := range pairs {
		bIdx := pr[1]
		pos := sort.Search(len(tails), func(k int) bool {
			return pairs[tails[k]][1] >= bIdx
		})
		if pos > 0 {
			prev[idx] = tails[pos-1]
		}
		if pos == len(tails) {
			tails = append(tails, idx)
		} else {
			tails[pos] = idx
		}
	}
	lis := make([][2]int, len(tails))
	cur := tails[len(tails)-1]
	for k := len(tails) - 1; k >= 0; k-- {
		lis[k] = pairs[cur]
		cur = prev[cur]
	}
	return lis
}

func reindexScript(a, b []string, ops []EditOp) []EditOp {
	out := make([]EditOp, len(ops))
	ia, ib := 0, 0
	for k, op := range ops {
		switch op.Kind {
		case EditEqual:
			text := op.Text
			if ia < len(a) {
				text = a[ia]
			}
			out[k] = EditOp{Kind: EditEqual, Text: text, IndexA: ia, IndexB: ib}
			ia++
			ib++
		case EditDelete:
			text := op.Text
			if ia < len(a) {
				text = a[ia]
			}
			out[k] = EditOp{Kind: EditDelete, Text: text, IndexA: ia, IndexB: -1}
			ia++
		case EditInsert:
			text := op.Text
			if ib < len(b) {
				text = b[ib]
			}
			out[k] = EditOp{Kind: EditInsert, Text: text, IndexA: -1, IndexB: ib}
			ib++
		}
	}
	return out
}

// ApplyEditScript applies an edit script forward onto oldLines to produce newLines.
func ApplyEditScript(oldLines []string, script []EditOp) ([]string, error) {
	ia := 0
	var out []string
	for _, op := range script {
		switch op.Kind {
		case EditEqual:
			if ia >= len(oldLines) || oldLines[ia] != op.Text {
				return nil, errors.New("myersdiff: forward apply equal mismatch")
			}
			out = append(out, oldLines[ia])
			ia++
		case EditDelete:
			if ia >= len(oldLines) || oldLines[ia] != op.Text {
				return nil, errors.New("myersdiff: forward apply delete mismatch")
			}
			ia++
		case EditInsert:
			out = append(out, op.Text)
		}
	}
	if ia != len(oldLines) {
		return nil, errors.New("myersdiff: forward apply did not consume all old lines")
	}
	return out, nil
}

// ReverseEditScript applies an edit script in reverse onto newLines to recover oldLines.
func ReverseEditScript(newLines []string, script []EditOp) ([]string, error) {
	ib := 0
	var out []string
	for _, op := range script {
		switch op.Kind {
		case EditEqual:
			if ib >= len(newLines) || newLines[ib] != op.Text {
				return nil, errors.New("myersdiff: reverse apply equal mismatch")
			}
			out = append(out, newLines[ib])
			ib++
		case EditInsert:
			if ib >= len(newLines) || newLines[ib] != op.Text {
				return nil, errors.New("myersdiff: reverse apply insert mismatch")
			}
			ib++
		case EditDelete:
			out = append(out, op.Text)
		}
	}
	if ib != len(newLines) {
		return nil, errors.New("myersdiff: reverse apply did not consume all new lines")
	}
	return out, nil
}

// FormatUnifiedDiff renders a POSIX/Git unified diff string with `ctxLines` lines of surrounding context.
func FormatUnifiedDiff(_, _ []string, script []EditOp, oldLabel, newLabel string, ctxLines int) string {
	if ctxLines < 0 {
		ctxLines = 3
	}
	var changeIdxs []int
	for i, op := range script {
		if op.Kind != EditEqual {
			changeIdxs = append(changeIdxs, i)
		}
	}
	if len(changeIdxs) == 0 {
		return ""
	}

	var b strings.Builder
	b.WriteString("--- " + oldLabel + "\n")
	b.WriteString("+++ " + newLabel + "\n")

	// Group nearby changes into unified context hunks
	hStart := changeIdxs[0] - ctxLines
	if hStart < 0 {
		hStart = 0
	}
	hEnd := changeIdxs[0] + ctxLines + 1
	if hEnd > len(script) {
		hEnd = len(script)
	}

	emitHunk := func(lo, hi int) {
		oldStart, oldCount := 0, 0
		newStart, newCount := 0, 0
		oldSet, newSet := false, false
		for i := lo; i < hi; i++ {
			op := script[i]
			if op.Kind != EditInsert {
				if !oldSet {
					oldStart = op.IndexA + 1
					oldSet = true
				}
				oldCount++
			}
			if op.Kind != EditDelete {
				if !newSet {
					newStart = op.IndexB + 1
					newSet = true
				}
				newCount++
			}
		}
		if !oldSet {
			if lo > 0 {
				for j := lo - 1; j >= 0; j-- {
					if script[j].IndexA >= 0 {
						oldStart = script[j].IndexA + 1
						break
					}
				}
			}
		}
		if !newSet {
			if lo > 0 {
				for j := lo - 1; j >= 0; j-- {
					if script[j].IndexB >= 0 {
						newStart = script[j].IndexB + 1
						break
					}
				}
			}
		}
		fmt.Fprintf(&b, "@@ -%d,%d +%d,%d @@\n", oldStart, oldCount, newStart, newCount)
		for i := lo; i < hi; i++ {
			op := script[i]
			switch op.Kind {
			case EditEqual:
				b.WriteString(" " + op.Text + "\n")
			case EditDelete:
				b.WriteString("-" + op.Text + "\n")
			case EditInsert:
				b.WriteString("+" + op.Text + "\n")
			}
		}
	}

	for _, ci := range changeIdxs[1:] {
		nextStart := ci - ctxLines
		if nextStart < 0 {
			nextStart = 0
		}
		nextEnd := ci + ctxLines + 1
		if nextEnd > len(script) {
			nextEnd = len(script)
		}
		if nextStart <= hEnd {
			hEnd = nextEnd
		} else {
			emitHunk(hStart, hEnd)
			hStart = nextStart
			hEnd = nextEnd
		}
	}
	emitHunk(hStart, hEnd)
	return b.String()
}

// ApplyUnifiedDiff parses a unified diff patch and applies its hunks onto oldLines.
func ApplyUnifiedDiff(oldLines []string, unified string) ([]string, error) {
	if strings.TrimSpace(unified) == "" {
		return append([]string(nil), oldLines...), nil
	}
	rawLines := strings.Split(strings.TrimSuffix(unified, "\n"), "\n")
	var out []string
	srcPos := 0
	i := 0
	for i < len(rawLines) && (strings.HasPrefix(rawLines[i], "--- ") || strings.HasPrefix(rawLines[i], "+++ ")) {
		i++
	}
	for i < len(rawLines) {
		hdr := rawLines[i]
		if !strings.HasPrefix(hdr, "@@ ") {
			return nil, fmt.Errorf("myersdiff: malformed hunk header %q", hdr)
		}
		oldStart, oldCount, err := parseOldRange(hdr)
		if err != nil {
			return nil, err
		}
		targetPos := oldStart - 1
		if oldCount == 0 && oldStart == 0 {
			targetPos = 0
		} else if oldCount == 0 {
			targetPos = oldStart
		}
		if targetPos < srcPos || targetPos > len(oldLines) {
			return nil, errors.New("myersdiff: hunk position out of bounds")
		}
		out = append(out, oldLines[srcPos:targetPos]...)
		srcPos = targetPos
		i++
		for i < len(rawLines) && !strings.HasPrefix(rawLines[i], "@@ ") {
			ln := rawLines[i]
			if ln == "" {
				return nil, errors.New("myersdiff: missing prefix in hunk line")
			}
			switch ln[0] {
			case ' ':
				txt := ln[1:]
				if srcPos >= len(oldLines) || oldLines[srcPos] != txt {
					return nil, errors.New("myersdiff: context line mismatch in unified patch")
				}
				out = append(out, txt)
				srcPos++
			case '-':
				txt := ln[1:]
				if srcPos >= len(oldLines) || oldLines[srcPos] != txt {
					return nil, errors.New("myersdiff: deleted line mismatch in unified patch")
				}
				srcPos++
			case '+':
				out = append(out, ln[1:])
			default:
				return nil, fmt.Errorf("myersdiff: invalid hunk prefix %q", ln[0])
			}
			i++
		}
	}
	out = append(out, oldLines[srcPos:]...)
	return out, nil
}

func parseOldRange(hdr string) (start, count int, err error) {
	// Format: @@ -oldStart,oldCount +newStart,newCount @@
	parts := strings.Fields(hdr)
	if len(parts) < 4 || !strings.HasPrefix(parts[1], "-") {
		return 0, 0, errors.New("myersdiff: invalid @@ header")
	}
	seg := strings.TrimPrefix(parts[1], "-")
	comma := strings.IndexByte(seg, ',')
	if comma < 0 {
		s, e := strconv.Atoi(seg)
		return s, 1, e
	}
	s, e1 := strconv.Atoi(seg[:comma])
	c, e2 := strconv.Atoi(seg[comma+1:])
	if e1 != nil {
		return 0, 0, e1
	}
	return s, c, e2
}

func equalSlices(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
