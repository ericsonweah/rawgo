package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"strings"

	"github.com/ericsonweah/rawgo/primitives/logger"
)

func cmdLoggerInspect(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("logger-inspect", flag.ContinueOnError)
	fs.SetOutput(stderr)
	selfTest := fs.Bool("self-test", false, "Verify structural PII/secret redaction & tail-sampling slog handler")
	redactText := fs.String("redact", "", "Scrub secrets and PII from the supplied text")
	asJSON := fs.Bool("json", false, "Emit structured JSON output")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	ctx := context.Background()
	if *selfTest {
		cliArgs := []string{"self-test"}
		if *asJSON {
			cliArgs = append(cliArgs, "--json")
		}
		return logger.RunCLI(ctx, cliArgs, stdout, stderr)
	}
	if strings.TrimSpace(*redactText) != "" {
		return logger.RunCLI(ctx, []string{"redact", "--text", *redactText}, stdout, stderr)
	}

	fmt.Fprintln(stderr, "logger-inspect: specify --self-test [--json] or --redact <text>")
	return 2
}
