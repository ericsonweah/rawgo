package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ericsonweah/rawgo/mvc/core"
	obspack "github.com/ericsonweah/rawgo/mvc/packs/observability"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/telemetry"
)

func cmdFlightRecorder(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("flight-recorder", flag.ContinueOnError)
	fs.SetOutput(stderr)
	inspectPath := fs.String("inspect", "", "Path to .rfrec.gz FlightSnapshot bundle to inspect")
	selfTest := fs.Bool("self-test", false, "Run end-to-end W3C Baggage, FlightRecorder & OpenMetrics exemplar self-test")
	jsonOut := fs.Bool("json", false, "Emit JSON output")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	if strings.TrimSpace(*inspectPath) != "" {
		forward := []string{"inspect-flight", "--file", *inspectPath}
		if *jsonOut {
			forward = append(forward, "--json")
		}
		return telemetry.RunCLI(context.Background(), forward, stdout, stderr)
	}

	if !*selfTest {
		fmt.Fprintln(stderr, `Usage:
  rawgo flight-recorder --self-test [--json]
  rawgo flight-recorder --inspect <bundle.rfrec.gz> [--json]`)
		return 2
	}

	tmpDir, err := os.MkdirTemp("", "rawgo-flight-selftest-*")
	if err != nil {
		fmt.Fprintf(stderr, "rawgo flight-recorder: temp dir error: %v\n", err)
		return 1
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	pack := obspack.New(obspack.Options{
		TailSampling: &telemetry.TailSamplingConfig{
			Enabled:            true,
			BaseSampleRate:     0.0,
			AlwaysSampleErrors: true,
		},
		FlightRecorder: &telemetry.FlightRecorderConfig{
			WindowDuration:     time.Minute,
			TriggerOnError:     true,
			MinTriggerInterval: time.Millisecond,
			AutoDumpDir:        filepath.Join(tmpDir, "dumps"),
		},
	})
	cfg := config.New()
	cfg.Set("APP_NAME", "rawgo-flight-selftest")
	cfg.Set("APP_SECRET", "rawgo-flight-selftest-secret-0123456789")

	app, err := core.New(core.Options{
		Config:     cfg,
		DataDir:    tmpDir,
		Extensions: []core.Extension{pack},
	})
	if err != nil {
		fmt.Fprintf(stderr, "rawgo flight-recorder: core.New failed: %v\n", err)
		return 1
	}
	defer func() { _ = app.Shutdown(context.Background()) }()

	bag, _ := telemetry.ParseBaggage("tenant.id=selftest,region=us-east")
	ctx := telemetry.ContextWithBaggage(context.Background(), bag)

	_, okSpan := pack.Tracer.Start(ctx, "precursor.query")
	okSpan.SetStatus(telemetry.StatusOK, "")
	okSpan.End()

	_, errSpan := pack.Tracer.Start(ctx, "checkout.commit")
	errSpan.SetStatus(telemetry.StatusError, "conflict")
	errSpan.End()

	snaps := pack.FlightRecorder.Snapshots()
	if len(snaps) != 1 || len(snaps[0].Spans) != 2 {
		fmt.Fprintf(stderr, "rawgo flight-recorder: expected 1 snapshot with 2 spans, got %+v\n", snaps)
		return 1
	}
	om := pack.Exemplars.RenderOpenMetrics()
	if !strings.Contains(om, "trace_id=") {
		fmt.Fprintf(stderr, "rawgo flight-recorder: missing OpenMetrics trace exemplar\n")
		return 1
	}

	if *jsonOut {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(map[string]any{
			"ok":                    true,
			"snapshot_id":           snaps[0].ID,
			"retroactive_spans":     len(snaps[0].Spans),
			"tail_dropped_in_store": pack.Tracer.Stats().TailDroppedSpans,
			"goroutines":            snaps[0].Vitals.Goroutines,
			"exemplars_verified":    true,
		})
		return 0
	}
	fmt.Fprintf(stdout, "rawgo flight-recorder self-test: PASS (snapshot=%s retroactive_spans=%d goroutines=%d)\n",
		snaps[0].ID, len(snaps[0].Spans), snaps[0].Vitals.Goroutines)
	return 0
}
