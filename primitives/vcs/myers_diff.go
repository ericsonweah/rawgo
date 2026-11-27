package vcs

// Origin: Native RawGo companion incorporation aligned with github.com/ericsonweah/rawgo/primitives/myersdiff
// (Eugene W. Myers O(ND) Shortest Edit Script, LCS & unified patch engine).

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// MyersEditKind identifies a line edit operation in VCS diffs.
type MyersEditKind string

const (
	MyersEqual  MyersEditKind = "equal"
	MyersDelete MyersEditKind = "delete"
	MyersInsert MyersEditKind = "insert"
)

// MyersLineEdit represents one line edit operation in a VCS diff.
type MyersLineEdit struct {
	Kind   MyersEditKind `json:"kind"`
	Text   string        `json:"text"`
	IndexA int           `json:"index_a"`
	IndexB int           `json:"index_b"`
}

// MyersDiffSummary summarizes a Myers SES + Unified Diff computation inside primitives/vcs.
type MyersDiffSummary struct {
	EditDistance                 int             `json:"edit_distance"`
	LCSLength                    int             `json:"lcs_length"`
	Edits                        []MyersLineEdit `json:"edits"`
	UnifiedPatch                 string          `json:"unified_patch"`
	SESIdentityVerified          bool            `json:"ses_identity_verified"`
	UnifiedPatchRoundtripVerified bool           `json:"unified_patch_roundtrip_verified"`
}

// ComputeMyersUnifiedDiff computes a minimal Myers Shortest Edit Script and unified diff patch
// between two text blobs and verifies lossless unified-patch reconstruction.
func ComputeMyersUnifiedDiff(oldBlob, newBlob []byte, contextLines int) (MyersDiffSummary, error) {
	a := vcsSplitLines(string(oldBlob))
	b := vcsSplitLines(string(newBlob))
	if contextLines <= 0 {
		contextLines = 3
	}
	edits := vcsMyersSES(a, b)
	lcs, dist := 0, 0
	for _, e := range edits {
		if e.Kind == MyersEqual {
			lcs++
		} else {
			dist++
		}
	}
	patch := vcsFormatUnified(edits, "a/blob", "b/blob", contextLines)
	applied, err := ApplyMyersUnifiedPatch(a, patch)
	if err != nil {
		return MyersDiffSummary{}, err
	}
	match := len(applied) == len(b)
	if match {
		for i := range b {
			if applied[i] != b[i] {
				match = false
				break
			}
		}
	}
	return MyersDiffSummary{
		EditDistance:                  dist,
		LCSLength:                     lcs,
		Edits:                         edits,
		UnifiedPatch:                  patch,
		SESIdentityVerified:           2*lcs+dist == len(a)+len(b),
		UnifiedPatchRoundtripVerified: match,
	}, nil
}

func vcsSplitLines(s string) []string {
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

func vcsMyersSES(a, b []string) []MyersLineEdit {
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
				goto done
			}
		}
	}
done:
	var rev []MyersLineEdit
	x, y := n, m
	for d := foundD; d > 0; d-- {
		vp := trace[d]
		k := x - y
		var prevK int
		if k == -d || (k != d && vp[off+k-1] < vp[off+k+1]) {
			prevK = k + 1
		} else {
			prevK = k - 1
		}
		px := vp[off+prevK]
		py := px - prevK
		for x > px && y > py {
			x--
			y--
			rev = append(rev, MyersLineEdit{Kind: MyersEqual, Text: a[x], IndexA: x, IndexB: y})
		}
		if x == px {
			y--
			rev = append(rev, MyersLineEdit{Kind: MyersInsert, Text: b[y], IndexA: -1, IndexB: y})
		} else {
			x--
			rev = append(rev, MyersLineEdit{Kind: MyersDelete, Text: a[x], IndexA: x, IndexB: -1})
		}
	}
	for x > 0 && y > 0 {
		x--
		y--
		rev = append(rev, MyersLineEdit{Kind: MyersEqual, Text: a[x], IndexA: x, IndexB: y})
	}
	for i, j := 0, len(rev)-1; i < j; i, j = i+1, j-1 {
		rev[i], rev[j] = rev[j], rev[i]
	}
	return rev
}

