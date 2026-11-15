package roaring

import (
	"bytes"
	"math"
	"reflect"
	"testing"
)

func TestRoaring64BitmapFullLifecycleAndRankSelect(t *testing.T) {
	if Version != "v0.2.0" {
		t.Fatalf("Version = %q, want v0.2.0", Version)
	}

	b := NewRoaring64Bitmap()
	if _, ok := b.Minimum(); ok {
		t.Fatalf("expected empty Minimum() == false")
	}
	if _, ok := b.Maximum(); ok {
		t.Fatalf("expected empty Maximum() == false")
	}
	if b.Cardinality() != 0 {
		t.Fatalf("expected empty Cardinality() == 0")
	}

	const hiA = uint64(1) << 32
	const hiB = uint64(77) << 32
	const hiMax = uint64(math.MaxUint32) << 32

	// Sparse Array container in bucket 0
	b.Add(5)
	b.Add(42)
	b.Add(70000)

	// Contiguous Run container crossing 16-bit chunk & 32-bit bucket boundary!
	b.AddRange(hiA-3, hiA+1000)

	// Dense Bitset container (> 4096 non-contiguous elements in bucket 77, chunk 0)
	for i := uint64(0); i < 5000; i++ {
		b.Add(hiB | (i * 2)) // 5000 even numbers -> Bitset container
	}

	// Uppermost 64-bit edge near math.MaxUint64
	b.AddRange(math.MaxUint64-2, math.MaxUint64)
	if !b.Contains(math.MaxUint64) || !b.Contains(hiMax|0xFFFFFFFD) {
		t.Fatalf("expected MaxUint64 boundary values to be present")
	}

	wantCard := uint64(3 + 1004 + 5000 + 3)
	if got := b.Cardinality(); got != wantCard {
		t.Fatalf("Cardinality() = %d, want %d", got, wantCard)
	}

	minV, okMin := b.Minimum()
	maxV, okMax := b.Maximum()
	if !okMin || minV != 5 || !okMax || maxV != math.MaxUint64 {
		t.Fatalf("Minimum/Maximum = (%d,%v) / (%d,%v)", minV, okMin, maxV, okMax)
	}

	// Verify Iterator streams strictly ascending values matching Cardinality, Rank, and Select.
	slice := b.ToSlice()
	if uint64(len(slice)) != wantCard {
		t.Fatalf("Iterator/ToSlice len = %d, want %d", len(slice), wantCard)
	}
	for idx := 0; idx < len(slice); idx++ {
		if idx > 0 && slice[idx] <= slice[idx-1] {
			t.Fatalf("non-strictly-increasing iterator at %d: %d <= %d", idx, slice[idx], slice[idx-1])
		}
		if idx%397 == 0 || idx == len(slice)-1 {
			v := slice[idx]
			if r := b.Rank(v); r != uint64(idx+1) {
				t.Fatalf("Rank(%d) = %d, want %d", v, r, idx+1)
			}
			sel, ok := b.Select(uint64(idx))
			if !ok || sel != v {
				t.Fatalf("Select(%d) = (%d, %v), want (%d, true)", idx, sel, ok, v)
			}
		}
	}
	if _, ok := b.Select(wantCard); ok {
		t.Fatalf("expected Select(Cardinality) to return false")
	}

	// Remove from Array, Run (middle split + endpoints), Bitset, and entire MaxUint64 bucket!
	b.Remove(42)
	b.Remove(hiA + 500) // splits Run container
	b.Remove(hiB + 20)  // removes from Bitset container
	b.Remove(math.MaxUint64 - 2)
	b.Remove(math.MaxUint64 - 1)
	b.Remove(math.MaxUint64)
	if b.Contains(42) || b.Contains(hiA+500) || b.Contains(hiB+20) || b.Contains(math.MaxUint64) {
		t.Fatalf("Remove failed to delete elements")
	}
	if got := b.Cardinality(); got != wantCard-6 {
		t.Fatalf("Cardinality after Remove = %d, want %d", got, wantCard-6)
	}
}

