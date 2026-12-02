package tsdb

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// RunCLI executes the standalone zero-dependency rawgo-tsdb CLI.
// Exit codes: 0 = success, 1 = runtime/integrity failure, 2 = invalid CLI usage.
func RunCLI(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if ctx == nil {
		ctx = context.Background()
	}
	if len(args) == 0 {
		printTSDBCLIUsage(stderr)
		return 2
	}

	sub := strings.TrimSpace(args[0])
	switch sub {
	case "-h", "--help", "help":
		printTSDBCLIUsage(stdout)
		return 0
	case "self-test":
		return runTSDBCLISelfTest(ctx, args[1:], stdout, stderr)
	case "inspect-wal", "inspect":
		return runTSDBCLIInspectWAL(ctx, args[1:], stdout, stderr)
	case "query":
		return runTSDBCLIQuery(ctx, args[1:], stdout, stderr)
	case "bench":
		return runTSDBCLIBench(ctx, args[1:], stdout, stderr)
	default:
		_, _ = fmt.Fprintf(stderr, "rawgo-tsdb: unknown subcommand %q\n\n", sub)
		printTSDBCLIUsage(stderr)
		return 2
	}
}

func printTSDBCLIUsage(w io.Writer) {
	_, _ = fmt.Fprintln(w, "Usage: rawgo-tsdb <subcommand> [flags]")
	_, _ = fmt.Fprintln(w, "")
	_, _ = fmt.Fprintln(w, "Subcommands:")
	_, _ = fmt.Fprintln(w, "  self-test    Verify Gorilla compression, WAL/snapshot torn-tail recovery, rollups, and PromQL")
	_, _ = fmt.Fprintln(w, "  inspect-wal  Verify offline CRC32C integrity of a TSDB WAL & snapshot directory (--dir <path>)")
	_, _ = fmt.Fprintln(w, "  query        Evaluate an instant or range PromQL query against --dir <wal_dir>")
	_, _ = fmt.Fprintln(w, "  bench        Measure Gorilla batch ingest throughput, compression ratio, and PromQL latency")
}

func runTSDBCLISelfTest(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("self-test", flag.ContinueOnError)
	fs.SetOutput(stderr)
	asJSON := fs.Bool("json", false, "Emit structured JSON output")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if err := ctx.Err(); err != nil {
		_, _ = fmt.Fprintf(stderr, "rawgo-tsdb self-test: %v\n", err)
		return 1
	}

	start := time.Now()
	tmpDir, err := os.MkdirTemp("", "rawgo-tsdb-selftest-*")
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "rawgo-tsdb self-test: mkdirtemp: %v\n", err)
		return 1
	}
	defer os.RemoveAll(tmpDir)

	walDir := filepath.Join(tmpDir, "wal")
	eng, err := OpenEngine(Options{
		ChunkSize:  64,
		MaxSeries:  4096,
		WALDir:     walDir,
		SyncPolicy: SyncAlways,
	})
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "rawgo-tsdb self-test: OpenEngine: %v\n", err)
		return 1
	}

	if err := eng.RegisterRollupRule(RollupRule{
		Name:           "http_latency_1m",
		SourceMetric:   "http_req_ms",
		StepMs:         60_000,
		TargetPrefix:   "http_req_ms:1m",
		Aggregations:   []string{"min", "max", "avg", "count"},
		RawRetentionMs: 120_000,
	}); err != nil {
		_ = eng.Close()
		_, _ = fmt.Fprintf(stderr, "rawgo-tsdb self-test: RegisterRollupRule: %v\n", err)
		return 1
	}

	baseMs := int64(1_700_000_040_000) // aligned to 60_000ms
	batch := make([]BatchSample, 0, 180)
	for i := 0; i < 180; i++ {
		batch = append(batch, BatchSample{
			Metric:      "http_req_ms",
			Labels:      map[string]string{"route": "/api/orders", "region": "us-east"},
			TimestampMs: baseMs + int64(i)*1000,
			Value:       10.0 + float64(i%10),
		})
	}
	if err := eng.IngestBatch(batch); err != nil {
		_ = eng.Close()
		_, _ = fmt.Fprintf(stderr, "rawgo-tsdb self-test: IngestBatch: %v\n", err)
		return 1
	}

	rollRes, err := eng.MaterializeRollups(baseMs + 180_000)
	if err != nil || rollRes.WindowsMaterialized != 3 {
		_ = eng.Close()
		_, _ = fmt.Fprintf(stderr, "rawgo-tsdb self-test: MaterializeRollups=%+v err=%v\n", rollRes, err)
		return 1
	}

	compRep := eng.CompactChunks()
	if err := eng.Checkpoint(); err != nil {
		_ = eng.Close()
		_, _ = fmt.Fprintf(stderr, "rawgo-tsdb self-test: Checkpoint: %v\n", err)
		return 1
	}
	_ = eng.Close()

	// Append a 5-byte torn crash tail to tsdb.wal and verify clean recovery.
	walFile := filepath.Join(walDir, "tsdb.wal")
	f, err := os.OpenFile(walFile, os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "rawgo-tsdb self-test: open wal: %v\n", err)
		return 1
	}
	_, _ = f.Write([]byte{0x00, 0x00, 0x00, 0x19, 0xAA})
	_ = f.Close()

	insp, err := InspectWALDir(walDir)
	if err != nil || !insp.CRC32CValid || insp.WALTornTailBytes != 5 {
		_, _ = fmt.Fprintf(stderr, "rawgo-tsdb self-test: InspectWALDir=%+v err=%v\n", insp, err)
		return 1
	}

	eng2, err := OpenEngine(Options{ChunkSize: 64, WALDir: walDir, SyncPolicy: SyncNone})
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "rawgo-tsdb self-test: reopen OpenEngine: %v\n", err)
		return 1
	}
	vec, qErr := eng2.QueryInstant(`http_req_ms:1m:avg{region="us-east"}`, baseMs+120_000)
	_ = eng2.Close()
	if qErr != nil || len(vec) != 1 || vec[0].Value != 14.5 {
		_, _ = fmt.Fprintf(stderr, "rawgo-tsdb self-test: QueryInstant rollup vec=%+v err=%v\n", vec, qErr)
		return 1
	}

	rawChunk := EncodeGorillaChunk([]Sample{
		{TimestampMs: baseMs, Value: 12.5},
		{TimestampMs: baseMs + 1000, Value: 12.5},
		{TimestampMs: baseMs + 2000, Value: 12.75},
		{TimestampMs: baseMs + 3000, Value: 12.75},
	})

	res := map[string]any{
		"ok":                   true,
		"windows_materialized": rollRes.WindowsMaterialized,
		"raw_samples_pruned":   rollRes.RawSamplesPruned,
		"series_compacted":     compRep.SeriesCompacted,
		"torn_bytes_recovered": insp.WALTornTailBytes,
		"gorilla_sample_ratio": rawChunk.CompressionRatio(),
		"duration_ms":          time.Since(start).Milliseconds(),
	}
	if *asJSON {
		_ = json.NewEncoder(stdout).Encode(res)
		return 0
	}
	_, _ = fmt.Fprintf(stdout, "rawgo-tsdb self-test OK (%dms): Gorilla + WAL torn-tail + %d rollup windows + PromQL verified\n",
		res["duration_ms"], rollRes.WindowsMaterialized)
	return 0
}