func vcsFormatUnified(script []MyersLineEdit, oldLabel, newLabel string, ctx int) string {
	var changes []int
	for i, op := range script {
		if op.Kind != MyersEqual {
			changes = append(changes, i)
		}
	}
	if len(changes) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("--- " + oldLabel + "\n+++ " + newLabel + "\n")
	lo := changes[0] - ctx
	if lo < 0 {
		lo = 0
	}
	hi := changes[0] + ctx + 1
	if hi > len(script) {
		hi = len(script)
	}
	emit := func(s, e int) {
		oStart, oCnt, nStart, nCnt := 0, 0, 0, 0
		oSet, nSet := false, false
		for i := s; i < e; i++ {
			op := script[i]
			if op.Kind != MyersInsert {
				if !oSet {
					oStart = op.IndexA + 1
					oSet = true
				}
				oCnt++
			}
			if op.Kind != MyersDelete {
				if !nSet {
					nStart = op.IndexB + 1
					nSet = true
				}
				nCnt++
			}
		}
		if !oSet && s > 0 {
			for j := s - 1; j >= 0; j-- {
				if script[j].IndexA >= 0 {
					oStart = script[j].IndexA + 1
					break
				}
			}
		}
		if !nSet && s > 0 {
			for j := s - 1; j >= 0; j-- {
				if script[j].IndexB >= 0 {
					nStart = script[j].IndexB + 1
					break
				}
			}
		}
		fmt.Fprintf(&b, "@@ -%d,%d +%d,%d @@\n", oStart, oCnt, nStart, nCnt)
		for i := s; i < e; i++ {
			switch script[i].Kind {
			case MyersEqual:
				b.WriteString(" " + script[i].Text + "\n")
			case MyersDelete:
				b.WriteString("-" + script[i].Text + "\n")
			case MyersInsert:
				b.WriteString("+" + script[i].Text + "\n")
			}
		}
	}
	for _, ci := range changes[1:] {
		ns := ci - ctx
		if ns < 0 {
			ns = 0
		}
		ne := ci + ctx + 1
		if ne > len(script) {
			ne = len(script)
		}
		if ns <= hi {
			hi = ne
		} else {
			emit(lo, hi)
			lo, hi = ns, ne
		}
	}
	emit(lo, hi)
	return b.String()
}

// ApplyMyersUnifiedPatch applies a unified diff string onto oldLines inside primitives/vcs.
func ApplyMyersUnifiedPatch(oldLines []string, unified string) ([]string, error) {
	if strings.TrimSpace(unified) == "" {
		return append([]string(nil), oldLines...), nil
	}
	lines := strings.Split(strings.TrimSuffix(unified, "\n"), "\n")
	var out []string
	srcPos := 0
	i := 0
	for i < len(lines) && (strings.HasPrefix(lines[i], "--- ") || strings.HasPrefix(lines[i], "+++ ")) {
		i++
	}
	for i < len(lines) {
		parts := strings.Fields(lines[i])
		if len(parts) < 4 || !strings.HasPrefix(parts[1], "-") {
			return nil, errors.New("vcs: invalid unified hunk header")
		}
		seg := strings.TrimPrefix(parts[1], "-")
		comma := strings.IndexByte(seg, ',')
		var oStart, oCnt int
		if comma < 0 {
			oStart, _ = strconv.Atoi(seg)
			oCnt = 1
		} else {
			oStart, _ = strconv.Atoi(seg[:comma])
			oCnt, _ = strconv.Atoi(seg[comma+1:])
		}
		target := oStart - 1
		if oCnt == 0 && oStart == 0 {
			target = 0
		} else if oCnt == 0 {
			target = oStart
		}
		out = append(out, oldLines[srcPos:target]...)
		srcPos = target
		i++
		for i < len(lines) && !strings.HasPrefix(lines[i], "@@ ") {
			ln := lines[i]
			switch ln[0] {
			case ' ':
				if srcPos >= len(oldLines) || oldLines[srcPos] != ln[1:] {
					return nil, errors.New("vcs: unified context mismatch")
				}
				out = append(out, ln[1:])
				srcPos++
			case '-':
				if srcPos >= len(oldLines) || oldLines[srcPos] != ln[1:] {
					return nil, errors.New("vcs: unified delete mismatch")
				}
				srcPos++
			case '+':
				out = append(out, ln[1:])
			}
			i++
		}
	}
	out = append(out, oldLines[srcPos:]...)
	return out, nil
}
