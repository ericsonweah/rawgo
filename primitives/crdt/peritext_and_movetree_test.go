package crdt

import (
	"fmt"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"
)

// nextPerm advances idx in-place to the next lexicographic permutation, returning false when exhausted.
func nextPerm(idx []int) bool {
	n := len(idx)
	if n < 2 {
		return false
	}
	i := n - 2
	for i >= 0 && idx[i] >= idx[i+1] {
		i--
	}
	if i < 0 {
		return false
	}
	j := n - 1
	for idx[j] <= idx[i] {
		j--
	}
	idx[i], idx[j] = idx[j], idx[i]
	for l, r := i+1, n-1; l < r; l, r = l+1, r-1 {
		idx[l], idx[r] = idx[r], idx[l]
	}
	return true
}

func TestV030FugueConcurrentCursorNonInterleaving(t *testing.T) {
	// 1. Concurrent typing at index 0 on an empty document:
	// Replica A types "Hello " and Replica B types "World ".
	repA := NewPeritextRichText("replica-A")
	repB := NewPeritextRichText("replica-B")

	if _, err := repA.InsertText(0, "Hello "); err != nil {
		t.Fatalf("repA.InsertText: %v", err)
	}
	if _, err := repB.InsertText(0, "World "); err != nil {
		t.Fatalf("repB.InsertText: %v", err)
	}

	if err := repA.Merge(repB); err != nil {
		t.Fatalf("repA.Merge(repB): %v", err)
	}
	if err := repB.Merge(repA); err != nil {
		t.Fatalf("repB.Merge(repA): %v", err)
	}

	gotA := repA.PlainText()
	gotB := repB.PlainText()
	if gotA != gotB {
		t.Fatalf("replicas diverged: %q vs %q", gotA, gotB)
	}
	if gotA != "Hello World " && gotA != "World Hello " {
		t.Fatalf("concurrent multi-char insertion interleaved! got %q", gotA)
	}

	// 2. Concurrent typing at the exact same interior cursor between "[" and "]":
	base := NewPeritextRichText("seed")
	if _, err := base.InsertText(0, "[]"); err != nil {
		t.Fatalf("base.InsertText: %v", err)
	}

	r1 := NewPeritextRichText("editor-1")
	r2 := NewPeritextRichText("editor-2")
	r3 := NewPeritextRichText("editor-3")
	for _, r := range []*PeritextRichText{r1, r2, r3} {
		if err := r.Merge(base); err != nil {
			t.Fatalf("seed merge: %v", err)
		}
	}

	// All 3 editors concurrently type multi-character phrases at cursor index 1 (between '[' and ']').
	if _, err := r1.InsertText(1, "Hello "); err != nil {
		t.Fatalf("r1.InsertText: %v", err)
	}
	if _, err := r2.InsertText(1, "World "); err != nil {
		t.Fatalf("r2.InsertText: %v", err)
	}
	if _, err := r3.InsertText(1, "RawGo "); err != nil {
		t.Fatalf("r3.InsertText: %v", err)
	}

	// Merge in deliberately opposite orders across r1, r2, r3.
	_ = r1.Merge(r2)
	_ = r1.Merge(r3)

	_ = r2.Merge(r3)
	_ = r2.Merge(r1)

	_ = r3.Merge(r1)
	_ = r3.Merge(r2)

	txt1, txt2, txt3 := r1.PlainText(), r2.PlainText(), r3.PlainText()
	if txt1 != txt2 || txt2 != txt3 {
		t.Fatalf("3-way interior merge diverged: %q vs %q vs %q", txt1, txt2, txt3)
	}
	if !strings.Contains(txt1, "Hello ") || !strings.Contains(txt1, "World ") || !strings.Contains(txt1, "RawGo ") {
		t.Fatalf("phrases interleaved inside brackets! got %q", txt1)
	}
	if txt1 != "[Hello World RawGo ]" {
		t.Fatalf("expected deterministic Fugue ordering %q, got %q", "[Hello World RawGo ]", txt1)
	}

	// 3. Concurrent backward (right-to-left) single-rune insertions at index 0:
	backA := NewPeritextRichText("back-A")
	backB := NewPeritextRichText("back-B")
	for _, ch := range []string{" ", "o", "l", "l", "e", "H"} {
		if _, err := backA.InsertText(0, ch); err != nil {
			t.Fatalf("backA: %v", err)
		}
	}
	for _, ch := range []string{" ", "d", "l", "r", "o", "W"} {
		if _, err := backB.InsertText(0, ch); err != nil {
			t.Fatalf("backB: %v", err)
		}
	}
	_ = backA.Merge(backB)
	_ = backB.Merge(backA)
	if backA.PlainText() != backB.PlainText() || (backA.PlainText() != "Hello World " && backA.PlainText() != "World Hello ") {
		t.Fatalf("backward typing interleaved or diverged: %q vs %q", backA.PlainText(), backB.PlainText())
	}
}

