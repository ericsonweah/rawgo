package ukkonen

import (
	"bytes"
	"math/rand"
	"reflect"
	"sort"
	"testing"
)

func naiveDistinctSubstrings(b []byte) int64 {
	if len(b) == 0 {
		return 0
	}
	seen := make(map[string]struct{}, len(b)*(len(b)+1)/2)
	for i := 0; i < len(b); i++ {
		for j := i + 1; j <= len(b); j++ {
			seen[string(b[i:j])] = struct{}{}
		}
	}
	return int64(len(seen))
}

func naiveLongestRepeatedSubstring(b []byte) []byte {
	counts := make(map[string]int)
	for i := 0; i < len(b); i++ {
		for j := i + 1; j <= len(b); j++ {
			counts[string(b[i:j])]++
		}
	}
	best := ""
	for sub, c := range counts {
		if c >= 2 {
			if len(sub) > len(best) || (len(sub) == len(best) && sub < best) {
				best = sub
			}
		}
	}
	if best == "" {
		return nil
	}
	return []byte(best)
}

func naiveFindAllOccurrences(text, pat []byte) []int {
	if len(pat) == 0 || len(pat) > len(text) {
		return nil
	}
	var out []int
	for i := 0; i+len(pat) <= len(text); i++ {
		if bytes.Equal(text[i:i+len(pat)], pat) {
			out = append(out, i)
		}
	}
	return out
}

func generateFibonacciBytes(iters int) []byte {
	a := []byte("a")
	b := []byte("ab")
	for k := 0; k < iters; k++ {
		next := make([]byte, 0, len(b)+len(a))
		next = append(next, b...)
		next = append(next, a...)
		a, b = b, next
	}
	return b
}

func TestOnlineSuffixTreeStreamingOracleParity(t *testing.T) {
	rng := rand.New(rand.NewSource(42))
	randDNA := make([]byte, 96)
	dnaAlpha := []byte("ACGT")
	for i := range randDNA {
		randDNA[i] = dnaAlpha[rng.Intn(len(dnaAlpha))]
	}

	randBinary := make([]byte, 64)
	for i := range randBinary {
		// Include 0x00 and repeated low-entropy bytes to test binary fidelity without sentinel collisions.
		randBinary[i] = byte(rng.Intn(4))
	}

	corpora := []struct {
		name string
		data []byte
	}{
		{name: "bananas", data: []byte("bananas")},
		{name: "banana_implicit", data: []byte("banana")},
		{name: "repetitive_a", data: bytes.Repeat([]byte("a"), 40)},
		{name: "periodic_abacaba", data: []byte("abacabadabacabaeabacabadabacaba")},
		{name: "fibonacci", data: generateFibonacciBytes(6)}, // length 34, rich maximal/implicit repeats
		{name: "dna_random", data: randDNA},
		{name: "binary_with_nulls", data: randBinary},
	}

	for _, tc := range corpora {
		t.Run(tc.name, func(t *testing.T) {
			ost := NewOnlineSuffixTree()
			if ost.DistinctSubstringCount() != 0 || ost.LongestRepeatedSubstring() != nil {
				t.Fatalf("expected empty initial OnlineSuffixTree")
			}

			for step := 0; step < len(tc.data); step++ {
				ost.ExtendByte(tc.data[step])
				prefix := tc.data[:step+1]

				gotDist := ost.DistinctSubstringCount()
				wantDist := naiveDistinctSubstrings(prefix)
				if gotDist != wantDist {
					t.Fatalf("step %d (%q): DistinctSubstringCount = %d, want %d", step, prefix, gotDist, wantDist)
				}

				gotLRS := ost.LongestRepeatedSubstring()
				wantLRS := naiveLongestRepeatedSubstring(prefix)
				if !bytes.Equal(gotLRS, wantLRS) {
					t.Fatalf("step %d (%q): LongestRepeatedSubstring = %q, want %q", step, prefix, gotLRS, wantLRS)
				}

				// Verify pattern queries at representative phases + final phase.
				if step == len(tc.data)-1 || step%7 == 0 || step < 12 {
					for i := 0; i < len(prefix); i++ {
						maxJ := i + 8
						if maxJ > len(prefix) {
							maxJ = len(prefix)
						}
						for j := i + 1; j <= maxJ; j++ {
							pat := prefix[i:j]
							if !ost.Contains(pat) {
								t.Fatalf("step %d: Contains(%q) = false, want true", step, pat)
							}
							wantOccs := naiveFindAllOccurrences(prefix, pat)
							gotOccs := ost.FindAllOccurrences(pat)
							if !reflect.DeepEqual(gotOccs, wantOccs) {
								t.Fatalf("step %d: FindAllOccurrences(%q) = %v, want %v", step, pat, gotOccs, wantOccs)
							}
							gotCnt := ost.CountOccurrences(pat)
							if gotCnt != len(wantOccs) {
								t.Fatalf("step %d: CountOccurrences(%q) = %d, want %d", step, pat, gotCnt, len(wantOccs))
							}
						}
					}
					absent := append([]byte(nil), prefix...)
					absent = append(absent, 0xFE)
					if ost.Contains(absent) || ost.CountOccurrences(absent) != 0 || ost.FindAllOccurrences(absent) != nil {
						t.Fatalf("step %d: expected absent pattern %x to have 0 matches", step, absent)
					}
				}
			}

			// Verify ExtendBytes produces identical query results to byte-by-byte ExtendByte.
			batchTree := NewOnlineSuffixTree()
			batchTree.ExtendBytes(tc.data[:len(tc.data)/2])
			batchTree.ExtendBytes(tc.data[len(tc.data)/2:])
			if batchTree.DistinctSubstringCount() != ost.DistinctSubstringCount() {
				t.Fatalf("ExtendBytes DistinctSubstringCount mismatch")
			}
			if !bytes.Equal(batchTree.LongestRepeatedSubstring(), ost.LongestRepeatedSubstring()) {
				t.Fatalf("ExtendBytes LongestRepeatedSubstring mismatch")
			}
		})
	}
}

