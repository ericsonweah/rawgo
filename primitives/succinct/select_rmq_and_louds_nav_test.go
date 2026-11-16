package succinct

import (
	"math/bits"
	"math/rand"
	"testing"
)

func TestV020CompactRankSelect_SparseDenseClusteredAndZeroAlloc(t *testing.T) {
	if Version != "v0.2.0" {
		t.Fatalf("Version = %q, want %q", Version, "v0.2.0")
	}

	// 1. Exhaustive broadword SelectInWord64 check across diverse 64-bit patterns.
	rng := rand.New(rand.NewSource(42))
	testWords := []uint64{
		0, 1, 1 << 63, ^uint64(0), 0x8040201008040201, 0x5555555555555555, 0xaaaaaaaaaaaaaaaa,
	}
	for i := 0; i < 2000; i++ {
		testWords = append(testWords, rng.Uint64())
	}
	for _, w := range testWords {
		if got := SelectInWord64(w, -1); got != -1 {
			t.Fatalf("SelectInWord64(%x, -1) = %d, want -1", w, got)
		}
		pop := bits.OnesCount64(w)
		if got := SelectInWord64(w, pop); got != -1 {
			t.Fatalf("SelectInWord64(%x, %d) = %d, want -1", w, pop, got)
		}
		rem := w
		for r := 0; r < pop; r++ {
			want := bits.TrailingZeros64(rem)
			if got := SelectInWord64(w, r); got != want {
				t.Fatalf("SelectInWord64(0x%016x, %d) = %d, want %d", w, r, got, want)
			}
			rem &= rem - 1
		}
	}

	// 2. Verify Rank1, Rank0, Select1, Select0 across sparse, dense, and clustered distributions.
	const nBits = 40000
	distributions := []struct {
		name string
		gen  func(i int) bool
	}{
		{
			name: "sparse_1_in_700", // triggers sparse exactPos spans (>16,384 bits per 512 ones)
			gen:  func(i int) bool { return i%709 == 7 },
		},
		{
			name: "dense_99_percent", // triggers sparse exactPos spans on Select0
			gen:  func(i int) bool { return i%677 != 13 },
		},
		{
			name: "clustered_bursts", // bursts of dense ones separated by 20,000-bit deserts
			gen: func(i int) bool {
				return (i >= 100 && i < 900) || (i >= 25000 && i < 25750 && i%2 == 0) || i == 39999
			},
		},
	}

	for _, dist := range distributions {
		t.Run(dist.name, func(t *testing.T) {
			raw := make([]bool, nBits)
			var onesPos, zerosPos []int
			for i := 0; i < nBits; i++ {
				b := dist.gen(i)
				raw[i] = b
				if b {
					onesPos = append(onesPos, i)
				} else {
					zerosPos = append(zerosPos, i)
				}
			}
			crs := NewCompactRankSelect(raw)
			if crs.BitLen() != nBits || crs.OnesCount() != len(onesPos) || crs.ZerosCount() != len(zerosPos) {
				t.Fatalf("counts mismatch: len=%d ones=%d/%d zeros=%d/%d",
					crs.BitLen(), crs.OnesCount(), len(onesPos), crs.ZerosCount(), len(zerosPos))
			}
			if crs.ByteSize() <= nBits/8 {
				t.Fatalf("unexpected ByteSize=%d for %d bits", crs.ByteSize(), nBits)
			}

			cumOne := 0
			for i := 0; i <= nBits; i++ {
				if got := crs.Rank1(i); got != cumOne {
					t.Fatalf("Rank1(%d) = %d, want %d", i, got, cumOne)
				}
				if got0 := crs.Rank0(i); got0 != i-cumOne {
					t.Fatalf("Rank0(%d) = %d, want %d", i, got0, i-cumOne)
				}
				if i < nBits && raw[i] {
					cumOne++
				}
			}

			for k, want := range onesPos {
				if got := crs.Select1(k); got != want {
					t.Fatalf("Select1(%d) = %d, want %d", k, got, want)
				}
			}
			for k, want := range zerosPos {
				if got := crs.Select0(k); got != want {
					t.Fatalf("Select0(%d) = %d, want %d", k, got, want)
				}
			}
			if crs.Select1(-1) != -1 || crs.Select1(len(onesPos)) != -1 {
				t.Fatalf("Select1 out-of-range failed")
			}
			if crs.Select0(-1) != -1 || crs.Select0(len(zerosPos)) != -1 {
				t.Fatalf("Select0 out-of-range failed")
			}

			// Verify 0 allocs/op on Rank1, Rank0, Select1, Select0!
			allocs := testing.AllocsPerRun(200, func() {
				_ = crs.Rank1(25123)
				_ = crs.Rank0(25123)
				if len(onesPos) > 0 {
					_ = crs.Select1(len(onesPos) / 2)
				}
				if len(zerosPos) > 0 {
					_ = crs.Select0(len(zerosPos) / 2)
				}
			})
			if allocs != 0 {
				t.Fatalf("expected 0 allocs/op on CompactRankSelect queries, got %v", allocs)
			}
		})
	}
}

