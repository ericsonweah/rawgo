package fmindex

import (
	"bytes"
	"math/rand"
	"reflect"
	"testing"
)

func TestV020Version(t *testing.T) {
	if Version != "v0.2.0" {
		t.Fatalf("expected Version == v0.2.0, got %q", Version)
	}
}

func bruteForceCountAndLocate(text, pattern []byte) (int, []int) {
	if len(pattern) == 0 || len(pattern) > len(text) {
		return 0, nil
	}
	var offsets []int
	for i := 0; i <= len(text)-len(pattern); i++ {
		if bytes.Equal(text[i:i+len(pattern)], pattern) {
			offsets = append(offsets, i)
		}
	}
	return len(offsets), offsets
}

func bruteForceKMismatches(text, pattern []byte, maxK int) []KMismatchMatch {
	if len(pattern) == 0 || maxK < 0 || len(pattern) > len(text) {
		return nil
	}
	var res []KMismatchMatch
	for i := 0; i <= len(text)-len(pattern); i++ {
		errs := 0
		for j := 0; j < len(pattern); j++ {
			if text[i+j] != pattern[j] {
				errs++
				if errs > maxK {
					break
				}
			}
		}
		if errs <= maxK {
			res = append(res, KMismatchMatch{Offset: i, Mismatches: errs})
		}
	}
	return res
}

func bruteForceMEMs(text, query []byte, minLen int) []MaximalExactMatch {
	if len(text) == 0 || len(query) == 0 {
		return nil
	}
	if minLen < 1 {
		minLen = 1
	}
	var res []MaximalExactMatch
	for q := 0; q <= len(query)-minLen; q++ {
		for t := 0; t <= len(text)-minLen; t++ {
			if q > 0 && t > 0 && query[q-1] == text[t-1] {
				continue // not left-maximal
			}
			l := 0
			for q+l < len(query) && t+l < len(text) && query[q+l] == text[t+l] {
				l++
			}
			if l >= minLen {
				res = append(res, MaximalExactMatch{
					TextPos:  t,
					QueryPos: q,
					Length:   l,
				})
			}
		}
	}
	return res
}

func TestV020WaveletFMIndex_CountLocateExtractAndBinaryZeroBytes(t *testing.T) {
	corpora := [][]byte{
		[]byte("mississippi"),
		[]byte("abracadabra$abracadabra#abracadabra"),
		// Arbitrary binary corpus including embedded 0x00 and 0xFF bytes.
		{0x00, 0x01, 0x00, 0xFF, 0x7F, 0x00, 0x01, 0x00, 0xFF, 0x42, 0x00, 0x01, 0x00},
		bytes.Repeat([]byte("ACGTACGTAAACCCGGGTTT"), 25),
	}

	for cIdx, orig := range corpora {
		for _, sampleRate := range []int{1, 4, 16, 32} {
			// Copy input and mutate caller buffer after build to prove raw text is not retained.
			buf := append([]byte(nil), orig...)
			wfm := BuildWaveletFMIndex(buf, sampleRate)
			for i := range buf {
				buf[i] ^= 0xAA
			}

			if wfm.TextLen() != len(orig) {
				t.Fatalf("corpus %d sr=%d: TextLen=%d want %d", cIdx, sampleRate, wfm.TextLen(), len(orig))
			}
			if wfm.ByteSize() <= 0 {
				t.Fatalf("corpus %d sr=%d: expected positive ByteSize", cIdx, sampleRate)
			}

			// Verify full lossless Extract and all substrings on smaller corpora + sampled slices on larger.
			full := wfm.Extract(0, len(orig)+10)
			if !bytes.Equal(full, orig) {
				t.Fatalf("corpus %d sr=%d: full Extract mismatch: got %x want %x", cIdx, sampleRate, full, orig)
			}

			step := 1
			if len(orig) > 64 {
				step = 13
			}
			for pos := 0; pos < len(orig); pos += step {
				for length := 1; length <= len(orig)-pos; length += step {
					gotSub := wfm.Extract(pos, length)
					wantSub := orig[pos : pos+length]
					if !bytes.Equal(gotSub, wantSub) {
						t.Fatalf("corpus %d sr=%d: Extract(%d,%d) mismatch: got %x want %x",
							cIdx, sampleRate, pos, length, gotSub, wantSub)
					}
					gotCnt := wfm.Count(wantSub)
					wantCnt, wantLoc := bruteForceCountAndLocate(orig, wantSub)
					if gotCnt != wantCnt {
						t.Fatalf("corpus %d sr=%d: Count(%x)=%d want %d",
							cIdx, sampleRate, wantSub, gotCnt, wantCnt)
					}
					gotLoc := wfm.Locate(wantSub)
					if !reflect.DeepEqual(gotLoc, wantLoc) {
						t.Fatalf("corpus %d sr=%d: Locate(%x)=%v want %v",
							cIdx, sampleRate, wantSub, gotLoc, wantLoc)
					}
				}
			}

			// Non-existent pattern & boundary checks.
			if c := wfm.Count([]byte{0xDE, 0xAD, 0xBE, 0xEF}); c != 0 {
				t.Fatalf("expected 0 count for absent pattern, got %d", c)
			}
			if loc := wfm.Locate([]byte{0xDE, 0xAD, 0xBE, 0xEF}); loc != nil {
				t.Fatalf("expected nil locate for absent pattern, got %v", loc)
			}
			if ext := wfm.Extract(-1, 5); ext != nil {
				t.Fatalf("expected nil Extract for negative pos")
			}
			if ext := wfm.Extract(len(orig), 1); ext != nil {
				t.Fatalf("expected nil Extract past end")
			}
		}
	}

	// Verify 0 allocs/op on Count.
	wfm := BuildWaveletFMIndex(bytes.Repeat([]byte("rawgo-wavelet-fmindex-kernel-"), 128), 16)
	pat := []byte("wavelet-fmindex")
	allocs := testing.AllocsPerRun(100, func() {
		if wfm.Count(pat) != 128 {
			t.Fatal("unexpected count")
		}
	})
	if allocs != 0 {
		t.Fatalf("expected 0 allocs/op for WaveletFMIndex.Count, got %v", allocs)
	}
}