func TestRoaring64SetOpsAndZeroAllocCardinalityAllContainerPairs(t *testing.T) {
	// Build 3 distinct 32-bit bitmaps in chunk 0 exercising Array, Bitset, and Run containers!
	bmArray := New()
	for i := uint32(0); i < 500; i++ {
		bmArray.Add(i * 13) // 500 sparse elements -> ArrayContainer
	}
	bmBitset := New()
	for i := uint32(0); i < 5000; i++ {
		bmBitset.Add(i * 3) // 5000 non-contiguous elements -> BitsetContainer
	}
	bmRun := New()
	bmRun.AddRange(1000, 9000) // 8001 contiguous elements -> RunContainer

	candidates := []*Bitmap{bmArray, bmBitset, bmRun}
	for i, x := range candidates {
		for j, y := range candidates {
			wantAnd := And(x, y).Cardinality()
			wantOr := Or(x, y).Cardinality()
			gotAnd := AndCardinality(x, y)
			gotOr := OrCardinality(x, y)
			if gotAnd != wantAnd || gotOr != wantOr {
				t.Fatalf("pair (%d,%d): AndCard=%d (want %d), OrCard=%d (want %d)", i, j, gotAnd, wantAnd, gotOr, wantOr)
			}
			wantJaccard := float64(wantAnd) / float64(wantOr)
			gotJaccard := JaccardIndex(x, y)
			if math.Abs(gotJaccard-wantJaccard) > 1e-12 {
				t.Fatalf("pair (%d,%d): Jaccard=%v, want %v", i, j, gotJaccard, wantJaccard)
			}

			allocs := testing.AllocsPerRun(50, func() {
				_ = AndCardinality(x, y)
				_ = OrCardinality(x, y)
				_ = JaccardIndex(x, y)
			})
			if allocs != 0 {
				t.Fatalf("expected 0 allocations for 32-bit cardinality estimators on pair (%d,%d), got %v", i, j, allocs)
			}
		}
	}

	// Verify 64-bit And, Or, Xor, AndNot + zero-allocation 64-bit cardinality estimators!
	r1 := Of64(1, 2, 3, (1<<33)|10, (1<<33)|20, (9<<34)|99)
	r1.AddRange((5<<32)|100, (5<<32)|2000)
	r2 := Of64(2, 3, 4, (1<<33)|20, (1<<33)|30, (12<<34)|77)
	r2.AddRange((5<<32)|1500, (5<<32)|2500)

	inter64 := r1.And(r2)
	union64 := r1.Or(r2)
	xor64 := r1.Xor(r2)
	diff64 := r1.AndNot(r2)

	if inter64.Cardinality() != r1.AndCardinality(r2) {
		t.Fatalf("64-bit AndCardinality mismatch: %d vs %d", r1.AndCardinality(r2), inter64.Cardinality())
	}
	if union64.Cardinality() != r1.OrCardinality(r2) {
		t.Fatalf("64-bit OrCardinality mismatch: %d vs %d", r1.OrCardinality(r2), union64.Cardinality())
	}
	// |A Δ B| == |A ∪ B| - |A ∩ B|
	if xor64.Cardinality() != union64.Cardinality()-inter64.Cardinality() {
		t.Fatalf("64-bit Xor cardinality mismatch: %d", xor64.Cardinality())
	}
	// |A \ B| == |A| - |A ∩ B|
	if diff64.Cardinality() != r1.Cardinality()-inter64.Cardinality() {
		t.Fatalf("64-bit AndNot cardinality mismatch: %d", diff64.Cardinality())
	}

	allocs64 := testing.AllocsPerRun(50, func() {
		_ = r1.AndCardinality(r2)
		_ = r1.OrCardinality(r2)
		_ = r1.JaccardIndex(r2)
	})
	if allocs64 != 0 {
		t.Fatalf("expected 0 allocations for 64-bit cardinality estimators, got %v", allocs64)
	}
}

