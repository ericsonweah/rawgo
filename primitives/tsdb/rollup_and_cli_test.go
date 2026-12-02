package tsdb_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/tsdb"
)

func TestRollupMaterializationIdempotenceWALRestartAndChunkCompaction(t *testing.T) {
	walDir := filepath.Join(t.TempDir(), "tsdb_wal")
	eng, err := tsdb.OpenEngine(tsdb.Options{
		ChunkSize:  16,
		MaxSeries:  2048,
		WALDir:     walDir,
		SyncPolicy: tsdb.SyncAlways,
	})
	if err != nil {
		t.Fatalf("OpenEngine: %v", err)
	}

	rule := tsdb.RollupRule{
		Name:           "rpc_1m",
		SourceMetric:   "rpc_duration_ms",
		StepMs:         60_000,
		TargetPrefix:   "rpc_duration_ms:1m",
		Aggregations:   []string{"min", "max", "sum", "count", "avg"},
		RawRetentionMs: 60_000,
	}
	if err := eng.RegisterRollupRule(rule); err != nil {
		t.Fatalf("RegisterRollupRule: %v", err)
	}

	baseMs := int64(1_700_100_000_000) // exact multiple of 60_000
	// Ingest 2 full 1-minute windows [baseMs, baseMs+120_000) plus 10s of open 3rd window,
	// including out-of-order and duplicate timestamps to exercise CompactChunks.
	for i := 0; i < 130; i++ {
		ts := baseMs + int64(i)*1000
		if err := eng.Ingest("rpc_duration_ms", map[string]string{"svc": "checkout"}, ts, 20.0+float64(i%4)); err != nil {
			t.Fatalf("Ingest(%d): %v", i, err)
		}
	}
	// Out-of-order duplicate overwrite at baseMs + 5000ms
	if err := eng.Ingest("rpc_duration_ms", map[string]string{"svc": "checkout"}, baseMs+5000, 21.0); err != nil {
		t.Fatalf("Ingest duplicate: %v", err)
	}

	// Materialize up to baseMs+130_000 -> seals 2 windows ([baseMs, +60k) and [+60k, +120k)),
	// leaves open window [+120k, +130k) untouched, and prunes raw samples < baseMs+70_000.
	res1, err := eng.MaterializeRollups(baseMs + 130_000)
	if err != nil {
		t.Fatalf("MaterializeRollups #1: %v", err)
	}
	if res1.WindowsMaterialized != 2 || res1.SamplesWritten != 10 || res1.RawSamplesPruned == 0 {
		t.Fatalf("unexpected MaterializeRollups #1 result: %+v", res1)
	}

	// Re-running with the same upToMs is strictly idempotent (0 new windows).
	res2, err := eng.MaterializeRollups(baseMs + 130_000)
	if err != nil {
		t.Fatalf("MaterializeRollups #2: %v", err)
	}
	if res2.WindowsMaterialized != 0 || res2.SamplesWritten != 0 {
		t.Fatalf("expected idempotent 0 windows on repeat pass, got %+v", res2)
	}

	// Compact fragmented chunks and checkpoint to disk.
	comp := eng.CompactChunks()
	if comp.SeriesCompacted == 0 {
		t.Fatalf("expected CompactChunks to compact active series, got %+v", comp)
	}
	if err := eng.Checkpoint(); err != nil {
		t.Fatalf("Checkpoint: %v", err)
	}
	if err := eng.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	// Reopen from WAL/snapshot, re-register rule, and verify watermark recovery skips the first 2 windows!
	eng2, err := tsdb.OpenEngine(tsdb.Options{
		ChunkSize:  16,
		WALDir:     walDir,
		SyncPolicy: tsdb.SyncAlways,
	})
	if err != nil {
		t.Fatalf("reopen OpenEngine: %v", err)
	}
	defer eng2.Close()

	if err := eng2.RegisterRollupRule(rule); err != nil {
		t.Fatalf("re-register rule: %v", err)
	}
	res3, err := eng2.MaterializeRollups(baseMs + 130_000)
	if err != nil {
		t.Fatalf("MaterializeRollups after restart: %v", err)
	}
	if res3.WindowsMaterialized != 0 {
		t.Fatalf("expected watermark recovery to skip already materialized windows, got %+v", res3)
	}

	// Exercise HTTP /api/v1/rollups and /api/v1/compact endpoints.
	srv := eng2.HTTPHandler()
	rReq := httptest.NewRequest(http.MethodGet, "/api/v1/rollups", nil)
	rRec := httptest.NewRecorder()
	srv.ServeHTTP(rRec, rReq)
	if rRec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/rollups code=%d body=%s", rRec.Code, rRec.Body.String())
	}
	cReq := httptest.NewRequest(http.MethodPost, "/api/v1/compact", nil)
	cRec := httptest.NewRecorder()
	srv.ServeHTTP(cRec, cReq)
	if cRec.Code != http.StatusOK {
		t.Fatalf("POST /api/v1/compact code=%d body=%s", cRec.Code, cRec.Body.String())
	}

	// Exercise CLI self-test, inspect-wal, query, and bench.
	ctx := context.Background()
	var out, errBuf bytes.Buffer
	if code := tsdb.RunCLI(ctx, []string{"self-test", "--json"}, &out, &errBuf); code != 0 {
		t.Fatalf("RunCLI self-test exit=%d stderr=%s", code, errBuf.String())
	}
	var stJSON map[string]any
	if err := json.Unmarshal(out.Bytes(), &stJSON); err != nil || stJSON["ok"] != true {
		t.Fatalf("RunCLI self-test json=%s err=%v", out.String(), err)
	}

	out.Reset()
	errBuf.Reset()
	if code := tsdb.RunCLI(ctx, []string{"inspect-wal", "--dir", walDir, "--json"}, &out, &errBuf); code != 0 {
		t.Fatalf("RunCLI inspect-wal exit=%d stderr=%s", code, errBuf.String())
	}

	out.Reset()
	errBuf.Reset()
	if code := tsdb.RunCLI(ctx, []string{"bench", "--series", "32", "--samples-per-series", "64", "--json"}, &out, &errBuf); code != 0 {
		t.Fatalf("RunCLI bench exit=%d stderr=%s", code, errBuf.String())
	}
}