func TestV020BidirectionalFMIndex_SynchronizedIntervalsKMismatchAndMEMs(t *testing.T) {
	rng := rand.New(rand.NewSource(20261115))
	alphabet := []byte("ACGTN")
	text := make([]byte, 600)
	for i := range text {
		text[i] = alphabet[rng.Intn(len(alphabet))]
	}

	bi := BuildBidirectionalFMIndex(text, 8)

	// 1. Verify ExtendLeft and ExtendRight produce identical synchronized intervals
	// regardless of the interleaved left/right construction order of a substring!
	for trial := 0; trial < 80; trial++ {
		start := rng.Intn(len(text) - 12)
		length := 1 + rng.Intn(12)
		sub := text[start : start+length]
		mid := length / 2

		iv := bi.FullInterval()
		// Extend right from mid..length-1, alternating with ExtendLeft from mid-1..0.
		l, r := mid-1, mid
		okAll := true
		for l >= 0 || r < length {
			if (l >= 0 && rng.Intn(2) == 0) || r >= length {
				var ok bool
				iv, ok = bi.ExtendLeft(iv, sub[l])
				if !ok {
					okAll = false
					break
				}
				l--
			} else {
				var ok bool
				iv, ok = bi.ExtendRight(iv, sub[r])
				if !ok {
					okAll = false
					break
				}
				r++
			}
			if iv.Ep-iv.Sp != iv.EpRev-iv.SpRev {
				t.Fatalf("trial %d: desynchronized forward/reverse interval sizes: %+v", trial, iv)
			}
		}
		if !okAll {
			t.Fatalf("trial %d: expected existing substring %q to succeed", trial, sub)
		}
		wantCnt, wantLoc := bruteForceCountAndLocate(text, sub)
		if iv.Size() != wantCnt {
			t.Fatalf("trial %d: interval size=%d want %d", trial, iv.Size(), wantCnt)
		}
		gotLoc := bi.LocateInterval(iv)
		if !reflect.DeepEqual(gotLoc, wantLoc) {
			t.Fatalf("trial %d: LocateInterval=%v want %v", trial, gotLoc, wantLoc)
		}
	}

	// 2. Verify Pigeonhole-seeded k-mismatch search (k = 0, 1, 2) against brute-force Hamming oracle.
	for trial := 0; trial < 60; trial++ {
		patLen := 1 + rng.Intn(18) // covers short (< k+1) and Pigeonhole (>= k+1) patterns
		pat := make([]byte, patLen)
		if trial%2 == 0 {
			off := rng.Intn(len(text) - patLen)
			copy(pat, text[off:off+patLen])
			// Inject 0..3 random mutations.
			muts := rng.Intn(4)
			for m := 0; m < muts; m++ {
				pos := rng.Intn(patLen)
				pat[pos] = alphabet[rng.Intn(len(alphabet))]
			}
		} else {
			for i := range pat {
				pat[i] = alphabet[rng.Intn(len(alphabet))]
			}
		}

		for k := 0; k <= 2; k++ {
			got := bi.SearchKBoundedMismatches(pat, k)
			want := bruteForceKMismatches(text, pat, k)
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("trial %d pat=%q k=%d:\ngot:  %v\nwant: %v", trial, pat, k, got, want)
			}
		}
	}

	// 3. Verify Maximal Exact Matches (MEMs) against brute-force oracle across multiple minLen values.
	for trial := 0; trial < 30; trial++ {
		qLen := 20 + rng.Intn(60)
		query := make([]byte, qLen)
		for i := range query {
			query[i] = alphabet[rng.Intn(len(alphabet))]
		}
		// Splice an exact copied segment with flanking mutations to create realistic long MEMs.
		if qLen >= 16 {
			src := rng.Intn(len(text) - 12)
			copy(query[4:16], text[src:src+12])
		}
		for _, minLen := range []int{1, 3, 6, 10} {
			got := bi.FindMaximalExactMatches(query, minLen)
			want := bruteForceMEMs(text, query, minLen)
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("trial %d minLen=%d MEM mismatch:\ngot (%d):  %v\nwant (%d): %v",
					trial, minLen, len(got), got, len(want), want)
			}
		}
	}

	// 4. Verify 0 allocs/op on ExtendLeft & ExtendRight.
	iv0 := bi.FullInterval()
	allocs := testing.AllocsPerRun(100, func() {
		iv1, _ := bi.ExtendRight(iv0, 'A')
		iv2, _ := bi.ExtendLeft(iv1, 'C')
		if iv2.Size() < 0 {
			t.Fatal("unreachable")
		}
	})
	if allocs != 0 {
		t.Fatalf("expected 0 allocs/op for ExtendLeft/ExtendRight, got %v", allocs)
	}
}