func TestRoaringBinaryMarshalUnmarshalDeterminismAndBoundsChecks(t *testing.T) {
	orig := NewRoaring64Bitmap()
	orig.Add(7)
	orig.Add(99)
	orig.AddRange((2<<32)|1000, (2<<32)|50000) // Run container: 49,001 values in tiny RLE bytes!
	for i := uint64(0); i < 4500; i++ {
		orig.Add((9 << 32) | (i * 5)) // Bitset container
	}

	b1, err := orig.MarshalBinary()
	if err != nil {
		t.Fatalf("MarshalBinary 1: %v", err)
	}
	b2, err := orig.MarshalBinary()
	if err != nil {
		t.Fatalf("MarshalBinary 2: %v", err)
	}
	if !bytes.Equal(b1, b2) {
		t.Fatalf("MarshalBinary is not byte-for-byte deterministic")
	}
	// 49,001 run elements + 4,500 bitset elements + 2 array elements should serialize in < 10KB (far smaller than 53,503 * 8B = 428KB).
	if len(b1) > 10000 {
		t.Fatalf("expected native container binary encoding < 10KB, got %d bytes", len(b1))
	}

	restored := NewRoaring64Bitmap()
	if err := restored.UnmarshalBinary(b1); err != nil {
		t.Fatalf("UnmarshalBinary failed: %v", err)
	}
	if !reflect.DeepEqual(restored.ToSlice(), orig.ToSlice()) {
		t.Fatalf("round-trip slice mismatch: got len=%d want len=%d", len(restored.ToSlice()), len(orig.ToSlice()))
	}

	// Corrupt payloads must be rejected cleanly with ErrInvalidRoaringBytes (never panic!).
	corruptions := [][]byte{
		nil,
		[]byte("BADMAGIC123456"),
		b1[:len(b1)-1],                    // truncated payload
		append(append([]byte{}, b1...), 0), // trailing garbage byte
	}
	// Mutate bucket count to huge value
	badCount := append([]byte{}, b1...)
	badCount[8] = 0xFF
	badCount[9] = 0xFF
	corruptions = append(corruptions, badCount)

	// Mutate bucket directory high keys to violate strict monotonicity
	badOrder := append([]byte{}, b1...)
	// Bucket 0 high = 99, Bucket 1 high = 2
	badOrder[12] = 99
	corruptions = append(corruptions, badOrder)

	for idx, payload := range corruptions {
		dst := NewRoaring64Bitmap()
		if err := dst.UnmarshalBinary(payload); err == nil {
			t.Fatalf("corruption case %d unexpectedly succeeded", idx)
		}
	}
}

func BenchmarkRoaring64ZeroAllocCardinality(b *testing.B) {
	r1 := NewRoaring64Bitmap()
	r2 := NewRoaring64Bitmap()
	for bucket := uint64(0); bucket < 8; bucket++ {
		hi := bucket << 32
		r1.AddRange(hi+100, hi+10000)
		for i := uint64(0); i < 4500; i++ {
			r2.Add(hi + i*3)
		}
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if c := r1.AndCardinality(r2); c == 0 {
			b.Fatal("unexpected zero intersection")
		}
	}
}

func BenchmarkRoaring64MarshalRoundTrip(b *testing.B) {
	bm := NewRoaring64Bitmap()
	bm.AddRange((1<<32)+500, (1<<32)+50000)
	for i := uint64(0); i < 4500; i++ {
		bm.Add((2 << 32) + i*5)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		raw, err := bm.MarshalBinary()
		if err != nil {
			b.Fatal(err)
		}
		var out Roaring64Bitmap
		if err := out.UnmarshalBinary(raw); err != nil {
			b.Fatal(err)
		}
	}
}
