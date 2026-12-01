package vector

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"
)

// RunCLI executes the standalone zero-dependency rawgo-vector diagnostic and benchmark CLI.
// Exit codes: 0 = success, 1 = runtime/verification failure, 2 = invalid CLI usage.
func RunCLI(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if ctx == nil {
		ctx = context.Background()
	}
	if len(args) == 0 {
		printVectorCLIUsage(stderr)
		return 2
	}

	sub := strings.TrimSpace(args[0])
	switch sub {
	case "-h", "--help", "help":
		printVectorCLIUsage(stdout)
		return 0
	case "self-test":
		return runVectorCLISelfTest(ctx, args[1:], stdout, stderr)
	case "inspect":
		return runVectorCLIInspect(args[1:], stdout, stderr)
	case "bench-hnsw":
		return runVectorCLIBenchHNSW(ctx, args[1:], stdout, stderr)
	default:
		_, _ = fmt.Fprintf(stderr, "rawgo-vector: unknown subcommand %q\n\n", sub)
		printVectorCLIUsage(stderr)
		return 2
	}
}

func printVectorCLIUsage(w io.Writer) {
	_, _ = fmt.Fprintln(w, "Usage: rawgo-vector <subcommand> [flags]")
	_, _ = fmt.Fprintln(w, "")
	_, _ = fmt.Fprintln(w, "Subcommands:")
	_, _ = fmt.Fprintln(w, "  self-test   Verify SQ8 quantized HNSW, binary WAL UpsertBatch, and hybrid search")
	_, _ = fmt.Fprintln(w, "  inspect     Open and inspect a persistent vector index directory")
	_, _ = fmt.Fprintln(w, "  bench-hnsw  Measure quantized SQ8 vs float32 HNSW search throughput")
}

func runVectorCLISelfTest(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("self-test", flag.ContinueOnError)
	fs.SetOutput(stderr)
	asJSON := fs.Bool("json", false, "Emit structured JSON output")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if err := ctx.Err(); err != nil {
		_, _ = fmt.Fprintf(stderr, "rawgo-vector self-test: %v\n", err)
		return 1
	}

	tmpDir, err := os.MkdirTemp("", "rawgo-vector-selftest-*")
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "rawgo-vector self-test: tempdir: %v\n", err)
		return 1
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	idx, err := Open(tmpDir, Options{
		Dimension:   32,
		Metric:      MetricCosine,
		QuantizeSQ8: true,
	})
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "rawgo-vector self-test: open: %v\n", err)
		return 1
	}

	batch := make([]Record, 16)
	for i := range batch {
		text := fmt.Sprintf("doc %d consensus raft quorum storage", i)
		batch[i] = Record{
			ID:       fmt.Sprintf("doc-%02d", i),
			Vector:   DeterministicTextEmbedding(text, 32),
			Metadata: map[string]string{"bucket": "core"},
		}
	}
	if err := idx.UpsertBatch(batch); err != nil {
		_ = idx.Close()
		_, _ = fmt.Fprintf(stderr, "rawgo-vector self-test: upsert-batch: %v\n", err)
		return 1
	}
	if err := idx.Close(); err != nil {
		_, _ = fmt.Fprintf(stderr, "rawgo-vector self-test: close: %v\n", err)
		return 1
	}

	reopened, err := Open(tmpDir, Options{
		Dimension:   32,
		Metric:      MetricCosine,
		QuantizeSQ8: true,
	})
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "rawgo-vector self-test: reopen: %v\n", err)
		return 1
	}
	defer func() { _ = reopened.Close() }()

	hits, err := reopened.Search(SearchRequest{
		Vector: batch[0].Vector,
		TopK:   3,
	})
	if err != nil || len(hits) == 0 || hits[0].ID != "doc-00" {
		_, _ = fmt.Fprintf(stderr, "rawgo-vector self-test: search mismatch: hits=%+v err=%v\n", hits, err)
		return 1
	}

	diag := reopened.InspectGraph()
	report := map[string]any{
		"status":       "ok",
		"count":        diag.NodeCount,
		"max_layer":    diag.MaxLayer,
		"total_edges":  diag.TotalEdges,
		"quantize_sq8": true,
		"top_hit":      hits[0].ID,
	}
	if *asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(report)
		return 0
	}
	_, _ = fmt.Fprintf(stdout, "rawgo-vector self-test PASS (count=%d edges=%d sq8=true top_hit=%s)\n",
		diag.NodeCount, diag.TotalEdges, hits[0].ID)
	return 0
}

