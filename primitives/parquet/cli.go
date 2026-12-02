package parquet

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
)

type cliSelfTestReport struct {
	OK               bool   `json:"ok"`
	Primitive        string `json:"primitive"`
	Version          string `json:"version"`
	TotalRowGroups   int    `json:"total_row_groups"`
	RowGroupsScanned int    `json:"row_groups_scanned"`
	ZoneMapPruned    int    `json:"zone_map_pruned"`
	BloomPruned      int    `json:"bloom_pruned"`
	MatchedRows      int    `json:"matched_rows"`
	BytesRead        int    `json:"bytes_read"`
	BytesSkipped     int    `json:"bytes_skipped"`
	Error            string `json:"error,omitempty"`
}

// RunCLI executes the standalone rawgo-parquet CLI without starting any web server.
// Exit codes: 0 = success, 1 = runtime/self-test error, 2 = invalid CLI usage.
func RunCLI(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if stdout == nil {
		stdout = io.Discard
	}
	if stderr == nil {
		stderr = io.Discard
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		fmt.Fprintf(stderr, "rawgo-parquet: %v\n", err)
		return 1
	}

	if len(args) == 0 {
		printParquetUsage(stderr)
		return 2
	}

	switch args[0] {
	case "help", "-h", "--help":
		printParquetUsage(stdout)
		return 0
	case "version":
		fs := flag.NewFlagSet("version", flag.ContinueOnError)
		fs.SetOutput(stderr)
		asJSON := fs.Bool("json", false, "output JSON")
		if err := fs.Parse(args[1:]); err != nil {
			return 2
		}
		if *asJSON {
			_ = json.NewEncoder(stdout).Encode(map[string]any{
				"ok":        true,
				"primitive": "parquet",
				"version":   Version,
			})
		} else {
			fmt.Fprintf(stdout, "rawgo-parquet %s\n", Version)
		}
		return 0
	case "self-test":
		fs := flag.NewFlagSet("self-test", flag.ContinueOnError)
		fs.SetOutput(stderr)
		asJSON := fs.Bool("json", false, "emit structured JSON report")
		if err := fs.Parse(args[1:]); err != nil {
			return 2
		}
		rep, err := runParquetSelfTest(ctx)
		if err != nil {
			rep.OK = false
			rep.Error = err.Error()
			if *asJSON {
				_ = json.NewEncoder(stdout).Encode(rep)
			} else {
				fmt.Fprintf(stderr, "rawgo-parquet self-test failed: %v\n", err)
			}
			return 1
		}
		if *asJSON {
			_ = json.NewEncoder(stdout).Encode(rep)
		} else {
			fmt.Fprintf(stdout, "rawgo-parquet %s self-test ok (rgs=%d scanned=%d bloom_pruned=%d rows=%d)\n",
				rep.Version, rep.TotalRowGroups, rep.RowGroupsScanned, rep.BloomPruned, rep.MatchedRows)
		}
		return 0
	default:
		fmt.Fprintf(stderr, "rawgo-parquet: unknown subcommand %q\n", args[0])
		printParquetUsage(stderr)
		return 2
	}
}

func printParquetUsage(w io.Writer) {
	fmt.Fprintln(w, "Usage: rawgo-parquet <command> [flags]")
	fmt.Fprintln(w, "Commands:")
	fmt.Fprintln(w, "  self-test [--json]   Write 2 row groups and verify Bloom, ZoneMap, and projection pushdown")
	fmt.Fprintln(w, "  version   [--json]   Print module semantic version")
	fmt.Fprintln(w, "  help                 Show this help text")
}