func runTSDBCLIInspectWAL(_ context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("inspect-wal", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dir := fs.String("dir", "", "Path to TSDB WAL & snapshot directory")
	asJSON := fs.Bool("json", false, "Emit structured JSON output")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if strings.TrimSpace(*dir) == "" {
		_, _ = fmt.Fprintln(stderr, "rawgo-tsdb inspect-wal: --dir is required")
		return 2
	}

	rep, err := InspectWALDir(*dir)
	if *asJSON {
		_ = json.NewEncoder(stdout).Encode(rep)
	} else {
		_, _ = fmt.Fprintf(stdout, "Dir: %s\nCRC32CValid: %v | WALExists: %v (%d B, %d records, torn=%d B) | SnapshotExists: %v (%d B, %d series, %d chunks)\n",
			rep.Dir, rep.CRC32CValid, rep.WALExists, rep.WALBytes, rep.WALValidRecords, rep.WALTornTailBytes,
			rep.SnapshotExists, rep.SnapshotBytes, rep.SnapshotSeriesCount, rep.SnapshotChunkCount)
	}
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "rawgo-tsdb inspect-wal: %v\n", err)
		return 1
	}
	if !rep.CRC32CValid || (!rep.WALExists && !rep.SnapshotExists) {
		return 1
	}
	return 0
}

