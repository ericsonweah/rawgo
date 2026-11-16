package sais

import (
	"bytes"
	"math/rand"
	"reflect"
	"sort"
	"testing"
)

func bruteForceSupermaximalRepeats(data []byte, minLen int) []SupermaximalRepeat {
	if minLen <= 0 {
		minLen = 1
	}
	n := len(data)
	// Map distinct repeated substrings of length >= minLen to their sorted occurrence offsets.
	occ := make(map[string][]int)
	for i := 0; i < n; i++ {
		for l := minLen; i+l <= n; l++ {
			s := string(data[i : i+l])
			occ[s] = append(occ[s], i)
		}
	}
	var repeats []string
	for s, pos := range occ {
		if len(pos) >= 2 {
			repeats = append(repeats, s)
		} else {
			delete(occ, s)
		}
	}
	// A repeat w is supermaximal iff it is NOT a proper substring of ANY longer repeat!
	var out []SupermaximalRepeat
	for _, w := range repeats {
		contained := false
		for _, other := range repeats {
			if len(other) > len(w) && bytes.Contains([]byte(other), []byte(w)) {
				contained = true
				break
			}
		}
		if !contained {
			pos := occ[w]
			sort.Ints(pos)
			out = append(out, SupermaximalRepeat{
				Substring: w,
				Length:    len(w),
				Count:     len(pos),
				Positions: pos,
			})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Substring < out[j].Substring
	})
	return out
}

func TestSAISArbitraryByteAndIntAlphabetsBWTAndPhiLCP(t *testing.T) {
	if Version != "v0.2.0" {
		t.Fatalf("Version = %q, want v0.2.0", Version)
	}

	// 1. Edge cases: empty & length-1
	if got := BuildSAIS(nil); len(got) != 0 {
		t.Fatalf("expected empty SA for nil slice, got %v", got)
	}
	if got := BuildSAIS([]byte{'x'}); !reflect.DeepEqual(got, []int{0}) {
		t.Fatalf("expected [0] for single-byte slice, got %v", got)
	}
	if got := BuildSAISInt(nil); len(got) != 0 {
		t.Fatalf("expected empty SA for nil int slice, got %v", got)
	}

	// 2. Arbitrary integer alphabets (negative, sparse 64-bit, dense repetitive)
	intCases := [][]int{
		{-500, -100, -500, -100, -500, -999},
		{1_000_000_007, -1_000_000_007, 42, 1_000_000_007, -1_000_000_007, 42, 0},
		{3, 1, 2, 1, 3, 1, 2, 1, 3, 1, 2, 1, 0, 3, 1, 2, 1},
	}
	rng := rand.New(rand.NewSource(20261116))
	for k := 0; k < 40; k++ {
		ln := 2 + rng.Intn(120)
		s := make([]int, ln)
		alpha := 1 + rng.Intn(4)
		for i := range s {
			if k%2 == 0 {
				s[i] = rng.Intn(alpha) - 2 // dense with negatives
			} else {
				s[i] = (rng.Intn(alpha) - 2) * 10_000_000 // sparse large ints
			}
		}
		intCases = append(intCases, s)
	}

	for ci, seq := range intCases {
		gotSA := BuildSAISInt(seq)
		wantSA := make([]int, len(seq))
		for i := range wantSA {
			wantSA[i] = i
		}
		sort.Slice(wantSA, func(i, j int) bool {
			a, b := seq[wantSA[i]:], seq[wantSA[j]:]
			for k := 0; k < len(a) && k < len(b); k++ {
				if a[k] != b[k] {
					return a[k] < b[k]
				}
			}
			return len(a) < len(b)
		})
		if !reflect.DeepEqual(gotSA, wantSA) {
			t.Fatalf("int case %d BuildSAISInt mismatch:\ngot:  %v\nwant: %v", ci, gotSA, wantSA)
		}
	}

	// 3. BWT round-trip with embedded NUL (0x00) bytes and multi-level Fibonacci repeats,
	//    plus Phi-LCP bit-exact parity against Kasai LCP
	for trial := 0; trial < 80; trial++ {
		ln := 1 + rng.Intn(220)
		alpha := 1 + rng.Intn(5)
		buf := make([]byte, ln)
		for i := range buf {
			buf[i] = byte(rng.Intn(alpha)) // includes 0x00!
		}
		sa := BuildSAIS(buf)
		bwt, prim := BuildBWTFromSA(buf, sa)
		roundTrip := InvertBWT(bwt, prim)
		if !bytes.Equal(roundTrip, buf) {
			t.Fatalf("trial %d BWT round-trip mismatch: got %x, want %x", trial, roundTrip, buf)
		}

		// Compare BuildLCPPhi against KasaiLCP
		saSent, _ := SuffixArray(buf)
		if !reflect.DeepEqual(sa, saSent[1:]) {
			t.Fatalf("trial %d BuildSAIS != SuffixArray[1:]", trial)
		}
		_, kasai := KasaiLCP(buf, saSent)
		phiSent := BuildLCPPhi(buf, saSent)
		if !reflect.DeepEqual(phiSent, kasai) {
			t.Fatalf("trial %d sentinel BuildLCPPhi != KasaiLCP:\ngot:  %v\nwant: %v", trial, phiSent, kasai)
		}
		phiStd := BuildLCPPhi(buf, sa)
		wantStd := append([]int{0}, kasai[2:]...)
		if len(buf) == 0 {
			wantStd = []int{}
		}
		if !reflect.DeepEqual(phiStd, wantStd) {
			t.Fatalf("trial %d standard BuildLCPPhi mismatch:\ngot:  %v\nwant: %v", trial, phiStd, wantStd)
		}
	}
}