func TestV030PeritextMarksExpandAnchorsTombstonesAndFactorialPermutations(t *testing.T) {
	// 1. Test ExpandBefore / ExpandAfter boundary semantics + tombstoned boundary anchors + mark splitting.
	docA := NewPeritextRichText("alice")
	docB := NewPeritextRichText("bob")

	if _, err := docA.InsertText(0, "Visit RawGo Docs!"); err != nil {
		t.Fatalf("InsertText: %v", err)
	}
	if err := docB.Merge(docA); err != nil {
		t.Fatalf("docB.Merge: %v", err)
	}

	// Alice marks "RawGo" [6..11) as bold (ExpandAfter=true) and link (ExpandBefore=false, ExpandAfter=false),
	// plus code & comment on "Docs" [12..16).
	if _, err := docA.AddMark(6, 11, MarkBold, nil, MarkExpandOptions{ExpandBefore: false, ExpandAfter: true}); err != nil {
		t.Fatalf("AddMark bold: %v", err)
	}
	if _, err := docA.AddMark(6, 11, MarkLink, map[string]string{"href": "https://rawgo.dev"}, MarkExpandOptions{ExpandBefore: false, ExpandAfter: false}); err != nil {
		t.Fatalf("AddMark link: %v", err)
	}
	if _, err := docA.AddMark(12, 16, MarkCode, nil, MarkExpandOptions{ExpandBefore: true, ExpandAfter: false}); err != nil {
		t.Fatalf("AddMark code: %v", err)
	}
	if _, err := docA.AddMark(12, 16, MarkComment, map[string]string{"id": "c-42"}, MarkExpandOptions{ExpandBefore: false, ExpandAfter: false}); err != nil {
		t.Fatalf("AddMark comment: %v", err)
	}

	// Concurrently, Bob types " v1.6" right at index 11 (immediately after "RawGo") and "API " at index 12 (before "Docs").
	if _, err := docB.InsertText(11, " v1.6"); err != nil {
		t.Fatalf("docB insert after RawGo: %v", err)
	}
	if _, err := docB.InsertText(17, "API "); err != nil { // index 12 + 5 (" v1.6") = 17 (right before "Docs")
		t.Fatalf("docB insert before Docs: %v", err)
	}

	_ = docA.Merge(docB)
	_ = docB.Merge(docA)

	if docA.PlainText() != "Visit RawGo v1.6 API Docs!" || docA.PlainText() != docB.PlainText() {
		t.Fatalf("unexpected merged plain text: %q vs %q", docA.PlainText(), docB.PlainText())
	}

	spansA := docA.FormattedSpans()
	spansB := docB.FormattedSpans()
	if !reflect.DeepEqual(spansA, spansB) {
		t.Fatalf("FormattedSpans diverged between Alice and Bob:\nA=%+v\nB=%+v", spansA, spansB)
	}

	// Verify boundary behavior:
	// - "RawGo" has BOTH bold AND link(https://rawgo.dev)
	// - " v1.6" inherited bold (ExpandAfter=true) but NOT link (ExpandAfter=false)!
	// - "API " inherited code (ExpandBefore=true on "Docs") but NOT comment (ExpandBefore=false)!
	// - "Docs" has BOTH code AND comment(c-42)!
	spanByText := make(map[string]RichTextSpan)
	for _, s := range spansA {
		spanByText[s.Text] = s
	}
	if s := spanByText["RawGo"]; !s.HasMark(MarkBold) || !s.HasMark(MarkLink) || s.MarkAttrs(MarkLink)["href"] != "https://rawgo.dev" {
		t.Fatalf("expected RawGo to carry bold+link, got %+v", s)
	}
	if s := spanByText[" v1.6"]; !s.HasMark(MarkBold) || s.HasMark(MarkLink) {
		t.Fatalf("expected ' v1.6' to expand bold ONLY (not link), got %+v", s)
	}
	if s := spanByText["API "]; !s.HasMark(MarkCode) || s.HasMark(MarkComment) {
		t.Fatalf("expected 'API ' to expand code ONLY (not comment), got %+v", s)
	}
	if s := spanByText["Docs"]; !s.HasMark(MarkCode) || !s.HasMark(MarkComment) || s.MarkAttrs(MarkComment)["id"] != "c-42" {
		t.Fatalf("expected 'Docs' to carry code+comment, got %+v", s)
	}

	// Delete the boundary characters 'R' and 'o' of "RawGo" (tombstoning the exact OpIDs that MarkLink anchored onto!),
	// verify "awG" STILL preserves MarkLink, and test explicit anchoring onto a tombstoned OpID!
	allBeforeDel := docA.VisibleOpIDs()
	rCharID := allBeforeDel[6] // 'R'
	if _, err := docA.DeleteRange(6, 1); err != nil { // delete 'R'
		t.Fatalf("delete R: %v", err)
	}
	if _, err := docA.DeleteRange(9, 1); err != nil { // delete 'o' (was 10, shifted to 9)
		t.Fatalf("delete o: %v", err)
	}
	// Anchor an italic mark explicitly starting at tombstoned 'R'!
	if _, err := docA.AddMarkByAnchor(
		BoundaryAnchor{TargetID: rCharID, Side: AnchorBefore},
		BoundaryAnchor{TargetID: allBeforeDel[10], Side: AnchorAfter}, // also tombstoned 'o'!
		MarkItalic,
		nil,
	); err != nil {
		t.Fatalf("AddMarkByAnchor onto tombstoned OpIDs: %v", err)
	}
	afterDelSpans := docA.FormattedSpans()
	foundAwG := false
	for _, s := range afterDelSpans {
		if s.Text == "awG" {
			foundAwG = true
			if !s.HasMark(MarkLink) || !s.HasMark(MarkItalic) || !s.HasMark(MarkBold) {
				t.Fatalf("expected 'awG' between tombstoned anchors to have bold+italic+link, got %+v", s)
			}
		}
	}
	if !foundAwG {
		t.Fatalf("expected 'awG' span after boundary tombstoning, got %+v", afterDelSpans)
	}

	// 2. Exhaustive 7! = 5,040 factorial operation permutation convergence test!
	// Build a set of 7 causally rich operations (parent/child inserts, concurrent insert, tombstone delete,
	// bold AddMark, link AddMark, and bold RemoveMark on subrange) and deliver in EVERY ONE of 7! = 5,040 orders!
	pA := NewPeritextRichText("rA")
	pB := NewPeritextRichText("rB")
	pC := NewPeritextRichText("rC")

	insAB, err := pA.InsertText(0, "AB") // 2 ops: 'A' (parent=ROOT), 'B' (parent='A')
	if err != nil {
		t.Fatalf("pA.InsertText: %v", err)
	}
	_ = pB.ApplyOps(insAB)
	_ = pC.ApplyOps(insAB)

	insC, err := pB.InsertText(1, "X") // 1 op: 'X' inserted between 'A' and 'B' -> "AXB"
	if err != nil {
		t.Fatalf("pB.InsertText: %v", err)
	}
	delB, err := pC.DeleteRange(1, 1) // 1 op: concurrently tombstones 'B'
	if err != nil {
		t.Fatalf("pC.DeleteRange: %v", err)
	}
	_ = pA.ApplyOps(insC) // pA now sees "AXB"
	markBold, err := pA.AddMark(0, 3, MarkBold, nil, MarkExpandOptions{ExpandBefore: true, ExpandAfter: true})
	if err != nil {
		t.Fatalf("pA.AddMark bold: %v", err)
	}
	markLink, err := pA.AddMark(0, 2, MarkLink, map[string]string{"href": "https://x.example"}, MarkExpandOptions{})
	if err != nil {
		t.Fatalf("pA.AddMark link: %v", err)
	}
	unmarkBoldX, err := pA.RemoveMark(1, 2, MarkBold, MarkExpandOptions{})
	if err != nil {
		t.Fatalf("pA.RemoveMark bold on X: %v", err)
	}

	sevenOps := []PeritextOp{
		insAB[0],    // 0: Insert 'A'
		insAB[1],    // 1: Insert 'B' (depends on 'A' — arrives BEFORE 'A' in half of all 5,040 permutations!)
		insC[0],     // 2: Insert 'X' (leftChild of 'B' — arrives BEFORE 'B' in half of all permutations!)
		delB[0],     // 3: Delete 'B' (arrives BEFORE Insert 'B' in half of all permutations!)
		markBold,    // 4: AddMark bold [0..3)
		markLink,    // 5: AddMark link [0..2)
		unmarkBoldX, // 6: RemoveMark bold [1..2) (arrives BEFORE AddMark bold in half of all permutations!)
	}

	perm := []int{0, 1, 2, 3, 4, 5, 6}
	var wantPlain string
	var wantSpans []RichTextSpan
	permCount := 0

	for {
		replica := NewPeritextRichText("verifier")
		for _, opIdx := range perm {
			if err := replica.ApplyOp(sevenOps[opIdx]); err != nil {
				t.Fatalf("perm %d ApplyOp: %v", permCount, err)
			}
		}
		gotPlain := replica.PlainText()
		gotSpans := replica.FormattedSpans()
		if permCount == 0 {
			wantPlain = gotPlain
			wantSpans = gotSpans
			if wantPlain != "AX" {
				t.Fatalf("expected converged plain text %q, got %q", "AX", wantPlain)
			}
		} else {
			if gotPlain != wantPlain {
				t.Fatalf("permutation #%d (%v) plain text diverged: got %q, want %q", permCount, perm, gotPlain, wantPlain)
			}
			if !reflect.DeepEqual(gotSpans, wantSpans) {
				t.Fatalf("permutation #%d (%v) FormattedSpans diverged:\ngot:  %+v\nwant: %+v", permCount, perm, gotSpans, wantSpans)
			}
		}
		permCount++
		if !nextPerm(perm) {
			break
		}
	}
	if permCount != 5040 {
		t.Fatalf("expected 7! = 5040 permutations, ran %d", permCount)
	}
}

