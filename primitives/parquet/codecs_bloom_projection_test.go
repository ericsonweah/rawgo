package parquet

import (
	"math"
	"reflect"
	"strings"
	"testing"
)

func TestParquetV020Codecs_RLEHybridDeltaBinaryPackedAndByteStreamSplit(t *testing.T) {
	if Version != "v0.2.0" {
		t.Fatalf("Version = %q, want v0.2.0", Version)
	}

	// 1. Hybrid RLE / Bit-Packing across bitWidths 0..32
	zeros := make([]uint32, 55)
	encZero, err := EncodeRLEBitPackedHybrid(zeros, 0)
	if err != nil {
		t.Fatalf("EncodeRLEBitPackedHybrid bw=0: %v", err)
	}
	decZero, err := DecodeRLEBitPackedHybrid(encZero, 0, len(zeros))
	if err != nil || !reflect.DeepEqual(decZero, zeros) {
		t.Fatalf("DecodeRLEBitPackedHybrid bw=0 mismatch: err=%v", err)
	}

	for _, bw := range []int{1, 3, 5, 11, 16, 24, 32} {
		var mask uint32
		if bw == 32 {
			mask = math.MaxUint32
		} else {
			mask = (uint32(1) << uint(bw)) - 1
		}
		var input []uint32
		// Repeated run (25x) -> RLE
		for i := 0; i < 25; i++ {
			input = append(input, 1&mask)
		}
		// Alternating literals (19x, non-multiple of 8) -> Bit-packed
		for i := 0; i < 19; i++ {
			input = append(input, uint32(i*7+3)&mask)
		}
		// Another repeated run (14x) -> RLE
		for i := 0; i < 14; i++ {
			input = append(input, mask)
		}
		// Trailing 3 literals -> Bit-packed tail
		input = append(input, 0, 1&mask, (mask >> 1))

		enc, err := EncodeRLEBitPackedHybrid(input, bw)
		if err != nil {
			t.Fatalf("EncodeRLEBitPackedHybrid(bw=%d): %v", bw, err)
		}
		dec, err := DecodeRLEBitPackedHybrid(enc, bw, len(input))
		if err != nil {
			t.Fatalf("DecodeRLEBitPackedHybrid(bw=%d): %v", bw, err)
		}
		if !reflect.DeepEqual(dec, input) {
			t.Fatalf("RLEHybrid round-trip mismatch for bw=%d: got len=%d want len=%d", bw, len(dec), len(input))
		}
	}

	if _, err := EncodeRLEBitPackedHybrid([]uint32{8}, 3); err != ErrValueOverflow {
		t.Fatalf("expected ErrValueOverflow for val=8 at bitWidth=3, got %v", err)
	}

	// 2. DELTA_BINARY_PACKED: constant-stride, jittered negative deltas, and extreme int64 bounds
	stride := make([]int64, 500)
	for i := range stride {
		stride[i] = 1_700_000_000_000 + int64(i)*100 // constant delta = 100 -> miniblock bitWidth = 0!
	}
	encStride := EncodeDeltaBinaryPackedInt64(stride)
	// 500 * 8 = 4000 raw bytes; constant delta miniblocks have bitWidth=0 so encoded size is < 64 bytes!
	if len(encStride) >= 64 {
		t.Fatalf("expected constant-stride DELTA_BINARY_PACKED < 64 bytes, got %d", len(encStride))
	}
	decStride, err := DecodeDeltaBinaryPackedInt64(encStride)
	if err != nil || !reflect.DeepEqual(decStride, stride) {
		t.Fatalf("DecodeDeltaBinaryPackedInt64 stride mismatch: err=%v", err)
	}

	jitter := make([]int64, 333)
	cur := int64(50000)
	for i := range jitter {
		jitter[i] = cur
		if i%2 == 0 {
			cur -= int64((i * 17) % 97)
		} else {
			cur += int64((i * 31) % 211)
		}
	}
	// Include extreme 64-bit signed values at the tail
	jitter = append(jitter, math.MinInt64, 0, math.MaxInt64, -42)
	encJitter := EncodeDeltaBinaryPackedInt64(jitter)
	decJitter, err := DecodeDeltaBinaryPackedInt64(encJitter)
	if err != nil || !reflect.DeepEqual(decJitter, jitter) {
		t.Fatalf("DecodeDeltaBinaryPackedInt64 jitter/extremes mismatch: err=%v", err)
	}

	// 3. BYTE_STREAM_SPLIT IEEE-754 float64 transposition
	floats := make([]float64, 256)
	for i := range floats {
		floats[i] = 100.25 + float64(i%8)*0.125
	}
	floats[0] = math.Copysign(0, -1) // -0.0 bit-exact check
	floats[1] = math.Inf(1)
	floats[2] = math.Inf(-1)

	splitBytes := EncodeByteStreamSplitFloat64(floats)
	if len(splitBytes) != len(floats)*8 {
		t.Fatalf("expected %d transposed bytes, got %d", len(floats)*8, len(splitBytes))
	}
	compressedLanes := packByteStreamRLE(splitBytes)
	if len(compressedLanes) >= len(splitBytes)/2 {
		t.Fatalf("expected transposed financial floats to compress >2x, raw=%d compressed=%d", len(splitBytes), len(compressedLanes))
	}
	decFloats, err := DecodeByteStreamSplitFloat64(splitBytes)
	if err != nil {
		t.Fatalf("DecodeByteStreamSplitFloat64: %v", err)
	}
	for i := range floats {
		if math.Float64bits(decFloats[i]) != math.Float64bits(floats[i]) {
			t.Fatalf("float64 bit mismatch at %d: got %x want %x", i, math.Float64bits(decFloats[i]), math.Float64bits(floats[i]))
		}
	}
}