func runTSDBCLIQuery(_ context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("query", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dir := fs.String("dir", "", "Path to TSDB WAL directory")
	expr := fs.String("expr", "", "PromQL query expression")
	timeMs := fs.Int64("time-ms", 0, "Instant evaluation timestamp in unix ms (default now)")
	startMs := fs.Int64("start-ms", 0, "Range query start timestamp in unix ms")
	endMs := fs.Int64("end-ms", 0, "Range query end timestamp in unix ms")
	stepMs := fs.Int64("step-ms", 15000, "Range query step in ms")
	asJSON := fs.Bool("json", false, "Emit structured JSON output")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if strings.TrimSpace(*dir) == "" || strings.TrimSpace(*expr) == "" {
		_, _ = fmt.Fprintln(stderr, "rawgo-tsdb query: --dir and --expr are required")
		return 2
	}

	eng, err := OpenEngine(Options{WALDir: *dir, SyncPolicy: SyncNone})
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "rawgo-tsdb query: %v\n", err)
		return 1
	}
	defer eng.Close()

	if *startMs > 0 && *endMs >= *startMs {
		mat, qErr := eng.QueryRange(*expr, *startMs, *endMs, *stepMs)
		if qErr != nil {
			_, _ = fmt.Fprintf(stderr, "rawgo-tsdb query: %v\n", qErr)
			return 1
		}
		if *asJSON {
			_ = json.NewEncoder(stdout).Encode(map[string]any{"ok": true, "type": "matrix", "series": mat})
			return 0
		}
		for _, s := range mat {
			_, _ = fmt.Fprintf(stdout, "%s (%d points)\n", s.SeriesKey, len(s.Samples))
		}
		return 0
	}

	vec, qErr := eng.QueryInstant(*expr, *timeMs)
	if qErr != nil {
		_, _ = fmt.Fprintf(stderr, "rawgo-tsdb query: %v\n", qErr)
		return 1
	}
	if *asJSON {
		_ = json.NewEncoder(stdout).Encode(map[string]any{"ok": true, "type": "vector", "vector": vec})
		return 0
	}
	for _, v := range vec {
		_, _ = fmt.Fprintf(stdout, "%s => %g @ %d\n", v.SeriesKey, v.Value, v.TimestampMs)
	}
	return 0
}

func runTSDBCLIBench(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("bench", flag.ContinueOnError)
	fs.SetOutput(stderr)
	seriesCnt := fs.Int("series", 256, "Number of distinct labeled time series")
	samplesPerSeries := fs.Int("samples-per-series", 256, "Samples ingested per series")
	asJSON := fs.Bool("json", false, "Emit structured JSON output")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *seriesCnt <= 0 || *samplesPerSeries <= 0 {
		_, _ = fmt.Fprintln(stderr, "rawgo-tsdb bench: --series and --samples-per-series must be > 0")
		return 2
	}

	eng := NewEngineWithOptions(Options{ChunkSize: 128, MaxSeries: *seriesCnt * 2})
	defer eng.Close()

	baseMs := int64(1_700_000_000_000)
	batch := make([]BatchSample, 0, *seriesCnt)
	start := time.Now()
	for step := 0; step < *samplesPerSeries; step++ {
		if ctx.Err() != nil {
			return 1
		}
		batch = batch[:0]
		ts := baseMs + int64(step)*1000
		for s := 0; s < *seriesCnt; s++ {
			batch = append(batch, BatchSample{
				Metric: "node_cpu_utilization",
				Labels: map[string]string{
					"host": fmt.Sprintf("host-%04d", s),
					"az":   fmt.Sprintf("az-%d", s%4),
				},
				TimestampMs: ts,
				Value:       42.5 + float64(step%8)*0.25,
			})
		}
		if err := eng.IngestBatch(batch); err != nil {
			_, _ = fmt.Fprintf(stderr, "rawgo-tsdb bench: %v\n", err)
			return 1
		}
	}
	eng.FlushChunks()
	ingestElapsed := time.Since(start)
	if ingestElapsed <= 0 {
		ingestElapsed = time.Nanosecond
	}

	comp := eng.CompactChunks()
	totalSamples := (*seriesCnt) * (*samplesPerSeries)
	samplesPerSec := float64(totalSamples) / ingestElapsed.Seconds()
	bytesPerSample := 0.0
	if totalSamples > 0 {
		bytesPerSample = float64(comp.BytesAfter) / float64(totalSamples)
	}

	qStart := time.Now()
	vec, err := eng.QueryInstant(`sum(node_cpu_utilization{az="az-1"})`, baseMs+int64(*samplesPerSeries)*1000)
	qElapsed := time.Since(qStart)
	if err != nil || len(vec) != 1 {
		_, _ = fmt.Fprintf(stderr, "rawgo-tsdb bench query failed: %v\n", err)
		return 1
	}

	res := map[string]any{
		"ok":                 true,
		"series":             *seriesCnt,
		"samples_per_series": *samplesPerSeries,
		"total_samples":      totalSamples,
		"samples_per_sec":    samplesPerSec,
		"bytes_per_sample":   bytesPerSample,
		"compression_ratio":  16.0 / max(bytesPerSample, 0.01),
		"query_us":           qElapsed.Microseconds(),
		"ingest_ms":          ingestElapsed.Milliseconds(),
	}
	if *asJSON {
		_ = json.NewEncoder(stdout).Encode(res)
		return 0
	}
	_, _ = fmt.Fprintf(stdout, "rawgo-tsdb bench: %.0f samples/sec (%.2f B/sample, %.1fx Gorilla compression, PromQL sum query=%d µs)\n",
		samplesPerSec, bytesPerSample, res["compression_ratio"], qElapsed.Microseconds())
	return 0
}
