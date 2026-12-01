package resilience

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"strings"
	"time"
)

// RunCLI executes the standalone zero-dependency rawgo-resilience verification and simulation CLI.
func RunCLI(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if ctx == nil {
		ctx = context.Background()
	}
	if len(args) == 0 {
		printResilienceCLIUsage(stderr)
		return 2
	}
	switch strings.TrimSpace(args[0]) {
	case "-h", "--help", "help":
		printResilienceCLIUsage(stdout)
		return 0
	case "self-test":
		return runResilienceSelfTest(ctx, args[1:], stdout, stderr)
	default:
		_, _ = fmt.Fprintf(stderr, "rawgo-resilience: unknown subcommand %q\n\n", args[0])
		printResilienceCLIUsage(stderr)
		return 2
	}
}

func printResilienceCLIUsage(w io.Writer) {
	_, _ = fmt.Fprintln(w, "Usage: rawgo-resilience <self-test> [flags]")
}

func runResilienceSelfTest(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("self-test", flag.ContinueOnError)
	fs.SetOutput(stderr)
	asJSON := fs.Bool("json", false, "Emit structured JSON output")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if err := ctx.Err(); err != nil {
		return 1
	}

	kl, err := NewKeyedRateLimiter(KeyedRateLimiterConfig{
		MaxKeys: 128,
		Template: RateLimiterConfig{
			Name:  "cli-limiter",
			Rate:  1000,
			Burst: 10,
		},
	})
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "rawgo-resilience self-test: %v\n", err)
		return 1
	}
	if !kl.Allow("tenant-a") || !kl.Allow("tenant-b") {
		_, _ = fmt.Fprintln(stderr, "rawgo-resilience self-test: expected initial tenant tokens allowed")
		return 1
	}

	qt := NewLatencyQuantileTracker(64, 0.95)
	for i := 1; i <= 20; i++ {
		qt.Record(time.Duration(i) * time.Millisecond)
	}
	val, err := ExecuteHedged(ctx, HedgedCallConfig{
		LatencyTracker: qt,
		HedgeDelay:     10 * time.Millisecond,
	}, func(_ context.Context, leg int) (string, error) {
		return fmt.Sprintf("leg-%d", leg), nil
	})
	if err != nil || val == "" {
		_, _ = fmt.Fprintf(stderr, "rawgo-resilience self-test: hedged call failed: %v\n", err)
		return 1
	}

	snap := kl.Snapshot()
	report := map[string]any{
		"status":      "ok",
		"active_keys": snap.ActiveKeys,
		"hedged_leg":  val,
	}
	if *asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(report)
		return 0
	}
	_, _ = fmt.Fprintf(stdout, "rawgo-resilience self-test PASS (active_keys=%d hedged=%s)\n", snap.ActiveKeys, val)
	return 0
}