func TestOnlineSuffixTreeZeroAllocQueries(t *testing.T) {
	ost := NewOnlineSuffixTree()
	ost.ExtendBytes(bytes.Repeat([]byte("ACGTACGTAGCTAGCT"), 64))
	pat := []byte("ACGTAGCT")

	allocsDist := testing.AllocsPerRun(100, func() {
		if ost.DistinctSubstringCount() <= 0 {
			t.Fatal("unexpected zero count")
		}
	})
	if allocsDist != 0 {
		t.Fatalf("expected 0 allocs/op for DistinctSubstringCount, got %v", allocsDist)
	}

	allocsContains := testing.AllocsPerRun(100, func() {
		if !ost.Contains(pat) {
			t.Fatal("expected match")
		}
	})
	if allocsContains != 0 {
		t.Fatalf("expected 0 allocs/op for Contains, got %v", allocsContains)
	}

	allocsCount := testing.AllocsPerRun(100, func() {
		if ost.CountOccurrences(pat) == 0 {
			t.Fatal("expected non-zero occurrences")
		}
	})
	if allocsCount != 0 {
		t.Fatalf("expected 0 allocs/op for CountOccurrences, got %v", allocsCount)
	}
}

func naiveGeneralizedLCSK(docs [][]byte, minDocs int) ([]byte, []int) {
	if minDocs <= 0 || minDocs > len(docs) {
		return nil, nil
	}
	subDocs := make(map[string]map[int]bool)
	for d, doc := range docs {
		for i := 0; i < len(doc); i++ {
			for j := i + 1; j <= len(doc); j++ {
				s := string(doc[i:j])
				m := subDocs[s]
				if m == nil {
					m = make(map[int]bool)
					subDocs[s] = m
				}
				m[d] = true
			}
		}
	}
	best := ""
	var bestIDs []int
	for s, m := range subDocs {
		if len(m) >= minDocs {
			if len(s) > len(best) || (len(s) == len(best) && s < best) {
				best = s
				bestIDs = bestIDs[:0]
				for d := range m {
					bestIDs = append(bestIDs, d)
				}
				sort.Ints(bestIDs)
			}
		}
	}
	if best == "" {
		return nil, nil
	}
	return []byte(best), bestIDs
}

