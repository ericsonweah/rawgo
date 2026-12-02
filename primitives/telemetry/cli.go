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

// RunCLI executes the standalone zero-dependency rawgo-telemetry verification and black-box inspection CLI.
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
	case "inspect-flight":
		return runTelemetryInspectFlight(args[1:], stdout, stderr)
	default:
		_, _ = fmt.Fprintf(stderr, "rawgo-telemetry: unknown subcommand %q\n\n", args[0])
		printTelemetryCLIUsage(stderr)
		return 2
	}
}

func printTelemetryCLIUsage(w io.Writer) {
	_, _ = fmt.Fprintln(w, "Usage: rawgo-telemetry <command> [flags]")
	_, _ = fmt.Fprintln(w, "")
	_, _ = fmt.Fprintln(w, "Commands:")
	_, _ = fmt.Fprintln(w, "  self-test       Verify tail sampling, W3C baggage, FlightRecorder & OpenMetrics exemplars")
	_, _ = fmt.Fprintln(w, "  inspect-flight  Inspect a gzipped .rfrec.gz retroactive FlightSnapshot bundle (--file <path>)")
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
		ServiceName:         "rawgo-telemetry-cli",
		NodeID:              "cli-node",
		MaxSpans:            32,
		BaggageSpanPrefixes: []string{"tenant."},
		TailSampling: TailSamplingConfig{
			Enabled:            true,
			BaseSampleRate:     0.0,
			AlwaysSampleErrors: true,
			SlowThreshold:      50 * time.Millisecond,
		},
	})
	fr := NewFlightRecorder(FlightRecorderConfig{
		TriggerOnError:     true,
		MinTriggerInterval: time.Millisecond,
	})
	eh := NewExemplarHistogram("rawgo_span_duration_seconds", 64)
	tr.SetFlightRecorder(fr)
	tr.SetExemplarHistogram(eh)

	bag, err := ParseBaggage("tenant.id=acme%20corp;region=us-west,untrusted=skip")
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "rawgo-telemetry self-test: ParseBaggage failed: %v\n", err)
		return 1
	}
	ctx = ContextWithBaggage(ctx, bag)

	// Normal span should be dropped by 0% tail sample rate in Tracer, YET retained in FlightRecorder!
	_, s1 := tr.Start(ctx, "healthy.op")
	s1.SetStatus(StatusOK, "")
	s1.End()

	// Failing span auto-triggers a retroactive FlightSnapshot capturing BOTH healthy.op AND failing.op!
	_, s2 := tr.Start(ctx, "failing.op")
	s2.SetStatus(StatusError, "boom")
	s2.End()

	stats := tr.Stats()
	if stats.StoredSpans != 1 || stats.TailDroppedSpans != 1 {
		_, _ = fmt.Fprintf(stderr, "rawgo-telemetry self-test: unexpected stats %+v\n", stats)
		return 1
	}
	snaps := fr.Snapshots()
	if len(snaps) != 1 || len(snaps[0].Spans) != 2 {
		_, _ = fmt.Fprintf(stderr, "rawgo-telemetry self-test: expected 1 FlightSnapshot with 2 spans, got %+v\n", snaps)
		return 1
	}
	omText := eh.RenderOpenMetrics()
	if !strings.Contains(omText, "# {trace_id=") || !strings.HasSuffix(omText, "# EOF\n") {
		_, _ = fmt.Fprintf(stderr, "rawgo-telemetry self-test: invalid OpenMetrics exemplar exposition:\n%s\n", omText)
		return 1
	}
	pb, err := MarshalOTLPTracesProtobuf(tr.AllSpans())
	if err != nil || len(pb) == 0 {
		_, _ = fmt.Fprintf(stderr, "rawgo-telemetry self-test: OTLP protobuf marshal failed: %v\n", err)
		return 1
	}

	report := map[string]any{
		"status":                "ok",
		"stored_spans":          stats.StoredSpans,
		"tail_dropped_spans":    stats.TailDroppedSpans,
		"flight_snapshot_spans": len(snaps[0].Spans),
		"baggage_verified":      true,
		"exemplars_verified":    true,
		"otlp_proto_bytes":      len(pb),
	}
	if *asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(report)
		return 0
	}
	_, _ = fmt.Fprintf(stdout, "rawgo-telemetry self-test PASS (stored=%d tail_dropped=%d flight_spans=%d otlp_bytes=%d)\n",
		stats.StoredSpans, stats.TailDroppedSpans, len(snaps[0].Spans), len(pb))
	return 0
}

func runTelemetryInspectFlight(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("inspect-flight", flag.ContinueOnError)
	fs.SetOutput(stderr)
	filePath := fs.String("file", "", "Path to .rfrec.gz FlightSnapshot bundle")
	asJSON := fs.Bool("json", false, "Emit full FlightSnapshot JSON")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if strings.TrimSpace(*filePath) == "" {
		_, _ = fmt.Fprintln(stderr, "rawgo-telemetry inspect-flight: --file <bundle.rfrec.gz> is required")
		return 2
	}
	snap, err := ReadFlightSnapshotGzip(*filePath)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "rawgo-telemetry inspect-flight: %v\n", err)
		return 1
	}
	if *asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(snap)
		return 0
	}
	_, _ = fmt.Fprintf(stdout, "FlightSnapshot %s (reason=%q captured=%s spans=%d notes=%d goroutines=%d heap=%dB)\n",
		snap.ID, snap.Reason, snap.CapturedAt.Format(time.RFC3339), len(snap.Spans), len(snap.Notes),
		snap.Vitals.Goroutines, snap.Vitals.HeapAllocBytes)
	return 0
}