func TestV030MoveTreeConcurrentCyclePreventionTrashAndFactorialPermutations(t *testing.T) {
	// 1. Classic Kleppmann concurrent cycle test: Move(A under B) || Move(B under A).
	t1 := NewMoveTree("node-1")
	t2 := NewMoveTree("node-2")

	opInitA, err := t1.MoveNode("A", TreeRootID, map[string]string{"title": "Dir A"})
	if err != nil {
		t.Fatalf("init A: %v", err)
	}
	opInitB, err := t1.MoveNode("B", TreeRootID, map[string]string{"title": "Dir B"})
	if err != nil {
		t.Fatalf("init B: %v", err)
	}
	opInitChild, err := t1.MoveNode("doc-1", "A", map[string]string{"title": "Spec"})
	if err != nil {
		t.Fatalf("init doc-1: %v", err)
	}
	t2.ApplyMoveOps([]MoveOp{opInitA, opInitB, opInitChild})

	// Partition! t1 moves A under B; concurrently t2 moves B under A!
	opAUnderB, err := t1.MoveNode("A", "B", nil)
	if err != nil {
		t.Fatalf("Move(A under B): %v", err)
	}
	opBUnderA, err := t2.MoveNode("B", "A", nil)
	if err != nil {
		t.Fatalf("Move(B under A): %v", err)
	}

	// Reconcile in opposite orders: t2 receives older opAUnderB AFTER having already applied opBUnderA,
	// forcing automatic undo-then-redo replay!
	t1.ApplyMoveOp(opBUnderA)
	t2.ApplyMoveOp(opAUnderB)

	if err := t1.CheckInvariants(); err != nil {
		t.Fatalf("t1 invariant failure: %v", err)
	}
	if err := t2.CheckInvariants(); err != nil {
		t.Fatalf("t2 invariant failure: %v", err)
	}
	if !reflect.DeepEqual(t1.Subtree(TreeRootID), t2.Subtree(TreeRootID)) {
		t.Fatalf("MoveTree replicas diverged:\nt1=%+v\nt2=%+v", t1.Subtree(TreeRootID), t2.Subtree(TreeRootID))
	}
	// Because (4, "node-1") < (4, "node-2"), opAUnderB applies first (ROOT -> B -> A -> doc-1),
	// and opBUnderA sees IsAncestor("B", "A") == true at exact application time and is rejected!
	if !t2.IsAncestor("B", "A") || !t2.IsAncestor("B", "doc-1") || t2.IsAncestor("A", "B") {
		t.Fatalf("unexpected hierarchy after concurrent cycle resolution: %+v", t2.Subtree(TreeRootID))
	}
	st2 := t2.Stats()
	if st2.UndoSteps == 0 || st2.RedoSteps == 0 || st2.RejectedCycleOps != 1 {
		t.Fatalf("expected undo/redo replay and 1 rejected cycle op on t2, got %+v", st2)
	}

	// 2. Exhaustive 7! = 5,040 permutation test on 3-way cycles + trash deletion + concurrent restoration!
	rA := NewMoveTree("rep-A")
	rB := NewMoveTree("rep-B")
	rC := NewMoveTree("rep-C")

	o1, _ := rA.MoveNode("A", TreeRootID, map[string]string{"v": "1"})
	o2, _ := rA.MoveNode("B", TreeRootID, map[string]string{"v": "1"})
	o3, _ := rA.MoveNode("C", "A", map[string]string{"v": "1"})
	rB.ApplyMoveOps([]MoveOp{o1, o2, o3})
	rC.ApplyMoveOps([]MoveOp{o1, o2, o3})

	// Concurrent conflicting 3-way cycle + trash move + metadata update:
	o4, _ := rA.MoveNode("A", "B", map[string]string{"v": "2-from-A"}) // A -> B
	o5, _ := rB.MoveNode("B", "C", map[string]string{"v": "2-from-B"}) // B -> C (while C is under A!)
	o6, _ := rC.DeleteNode("C")                                        // C -> TRASH
	o7, _ := rB.MoveNode("D", "A", map[string]string{"v": "leaf-D"})   // new child D -> A

	ops := []MoveOp{o1, o2, o3, o4, o5, o6, o7}
	perm := []int{0, 1, 2, 3, 4, 5, 6}
	var wantLive, wantTrash []TreeNodeSnapshot
	count := 0

	for {
		mt := NewMoveTree("perm-check")
		for _, idx := range perm {
			mt.ApplyMoveOp(ops[idx])
			// Invariant must hold after EVERY SINGLE intermediate step, even out-of-order!
			if err := mt.CheckInvariants(); err != nil {
				t.Fatalf("perm %d (%v) intermediate invariant broken: %v", count, perm, err)
			}
		}
		gotLive := mt.Subtree(TreeRootID)
		gotTrash := mt.Subtree(TrashRootID)
		if count == 0 {
			wantLive = gotLive
			wantTrash = gotTrash
		} else {
			if !reflect.DeepEqual(gotLive, wantLive) || !reflect.DeepEqual(gotTrash, wantTrash) {
				t.Fatalf("perm %d (%v) MoveTree diverged!\ngotLive=%+v\nwantLive=%+v\ngotTrash=%+v\nwantTrash=%+v",
					count, perm, gotLive, wantLive, gotTrash, wantTrash)
			}
		}
		count++
		if !nextPerm(perm) {
			break
		}
	}
	if count != 5040 {
		t.Fatalf("expected 5040 MoveTree permutations, ran %d", count)
	}
}

