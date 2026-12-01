package journal

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"
)

// JournalSelfTestReport captures the structured output of `rawgo-journal self-test`.
type JournalSelfTestReport struct {
	OK                       bool   `json:"ok"`
	DurableBatchSeq          uint64 `json:"durable_batch_seq"`
	AuditChainVerified       bool   `json:"audit_chain_verified"`
	TamperRejected           bool   `json:"tamper_rejected"`
	MerkleCheckpointRootHex  string `json:"merkle_checkpoint_root_hex"`
}

// RunCLI executes the standalone zero-dependency rawgo-journal CLI (0=ok, 1=failed, 2=usage).
func RunCLI(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		_, _ = fmt.Fprintf(stderr, "rawgo-journal: context cancelled: %v\n", err)
		return 1
	}
	if len(args) == 0 {
		printJournalCLIUsage(stderr)
		return 2
	}

	switch strings.TrimSpace(args[0]) {
	case "-h", "--help", "help":
		printJournalCLIUsage(stdout)
		return 0
	case "self-test":
		return runJournalSelfTestCLI(ctx, args[1:], stdout, stderr)
	case "verify":
		return runJournalVerifyCLI(args[1:], stdout, stderr)
	case "bench-batch":
		return runJournalBenchBatchCLI(ctx, args[1:], stdout, stderr)
	default:
		_, _ = fmt.Fprintf(stderr, "rawgo-journal: unknown subcommand %q\n", args[0])
		printJournalCLIUsage(stderr)
		return 2
	}
}

func printJournalCLIUsage(w io.Writer) {
	_, _ = fmt.Fprintln(w, "Usage: rawgo-journal <self-test|verify|bench-batch> [flags]")
	_, _ = fmt.Fprintln(w, "  self-test    [--json]                     Verify group-commit WAL, CRC32 segments & Ed25519 Merkle audit chain")
	_, _ = fmt.Fprintln(w, "  verify       --dir <path> [--json]        Verify a durable journal directory")
	_, _ = fmt.Fprintln(w, "  bench-batch  [--records 400] [--json]     Benchmark concurrent DurabilitySyncBatch group-commit throughput")
}

func runJournalSelfTestCLI(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("self-test", flag.ContinueOnError)
	fs.SetOutput(stderr)
	asJSON := fs.Bool("json", false, "Emit structured JSON output")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	tmpDir, err := os.MkdirTemp("", "rawgo-journal-selftest-*")
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "rawgo-journal self-test: %v\n", err)
		return 1
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	j, err := Open(tmpDir, Options{
		DurabilityPolicy:  DurabilitySyncBatch,
		BatchSyncMaxDelay: time.Millisecond,
	})
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "rawgo-journal self-test Open: %v\n", err)
		return 1
	}
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			_, _ = j.Append(ctx, Entry{
				Kind:    "wal.group_commit",
				Key:     []byte(fmt.Sprintf("k-%d", id)),
				Payload: []byte(`{"status":"committed"}`),
			})
		}(g)
	}
	wg.Wait()
	wm := j.Watermarks()
	_ = j.Close()

	if _, vErr := Verify(tmpDir); vErr != nil {
		_, _ = fmt.Fprintf(stderr, "rawgo-journal self-test Verify: %v\n", vErr)
		return 1
	}

	now := time.Now().UTC()
	e1 := AppendChainedAuditEntry(nil, "ev-1", "t-1", "ops", "wal.seal", "seg:1", "allow", []byte("p1"), now)
	e2 := AppendChainedAuditEntry(&e1, "ev-2", "t-1", "ops", "wal.checkpoint", "seg:1", "allow", []byte("p2"), now.Add(time.Second))
	chain := []ChainedAuditEntry{e1, e2}
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	cp, err := SignAuditCheckpointEd25519("t-1", chain, "k-1", priv, now.Add(2*time.Second))
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "rawgo-journal self-test SignAuditCheckpoint: %v\n", err)
		return 1
	}
	chainOK := VerifyAuditCheckpointEd25519(cp, chain, pub) == nil
	tampered := []ChainedAuditEntry{e1, e2}
	tampered[0].Outcome = "forged"
	tamperBlocked := errors.Is(VerifyAuditCheckpointEd25519(cp, tampered, pub), ErrAuditChainTampered)

	ok := wm.DurableSeq == 8 && chainOK && tamperBlocked
	rep := JournalSelfTestReport{
		OK:                      ok,
		DurableBatchSeq:         wm.DurableSeq,
		AuditChainVerified:      chainOK,
		TamperRejected:          tamperBlocked,
		MerkleCheckpointRootHex: cp.MerkleRootHex,
	}
	if *asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(rep)
	} else {
		_, _ = fmt.Fprintf(stdout, "rawgo-journal self-test: ok=%v durable_seq=%d audit_chain=%v\n",
			rep.OK, rep.DurableBatchSeq, rep.AuditChainVerified)
	}
	if !ok {
		return 1
	}
	return 0
}

func runJournalVerifyCLI(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("verify", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dir := fs.String("dir", "", "Journal directory to verify")
	asJSON := fs.Bool("json", false, "Emit structured JSON output")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if strings.TrimSpace(*dir) == "" {
		_, _ = fmt.Fprintln(stderr, "rawgo-journal verify: --dir is required")
		return 2
	}
	rep, err := Verify(*dir)
	if *asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(rep)
	} else {
		_, _ = fmt.Fprintf(stdout, "rawgo-journal verify: err=%v\n", err)
	}
	if err != nil {
		return 1
	}
	return 0
}

func runJournalBenchBatchCLI(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("bench-batch", flag.ContinueOnError)
	fs.SetOutput(stderr)
	records := fs.Int("records", 400, "Total records to append across concurrent group-commit writers")
	asJSON := fs.Bool("json", false, "Emit structured JSON output")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *records <= 0 {
		*records = 400
	}

	tmpDir, err := os.MkdirTemp("", "rawgo-journal-bench-*")
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "rawgo-journal bench-batch: %v\n", err)
		return 1
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	j, err := Open(tmpDir, Options{
		DurabilityPolicy:    DurabilitySyncBatch,
		BatchSyncMaxDelay:   time.Millisecond,
		BatchSyncMaxRecords: 32,
	})
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "rawgo-journal bench-batch Open: %v\n", err)
		return 1
	}

	started := time.Now()
	workers := 8
	perWorker := (*records + workers - 1) / workers
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < perWorker; i++ {
				_, _ = j.AppendBytes(ctx, []byte("group-commit-wal-record-payload-64b-0123456789abcdef"))
			}
		}()
	}
	wg.Wait()
	elapsed := time.Since(started)
	wm := j.Watermarks()
	_ = j.Close()

	opsPerSec := float64(wm.DurableSeq) / elapsed.Seconds()
	out := map[string]any{
		"ok":          true,
		"durable_seq": wm.DurableSeq,
		"elapsed_ms":  elapsed.Milliseconds(),
		"ops_per_sec": opsPerSec,
	}
	if *asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(out)
		return 0
	}
	_, _ = fmt.Fprintf(stdout, "rawgo-journal bench-batch: durable_seq=%d elapsed=%s ops_per_sec=%.0f\n",
		wm.DurableSeq, elapsed, opsPerSec)
	return 0
}
