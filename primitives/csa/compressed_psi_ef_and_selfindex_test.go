package csa

import (
	"bytes"
	"math/rand"
	"reflect"
	"testing"
)

func makeCSABenchCorpus(targetLen int) []byte {
	var buf bytes.Buffer
	phrases := []string{
		"grossi_vitter_sadakane_compressed_suffix_array|",
		"monotone_elias_fano_psi_self_index_navigation|",
		"ACGTACGTACGT_TANDEM_GENOMIC_REPEAT_SEGMENT_42|",
		"select_region_sum_revenue_from_ledger_pivot_q1_q2|",
	}
	rng := rand.New(rand.NewSource(20261116))
	for buf.Len() < targetLen {
		buf.WriteString(phrases[rng.Intn(len(phrases))])
	}
	return buf.Bytes()[:targetLen]
}

func TestEliasFanoMonotoneAndTextFreeCompressedSuffixArray(t *testing.T) {
	if Version != "v0.2.0" {
		t.Fatalf("Version = %q, want v0.2.0", Version)
	}

	// 1. EliasFanoMonotone randomized round-trip across word boundaries
	rng := rand.New(rand.NewSource(7182818))
	for trial := 0; trial < 40; trial++ {
		m := 1 + rng.Intn(500)
		vals := make([]int, m)
		cur := rng.Intn(7)
		for i := 0; i < m; i++ {
			cur += 1 + rng.Intn(29)
			vals[i] = cur
		}
		ef := BuildEliasFanoMonotone(vals, cur+50)
		if ef.Len() != m {
			t.Fatalf("ef.Len() = %d, want %d", ef.Len(), m)
		}
		for i, want := range vals {
			if got := ef.Get(i); got != want {
				t.Fatalf("trial %d ef.Get(%d) = %d, want %d", trial, i, got, want)
			}
		}
	}

	// 2. Build self-index CSA, WIPE caller's input slice to 0xFF, and verify:
	//    - csa.Text == nil && csa.Psi == nil && csa.fullSA == nil
	//    - SpaceBytes() < RawSABytes() (and < 4*N 32-bit raw SA bytes!)
	//    - Full text & random substring Extract(start, length)
	//    - BackwardSearchRange == ForwardSearchRange
	//    - Count & sorted Locate exact parity against brute-force bytes scan
	original := makeCSABenchCorpus(32768)
	immutableRef := append([]byte(nil), original...)

	for _, stride := range []int{8, 16, 32} {
		workBuf := append([]byte(nil), immutableRef...)
		selfCSA := NewCompressedSuffixArray(workBuf, stride)
		for i := range workBuf {
			workBuf[i] = 0xFF // destroy caller's input slice to prove zero text aliasing!
		}
		if selfCSA.Text != nil || selfCSA.Psi != nil || selfCSA.fullSA != nil {
			t.Fatalf("expected NewCompressedSuffixArray to retain zero uncompressed Text/Psi/SA slices")
		}

		space := selfCSA.SpaceBytes()
		raw64 := selfCSA.RawSABytes()
		raw32 := selfCSA.N * 4
		if space <= 0 || space >= raw64 || space >= raw32 {
			t.Fatalf("stride=%d SpaceBytes()=%d must be strictly less than raw32=%d and raw64=%d",
				stride, space, raw32, raw64)
		}

		// Reconstruct entire 32 KB text without stored Text!
		fullExtract := selfCSA.Extract(0, len(immutableRef))
		if !bytes.Equal(fullExtract, immutableRef) {
			t.Fatalf("stride=%d full Extract(0, %d) mismatch against original text", stride, len(immutableRef))
		}

		// Random substring Extract checks (including cross-stride boundaries & clamping)
		for q := 0; q < 150; q++ {
			st := rng.Intn(len(immutableRef))
			ln := 1 + rng.Intn(128)
			end := st + ln
			if end > len(immutableRef) {
				end = len(immutableRef)
			}
			gotSub := selfCSA.Extract(st, ln)
			if !bytes.Equal(gotSub, immutableRef[st:end]) {
				t.Fatalf("stride=%d Extract(%d, %d) = %q, want %q", stride, st, ln, gotSub, immutableRef[st:end])
			}
		}

		// Pattern Count & Locate checks (hits + misses + Forward vs Backward range equivalence)
		patterns := [][]byte{
			[]byte("elias_fano"),
			[]byte("ACGTACGTACGT"),
			[]byte("pivot_q1_q2"),
			[]byte("|"),
			[]byte("nonexistent_pattern_xyz"),
			immutableRef[1234 : 1234+29],
		}
		for _, pat := range patterns {
			bLo, bHi := selfCSA.BackwardSearchRange(pat)
			fLo, fHi := selfCSA.ForwardSearchRange(pat)
			if bLo != fLo || bHi != fHi {
				t.Fatalf("stride=%d pattern=%q BackwardSearchRange=(%d,%d) != ForwardSearchRange=(%d,%d)",
					stride, pat, bLo, bHi, fLo, fHi)
			}

			gotCount := selfCSA.Count(pat)
			gotLoc := selfCSA.Locate(pat)

			var wantLoc []int
			for i := 0; i+len(pat) <= len(immutableRef); i++ {
				if bytes.Equal(immutableRef[i:i+len(pat)], pat) {
					wantLoc = append(wantLoc, i)
				}
			}
			if gotCount != len(wantLoc) {
				t.Fatalf("stride=%d Count(%q) = %d, want %d", stride, pat, gotCount, len(wantLoc))
			}
			if len(gotLoc) != len(wantLoc) || (len(wantLoc) > 0 && !reflect.DeepEqual(gotLoc, wantLoc)) {
				t.Fatalf("stride=%d Locate(%q) = %v, want %v", stride, pat, gotLoc, wantLoc)
			}
		}
	}

	// 3. Binary payload containing embedded 0x00 NUL bytes!
	binData := []byte{0x00, 0x05, 0x00, 0x00, 0x05, 0x09, 0x00, 0x05, 0x00}
	binCSA := NewCompressedSuffixArray(binData, 2)
	if got := binCSA.Extract(0, len(binData)); !bytes.Equal(got, binData) {
		t.Fatalf("embedded NUL Extract = %x, want %x", got, binData)
	}
	wantNulLoc := []int{0, 3, 6}
	if got := binCSA.Locate([]byte{0x00, 0x05}); !reflect.DeepEqual(got, wantNulLoc) {
		t.Fatalf("embedded NUL Locate = %v, want %v", got, wantNulLoc)
	}
}

