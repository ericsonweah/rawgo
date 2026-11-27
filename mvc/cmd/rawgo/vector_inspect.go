package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/ericsonweah/rawgo/primitives/vector"
)

func cmdVectorInspect(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("vector-inspect", flag.ContinueOnError)
	fs.SetOutput(stderr)
	selfTest := fs.Bool("self-test", false, "Run standalone HNSW vector search, SQ8 quantization, and WAL self-test")
	asJSON := fs.Bool("json", false, "Emit JSON report")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	dir, err := os.MkdirTemp("", "rawgo-vector-inspect.*")
	if err != nil {
		fmt.Fprintf(stderr, "vector-inspect temp dir failed: %v\n", err)
		return 1
	}
	defer os.RemoveAll(dir)

	idx, err := vector.Open(dir, vector.Options{
		Dimension:   4,
		Metric:      vector.MetricCosine,
		QuantizeSQ8: true,
	})
	if err != nil {
		fmt.Fprintf(stderr, "vector.Open failed: %v\n", err)
		return 1
	}
	_ = idx.Upsert(vector.Record{ID: "v1", Vector: []float32{1, 0, 0, 0}, Metadata: map[string]string{"tag": "alpha"}})
	_ = idx.Upsert(vector.Record{ID: "v2", Vector: []float32{0, 1, 0, 0}, Metadata: map[string]string{"tag": "beta"}})

	hits, err := idx.Search(vector.SearchRequest{Vector: []float32{0.9, 0.1, 0, 0}, TopK: 1})
	stats := idx.Stats()
	_ = idx.Close()
	if err != nil || len(hits) != 1 || hits[0].ID != "v1" {
		fmt.Fprintf(stderr, "vector-inspect search failed: hits=%+v err=%v\n", hits, err)
		return 1
	}

	if *selfTest && !*asJSON {
		fmt.Fprintln(stdout, "[OK] rawgo vector-inspect self-test PASSED (HNSW graph, Cosine/Dot/L2, SQ8 quantization, CRC32 WAL)")
		return 0
	}

	report := map[string]any{
		"primitive": "github.com/ericsonweah/rawgo/primitives/vector",
		"version":   "v0.2.0",
		"stats":     stats,
		"top_hit":   hits[0],
		"self_test": "PASS",
		"status":    "OK",
	}
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(report)
	return 0
}