func TestV020SuccinctRMQ_ExhaustiveAllPairsAndBalancedParenthesesOps(t *testing.T) {
	// Include duplicates, negative values, monotonic runs, and boundary minima across multiple superblocks!
	const n = 580 // > 1,024 BP bits (spans multiple superblocks and >= 19 64-bit words)
	rng := rand.New(rand.NewSource(20261115))
	arr := make([]int64, n)
	for i := 0; i < n; i++ {
		arr[i] = int64(rng.Intn(90) - 45) // frequent ties to stress leftmost tie-breaking!
	}

	rmq := BuildSuccinctRMQ(arr)
	if rmq.Len() != n || rmq.BitLen() != 2*n {
		t.Fatalf("unexpected SuccinctRMQ dimensions: Len=%d BitLen=%d", rmq.Len(), rmq.BitLen())
	}
	// Mutate original slice in-place to prove SuccinctRMQ retained zero references to arr!
	oracle := make([]int64, n)
	copy(oracle, arr)
	for i := range arr {
		arr[i] = 999999999
	}

	// 1. Verify 100% agreement with brute-force argmin across ALL O(N^2) pairs [l, r]!
	for l := 0; l < n; l++ {
		bestIdx := l
		bestVal := oracle[l]
		for r := l; r < n; r++ {
			if oracle[r] < bestVal {
				bestVal = oracle[r]
				bestIdx = r
			}
			got := rmq.RangeMinIndex(l, r)
			if got != bestIdx {
				t.Fatalf("RangeMinIndex(%d, %d) = %d (val=%d), want %d (val=%d)",
					l, r, got, oracle[got], bestIdx, bestVal)
			}
		}
	}
	if rmq.RangeMinIndex(-1, 2) != -1 || rmq.RangeMinIndex(5, 3) != -1 || rmq.RangeMinIndex(0, n) != -1 {
		t.Fatalf("expected -1 on invalid RangeMinIndex bounds")
	}

	// 2. Verify Balanced Parentheses Excess, FindClose, FindOpen, Enclose against exact stack oracle!
	var openStack []int
	matchClose := make([]int, 2*n)
	matchOpen := make([]int, 2*n)
	parentOpen := make([]int, 2*n)
	for i := 0; i < 2*n; i++ {
		matchClose[i] = -1
		matchOpen[i] = -1
		parentOpen[i] = -1
	}
	curEx := 0
	for p := 0; p < 2*n; p++ {
		if rmq.bp.Get(p) {
			if len(openStack) > 0 {
				parentOpen[p] = openStack[len(openStack)-1]
			}
			openStack = append(openStack, p)
			curEx++
		} else {
			op := openStack[len(openStack)-1]
			openStack = openStack[:len(openStack)-1]
			matchClose[op] = p
			matchOpen[p] = op
			parentOpen[p] = parentOpen[op]
			curEx--
		}
		if gotEx := rmq.Excess(p); gotEx != curEx {
			t.Fatalf("Excess(%d) = %d, want %d", p, gotEx, curEx)
		}
	}
	if len(openStack) != 0 || curEx != 0 {
		t.Fatalf("BP sequence not balanced")
	}

	for p := 0; p < 2*n; p++ {
		if gotC := rmq.FindClose(p); gotC != matchClose[p] {
			t.Fatalf("FindClose(%d) = %d, want %d", p, gotC, matchClose[p])
		}
		if gotO := rmq.FindOpen(p); gotO != matchOpen[p] {
			t.Fatalf("FindOpen(%d) = %d, want %d", p, gotO, matchOpen[p])
		}
		if gotE := rmq.Enclose(p); gotE != parentOpen[p] {
			t.Fatalf("Enclose(%d) = %d, want %d", p, gotE, parentOpen[p])
		}
	}

	allocs := testing.AllocsPerRun(200, func() {
		_ = rmq.RangeMinIndex(17, n-19)
		_ = rmq.FindClose(0)
		_ = rmq.FindOpen(matchClose[0])
		_ = rmq.Enclose(1)
	})
	if allocs != 0 {
		t.Fatalf("expected 0 allocs/op on SuccinctRMQ queries, got %v", allocs)
	}
}

