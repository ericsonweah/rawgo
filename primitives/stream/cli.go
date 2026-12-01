package stream

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"
)

// RunCLI executes the standalone zero-dependency Stream commit-log inspection, self-test, and benchmark CLI.
// Exit codes: 0 = success, 1 = runtime failure, 2 = invalid CLI usage.
func RunCLI(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if ctx == nil {
		ctx = context.Background()
	}
	if len(args) == 0 {
		printStreamCLIUsage(stderr)
		return 2
	}
	switch strings.TrimSpace(args[0]) {
	case "-h", "--help", "help":
		printStreamCLIUsage(stdout)
		return 0
	case "inspect":
		return runStreamCLIInspect(ctx, args[1:], stdout, stderr)
	case "self-test":
		return runStreamCLISelfTest(ctx, args[1:], stdout, stderr)
	case "bench-wal":
		return runStreamCLIBenchWAL(ctx, args[1:], stdout, stderr)
	default:
		fmt.Fprintf(stderr, "rawgo-stream: unknown subcommand %q\n\n", args[0])
		printStreamCLIUsage(stderr)
		return 2
	}
}

func printStreamCLIUsage(w io.Writer) {
	fmt.Fprintln(w, "Usage: rawgo-stream <subcommand> [flags]")
	fmt.Fprintln(w, "")
	fmt.Fprintln(w, "Subcommands:")
	fmt.Fprintln(w, "  inspect    Inspect a durable stream.wal & snapshot.json directory read-only")
	fmt.Fprintln(w, "  self-test  Verify durable binary WAL group-commit, transactions & consumer groups")
	fmt.Fprintln(w, "  bench-wal  Measure concurrent durable Publish group-commit throughput")
}

func emitStreamCLI(w io.Writer, asJSON bool, payload any, human string) error {
	if asJSON {
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(payload)
	}
	_, err := fmt.Fprintln(w, human)
	return err
}

func runStreamCLIInspect(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if err := ctx.Err(); err != nil {
		fmt.Fprintf(stderr, "rawgo-stream inspect: %v\n", err)
		return 1
	}
	fs := flag.NewFlagSet("inspect", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dir := fs.String("dir", "", "Path to durable stream directory")
	asJSON := fs.Bool("json", false, "Emit structured JSON output")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if strings.TrimSpace(*dir) == "" {
		fmt.Fprintln(stderr, "rawgo-stream inspect: --dir is required")
		return 2
	}
	insp, err := InspectStreamDir(*dir)
	if err != nil {
		fmt.Fprintf(stderr, "rawgo-stream inspect: %v\n", err)
		return 1
	}
	human := fmt.Sprintf("dir=%s topics=%d groups=%d producers=%d wal_bytes=%d syncs=%d group_commits=%d",
		insp.Dir, len(insp.Topics), len(insp.ConsumerGroups), insp.ProducerCount,
		insp.Stats.FileBytes, insp.Stats.SyncsTotal, insp.Stats.GroupCommitsTotal)
	if err := emitStreamCLI(stdout, *asJSON, insp, human); err != nil {
		fmt.Fprintf(stderr, "rawgo-stream inspect: %v\n", err)
		return 1
	}
	return 0
}

func runStreamCLISelfTest(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("self-test", flag.ContinueOnError)
	fs.SetOutput(stderr)
	asJSON := fs.Bool("json", false, "Emit structured JSON output")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if err := ctx.Err(); err != nil {
		fmt.Fprintf(stderr, "rawgo-stream self-test: %v\n", err)
		return 1
	}

	tmpDir, err := os.MkdirTemp("", "rawgo-stream-cli-selftest-*")
	if err != nil {
		fmt.Fprintf(stderr, "rawgo-stream self-test: %v\n", err)
		return 1
	}
	defer os.RemoveAll(tmpDir)

	b, err := OpenBroker(BrokerOptions{
		DataDir:           tmpDir,
		SyncPolicy:        SyncGroupCommit,
		DefaultPartitions: 2,
	})
	if err != nil {
		fmt.Fprintf(stderr, "rawgo-stream self-test: %v\n", err)
		return 1
	}

	const producers = 16
	var wg sync.WaitGroup
	errCh := make(chan error, producers)
	for i := 0; i < producers; i++ {
		i := i
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, pErr := b.PublishContext(ctx, PublishRequest{
				Topic:          "events.orders",
				Key:            fmt.Sprintf("ord-%d", i),
				Value:          []byte(fmt.Sprintf(`{"order":%d}`, i)),
				ProducerID:     fmt.Sprintf("p-%d", i),
				ProducerEpoch:  1,
				SequenceNumber: 1,
			})
			errCh <- pErr
		}()
	}
	wg.Wait()
	close(errCh)
	for pErr := range errCh {
		if pErr != nil {
			_ = b.Close()
			fmt.Fprintf(stderr, "rawgo-stream self-test publish: %v\n", pErr)
			return 1
		}
	}
	st := b.Stats()
	if err := b.Close(); err != nil {
		fmt.Fprintf(stderr, "rawgo-stream self-test close: %v\n", err)
		return 1
	}

	insp, err := InspectStreamDir(tmpDir)
	if err != nil || len(insp.Topics) != 1 || insp.Topics[0].RetainedRecords != producers {
		fmt.Fprintf(stderr, "rawgo-stream self-test inspect mismatch: insp=%+v err=%v\n", insp, err)
		return 1
	}

	report := map[string]any{
		"status":           "ok",
		"published_total":  st.PublishedTotal,
		"syncs_total":      st.WAL.SyncsTotal,
		"group_commits":    st.WAL.GroupCommitsTotal,
		"retained_records": insp.Topics[0].RetainedRecords,
	}
	human := fmt.Sprintf("PASS published=%d retained=%d syncs=%d group_commits=%d",
		st.PublishedTotal, insp.Topics[0].RetainedRecords, st.WAL.SyncsTotal, st.WAL.GroupCommitsTotal)
	if err := emitStreamCLI(stdout, *asJSON, report, human); err != nil {
		fmt.Fprintf(stderr, "rawgo-stream self-test: %v\n", err)
		return 1
	}
	return 0
}

