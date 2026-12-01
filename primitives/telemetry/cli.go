package telemetry

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"strings"
	"time"
)

// RunCLI executes the standalone zero-dependency rawgo-telemetry verification CLI.
func RunCLI(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if ctx == nil {
		ctx = context.Background()
	}
	if len(args) == 0 {
		printTelemetryCLIUsage(stderr)
		return 2
	}
	switch strings.TrimSpace(args[0]) {
	case "-h", "--help", "help":
		printTelemetryCLIUsage(stdout)
		return 0
	case "self-test":
		return runTelemetrySelfTest(ctx, args[1:], stdout, stderr)
	default:
		_, _ = fmt.Fprintf(stderr, "rawgo-telemetry: unknown subcommand %q\n\n", args[0])
		printTelemetryCLIUsage(stderr)
		return 2
	}
}

func printTelemetryCLIUsage(w io.Writer) {
	_, _ = fmt.Fprintln(w, "Usage: rawgo-telemetry <self-test> [flags]")
}

func runTelemetrySelfTest(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("self-test", flag.ContinueOnError)
	fs.SetOutput(stderr)
	asJSON := fs.Bool("json", false, "Emit structured JSON output")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if err := ctx.Err(); err != nil {
		return 1
	}

	tr := NewTracer(TracerConfig{
		ServiceName: "rawgo-telemetry-cli",
		NodeID:      "cli-node",
		MaxSpans:    32,
		TailSampling: TailSamplingConfig{
			Enabled:            true,
			BaseSampleRate:     0.0,
			AlwaysSampleErrors: true,
			SlowThreshold:      50 * time.Millisecond,
		},
	})
	// Normal span should be dropped by 0% base rate; error span must be retained!
	_, s1 := tr.Start(ctx, "healthy.op")
	s1.SetStatus(StatusOK, "")
	s1.End()

	_, s2 := tr.Start(ctx, "failing.op")
	s2.SetStatus(StatusError, "boom")
	s2.End()

	stats := tr.Stats()
	if stats.StoredSpans != 1 || stats.TailDroppedSpans != 1 {
		_, _ = fmt.Fprintf(stderr, "rawgo-telemetry self-test: unexpected stats %+v\n", stats)
		return 1
	}
	pb, err := MarshalOTLPTracesProtobuf(tr.AllSpans())
	if err != nil || len(pb) == 0 {
		_, _ = fmt.Fprintf(stderr, "rawgo-telemetry self-test: OTLP protobuf marshal failed: %v\n", err)
		return 1
	}

	report := map[string]any{
		"status":             "ok",
		"stored_spans":       stats.StoredSpans,
		"tail_dropped_spans": stats.TailDroppedSpans,
		"otlp_proto_bytes":   len(pb),
	}
	if *asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(report)
		return 0
	}
	_, _ = fmt.Fprintf(stdout, "rawgo-telemetry self-test PASS (stored=%d tail_dropped=%d otlp_bytes=%d)\n",
		stats.StoredSpans, stats.TailDroppedSpans, len(pb))
	return 0
}