func TestV030InertGoroutinesAndConcurrentRaceSafety(t *testing.T) {
	before := runtime.NumGoroutine()
	rt := NewPeritextRichText("race-rt")
	mt := NewMoveTree("race-mt")
	after := runtime.NumGoroutine()
	if after > before {
		t.Fatalf("CRDT v0.3.0 constructors spawned goroutines: before=%d after=%d", before, after)
	}

	_, _ = rt.InsertText(0, "Initial collaborative paragraph.")
	_, _ = mt.MoveNode("folder-0", TreeRootID, nil)

	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			peerRT := NewPeritextRichText(fmt.Sprintf("peer-rt-%d", worker))
			peerMT := NewMoveTree(fmt.Sprintf("peer-mt-%d", worker))
			_ = peerRT.Merge(rt)
			peerMT.Merge(mt)

			for i := 0; i < 15; i++ {
				_, _ = peerRT.InsertText(0, fmt.Sprintf("[%d]", worker))
				if peerRT.Len() >= 3 {
					_, _ = peerRT.AddMark(0, 3, MarkBold, nil, MarkExpandOptions{ExpandAfter: true})
				}
				_ = rt.Merge(peerRT)
				_ = rt.PlainText()
				_ = rt.FormattedSpans()

				node := fmt.Sprintf("n-%d", (worker+i)%6)
				parent := fmt.Sprintf("n-%d", (worker+i+1)%6)
				op, err := peerMT.MoveNode(node, parent, map[string]string{"w": "1"})
				if err == nil {
					mt.ApplyMoveOp(op)
				}
				_ = mt.Subtree(TreeRootID)
			}
		}(g)
	}
	wg.Wait()
	if err := mt.CheckInvariants(); err != nil {
		t.Fatalf("concurrent MoveTree invariant check failed: %v", err)
	}
}