func FuzzRollupAndGorillaDecode(f *testing.F) {
	seed := tsdb.EncodeGorillaChunk([]tsdb.Sample{
		{TimestampMs: 1000, Value: 1.5},
		{TimestampMs: 2000, Value: 2.5},
		{TimestampMs: 3050, Value: -0.25},
	})
	f.Add(seed.Count, seed.MinTimestamp, seed.MaxTimestamp, seed.Data)
	f.Fuzz(func(t *testing.T, count int, minTS, maxTS int64, data []byte) {
		if count > 4096 {
			count = 4096
		}
		_, _ = tsdb.DecodeGorillaChunk(tsdb.GorillaChunk{
			Count:        count,
			MinTimestamp: minTS,
			MaxTimestamp: maxTS,
			Data:         data,
		})
	})
}

func BenchmarkMaterializeRollups(b *testing.B) {
	eng := tsdb.NewEngineWithOptions(tsdb.Options{ChunkSize: 128, MaxSeries: 1024})
	defer eng.Close()
	_ = eng.RegisterRollupRule(tsdb.RollupRule{
		Name:         "cpu_1m",
		SourceMetric: "cpu_busy",
		StepMs:       60_000,
		Aggregations: []string{"min", "max", "avg", "count"},
	})
	baseMs := int64(1_700_000_000_000)
	batch := make([]tsdb.BatchSample, 0, 64*60)
	for s := 0; s < 64; s++ {
		lbl := map[string]string{"host": "h" + string(rune('a'+(s%26))), "shard": string(rune('0' + (s % 10)))}
		for t := 0; t < 60; t++ {
			batch = append(batch, tsdb.BatchSample{
				Metric:      "cpu_busy",
				Labels:      lbl,
				TimestampMs: baseMs + int64(t)*1000,
				Value:       55.0 + float64(t%5),
			})
		}
	}
	_ = eng.IngestBatch(batch)

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		winBase := baseMs + int64(i+1)*60_000
		sub := batch[:64]
		for j := range sub {
			sub[j].TimestampMs = winBase + 1000
		}
		_ = eng.IngestBatch(sub)
		_, _ = eng.MaterializeRollups(winBase + 60_000)
	}
}
