package logger

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"strings"
)

// RunCLI executes the standalone zero-dependency rawgo-logger redaction and audit CLI.
func RunCLI(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if ctx == nil {
		ctx = context.Background()
	}
	if len(args) == 0 {
		printLoggerCLIUsage(stderr)
		return 2
	}
	switch strings.TrimSpace(args[0]) {
	case "-h", "--help", "help":
		printLoggerCLIUsage(stdout)
		return 0
	case "self-test":
		return runLoggerSelfTest(ctx, args[1:], stdout, stderr)
	case "redact":
		return runLoggerRedactCLI(args[1:], stdout, stderr)
	default:
		_, _ = fmt.Fprintf(stderr, "rawgo-logger: unknown subcommand %q\n\n", args[0])
		printLoggerCLIUsage(stderr)
		return 2
	}
}

func printLoggerCLIUsage(w io.Writer) {
	_, _ = fmt.Fprintln(w, "Usage: rawgo-logger <self-test|redact> [flags]")
}

func runLoggerSelfTest(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("self-test", flag.ContinueOnError)
	fs.SetOutput(stderr)
	asJSON := fs.Bool("json", false, "Emit structured JSON output")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if err := ctx.Err(); err != nil {
		return 1
	}

	sr := NewStructuralPIIRedactor(PIIRedactorConfig{PreserveEmailDomain: true})
	clean := "service healthy status=200 latency_ms=1.4"
	if got := sr.RedactString(clean); got != clean {
		_, _ = fmt.Fprintf(stderr, "rawgo-logger self-test: clean string mutated: %q\n", got)
		return 1
	}
	scrubbed := sr.RedactString("Authorization: Bearer sk_live_1234567890abcdef user=alice@example.com")
	if strings.Contains(scrubbed, "sk_live_") || strings.Contains(scrubbed, "alice@") {
		_, _ = fmt.Fprintf(stderr, "rawgo-logger self-test: leaked secret in %q\n", scrubbed)
		return 1
	}

	var buf bytes.Buffer
	h, err := NewHandler(Config{Writer: &buf, Level: slog.LevelInfo, Format: FormatJSON})
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "rawgo-logger self-test: handler: %v\n", err)
		return 1
	}
	ts := NewTailSamplingHandler(h, TailSamplerConfig{BaseSampleBps: 0, ErrorMinLevel: slog.LevelError, MaxTrackedTraces: 32})
	sl := slog.New(ts)
	sl.ErrorContext(ctx, "db timeout", "api_key", "super-secret-value")

	report := map[string]any{
		"status":         "ok",
		"scrubbed_check": true,
		"emitted_bytes":  buf.Len(),
	}
	if *asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(report)
		return 0
	}
	_, _ = fmt.Fprintf(stdout, "rawgo-logger self-test PASS (bytes=%d)\n", buf.Len())
	return 0
}

func runLoggerRedactCLI(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("redact", flag.ContinueOnError)
	fs.SetOutput(stderr)
	text := fs.String("text", "", "Input text to scrub for secrets/PII")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	sr := NewStructuralPIIRedactor(PIIRedactorConfig{})
	_, _ = fmt.Fprintln(stdout, sr.RedactString(*text))
	return 0
}
