package queue

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"
)

// QueueSelfTestReport captures the structured output of `rawgo-queue self-test`.
type QueueSelfTestReport struct {
	OK                       bool `json:"ok"`
	CompletedJobs            int  `json:"completed_jobs"`
	BackpressureRejected     bool `json:"backpressure_rejected"`
	IdempotencyConflictCaught bool `json:"idempotency_conflict_caught"`
	DistributedFencingBlocked bool `json:"distributed_fencing_blocked"`
}

// RunCLI executes the standalone zero-dependency rawgo-queue CLI (0=ok, 1=failed, 2=usage).
func RunCLI(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		_, _ = fmt.Fprintf(stderr, "rawgo-queue: context cancelled: %v\n", err)
		return 1
	}
	if len(args) == 0 {
		printQueueCLIUsage(stderr)
		return 2
	}

	switch strings.TrimSpace(args[0]) {
	case "-h", "--help", "help":
		printQueueCLIUsage(stdout)
		return 0
	case "self-test":
		return runQueueSelfTestCLI(ctx, args[1:], stdout, stderr)
	case "bench-enqueue":
		return runQueueBenchCLI(ctx, args[1:], stdout, stderr)
	default:
		_, _ = fmt.Fprintf(stderr, "rawgo-queue: unknown subcommand %q\n", args[0])
		printQueueCLIUsage(stderr)
		return 2
	}
}

func printQueueCLIUsage(w io.Writer) {
	_, _ = fmt.Fprintln(w, "Usage: rawgo-queue <self-test|bench-enqueue> [flags]")
	_, _ = fmt.Fprintln(w, "  self-test      [--json]                Verify bounded admission, idempotency, WAL & distributed lease fencing")
	_, _ = fmt.Fprintln(w, "  bench-enqueue  [--jobs 1000] [--json]  Benchmark priority job submission and worker execution throughput")
}

func runQueueSelfTestCLI(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("self-test", flag.ContinueOnError)
	fs.SetOutput(stderr)
	asJSON := fs.Bool("json", false, "Emit structured JSON output")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	tmpDir, err := os.MkdirTemp("", "rawgo-queue-selftest-*")
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "rawgo-queue self-test: %v\n", err)
		return 1
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	q, err := New(Options{
		StoragePath:  filepath.Join(tmpDir, "queue.wal"),
		MaxPending:   2,
		PollInterval: 5 * time.Millisecond,
	})
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "rawgo-queue self-test New: %v\n", err)
		return 1
	}

	var ran atomic.Int32
	doneCh := make(chan struct{}, 4)
	q.Register("invoice.send", func(_ context.Context, _ Job) error {
		ran.Add(1)
		doneCh <- struct{}{}
		return nil
	})

	_, err1 := q.Enqueue(ctx, Job{Type: "invoice.send", IdempotencyKey: "idem-1", Payload: map[string]string{"inv": "100"}})
	_, errConflict := q.Enqueue(ctx, Job{Type: "invoice.send", IdempotencyKey: "idem-1", Payload: map[string]string{"inv": "999"}})
	idemCaught := errors.Is(errConflict, ErrIdempotencyConflict)

	_, err2 := q.Enqueue(ctx, Job{Type: "invoice.send", IdempotencyKey: "idem-2", Payload: map[string]string{"inv": "101"}})
	_, errCap := q.Enqueue(ctx, Job{Type: "invoice.send"})
	capBlocked := errors.Is(errCap, ErrQueueCapacityExceeded)
	if err1 != nil || err2 != nil {
		_ = q.Shutdown(ctx)
		_, _ = fmt.Fprintf(stderr, "rawgo-queue self-test enqueue failed: %v / %v\n", err1, err2)
		return 1
	}

	q.StartWorkers(ctx, 2)
	for i := 0; i < 2; i++ {
		select {
		case <-doneCh:
		case <-time.After(2 * time.Second):
			_ = q.Shutdown(ctx)
			_, _ = fmt.Fprintln(stderr, "rawgo-queue self-test timed out waiting for workers")
			return 1
		}
	}
	_ = q.Shutdown(ctx)

	// Verify pull-based lease epoch fencing rejects stale worker receipts after lease takeover.
	qLease, err := New(Options{LeaseDuration: 15 * time.Millisecond})
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "rawgo-queue self-test lease queue: %v\n", err)
		return 1
	}
	qLease.Register("reconcile", func(_ context.Context, _ Job) error { return nil })
	_, _ = qLease.Enqueue(ctx, Job{Type: "reconcile", MaxAttempts: 3})
	res1, ok1, _ := qLease.Reserve(ctx)
	time.Sleep(25 * time.Millisecond) // allow lease 1 to expire so worker 2 claims epoch 2
	res2, ok2, _ := qLease.Reserve(ctx)
	_, staleAckErr := qLease.Ack(ctx, res1.Receipt)
	_, freshAckErr := qLease.Ack(ctx, res2.Receipt)
	_ = qLease.Shutdown(ctx)
	fencingOK := ok1 && ok2 && errors.Is(staleAckErr, ErrLeaseLost) && freshAckErr == nil

	ok := int(ran.Load()) == 2 && capBlocked && idemCaught && fencingOK
	rep := QueueSelfTestReport{
		OK:                        ok,
		CompletedJobs:             int(ran.Load()),
		BackpressureRejected:      capBlocked,
		IdempotencyConflictCaught: idemCaught,
		DistributedFencingBlocked: fencingOK,
	}
	if *asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(rep)
	} else {
		_, _ = fmt.Fprintf(stdout, "rawgo-queue self-test: ok=%v completed=%d fencing=%v\n",
			rep.OK, rep.CompletedJobs, rep.DistributedFencingBlocked)
	}
	if !ok {
		return 1
	}
	return 0
}