func naiveMaximalRepeats(docs [][]byte, minLen int) []MaximalRepeat {
	if minLen < 1 {
		minLen = 1
	}
	type occ struct {
		docID int
		pos   int
	}
	occMap := make(map[string][]occ)
	for d, doc := range docs {
		for i := 0; i < len(doc); i++ {
			for j := i + minLen; j <= len(doc); j++ {
				s := string(doc[i:j])
				occMap[s] = append(occMap[s], occ{docID: d, pos: i})
			}
		}
	}

	var out []MaximalRepeat
	for s, occs := range occMap {
		if len(occs) < 2 {
			continue
		}
		l := len(s)
		leftDiv := false
		rightDiv := false
		firstLeft := int32(0)
		firstRight := int32(0)
		for idx, o := range occs {
			var lc, rc int32
			if o.pos == 0 {
				lc = int32(-1 - o.docID)
			} else {
				lc = int32(docs[o.docID][o.pos-1])
			}
			if o.pos+l == len(docs[o.docID]) {
				rc = int32(256 + o.docID)
			} else {
				rc = int32(docs[o.docID][o.pos+l])
			}
			if idx == 0 {
				firstLeft = lc
				firstRight = rc
			} else {
				if lc != firstLeft {
					leftDiv = true
				}
				if rc != firstRight {
					rightDiv = true
				}
			}
		}
		if !leftDiv || !rightDiv {
			continue
		}
		docSet := make(map[int]bool)
		for _, o := range occs {
			docSet[o.docID] = true
		}
		var docIDs []int
		for d := range docSet {
			docIDs = append(docIDs, d)
		}
		sort.Ints(docIDs)
		out = append(out, MaximalRepeat{
			Substring:     []byte(s),
			Length:        l,
			TotalCount:    len(occs),
			DocumentCount: len(docIDs),
			DocIDs:        docIDs,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Length != out[j].Length {
			return out[i].Length > out[j].Length
		}
		return bytes.Compare(out[i].Substring, out[j].Substring) < 0
	})
	return out
}

func TestGeneralizedSuffixTreeOracleParity(t *testing.T) {
	docs := [][]byte{
		[]byte("x_consensus_raft_quorum_v1\x00tail"),
		[]byte("y_consensus_raft_quorum_v2\x00end"),
		[]byte("z_consensus_raft_log_compaction"),
		[]byte("w_paxos_quorum_v1_and_raft_log"),
		[]byte("u_raft_log_snapshot_engine"),
	}

	gst, err := BuildGeneralizedSuffixTree(docs)
	if err != nil {
		t.Fatalf("BuildGeneralizedSuffixTree failed: %v", err)
	}
	if gst.NumDocuments() != len(docs) {
		t.Fatalf("NumDocuments = %d, want %d", gst.NumDocuments(), len(docs))
	}

	// Verify LongestCommonSubstringK for every k in 1..len(docs)+1.
	for k := 1; k <= len(docs)+1; k++ {
		gotSub, gotIDs := gst.LongestCommonSubstringK(k)
		wantSub, wantIDs := naiveGeneralizedLCSK(docs, k)
		if !bytes.Equal(gotSub, wantSub) || !reflect.DeepEqual(gotIDs, wantIDs) {
			t.Fatalf("k=%d: LongestCommonSubstringK = (%q, %v), want (%q, %v)", k, gotSub, gotIDs, wantSub, wantIDs)
		}
	}

	// Verify DocumentFrequency across all substrings of all docs + absent patterns + binary 0x00 substrings.
	for _, doc := range docs {
		for i := 0; i < len(doc); i++ {
			for j := i + 1; j <= len(doc) && j <= i+10; j++ {
				pat := doc[i:j]
				gotCnt, gotIDs := gst.DocumentFrequency(pat)
				var wantIDs []int
				for dIdx, dBytes := range docs {
					if bytes.Contains(dBytes, pat) {
						wantIDs = append(wantIDs, dIdx)
					}
				}
				if gotCnt != len(wantIDs) || !reflect.DeepEqual(gotIDs, wantIDs) {
					t.Fatalf("DocumentFrequency(%q) = (%d, %v), want (%d, %v)", pat, gotCnt, gotIDs, len(wantIDs), wantIDs)
				}
			}
		}
	}
	if cnt, ids := gst.DocumentFrequency([]byte("nonexistent_token")); cnt != 0 || ids != nil {
		t.Fatalf("expected 0 doc frequency for absent token, got (%d, %v)", cnt, ids)
	}

	// Verify MaximalRepeats against exact Gusfield left+right maximality oracle.
	for _, minLen := range []int{1, 3, 6, 12} {
		gotMR := gst.MaximalRepeats(minLen)
		wantMR := naiveMaximalRepeats(docs, minLen)
		if !reflect.DeepEqual(gotMR, wantMR) {
			t.Fatalf("minLen=%d: MaximalRepeats mismatch:\ngot:  %+v\nwant: %+v", minLen, gotMR, wantMR)
		}
	}
}

func TestGeneralizedSuffixTreeMultiWordOver64Docs(t *testing.T) {
	// Exercise D = 80 documents (> 64 bits, requiring 2 uint64 bitmask words per node).
	const D = 80
	docs := make([]string, D)
	for d := 0; d < D; d++ {
		switch {
		case d < 20:
			docs[d] = "header_SHARED_ALL_DOCS_clusterA_special_token_" + string(rune('A'+(d%26)))
		case d < 55:
			docs[d] = "prefix_SHARED_ALL_DOCS_clusterB_long_shared_segment_99"
		default:
			docs[d] = "footer_SHARED_ALL_DOCS_clusterC_tail"
		}
	}

	gst, err := BuildGeneralizedSuffixTreeStrings(docs)
	if err != nil {
		t.Fatalf("BuildGeneralizedSuffixTreeStrings(80) failed: %v", err)
	}

	// All 80 docs share "_SHARED_ALL_DOCS_cluster"
	subAll, idsAll := gst.LongestCommonSubstringK(D)
	if string(subAll) != "_SHARED_ALL_DOCS_cluster" || len(idsAll) != D {
		t.Fatalf("80-doc all-LCS = (%q, len=%d), want ('_SHARED_ALL_DOCS_cluster', 80)", subAll, len(idsAll))
	}

	// At least 35 docs (clusterB has 35 docs: 20..54) share "_SHARED_ALL_DOCS_clusterB_long_shared_segment_99"
	sub35, ids35 := gst.LongestCommonSubstringK(35)
	if string(sub35) != "prefix_SHARED_ALL_DOCS_clusterB_long_shared_segment_99" || len(ids35) != 35 || ids35[0] != 20 || ids35[34] != 54 {
		t.Fatalf("80-doc k=35 LCS = (%q, len=%d), want clusterB full string", sub35, len(ids35))
	}

	dfCnt, dfIDs := gst.DocumentFrequency([]byte("clusterC_tail"))
	if dfCnt != 25 || len(dfIDs) != 25 || dfIDs[0] != 55 || dfIDs[24] != 79 {
		t.Fatalf("unexpected DocumentFrequency for clusterC_tail: cnt=%d, ids=%v", dfCnt, dfIDs)
	}
}

func BenchmarkOnlineSuffixTreeStream16KB(b *testing.B) {
	rng := rand.New(rand.NewSource(7))
	alpha := []byte("ACGT")
	data := make([]byte, 16*1024)
	for i := range data {
		data[i] = alpha[rng.Intn(4)]
	}
	b.SetBytes(int64(len(data)))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		ost := NewOnlineSuffixTree()
		ost.ExtendBytes(data)
		if ost.DistinctSubstringCount() == 0 {
			b.Fatal("unexpected zero")
		}
	}
}