func runParquetSelfTest(ctx context.Context) (cliSelfTestReport, error) {
	rep := cliSelfTestReport{
		Primitive: "parquet",
		Version:   Version,
	}
	if err := ctx.Err(); err != nil {
		return rep, err
	}

	schema := []ColumnSchema{
		{Name: "id", Type: ColInt64},
		{Name: "symbol", Type: ColString},
		{Name: "price", Type: ColFloat64},
		{Name: "payload", Type: ColString},
	}
	w := NewColumnarTableWriter(schema)
	w.SetBloomFPP(0.001)

	// RowGroup 1: id in {10, 20, 100} -> ZoneMap [10, 100] overlaps 50, pruned by SplitBlockBloomFilter
	if err := w.WriteRowGroup(ColumnarRowGroupBatch{
		NumRows:     3,
		Int64Cols:   map[string][]int64{"id": {10, 20, 100}},
		StringCols:  map[string][]string{"symbol": {"AAPL", "MSFT", "GOOG"}, "payload": {"blob-a1", "blob-a2", "blob-a3"}},
		Float64Cols: map[string][]float64{"price": {180.5, 415.0, 172.25}},
	}); err != nil {
		return rep, fmt.Errorf("write row group 1: %w", err)
	}

	// RowGroup 2: id in {40, 50, 60} -> ZoneMap [40, 60] & Bloom contain 50 -> scanned!
	if err := w.WriteRowGroup(ColumnarRowGroupBatch{
		NumRows:     3,
		Int64Cols:   map[string][]int64{"id": {40, 50, 60}},
		StringCols:  map[string][]string{"symbol": {"AMZN", "NVDA", "TSLA"}, "payload": {"blob-b1", "blob-b2", "blob-b3"}},
		Float64Cols: map[string][]float64{"price": {195.0, 132.75, 240.0}},
	}); err != nil {
		return rep, fmt.Errorf("write row group 2: %w", err)
	}

	raw, err := w.Bytes()
	if err != nil {
		return rep, fmt.Errorf("writer bytes: %w", err)
	}

	scanner, err := NewColumnarTableScanner(raw)
	if err != nil {
		return rep, fmt.Errorf("new scanner: %w", err)
	}

	// Scan 1: Bloom + projection pushdown (id = 50, projecting id and price, skipping payload)
	resBloom, err := scanner.Scan(ColumnarScanOptions{
		ProjectedColumns: []string{"id", "price"},
		Predicates: []ColumnPredicate{
			EqInt64("id", 50),
			RangeInt64("id", 30, 80),
		},
	})
	if err != nil {
		return rep, fmt.Errorf("bloom scan: %w", err)
	}
	if resBloom.Stats.TotalRowGroups != 2 || resBloom.Stats.BloomPruned != 1 || resBloom.Stats.RowGroupsScanned != 1 {
		return rep, fmt.Errorf("unexpected bloom scan stats: %+v", resBloom.Stats)
	}
	if len(resBloom.Rows) != 1 || resBloom.Rows[0]["id"] != int64(50) || resBloom.Rows[0]["price"] != float64(132.75) {
		return rep, fmt.Errorf("unexpected bloom scan rows: %+v", resBloom.Rows)
	}
	if _, hasPayload := resBloom.Rows[0]["payload"]; hasPayload {
		return rep, fmt.Errorf("unprojected payload column materialized in row: %+v", resBloom.Rows[0])
	}

	// Scan 2: ZoneMap pruning check (id BETWEEN 45 AND 65 prunes RG1 only if RG1 max < 45; check id BETWEEN 800 AND 900 -> both ZoneMap pruned!)
	resZone, err := scanner.Scan(ColumnarScanOptions{
		ProjectedColumns: []string{"id"},
		Predicates:       []ColumnPredicate{RangeInt64("id", 800, 900)},
	})
	if err != nil {
		return rep, fmt.Errorf("zonemap scan: %w", err)
	}
	if resZone.Stats.ZoneMapPruned != 2 || len(resZone.Rows) != 0 {
		return rep, fmt.Errorf("expected 2 ZoneMap-pruned row groups, got %+v", resZone.Stats)
	}

	rep.TotalRowGroups = resBloom.Stats.TotalRowGroups
	rep.RowGroupsScanned = resBloom.Stats.RowGroupsScanned
	rep.ZoneMapPruned = resZone.Stats.ZoneMapPruned
	rep.BloomPruned = resBloom.Stats.BloomPruned
	rep.MatchedRows = len(resBloom.Rows)
	rep.BytesRead = resBloom.Stats.BytesRead
	rep.BytesSkipped = resBloom.Stats.BytesSkipped
	rep.OK = true
	return rep, nil
}
