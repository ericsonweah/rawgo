package olap

import "testing"

func TestColumnarTelemetryLakehouseCompressionPruningAndDDSketchRollups(t *testing.T) {
	lh := NewTelemetryLakehouse()

	// Block 1: low-latency block (max < 90ms)
	lowBatch := make([]TelemetrySpanRecord, 80)
	for i := range lowBatch {
		lowBatch[i] = TelemetrySpanRecord{
			TraceID:     "tr_low_" + string(rune('a'+(i%20))),
			Service:     "edge-gateway",
			Region:      "us-east",
			Route:       "GET /healthz",
			StatusClass: "2xx",
			HostID:      "srv-1",
			LatencyMS:   12.0 + float64(i%10),
			BytesOut:    512,
		}
	}
	b1, err := lh.IngestBatch("org_acme", lowBatch)
	if err != nil {
		t.Fatalf("IngestBatch 1 failed: %v", err)
	}
	if b1.CompressionRatio <= 1.5 {
		t.Fatalf("expected meaningful dictionary+RLE compression ratio > 1.5x, got %.2fx (%d -> %d)", b1.CompressionRatio, b1.RawBytes, b1.CompressedBytes)
	}

	// Block 2: mixed multi-service batch with tail latencies > 200ms
	b2, err := lh.IngestBatch("org_acme", SyntheticTelemetryBatch("srv-2", 160))
	if err != nil || b2.RowCount != 160 {
		t.Fatalf("IngestBatch 2 failed: err=%v b2=%+v", err, b2)
	}

	// Query with MinLatencyMS=100 -> Block 1 MUST be zone-map pruned without RLE decoding!
	resPruned, err := lh.QueryRollup("org_acme", LakehouseRollupQuery{
		GroupByDimension: "service",
		MinLatencyMS:     100.0,
	})
	if err != nil {
		t.Fatalf("QueryRollup pruned failed: %v", err)
	}
	if resPruned.TotalBlocks != 2 || resPruned.PrunedBlocks != 1 || resPruned.ScannedBlocks != 1 {
		t.Fatalf("expected 1 block zone-map pruned and 1 scanned, got %+v", resPruned)
	}

	// Full rollup by region
	resFull, err := lh.QueryRollup("org_acme", LakehouseRollupQuery{
		GroupByDimension: "region",
	})
	if err != nil || resFull.MatchedRows != 240 || len(resFull.Cells) != 3 {
		t.Fatalf("unexpected full region rollup: err=%v res=%+v", err, resFull)
	}
	for _, cell := range resFull.Cells {
		if cell.P95LatencyMS < cell.P50LatencyMS || cell.DistinctTraces == 0 {
			t.Fatalf("invalid DDSketch/HLL metrics on cell %+v", cell)
		}
	}
}