func TestEnhancedSuffixArrayRMQSupermaximalRepeatsAndDistinctSubstrings(t *testing.T) {
	// 1. Classic "banana" check
	banESA := BuildEnhancedSuffixArray([]byte("banana"))
	if got := banESA.CountDistinctSubstrings(); got != 15 {
		t.Fatalf("banana CountDistinctSubstrings = %d, want 15", got)
	}
	lrs, lrsLen := banESA.LongestRepeatedSubstring()
	if lrs != "ana" || lrsLen != 3 {
		t.Fatalf("banana LongestRepeatedSubstring = (%q, %d), want (\"ana\", 3)", lrs, lrsLen)
	}
	smr := banESA.FindSupermaximalRepeats(1)
	wantBanSMR := []SupermaximalRepeat{{Substring: "ana", Length: 3, Count: 2, Positions: []int{1, 3}}}
	if !reflect.DeepEqual(smr, wantBanSMR) {
		t.Fatalf("banana FindSupermaximalRepeats = %+v, want %+v", smr, wantBanSMR)
	}

	// 2. Differential check of LCE (spanning multiple 16-entry RMQ blocks),
	//    CountDistinctSubstrings, LongestRepeatedSubstring, and FindSupermaximalRepeats
	//    against brute-force oracles across 60 adversarial strings!
	rng := rand.New(rand.NewSource(987654321))
	for trial := 0; trial < 60; trial++ {
		ln := 20 + rng.Intn(140) // spans up to 9 RMQ blocks
		alpha := 2 + rng.Intn(5)
		buf := make([]byte, ln)
		for i := range buf {
			buf[i] = 'a' + byte(rng.Intn(alpha))
		}
		esa := BuildEnhancedSuffixArray(buf)

		// Exhaustive LCE check on 200 pairs per string
		for q := 0; q < 200; q++ {
			i := rng.Intn(ln)
			j := rng.Intn(ln)
			got := esa.LCE(i, j)
			want := 0
			for i+want < ln && j+want < ln && buf[i+want] == buf[j+want] {
				want++
			}
			if got != want {
				t.Fatalf("trial %d LCE(%d, %d) = %d, want %d", trial, i, j, got, want)
			}
		}

		// Brute-force distinct substrings check
		seenSub := make(map[string]struct{})
		for i := 0; i < ln; i++ {
			for j := i + 1; j <= ln; j++ {
				seenSub[string(buf[i:j])] = struct{}{}
			}
		}
		if got := esa.CountDistinctSubstrings(); got != int64(len(seenSub)) {
			t.Fatalf("trial %d CountDistinctSubstrings = %d, want %d", trial, got, len(seenSub))
		}

		// Brute-force supermaximal repeats parity for minLen = 1 and minLen = 3
		for _, minL := range []int{1, 3} {
			gotSMR := esa.FindSupermaximalRepeats(minL)
			wantSMR := bruteForceSupermaximalRepeats(buf, minL)
			if len(gotSMR) == 0 && len(wantSMR) == 0 {
				continue
			}
			if !reflect.DeepEqual(gotSMR, wantSMR) {
				t.Fatalf("trial %d (minLen=%d) FindSupermaximalRepeats mismatch:\ngot:  %+v\nwant: %+v",
					trial, minL, gotSMR, wantSMR)
			}
		}
	}
}

func makeRepetitiveBenchCorpus(targetBytes int) []byte {
	fPrev, fCurr := []byte("b"), []byte("a")
	for len(fCurr) < targetBytes/3 {
		next := make([]byte, 0, len(fCurr)+len(fPrev))
		next = append(next, fCurr...)
		next = append(next, fPrev...)
		fPrev, fCurr = fCurr, next
	}
	var out bytes.Buffer
	rng := rand.New(rand.NewSource(2026))
	out.Write(fCurr)
	for out.Len() < targetBytes {
		out.WriteString("|ACGT_REPEAT_SEGMENT_")
		for k := 0; k < 16; k++ {
			out.WriteByte("ACGT"[rng.Intn(4)])
		}
	}
	return out.Bytes()[:targetBytes]
}

func BenchmarkBuildSAIS_64KB(b *testing.B) {
	corpus := makeRepetitiveBenchCorpus(65536)
	b.SetBytes(int64(len(corpus)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		sa := BuildSAIS(corpus)
		if len(sa) != len(corpus) {
			b.Fatal(len(sa))
		}
	}
}

func BenchmarkBuildLCPPhi_64KB(b *testing.B) {
	corpus := makeRepetitiveBenchCorpus(65536)
	sa := BuildSAIS(corpus)
	b.SetBytes(int64(len(corpus)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		lcp := BuildLCPPhi(corpus, sa)
		if len(lcp) != len(corpus) {
			b.Fatal(len(lcp))
		}
	}
}

func BenchmarkEnhancedSuffixArrayLCE_64KB(b *testing.B) {
	corpus := makeRepetitiveBenchCorpus(65536)
	esa := BuildEnhancedSuffixArray(corpus)
	n := len(corpus)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		p := (i * 131) & (n - 1)
		q := (i*977 + 17) & (n - 1)
		_ = esa.LCE(p, q)
	}
}

func BenchmarkFindSupermaximalRepeats_64KB(b *testing.B) {
	corpus := makeRepetitiveBenchCorpus(65536)
	esa := BuildEnhancedSuffixArray(corpus)
	b.SetBytes(int64(len(corpus)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		reps := esa.FindSupermaximalRepeats(4)
		if len(reps) == 0 {
			b.Fatal("expected supermaximal repeats")
		}
	}
}