func runQueueBenchCLI(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("bench-enqueue", flag.ContinueOnError)
	fs.SetOutput(stderr)
	jobs := fs.Int("jobs", 1000, "Number of in-memory jobs to enqueue and execute")
	asJSON := fs.Bool("json", false, "Emit structured JSON output")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *jobs <= 0 {
		*jobs = 1000
	}

	q, err := New(Options{
		MaxPending:   *jobs + 64,
		PollInterval: time.Millisecond,
	})
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "rawgo-queue bench-enqueue: %v\n", err)
		return 1
	}
	var completed atomic.Int64
	allDone := make(chan struct{})
	target := int64(*jobs)
	q.Register("bench.noop", func(_ context.Context, _ Job) error {
		if completed.Add(1) == target {
			close(allDone)
		}
		return nil
	})
	q.StartWorkers(ctx, 8)
	started := time.Now()
	for i := 0; i < *jobs; i++ {
		if _, err := q.Enqueue(ctx, Job{Type: "bench.noop", Priority: i % 3}); err != nil {
			_ = q.Shutdown(ctx)
			_, _ = fmt.Fprintf(stderr, "rawgo-queue bench-enqueue failed at %d: %v\n", i, err)
			return 1
		}
	}
	select {
	case <-allDone:
	case <-ctx.Done():
	case <-time.After(10 * time.Second):
	}
	elapsed := time.Since(started)
	_ = q.Shutdown(ctx)

	jobsPerSec := float64(completed.Load()) / elapsed.Seconds()
	out := map[string]any{
		"ok":           completed.Load() == target,
		"completed":    completed.Load(),
		"elapsed_ms":   elapsed.Milliseconds(),
		"jobs_per_sec": jobsPerSec,
	}
	if *asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(out)
		return 0
	}
	_, _ = fmt.Fprintf(stdout, "rawgo-queue bench-enqueue: completed=%d elapsed=%s jobs_per_sec=%.0f\n",
		completed.Load(), elapsed, jobsPerSec)
	return 0
}
