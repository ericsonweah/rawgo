package mvc_test

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/mvc"
	"github.com/ericsonweah/rawgo/primitives/colors"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/console"
	"github.com/ericsonweah/rawgo/primitives/highlight"
	rawlogger "github.com/ericsonweah/rawgo/primitives/logger"
)

func TestMVCColorsCompositionWithConsoleLoggerAndHighlighter(t *testing.T) {
	cfg := config.New()
	cfg.Set("APP_NAME", "ColorsMVCApp")
	cfg.Set("APP_ENV", "testing")
	cfg.Set("APP_SECRET", "0123456789abcdef0123456789abcdef")
	cfg.Set("DATA_DIR", t.TempDir())
	app, err := mvc.New(mvc.Options{Config: cfg})
	if err != nil {
		t.Fatalf("mvc.New failed: %v", err)
	}
	defer func() { _ = app.Shutdown(context.Background()) }()

	if app.Colors == nil {
		t.Fatalf("expected app.Colors to be initialized")
	}

	// 1. Compose rawgo-colors with rawgo-code-highlighter (tokenization in highlight, terminal SGR in colors)
	src := "package main\nfunc main() { println(\"hello\") }\n"
	termHighlighted, err := app.HighlightCodeTerminal(
		context.Background(),
		src,
		highlight.Options{Language: "go"},
		colors.NewRenderer(colors.DefaultProfile()),
	)
	if err != nil {
		t.Fatalf("HighlightCodeTerminal failed: %v", err)
	}
	if !strings.Contains(termHighlighted, "\x1b[") {
		t.Fatalf("expected ANSI SGR sequences in terminal highlighted code, got %q", termHighlighted)
	}
	if colors.StripSGR(termHighlighted) != src {
		t.Fatalf("expected stripped terminal code to match source verbatim:\ngot:  %q\nwant: %q", colors.StripSGR(termHighlighted), src)
	}

	// 2. Compose rawgo-colors with rawgo-logger (CapturedEntry -> styled terminal line)
	entry := rawlogger.CapturedEntry{
		Time:    time.Date(2026, 11, 6, 12, 0, 0, 0, time.UTC),
		Level:   "WARN",
		Message: "slow query\x1b[2J detected",
		Attrs:   map[string]any{"table": "orders"},
	}
	logLine := app.FormatLogEntryTerminal(entry, colors.NewRenderer(colors.DefaultProfile()))
	if !strings.Contains(logLine, "\x1b[") {
		t.Fatalf("expected styled log line, got %q", logLine)
	}
	if strings.Contains(logLine, "\x1b[2J") {
		t.Fatalf("expected untrusted screen-clear sequence to be sanitized in log line: %q", logLine)
	}
	plainLog := colors.StripSGR(logLine)
	if !strings.Contains(plainLog, "[WARN] slow query detected") || !strings.Contains(plainLog, "table=orders") {
		t.Fatalf("unexpected plain log line content: %q", plainLog)
	}

	// 3. Compose rawgo-colors with rawgo-console (text mode with color vs JSON mode without escape codes)
	cmd := console.NewCommand("diag-color", "emit styled status in text mode and clean JSON in json mode")
	cmd.Handler = func(c *console.CommandContext) error {
		r := app.ConsoleColorRenderer(c)
		badge := r.SuccessLine("subsystem healthy")
		return c.Render(map[string]string{"badge": badge}, func(w io.Writer) error {
			_, wErr := fmt.Fprintln(w, badge)
			return wErr
		})
	}
	if err := app.RegisterConsoleCommand(cmd); err != nil {
		t.Fatalf("RegisterConsoleCommand failed: %v", err)
	}

	// 3a. Text mode with ColorAlways -> emits SGR codes
	var outText, errText bytes.Buffer
	resText := app.ExecuteConsole(context.Background(), console.RunRequest{
		Args:       []string{"diag-color"},
		Stdout:     &outText,
		Stderr:     &errText,
		Color:      console.ColorAlways,
		IsTerminal: true,
	})
	if resText.Err != nil {
		t.Fatalf("ExecuteConsole text failed: %v", resText.Err)
	}
	if !strings.Contains(outText.String(), "\x1b[") {
		t.Fatalf("expected SGR codes in console text mode with ColorAlways, got %q", outText.String())
	}

	// 3b. JSON mode (--format json) -> ConsoleColorRenderer enforces PlainProfile (zero escape codes)
	var outJSON, errJSON bytes.Buffer
	resJSON := app.ExecuteConsole(context.Background(), console.RunRequest{
		Args:       []string{"diag-color", "--format", "json"},
		Stdout:     &outJSON,
		Stderr:     &errJSON,
		Color:      console.ColorAlways,
		IsTerminal: true,
	})
	if resJSON.Err != nil {
		t.Fatalf("ExecuteConsole json failed: %v", resJSON.Err)
	}
	if strings.Contains(outJSON.String(), "\x1b") || strings.Contains(outJSON.String(), "\\u001b") {
		t.Fatalf("expected zero escape codes in JSON console output, got %q", outJSON.String())
	}

	// 4. Reusable MVC operation "colors.status"
	opOut, err := app.ExecuteOperation(context.Background(), "colors.status", map[string]any{
		"level":   "ok",
		"message": "ready",
		"plain":   true,
	})
	if err != nil {
		t.Fatalf("ExecuteOperation colors.status failed: %v", err)
	}
	if opOut != "[OK] ready" {
		t.Fatalf("expected '[OK] ready', got %v", opOut)
	}
}
