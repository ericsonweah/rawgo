package parquet

import (
	"bytes"
	"context"
	"strings"
	"testing"
)

func FuzzParquetCodecsAndScanner(f *testing.F) {
	w := NewColumnarTableWriter([]ColumnSchema{
		{Name: "id", Type: ColInt64},
		{Name: "sym", Type: ColString},
		{Name: "px", Type: ColFloat64},
	})
	_ = w.WriteRowGroup(ColumnarRowGroupBatch{
		NumRows:     3,
		Int64Cols:   map[string][]int64{"id": {1, 2, 3}},
		StringCols:  map[string][]string{"sym": {"A", "B", "C"}},
		Float64Cols: map[string][]float64{"px": {1.5, 2.5, 3.5}},
	})
	validBytes, _ := w.Bytes()
	f.Add(validBytes, uint8(4), uint8(8))
	f.Add(EncodeDeltaBinaryPackedInt64([]int64{10, 20, 30, 40, -50, 1000}), uint8(8), uint8(6))
	f.Add(EncodeByteStreamSplitFloat64([]float64{1.25, -2.5, 0.0, 99.75}), uint8(1), uint8(4))
	f.Add(make([]byte, 32), uint8(0), uint8(16))
	f.Add([]byte("RGP2{}RGP2"), uint8(33), uint8(0))

	f.Fuzz(func(t *testing.T, data []byte, bwByte uint8, cntByte uint8) {
		bw := int(bwByte % 35)
		cnt := int(cntByte)

		_, _ = DecodeRLEBitPackedHybrid(data, bw, cnt)
		_, _ = DecodeDeltaBinaryPackedInt64(data)
		_, _ = DecodeByteStreamSplitFloat64(data)

		var bf SplitBlockBloomFilter
		if err := bf.UnmarshalBinary(data); err == nil {
			_ = bf.MayContainString("probe")
			_ = bf.MayContainInt64(42)
		}

		scanner, err := NewColumnarTableScanner(data)
		if err == nil {
			_, _ = scanner.Scan(ColumnarScanOptions{})
			if schema := scanner.Schema(); len(schema) > 0 {
				_, _ = scanner.Scan(ColumnarScanOptions{
					ProjectedColumns: []string{schema[0].Name},
					Predicates:       []ColumnPredicate{EqInt64(schema[0].Name, 2)},
				})
			}
		}
	})
}

func TestXXHash64StringParityAndZeroAlloc(t *testing.T) {
	for n := 0; n <= 96; n++ {
		s := strings.Repeat("a1B2c3D4e5", (n/10)+1)[:n]
		got := XXHash64String(s)
		want := XXHash64([]byte(s), 0)
		if got != want {
			t.Fatalf("len=%d: XXHash64String = %#x, want %#x", n, got, want)
		}
	}

	bf := NewSplitBlockBloomFilter(128, 0.01)
	probe := "zero-alloc-bloom-string-symbol-NVDA-0123456789"
	allocs := testing.AllocsPerRun(200, func() {
		bf.InsertString(probe)
		if !bf.MayContainString(probe) {
			t.Fatal("expected MayContainString == true")
		}
	})
	if allocs != 0 {
		t.Fatalf("expected 0 allocs for InsertString+MayContainString, got %v", allocs)
	}
}

func TestTwoPhaseLateMaterializationSkipsNonPredicateColumnsWhenZeroSurvivors(t *testing.T) {
	schema := []ColumnSchema{
		{Name: "id", Type: ColInt64},
		{Name: "tag", Type: ColString},
		{Name: "projected_blob", Type: ColString},
	}
	w := NewColumnarTableWriter(schema)
	w.SetBloomFPP(0.001)

	bigProjected := strings.Repeat("HEAVY_PROJECTED_COL_", 256)
	// Row 0 has id=100, tag="ALPHA"; Row 1 has id=200, tag="BETA".
	// Querying `id = 100 AND tag = "BETA"` passes BOTH ZoneMap and Bloom at the RowGroup level
	// (because 100 and "BETA" both exist in RG 1!), yet 0 rows match the conjunction!
	// Phase 2 MUST skip decoding `projected_blob` completely and account its bytes in BytesSkipped!
	if err := w.WriteRowGroup(ColumnarRowGroupBatch{
		NumRows:   2,
		Int64Cols: map[string][]int64{"id": {100, 200}},
		StringCols: map[string][]string{
			"tag":            {"ALPHA", "BETA"},
			"projected_blob": {bigProjected + "0", bigProjected + "1"},
		},
	}); err != nil {
		t.Fatalf("WriteRowGroup: %v", err)
	}

	raw, err := w.Bytes()
	if err != nil {
		t.Fatalf("Bytes: %v", err)
	}
	scanner, err := NewColumnarTableScanner(raw)
	if err != nil {
		t.Fatalf("NewColumnarTableScanner: %v", err)
	}

	res, err := scanner.Scan(ColumnarScanOptions{
		ProjectedColumns: []string{"id", "projected_blob"},
		Predicates: []ColumnPredicate{
			EqInt64("id", 100),
			EqString("tag", "BETA"),
		},
	})
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if len(res.Rows) != 0 || res.Stats.RowGroupsScanned != 1 {
		t.Fatalf("expected 0 rows and 1 scanned RG, got rows=%d stats=%+v", len(res.Rows), res.Stats)
	}
	if res.Stats.BytesSkipped < len(bigProjected) {
		t.Fatalf("expected Phase 2 late materialization to skip projected_blob (%d+ bytes), got stats=%+v",
			len(bigProjected), res.Stats)
	}
}

func TestParquetCLISelfTestJSON(t *testing.T) {
	var out, errBuf bytes.Buffer
	code := RunCLI(context.Background(), []string{"self-test", "--json"}, &out, &errBuf)
	if code != 0 {
		t.Fatalf("expected exit 0, got %d (stderr=%s, stdout=%s)", code, errBuf.String(), out.String())
	}
	if !bytes.Contains(out.Bytes(), []byte(`"ok":true`)) {
		t.Fatalf("expected ok:true in JSON output, got %s", out.String())
	}
}