func runStreamCLIBenchWAL(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("bench-wal", flag.ContinueOnError)
	fs.SetOutput(stderr)
	records := fs.Int("records", 512, "Total durable records to publish")
	conc := fs.Int("concurrency", 16, "Concurrent producer goroutines")
	asJSON := fs.Bool("json", false, "Emit structured JSON output")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *records <= 0 || *conc <= 0 {
		fmt.Fprintln(stderr, "rawgo-stream bench-wal: --records and --concurrency must be > 0")
		return 2
	}

	tmpDir, err := os.MkdirTemp("", "rawgo-stream-bench-wal-*")
	if err != nil {
		fmt.Fprintf(stderr, "rawgo-stream bench-wal: %v\n", err)
		return 1
	}
	defer os.RemoveAll(tmpDir)

	b, err := OpenBroker(BrokerOptions{
		DataDir:           tmpDir,
		SyncPolicy:        SyncGroupCommit,
		DefaultPartitions: 4,
	})
	if err != nil {
		fmt.Fprintf(stderr, "rawgo-stream bench-wal: %v\n", err)
		return 1
	}
	defer func() { _ = b.Close() }()

	workCh := make(chan int, *records)
	for i := 0; i < *records; i++ {
		workCh <- i
	}
	close(workCh)

	payload := []byte(`{"event":"payment.settled","amount":19900}`)
	start := time.Now()
	var wg sync.WaitGroup
	var firstErr error
	var errOnce sync.Once

	for w := 0; w < *conc; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for idx := range workCh {
				_, pErr := b.PublishContext(ctx, PublishRequest{
					Topic: "payments",
					Key:   fmt.Sprintf("k-%d", idx&15),
					Value: payload,
				})
				if pErr != nil {
					errOnce.Do(func() { firstErr = pErr })
					return
				}
			}
		}()
	}
	wg.Wait()
	elapsed := time.Since(start)
	if firstErr != nil {
		fmt.Fprintf(stderr, "rawgo-stream bench-wal: %v\n", firstErr)
		return 1
	}

	st := b.Stats()
	opsPerSec := float64(*records) / elapsed.Seconds()
	report := map[string]any{
		"records":                 *records,
		"concurrency":             *conc,
		"elapsed_ms":              float64(elapsed.Microseconds()) / 1000.0,
		"records_per_sec":         opsPerSec,
		"syncs_total":             st.WAL.SyncsTotal,
		"group_commits_total":     st.WAL.GroupCommitsTotal,
		"batched_publishes_total": st.WAL.BatchedPublishesTotal,
		"wal_bytes":               st.WAL.FileBytes,
	}
	human := fmt.Sprintf("records=%d concurrency=%d elapsed=%s rec/sec=%.1f syncs=%d group_commits=%d",
		*records, *conc, elapsed.Round(100*time.Microsecond), opsPerSec, st.WAL.SyncsTotal, st.WAL.GroupCommitsTotal)
	if err := emitStreamCLI(stdout, *asJSON, report, human); err != nil {
		fmt.Fprintf(stderr, "rawgo-stream bench-wal: %v\n", err)
		return 1
	}
	return 0
}