func TestXXHash64AndSplitBlockBloomFilterSpec(t *testing.T) {
	// Official xxHash64 test vectors (seed = 0)
	if got := XXHash64(nil, 0); got != 0xef46db3751d8e999 {
		t.Fatalf("XXHash64(\"\") = 0x%x, want 0xef46db3751d8e999", got)
	}
	longInput := []byte("0123456789abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ-RawGo-Parquet-SBBF")
	if XXHash64(longInput, 0) != XXHash64(longInput, 0) || XXHash64(longInput, 0) == XXHash64(longInput, 1) {
		t.Fatalf("unexpected XXHash64 seed/determinism behavior")
	}

	bf := NewSplitBlockBloomFilter(1000, 0.01)
	for i := int64(0); i < 1000; i++ {
		bf.InsertInt64(i * 10)
	}
	// Zero false negatives allowed
	for i := int64(0); i < 1000; i++ {
		if !bf.MayContainInt64(i * 10) {
			t.Fatalf("false negative in SplitBlockBloomFilter at %d", i*10)
		}
	}
	// False positive rate check over 10,000 absent items
	fp := 0
	for i := int64(0); i < 10000; i++ {
		if bf.MayContainInt64(i*10 + 3) {
			fp++
		}
	}
	fpp := float64(fp) / 10000.0
	if fpp > 0.03 {
		t.Fatalf("SplitBlockBloomFilter false positive rate too high: %.4f", fpp)
	}
}