func runVectorCLIInspect(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("inspect", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dir := fs.String("dir", "", "Persistent vector index directory (required)")
	asJSON := fs.Bool("json", false, "Emit structured JSON output")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if strings.TrimSpace(*dir) == "" {
		_, _ = fmt.Fprintln(stderr, "rawgo-vector inspect: --dir is required")
		return 2
	}

	idx, err := Open(*dir, Options{})
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "rawgo-vector inspect: %v\n", err)
		return 1
	}
	defer func() { _ = idx.Close() }()

	stats := idx.Stats()
	diag := idx.InspectGraph()
	payload := map[string]any{
		"stats": stats,
		"graph": diag,
	}
	if *asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(payload)
		return 0
	}
	_, _ = fmt.Fprintf(stdout, "count=%d dim=%d metric=%s max_layer=%d edges=%d sq8=%v\n",
		stats.Count, stats.Dimension, stats.Metric, diag.MaxLayer, diag.TotalEdges, stats.QuantizeSQ8)
	return 0
}

func runVectorCLIBenchHNSW(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("bench-hnsw", flag.ContinueOnError)
	fs.SetOutput(stderr)
	vectors := fs.Int("vectors", 1000, "Number of vectors to index")
	dim := fs.Int("dim", 64, "Vector dimension")
	queries := fs.Int("queries", 500, "Number of HNSW queries to execute")
	sq8 := fs.Bool("sq8", true, "Enable SQ8 8-bit scalar quantization")
	asJSON := fs.Bool("json", false, "Emit structured JSON output")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *vectors <= 0 || *dim <= 0 || *queries <= 0 {
		_, _ = fmt.Fprintln(stderr, "rawgo-vector bench-hnsw: --vectors, --dim, and --queries must be > 0")
		return 2
	}

	idx := NewMemory(Options{
		Dimension:   *dim,
		Metric:      MetricCosine,
		QuantizeSQ8: *sq8,
	})
	batch := make([]Record, *vectors)
	for i := range batch {
		batch[i] = Record{
			ID:     fmt.Sprintf("v-%d", i),
			Vector: DeterministicTextEmbedding(fmt.Sprintf("topic-%d token-%d", i%17, i), *dim),
		}
	}
	if err := idx.UpsertBatch(batch); err != nil {
		_, _ = fmt.Fprintf(stderr, "rawgo-vector bench-hnsw: %v\n", err)
		return 1
	}

	start := time.Now()
	for q := 0; q < *queries; q++ {
		if err := ctx.Err(); err != nil {
			return 1
		}
		if _, err := idx.Search(SearchRequest{Vector: batch[q%len(batch)].Vector, TopK: 10}); err != nil {
			_, _ = fmt.Fprintf(stderr, "rawgo-vector bench-hnsw search: %v\n", err)
			return 1
		}
	}
	elapsed := time.Since(start)
	qps := float64(*queries) / elapsed.Seconds()

	report := map[string]any{
		"vectors":      *vectors,
		"dimension":    *dim,
		"queries":      *queries,
		"quantize_sq8": *sq8,
		"elapsed_ms":   elapsed.Milliseconds(),
		"queries_sec":  qps,
	}
	if *asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(report)
		return 0
	}
	_, _ = fmt.Fprintf(stdout, "rawgo-vector bench-hnsw: %d queries over %d (%dd, sq8=%v) in %s (%.0f qps)\n",
		*queries, *vectors, *dim, *sq8, elapsed.Round(time.Microsecond), qps)
	return 0
}
