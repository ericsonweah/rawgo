package observe

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"strings"
	"time"
)

// RunCLI executes the standalone zero-dependency rawgo-observe diagnostic and profiling CLI.
// Exit codes: 0 = success, 1 = runtime/verification failure, 2 = invalid CLI usage.
func RunCLI(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if ctx == nil {
		ctx = context.Background()
	}
	if len(args) == 0 {
		printObserveCLIUsage(stderr)
		return 2
	}
	switch strings.TrimSpace(args[0]) {
	case "-h", "--help", "help":
		printObserveCLIUsage(stdout)
		return 0
	case "self-test":
		return runObserveSelfTest(ctx, args[1:], stdout, stderr)
	case "profile":
		return runObserveProfileCLI(args[1:], stdout, stderr)
	default:
		_, _ = fmt.Fprintf(stderr, "rawgo-observe: unknown subcommand %q\n\n", args[0])
		printObserveCLIUsage(stderr)
		return 2
	}
}

func printObserveCLIUsage(w io.Writer) {
	_, _ = fmt.Fprintln(w, "Usage: rawgo-observe <self-test|profile> [flags]")
}

func runObserveSelfTest(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("self-test", flag.ContinueOnError)
	fs.SetOutput(stderr)
	asJSON := fs.Bool("json", false, "Emit structured JSON output")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if err := ctx.Err(); err != nil {
		return 1
	}

	reg := NewBoundedMetricsRegistry(MetricsOptions{MaxSeries: 64})
	hist := reg.Histogram("http_duration_ms")
	for _, v := range []float64{1.2, 4.8, 12.5, 45.0, 120.0} {
		hist.Observe(v)
	}
	snap := hist.Snapshot()
	if snap.Count != 5 || snap.Max != 120.0 {
		_, _ = fmt.Fprintf(stderr, "rawgo-observe self-test: unexpected histogram snapshot: %+v\n", snap)
		return 1
	}

	prof := CaptureLiveRuntimeProfile("goroutine", 0, 5)
	report := map[string]any{
		"status":          "ok",
		"histogram_count": snap.Count,
		"histogram_p95":   snap.P95,
		"goroutines":      prof.NumGoroutine,
		"flame_bars":      len(prof.Frames),
	}
	if *asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(report)
		return 0
	}
	_, _ = fmt.Fprintf(stdout, "rawgo-observe self-test PASS (count=%d p95=%.1fms bars=%d)\n",
		snap.Count, snap.P95, len(prof.Frames))
	return 0
}

func runObserveProfileCLI(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("profile", flag.ContinueOnError)
	fs.SetOutput(stderr)
	focus := fs.String("focus", "goroutine", "Profile focus: goroutine, heap, or cpu")
	window := fs.Duration("window", 20*time.Millisecond, "CPU sample window")
	asJSON := fs.Bool("json", false, "Emit structured JSON output")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	snap := CaptureLiveRuntimeProfile(*focus, *window, 6)
	if *asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(snap)
		return 0
	}
	_, _ = fmt.Fprintf(stdout, "focus=%s goroutines=%d heap_bytes=%d samples=%d top=%s\n",
		snap.Focus, snap.NumGoroutine, snap.HeapAllocBytes, snap.TotalSamples, snap.TopHotSymbol)
	return 0
}