func TestColumnarTableBloomPruningNullableDefLevelsAndProjectionPushdown(t *testing.T) {
	schema := []ColumnSchema{
		{Name: "user_id", Type: ColInt64},
		{Name: "symbol", Type: ColString},
		{Name: "price", Type: ColFloat64},
		{Name: "notes", Type: ColString},
		{Name: "heavy_payload", Type: ColString},
	}

	w := NewColumnarTableWriter(schema)
	w.SetBloomFPP(0.001)

	bigBlobA := strings.Repeat("PAYLOAD_ALPHA_0123456789_", 400)
	bigBlobB := strings.Repeat("PAYLOAD_BRAVO_9876543210_", 400)
	bigBlobC := strings.Repeat("PAYLOAD_CHARLIE_ABCDEFGH_", 400)

	// RowGroup 1: user_id in {100, 200, 1000} -> ZoneMap [100, 1000] OVERLAPS target 500,
	// so ZoneMap CANNOT prune RowGroup 1, but SplitBlockBloomFilter MUST prune it!
	if err := w.WriteRowGroup(ColumnarRowGroupBatch{
		NumRows: 4,
		Int64Cols: map[string][]int64{
			"user_id": {100, 200, 200, 1000},
		},
		StringCols: map[string][]string{
			"symbol":        {"AMZN", "GOOG", "MSFT", "ZZZZ"},
			"notes":         {"n1", "", "n3", ""},
			"heavy_payload": {bigBlobA, bigBlobA + "1", bigBlobA + "2", bigBlobA + "3"},
		},
		Float64Cols: map[string][]float64{
			"price": {410.5, 175.25, 185.0, 510.75},
		},
		DefinitionLevels: map[string][]uint32{
			"notes": {1, 0, 1, 0},
		},
	}); err != nil {
		t.Fatalf("WriteRowGroup 1: %v", err)
	}

	// RowGroup 2: user_id in {100, 500, 500, 1000} -> ZoneMap [100, 1000] AND Bloom contains 500 -> SCANNED!
	if err := w.WriteRowGroup(ColumnarRowGroupBatch{
		NumRows: 4,
		Int64Cols: map[string][]int64{
			"user_id": {100, 500, 500, 1000},
		},
		StringCols: map[string][]string{
			"symbol":        {"AAPL", "NVDA", "TSLA", "AAPL"},
			"notes":         {"ignore", "filled-order", "", "tail"}, // row 2 is NULL via DefinitionLevels!
			"heavy_payload": {bigBlobB, bigBlobB + "1", bigBlobB + "2", bigBlobB + "3"},
		},
		Float64Cols: map[string][]float64{
			"price": {190.0, 128.5, 245.75, 191.25},
		},
		DefinitionLevels: map[string][]uint32{
			"notes": {1, 1, 0, 1},
		},
	}); err != nil {
		t.Fatalf("WriteRowGroup 2: %v", err)
	}

	// RowGroup 3: user_id in {5000, 6000, 7000, 8000} -> ZoneMap [5000, 8000] -> PRUNED BY ZONEMAP!
	if err := w.WriteRowGroup(ColumnarRowGroupBatch{
		NumRows: 4,
		Int64Cols: map[string][]int64{
			"user_id": {5000, 6000, 7000, 8000},
		},
		StringCols: map[string][]string{
			"symbol":        {"NVDA", "NVDA", "NVDA", "NVDA"},
			"notes":         {"a", "b", "c", "d"},
			"heavy_payload": {bigBlobC, bigBlobC + "1", bigBlobC + "2", bigBlobC + "3"},
		},
		Float64Cols: map[string][]float64{
			"price": {130.0, 131.0, 132.0, 133.0},
		},
	}); err != nil {
		t.Fatalf("WriteRowGroup 3: %v", err)
	}

	raw, err := w.Bytes()
	if err != nil {
		t.Fatalf("ColumnarTableWriter.Bytes: %v", err)
	}

	scanner, err := NewColumnarTableScanner(raw)
	if err != nil {
		t.Fatalf("NewColumnarTableScanner: %v", err)
	}

	// Query: user_id = 500 AND symbol IN ('NVDA', 'TSLA'), projecting ONLY (user_id, price, notes).
	// `heavy_payload` is NOT projected and MUST be skipped cleanly!
	res, err := scanner.Scan(ColumnarScanOptions{
		ProjectedColumns: []string{"user_id", "price", "notes"},
		Predicates: []ColumnPredicate{
			EqInt64("user_id", 500),
			InString("symbol", "NVDA", "TSLA"),
		},
	})
	if err != nil {
		t.Fatalf("scanner.Scan: %v", err)
	}

	if res.Stats.TotalRowGroups != 3 ||
		res.Stats.ZoneMapPruned != 1 ||
		res.Stats.BloomPruned != 1 ||
		res.Stats.RowGroupsScanned != 1 {
		t.Fatalf("unexpected ScanStats pruning counts: %+v", res.Stats)
	}
	if res.Stats.BytesSkipped <= res.Stats.BytesRead || res.Stats.BytesRead == 0 {
		t.Fatalf("expected projection + row-group pruning to skip majority of bytes; got %+v", res.Stats)
	}
	if len(res.Rows) != 2 {
		t.Fatalf("expected 2 matching rows, got %d (%+v)", len(res.Rows), res.Rows)
	}
	if _, leaked := res.Rows[0]["heavy_payload"]; leaked {
		t.Fatalf("unprojected column heavy_payload leaked into output row: %+v", res.Rows[0])
	}
	if res.Rows[0]["price"] != float64(128.5) || res.Rows[0]["notes"] != "filled-order" {
		t.Fatalf("unexpected row 0: %+v", res.Rows[0])
	}
	if res.Rows[1]["price"] != float64(245.75) || res.Rows[1]["notes"] != nil {
		t.Fatalf("expected row 1 notes to be nil via DefinitionLevels=0, got %+v", res.Rows[1])
	}
}

