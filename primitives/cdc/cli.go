package cdc

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
)

type cliSelfTestReport struct {
	OK                   bool   `json:"ok"`
	Primitive            string `json:"primitive"`
	Version              string `json:"version"`
	StreamedChunks       int    `json:"streamed_chunks"`
	SnapshotConvergedRows int   `json:"snapshot_converged_rows"`
	ProjectedSchemaVer   uint64 `json:"projected_schema_ver"`
	OutboxDelivered      int    `json:"outbox_delivered"`
	OutboxCompacted      int    `json:"outbox_compacted"`
	Error                string `json:"error,omitempty"`
}

// RunCLI executes the standalone rawgo-cdc CLI without booting any web runtime.
// Exit codes: 0 = success, 1 = runtime/self-test failure, 2 = invalid CLI arguments.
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
		fmt.Fprintf(stderr, "rawgo-cdc: %v\n", err)
		return 1
	}

	if len(args) == 0 {
		printCDCUsage(stderr)
		return 2
	}

	switch args[0] {
	case "help", "-h", "--help":
		printCDCUsage(stdout)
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
				"primitive": "cdc",
				"version":   Version,
			})
		} else {
			fmt.Fprintf(stdout, "rawgo-cdc %s\n", Version)
		}
		return 0
	case "self-test":
		fs := flag.NewFlagSet("self-test", flag.ContinueOnError)
		fs.SetOutput(stderr)
		asJSON := fs.Bool("json", false, "emit structured JSON report")
		if err := fs.Parse(args[1:]); err != nil {
			return 2
		}
		rep, err := runCDCSelfTest(ctx)
		if err != nil {
			rep.OK = false
			rep.Error = err.Error()
			if *asJSON {
				_ = json.NewEncoder(stdout).Encode(rep)
			} else {
				fmt.Fprintf(stderr, "rawgo-cdc self-test failed: %v\n", err)
			}
			return 1
		}
		if *asJSON {
			_ = json.NewEncoder(stdout).Encode(rep)
		} else {
			fmt.Fprintf(stdout, "rawgo-cdc %s self-test ok (chunks=%d rows=%d schema=v%d outbox=%d)\n",
				rep.Version, rep.StreamedChunks, rep.SnapshotConvergedRows, rep.ProjectedSchemaVer, rep.OutboxDelivered)
		}
		return 0
	default:
		fmt.Fprintf(stderr, "rawgo-cdc: unknown subcommand %q\n", args[0])
		printCDCUsage(stderr)
		return 2
	}
}

func printCDCUsage(w io.Writer) {
	fmt.Fprintln(w, "Usage: rawgo-cdc <command> [flags]")
	fmt.Fprintln(w, "Commands:")
	fmt.Fprintln(w, "  self-test [--json]   Verify FastCDC SplitReader, Watermark snapshot/catchup, SchemaEvolution, and Outbox")
	fmt.Fprintln(w, "  version   [--json]   Print module semantic version")
	fmt.Fprintln(w, "  help                 Show this help text")
}