// ============================================================================
// Benchmarks (`-count=3 -benchmem`)
// ============================================================================

func BenchmarkPeritextRichTextConvergence(b *testing.B) {
	rA := NewPeritextRichText("bench-A")
	rB := NewPeritextRichText("bench-B")
	_, _ = rA.InsertText(0, "RawGo collaborative rich-text engine")
	_ = rB.Merge(rA)
	_, _ = rA.AddMark(0, 5, MarkBold, nil, MarkExpandOptions{ExpandAfter: true})
	_, _ = rA.AddMark(6, 19, MarkItalic, nil, MarkExpandOptions{})
	_, _ = rB.InsertText(5, " v0.3")
	_, _ = rB.AddMark(20, 29, MarkCode, nil, MarkExpandOptions{})

	opsA := rA.ExportOps()
	opsB := rB.ExportOps()

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		target := NewPeritextRichText("sink")
		_ = target.ApplyOps(opsB)
		_ = target.ApplyOps(opsA)
		spans := target.FormattedSpans()
		if len(spans) == 0 {
			b.Fatal("empty spans")
		}
	}
}

func BenchmarkMoveTreeUndoRedoConvergence(b *testing.B) {
	tA := NewMoveTree("bench-node-A")
	tB := NewMoveTree("bench-node-B")
	for i := 0; i < 16; i++ {
		parent := TreeRootID
		if i > 0 {
			parent = fmt.Sprintf("dir-%d", (i-1)/2)
		}
		op, _ := tA.MoveNode(fmt.Sprintf("dir-%d", i), parent, nil)
		tB.ApplyMoveOp(op)
	}
	// Generate concurrent out-of-order conflicting moves requiring undo-then-redo replay.
	_, _ = tA.MoveNode("dir-3", "dir-10", nil)
	_, _ = tA.MoveNode("dir-7", "dir-2", nil)
	_, _ = tB.MoveNode("dir-10", "dir-3", nil)
	_, _ = tB.DeleteNode("dir-8")

	opsA := tA.ExportOps()
	opsB := tB.ExportOps()

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		sink := NewMoveTree("sink")
		sink.ApplyMoveOps(opsB)
		sink.ApplyMoveOps(opsA)
		if !sink.IsLive("dir-0") {
			b.Fatal("expected dir-0 live")
		}
	}
}