func TestV020LOUDSNavigator_FullTreeNavigationAndLCA(t *testing.T) {
	// 12-node BFS tree:
	//         0
	//      /  |  \
	//     1   2   3
	//    / \     /|\
	//   4   5   6 7 8
	//      / \      |
	//     9  10    11
	bfs := [][]int{
		0:  {1, 2, 3},
		1:  {4, 5},
		2:  {},
		3:  {6, 7, 8},
		4:  {},
		5:  {9, 10},
		6:  {},
		7:  {},
		8:  {11},
		9:  {},
		10: {},
		11: {},
	}
	nav := BuildLOUDSNavigator(bfs)
	if nav.NodeCount != 12 || nav.BitLen() != 2*12+1 {
		t.Fatalf("unexpected LOUDSNavigator NodeCount=%d BitLen=%d (want 12, 25)", nav.NodeCount, nav.BitLen())
	}

	// Build explicit reference tree oracle.
	wantParent := make([]int, len(bfs))
	wantParent[0] = -1
	for u, kids := range bfs {
		if gotDeg := nav.Degree(u); gotDeg != len(kids) {
			t.Fatalf("Degree(%d) = %d, want %d", u, gotDeg, len(kids))
		}
		if len(kids) == 0 {
			if nav.FirstChild(u) != -1 || nav.LastChild(u) != -1 {
				t.Fatalf("leaf %d expected FirstChild/LastChild == -1", u)
			}
		} else {
			if nav.FirstChild(u) != kids[0] {
				t.Fatalf("FirstChild(%d) = %d, want %d", u, nav.FirstChild(u), kids[0])
			}
			if nav.LastChild(u) != kids[len(kids)-1] {
				t.Fatalf("LastChild(%d) = %d, want %d", u, nav.LastChild(u), kids[len(kids)-1])
			}
		}
		for rank, c := range kids {
			wantParent[c] = u
			if gotRank := nav.ChildRank(c); gotRank != rank {
				t.Fatalf("ChildRank(%d) = %d, want %d", c, gotRank, rank)
			}
			wantNext := -1
			if rank+1 < len(kids) {
				wantNext = kids[rank+1]
			}
			if gotNext := nav.NextSibling(c); gotNext != wantNext {
				t.Fatalf("NextSibling(%d) = %d, want %d", c, gotNext, wantNext)
			}
		}
	}
	if nav.Parent(0) != -1 || nav.ChildRank(0) != -1 || nav.NextSibling(0) != -1 {
		t.Fatalf("root 0 expected Parent/ChildRank/NextSibling == -1")
	}
	for u := 1; u < len(bfs); u++ {
		if gotP := nav.Parent(u); gotP != wantParent[u] {
			t.Fatalf("Parent(%d) = %d, want %d", u, gotP, wantParent[u])
		}
	}

	var refSubtree func(u int) int
	refSubtree = func(u int) int {
		s := 1
		for _, c := range bfs[u] {
			s += refSubtree(c)
		}
		return s
	}
	for u := 0; u < len(bfs); u++ {
		if gotS := nav.SubtreeSize(u); gotS != refSubtree(u) {
			t.Fatalf("SubtreeSize(%d) = %d, want %d", u, gotS, refSubtree(u))
		}
	}

	refLCA := func(u, v int) int {
		anc := make(map[int]bool)
		for x := u; x != -1; x = wantParent[x] {
			anc[x] = true
		}
		for y := v; y != -1; y = wantParent[y] {
			if anc[y] {
				return y
			}
		}
		return -1
	}
	for u := 0; u < len(bfs); u++ {
		for v := 0; v < len(bfs); v++ {
			if got := nav.LCA(u, v); got != refLCA(u, v) {
				t.Fatalf("LCA(%d, %d) = %d, want %d", u, v, got, refLCA(u, v))
			}
		}
	}

	allocs := testing.AllocsPerRun(200, func() {
		_ = nav.LCA(9, 11)
		_ = nav.SubtreeSize(3)
		_ = nav.LastChild(0)
		_ = nav.NextSibling(6)
		_ = nav.ChildRank(8)
	})
	if allocs != 0 {
		t.Fatalf("expected 0 allocs/op on LOUDSNavigator queries, got %v", allocs)
	}
}

func BenchmarkV020CompactRankSelect_Select1AndRank1_1MBits(b *testing.B) {
	const n = 1_000_000
	raw := make([]bool, n)
	for i := 0; i < n; i += 7 {
		raw[i] = true
	}
	crs := NewCompactRankSelect(raw)
	ones := crs.OnesCount()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		pos := crs.Select1((i * 131) % ones)
		if crs.Rank1(pos) < 0 {
			b.Fatal("invalid rank")
		}
	}
}

func BenchmarkV020SuccinctRMQ_RangeMinIndex_100K(b *testing.B) {
	const n = 100_000
	rng := rand.New(rand.NewSource(7))
	vals := make([]int64, n)
	for i := range vals {
		vals[i] = rng.Int63()
	}
	rmq := BuildSuccinctRMQ(vals)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		l := (i * 97) % (n / 2)
		r := l + 500 + (i % (n / 2))
		if r >= n {
			r = n - 1
		}
		if rmq.RangeMinIndex(l, r) < 0 {
			b.Fatal("invalid RMQ")
		}
	}
}

func BenchmarkV020LOUDSNavigator_LCA_10KNodes(b *testing.B) {
	const n = 10_000
	bfs := make([][]int, n)
	next := 1
	for u := 0; u < n && next < n; u++ {
		for k := 0; k < 4 && next < n; k++ {
			bfs[u] = append(bfs[u], next)
			next++
		}
	}
	nav := BuildLOUDSNavigator(bfs)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		u := (i * 73) % n
		v := (i*199 + 5000) % n
		if nav.LCA(u, v) < 0 {
			b.Fatal("invalid LCA")
		}
	}
}