func BenchmarkCSABuildSelfIndex_64KB(b *testing.B) {
	corpus := makeCSABenchCorpus(65536)
	b.SetBytes(int64(len(corpus)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		idx := NewCompressedSuffixArray(corpus, 16)
		if idx.SpaceBytes() >= idx.RawSABytes() {
			b.Fatal("expected compressed space < raw SA")
		}
	}
}

func BenchmarkCSACountBackwardEF_64KB(b *testing.B) {
	corpus := makeCSABenchCorpus(65536)
	idx := NewCompressedSuffixArray(corpus, 16)
	pat := []byte("elias_fano_psi")
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if n := idx.Count(pat); n == 0 {
			b.Fatal("expected matches")
		}
	}
}

func BenchmarkCSALocate_64KB(b *testing.B) {
	corpus := makeCSABenchCorpus(65536)
	idx := NewCompressedSuffixArray(corpus, 16)
	pat := []byte("elias_fano_psi_self_index_navigation")
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		hits := idx.Locate(pat)
		if len(hits) == 0 {
			b.Fatal("expected matches")
		}
	}
}

func BenchmarkCSAExtract64Bytes_64KB(b *testing.B) {
	corpus := makeCSABenchCorpus(65536)
	idx := NewCompressedSuffixArray(corpus, 16)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		off := (i * 257) & 32767
		sub := idx.Extract(off, 64)
		if len(sub) != 64 {
			b.Fatal(len(sub))
		}
	}
}
