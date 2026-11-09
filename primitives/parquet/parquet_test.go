package parquet

import "testing"

func TestParquetDictionaryRLEDeltaZigZagAndZoneMapPruning(t *testing.T) {
	schema := []ColumnSchema{
		{Name: "ts", Type: ColInt64},
		{Name: "region", Type: ColString},
	}
	w := NewWriter(schema)

	// RowGroup 1: ts in [1000..1002], region = "eu-central"
	if err := w.WriteRowGroup(
		map[string][]int64{"ts": {1000, 1001, 1002}},
		map[string][]string{"region": {"eu-central", "eu-central", "eu-central"}},
		3,
	); err != nil {
		t.Fatalf("WriteRowGroup 1 failed: %v", err)
	}

	// RowGroup 2: ts in [5000..5002], region = "us-west"
	if err := w.WriteRowGroup(
		map[string][]int64{"ts": {5000, 5001, 5002}},
		map[string][]string{"region": {"us-west", "us-west", "us-west"}},
		3,
	); err != nil {
		t.Fatalf("WriteRowGroup 2 failed: %v", err)
	}

	raw, err := w.Bytes()
	if err != nil {
		t.Fatalf("Writer.Bytes failed: %v", err)
	}

	// Query ts in [4500, 5500]: RowGroup 1 MUST be pruned by its ZoneMap without decompressing!
	res, err := ScanWithFilter(raw, &Predicate{
		IntColumn: "ts",
		MinInt:    4500,
		MaxInt:    5500,
	})
	if err != nil {
		t.Fatalf("ScanWithFilter failed: %v", err)
	}
	if res.RowGroupsPruned != 1 || res.RowGroupsScanned != 1 || len(res.Rows) != 3 {
		t.Fatalf("expected 1 pruned RowGroup, 1 scanned RowGroup, 3 rows; got %+v", res)
	}
	if res.Rows[0]["region"] != "us-west" || res.Rows[2]["ts"] != int64(5002) {
		t.Fatalf("unexpected decoded row values: %+v", res.Rows)
	}
}
