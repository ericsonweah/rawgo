package succinct

import "testing"

func TestRankSelectEliasFanoLOUDSTreeAndWaveletTreeQuantiles(t *testing.T) {
	// 1. Jacobson/Clark RankBitVector O(1) Rank1/Rank0 and Select1/Select0
	bitsIn := make([]bool, 200)
	var onesIdx []int
	for i := 0; i < 200; i++ {
		if i%3 == 0 || i%7 == 0 {
			bitsIn[i] = true
			onesIdx = append(onesIdx, i)
		}
	}
	bv := NewRankBitVector(bitsIn)
	if bv.OnesCount() != len(onesIdx) {
		t.Fatalf("expected OnesCount=%d, got %d", len(onesIdx), bv.OnesCount())
	}
	for k, pos := range onesIdx {
		if got := bv.Select1(k); got != pos {
			t.Fatalf("Select1(%d)=%d, want %d", k, got, pos)
		}
		if r := bv.Rank1(pos); r != k {
			t.Fatalf("Rank1(%d)=%d, want %d", pos, r, k)
		}
	}

	// 2. Elias-Fano monotone sequence compression, O(1) Get & NextGEQ
	sorted := []uint64{3, 7, 19, 42, 105, 512, 1024, 4096, 8192, 16384}
	ef := EncodeEliasFano(sorted)
	for i, want := range sorted {
		if got := ef.Get(i); got != want {
			t.Fatalf("EliasFano.Get(%d)=%d, want %d", i, got, want)
		}
	}
	val, idx, ok := ef.NextGEQ(500)
	if !ok || val != 512 || idx != 5 {
		t.Fatalf("expected NextGEQ(500) -> (512, 5, true), got (%d, %d, %v)", val, idx, ok)
	}

	// 3. LOUDS Succinct Tree (6 nodes in BFS order: 0 -> [1,2,3], 1 -> [4,5], 2 -> [], 3 -> [], 4 -> [], 5 -> [])
	louds := BuildLOUDSTree([][]int{
		{1, 2, 3},
		{4, 5},
		{},
		{},
		{},
		{},
	})
	if louds.Degree(0) != 3 || louds.Degree(1) != 2 || louds.Degree(2) != 0 {
		t.Fatalf("unexpected LOUDS degrees: d(0)=%d d(1)=%d d(2)=%d", louds.Degree(0), louds.Degree(1), louds.Degree(2))
	}
	if louds.FirstChild(1) != 4 || louds.Parent(5) != 1 || louds.Parent(3) != 0 {
		t.Fatalf("unexpected LOUDS navigation: firstChild(1)=%d parent(5)=%d parent(3)=%d",
			louds.FirstChild(1), louds.Parent(5), louds.Parent(3))
	}

	// 4. Wavelet Tree Access, Rank & RangeQuantile
	seq := []int{9, 1, 7, 3, 7, 2, 8, 5, 7, 4}
	wt := BuildWaveletTree(seq)
	for i, want := range seq {
		if got := wt.Access(i); got != want {
			t.Fatalf("WaveletTree.Access(%d)=%d, want %d", i, got, want)
		}
	}
	if r := wt.Rank(7, 9); r != 3 {
		t.Fatalf("expected Rank(7, 9)=3, got %d", r)
	}
	// Subarray seq[2:8] is [7, 3, 7, 2, 8, 5] -> sorted: [2, 3, 5, 7, 7, 8]
	// k=0 -> 2, k=2 -> 5, k=5 -> 8
	if q0 := wt.RangeQuantile(2, 8, 0); q0 != 2 {
		t.Fatalf("expected RangeQuantile(2,8,0)=2, got %d", q0)
	}
	if q2 := wt.RangeQuantile(2, 8, 2); q2 != 5 {
		t.Fatalf("expected RangeQuantile(2,8,2)=5, got %d", q2)
	}
	if q5 := wt.RangeQuantile(2, 8, 5); q5 != 8 {
		t.Fatalf("expected RangeQuantile(2,8,5)=8, got %d", q5)
	}
}