func BenchmarkV020WaveletFMIndex_Count_64KB(b *testing.B) {
	rng := rand.New(rand.NewSource(42))
	alphabet := []byte("ACGT")
	data := make([]byte, 65536)
	for i := range data {
		data[i] = alphabet[rng.Intn(len(alphabet))]
	}
	idx := BuildWaveletFMIndex(data, 16)
	pat := data[1024 : 1024+16]

	b.ReportAllocs()
	b.ResetTimer()
	sink := 0
	for i := 0; i < b.N; i++ {
		sink += idx.Count(pat)
	}
	if sink == 0 {
		b.Fatal("expected matches")
	}
}

func BenchmarkV020BidirectionalFMIndex_KMismatch2_16KB(b *testing.B) {
	rng := rand.New(rand.NewSource(99))
	alphabet := []byte("ACGT")
	data := make([]byte, 16384)
	for i := range data {
		data[i] = alphabet[rng.Intn(len(alphabet))]
	}
	bi := BuildBidirectionalFMIndex(data, 16)
	pat := append([]byte(nil), data[4096:4096+24]...)
	pat[5] ^= 'A' ^ 'G'
	pat[17] ^= 'C' ^ 'T'

	b.ReportAllocs()
	b.ResetTimer()
	total := 0
	for i := 0; i < b.N; i++ {
		total += len(bi.SearchKBoundedMismatches(pat, 2))
	}
	if total == 0 {
		b.Fatal("expected >= 1 2-mismatch match")
	}
}

func BenchmarkV020BidirectionalFMIndex_MEMs_16KB(b *testing.B) {
	rng := rand.New(rand.NewSource(1234))
	alphabet := []byte("ACGT")
	data := make([]byte, 16384)
	for i := range data {
		data[i] = alphabet[rng.Intn(len(alphabet))]
	}
	bi := BuildBidirectionalFMIndex(data, 16)
	query := make([]byte, 128)
	copy(query[0:48], data[500:548])
	copy(query[48:96], data[9000:9048])
	copy(query[96:128], data[12000:12032])

	b.ReportAllocs()
	b.ResetTimer()
	total := 0
	for i := 0; i < b.N; i++ {
		total += len(bi.FindMaximalExactMatches(query, 10))
	}
	if total == 0 {
		b.Fatal("expected MEMs")
	}
}