func BenchmarkOnlineSuffixTreeQueries(b *testing.B) {
	rng := rand.New(rand.NewSource(11))
	alpha := []byte("ACGT")
	data := make([]byte, 16*1024)
	for i := range data {
		data[i] = alpha[rng.Intn(4)]
	}
	ost := NewOnlineSuffixTree()
	ost.ExtendBytes(data)
	pat := data[1024 : 1024+14]

	b.Run("CountOccurrences", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			if ost.CountOccurrences(pat) == 0 {
				b.Fatal("expected match")
			}
		}
	})

	b.Run("DistinctSubstringCount", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			if ost.DistinctSubstringCount() == 0 {
				b.Fatal("expected > 0")
			}
		}
	})
}

func BenchmarkGeneralizedSuffixTree16Docs(b *testing.B) {
	rng := rand.New(rand.NewSource(99))
	alpha := []byte("abcdefgh")
	docs := make([][]byte, 16)
	totalBytes := 0
	for d := range docs {
		buf := make([]byte, 1024)
		for i := range buf {
			buf[i] = alpha[rng.Intn(len(alpha))]
		}
		copy(buf[400:], []byte("shared_kernel_consensus_protocol_v2"))
		docs[d] = buf
		totalBytes += len(buf)
	}

	b.Run("BuildAndLCSK", func(b *testing.B) {
		b.SetBytes(int64(totalBytes))
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			gst, err := BuildGeneralizedSuffixTree(docs)
			if err != nil {
				b.Fatal(err)
			}
			sub, _ := gst.LongestCommonSubstringK(12)
			if len(sub) < 35 {
				b.Fatalf("unexpected LCS: %q", sub)
			}
		}
	})
}