func BenchmarkParquetDeltaBinaryPackedInt64(b *testing.B) {
	vals := make([]int64, 4096)
	for i := range vals {
		vals[i] = 1_700_000_000 + int64(i)*10 + int64(i%5)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		enc := EncodeDeltaBinaryPackedInt64(vals)
		dec, err := DecodeDeltaBinaryPackedInt64(enc)
		if err != nil || len(dec) != len(vals) {
			b.Fatal(err)
		}
	}
}

func BenchmarkParquetByteStreamSplitFloat64(b *testing.B) {
	vals := make([]float64, 4096)
	for i := range vals {
		vals[i] = 150.125 + float64(i%16)*0.25
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		enc := EncodeByteStreamSplitFloat64(vals)
		dec, err := DecodeByteStreamSplitFloat64(enc)
		if err != nil || len(dec) != len(vals) {
			b.Fatal(err)
		}
	}
}

func BenchmarkParquetBloomAndProjectionScan(b *testing.B) {
	schema := []ColumnSchema{
		{Name: "id", Type: ColInt64},
		{Name: "sym", Type: ColString},
		{Name: "px", Type: ColFloat64},
		{Name: "wide_log", Type: ColString},
	}
	w := NewColumnarTableWriter(schema)
	wide := strings.Repeat("LOG_PAYLOAD_SEGMENT_", 64)
	for rg := 0; rg < 16; rg++ {
		ids := make([]int64, 256)
		syms := make([]string, 256)
		pxs := make([]float64, 256)
		logs := make([]string, 256)
		for r := 0; r < 256; r++ {
			// Every row group spans [0, 100000] so ZoneMap overlaps, but each RG only holds specific mod-16 keys!
			ids[r] = int64(r*400 + rg)
			syms[r] = "AAPL"
			pxs[r] = 190.5 + float64(r)*0.01
			logs[r] = wide
		}
		if err := w.WriteRowGroup(ColumnarRowGroupBatch{
			NumRows:     256,
			Int64Cols:   map[string][]int64{"id": ids},
			StringCols:  map[string][]string{"sym": syms, "wide_log": logs},
			Float64Cols: map[string][]float64{"px": pxs},
		}); err != nil {
			b.Fatal(err)
		}
	}
	raw, err := w.Bytes()
	if err != nil {
		b.Fatal(err)
	}
	scanner, err := NewColumnarTableScanner(raw)
	if err != nil {
		b.Fatal(err)
	}
	opts := ColumnarScanOptions{
		ProjectedColumns: []string{"id", "px"},
		Predicates:       []ColumnPredicate{EqInt64("id", 400*10+7)},
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res, err := scanner.Scan(opts)
		if err != nil || len(res.Rows) != 1 {
			b.Fatalf("scan failed: rows=%d err=%v", len(res.Rows), err)
		}
	}
}