func runCDCSelfTest(ctx context.Context) (cliSelfTestReport, error) {
	rep := cliSelfTestReport{
		Primitive: "cdc",
		Version:   Version,
	}
	if err := ctx.Err(); err != nil {
		return rep, err
	}

	// 1. FastCDC SplitReader parity & reconstruction
	chunker, err := NewChunker(Config{MinSize: 64, AvgSize: 256, MaxSize: 1024})
	if err != nil {
		return rep, fmt.Errorf("new chunker: %w", err)
	}
	payload := bytes.Repeat([]byte("RawGo-FastCDC-Streaming-Gear-Rolling-Window-0123456789!"), 40)
	var rebuilt bytes.Buffer
	chunkCnt := 0
	if err := chunker.SplitReader(bytes.NewReader(payload), func(ch Chunk) error {
		chunkCnt++
		rebuilt.Write(ch.Data)
		return nil
	}); err != nil {
		return rep, fmt.Errorf("split reader: %w", err)
	}
	if !bytes.Equal(rebuilt.Bytes(), payload) || chunkCnt == 0 {
		return rep, fmt.Errorf("split reader reconstruction mismatch (chunks=%d)", chunkCnt)
	}
	rep.StreamedChunks = chunkCnt

	// 2. Watermark snapshot + log catchup over LiveMemoryTable
	src := NewLiveMemoryTable("accounts", 1)
	for i := 1; i <= 12; i++ {
		pk := fmt.Sprintf("acct-%03d", i)
		if _, err := src.Insert(pk, map[string]any{"id": pk, "balance": int64(i * 100)}); err != nil {
			return rep, fmt.Errorf("seed insert: %w", err)
		}
	}
	sink := NewMaterializedSink()
	pipe, err := NewIncrementalCDCPipeline(src, sink, 4, nil)
	if err != nil {
		return rep, fmt.Errorf("new pipeline: %w", err)
	}
	if _, err := pipe.RunCatchup(ctx); err != nil {
		return rep, fmt.Errorf("run catchup: %w", err)
	}
	_ = src.Upsert("acct-013", map[string]any{"id": "acct-013", "balance": int64(1300)})
	if _, err := pipe.PollLogTail(ctx); err != nil {
		return rep, fmt.Errorf("poll log tail: %w", err)
	}
	srcRows, srcDigest, _ := src.SnapshotClone()
	_, sinkDigest, _ := sink.SnapshotClone()
	if srcDigest != sinkDigest || len(srcRows) != 13 {
		return rep, fmt.Errorf("snapshot/log-tail digest mismatch (rows=%d)", len(srcRows))
	}
	rep.SnapshotConvergedRows = len(srcRows)

	// 3. SchemaEvolutionRegistry
	reg := NewSchemaEvolutionRegistry()
	if _, err := reg.RegisterTable("accounts", CompatFull, []ColumnDef{
		{Name: "id", Type: ColTypeString, PrimaryKey: true},
		{Name: "balance", Type: ColTypeInt64},
	}); err != nil {
		return rep, fmt.Errorf("register schema: %w", err)
	}
	if _, err := reg.AddColumn("accounts", ColumnDef{
		Name: "currency", Type: ColTypeString, HasDefault: true, DefaultValue: "USD",
	}); err != nil {
		return rep, fmt.Errorf("add column: %w", err)
	}
	v3, err := reg.RenameColumn("accounts", "balance", "amount_cents")
	if err != nil {
		return rep, fmt.Errorf("rename column: %w", err)
	}
	proj, err := reg.ProjectEvent(ChangeEvent{
		LSN:           1,
		Table:         "accounts",
		Op:            CDCOpInsert,
		PrimaryKey:    "acct-001",
		SchemaVersion: 1,
		After:         map[string]any{"id": "acct-001", "balance": int64(100)},
	}, v3.Version)
	if err != nil || proj.After["amount_cents"] != int64(100) || proj.After["currency"] != "USD" {
		return rep, fmt.Errorf("project event failed: proj=%+v err=%v", proj, err)
	}
	rep.ProjectedSchemaVer = proj.SchemaVersion

	// 4. TransactionalOutboxRouter + CompactBeforeLSN
	router := NewTransactionalOutboxRouter(OutboxRouterConfig{MaxDedupWindow: 64, MaxDeliveryAttempts: 2})
	delivered := 0
	for seq := uint64(1); seq <= 4; seq++ {
		res, err := router.Publish(ctx, OutboxEvent{
			EventID:     fmt.Sprintf("ev-%d", seq),
			ProducerID:  "p1",
			SequenceLSN: seq,
			EventType:   "account.updated",
		}, func(_ context.Context, _ OutboxEvent) error {
			delivered++
			return nil
		})
		if err != nil || res.DuplicateIgnored {
			return rep, fmt.Errorf("outbox publish %d: res=%+v err=%v", seq, res, err)
		}
	}
	compacted := router.CompactBeforeLSN(3)
	if delivered != 4 || compacted != 2 {
		return rep, fmt.Errorf("unexpected outbox stats: delivered=%d compacted=%d", delivered, compacted)
	}
	rep.OutboxDelivered = delivered
	rep.OutboxCompacted = compacted
	rep.OK = true
	return rep, nil
}
