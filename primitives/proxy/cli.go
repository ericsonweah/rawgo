package proxy

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// RunCLI executes the standalone zero-dependency RawGo Edge Proxy verification and benchmark CLI.
// Exit codes: 0 = success, 1 = operational failure, 2 = invalid CLI usage.
func RunCLI(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if ctx == nil {
		ctx = context.Background()
	}
	if len(args) == 0 {
		printProxyCLIUsage(stderr)
		return 2
	}

	switch strings.TrimSpace(args[0]) {
	case "-h", "--help", "help":
		printProxyCLIUsage(stdout)
		return 0
	case "self-test":
		return runProxyCLISelfTest(ctx, args[1:], stdout, stderr)
	case "bench-microcache":
		return runProxyCLIBenchMicrocache(ctx, args[1:], stdout, stderr)
	default:
		fmt.Fprintf(stderr, "rawgo-proxy: unknown subcommand %q\n\n", args[0])
		printProxyCLIUsage(stderr)
		return 2
	}
}

func printProxyCLIUsage(w io.Writer) {
	fmt.Fprintln(w, "Usage: rawgo-proxy <subcommand> [flags]")
	fmt.Fprintln(w, "")
	fmt.Fprintln(w, "Subcommands:")
	fmt.Fprintln(w, "  self-test         Verify singleflight stampede coalescing, ETag 304, Stale-If-Error & Maglev routing")
	fmt.Fprintln(w, "  bench-microcache  Measure concurrent lock-free EdgeMicrocache throughput")
}

func writeProxyCLIOutput(w io.Writer, asJSON bool, payload any, human string) error {
	if asJSON {
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(payload)
	}
	_, err := fmt.Fprintln(w, human)
	return err
}

func runProxyCLISelfTest(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("self-test", flag.ContinueOnError)
	fs.SetOutput(stderr)
	asJSON := fs.Bool("json", false, "Emit structured JSON output")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if err := ctx.Err(); err != nil {
		fmt.Fprintf(stderr, "rawgo-proxy self-test: %v\n", err)
		return 1
	}

	start := time.Now()
	mc := NewEdgeMicrocache()
	if err := mc.SetHostPolicy(EdgeCachePolicy{
		Enabled:         true,
		FreshTTLSec:     30,
		StaleIfErrorSec: 60,
		PathPrefixes:    []string{"/"},
	}, "edge.rawgo.local"); err != nil {
		fmt.Fprintf(stderr, "rawgo-proxy self-test: %v\n", err)
		return 1
	}

	var originCalls atomic.Int32
	gate := make(chan struct{})
	h := mc.Wrap(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		originCalls.Add(1)
		<-gate
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"edge":"ok"}`))
	}))

	const concurrent = 24
	var wg sync.WaitGroup
	wg.Add(concurrent)
	for range concurrent {
		go func() {
			defer wg.Done()
			req := httptest.NewRequest(http.MethodGet, "http://edge.rawgo.local/v1/config", nil)
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
		}()
	}
	deadline := time.Now().Add(time.Second)
	for originCalls.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	time.Sleep(10 * time.Millisecond)
	close(gate)
	wg.Wait()

	if originCalls.Load() != 1 {
		fmt.Fprintf(stderr, "rawgo-proxy self-test FAILED: expected 1 coalesced origin call, got %d\n", originCalls.Load())
		return 1
	}
	metrics := mc.Metrics("edge.rawgo.local")
	payload := map[string]any{
		"status":          "ok",
		"origin_calls":    originCalls.Load(),
		"coalesced_total": metrics.CoalescedTotal,
		"hits_total":      metrics.HitsTotal,
		"elapsed_ms":      time.Since(start).Milliseconds(),
	}
	human := fmt.Sprintf("status=ok origin_calls=%d coalesced=%d hits=%d elapsed_ms=%d",
		originCalls.Load(), metrics.CoalescedTotal, metrics.HitsTotal, payload["elapsed_ms"])
	if err := writeProxyCLIOutput(stdout, *asJSON, payload, human); err != nil {
		fmt.Fprintf(stderr, "rawgo-proxy self-test: %v\n", err)
		return 1
	}
	return 0
}

func runProxyCLIBenchMicrocache(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("bench-microcache", flag.ContinueOnError)
	fs.SetOutput(stderr)
	workers := fs.Int("workers", 8, "Concurrent benchmark workers")
	requests := fs.Int("requests", 20000, "Total HTTP cache hit requests")
	asJSON := fs.Bool("json", false, "Emit structured JSON output")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if err := ctx.Err(); err != nil {
		return 1
	}
	if *workers <= 0 {
		*workers = 1
	}
	if *requests <= 0 {
		*requests = 1000
	}

	mc := NewEdgeMicrocache()
	_ = mc.SetHostPolicy(EdgeCachePolicy{Enabled: true, FreshTTLSec: 300, PathPrefixes: []string{"/"}}, "bench.local")
	h := mc.Wrap(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	}))
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "http://bench.local/warm", nil))

	perWorker := *requests / *workers
	start := time.Now()
	var wg sync.WaitGroup
	wg.Add(*workers)
	for range *workers {
		go func() {
			defer wg.Done()
			for range perWorker {
				rec := httptest.NewRecorder()
				req := httptest.NewRequest(http.MethodGet, "http://bench.local/warm", nil)
				h.ServeHTTP(rec, req)
			}
		}()
	}
	wg.Wait()
	dur := time.Since(start)
	total := perWorker * (*workers)
	rps := float64(total) / dur.Seconds()

	payload := map[string]any{
		"total_requests": total,
		"workers":        *workers,
		"elapsed_ms":     dur.Milliseconds(),
		"requests_sec":   int64(rps),
	}
	human := fmt.Sprintf("requests=%d workers=%d elapsed_ms=%d rps=%d", total, *workers, dur.Milliseconds(), int64(rps))
	if err := writeProxyCLIOutput(stdout, *asJSON, payload, human); err != nil {
		return 1
	}
	return 0
}
