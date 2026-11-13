package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/colors"
)

func TestRunShowcaseSeparateStreamsAndPolicies(t *testing.T) {
	var stdout, stderr bytes.Buffer
	ttyCap := &colors.Capability{
		IsTerminal:         true,
		Depth:              colors.DepthTrueColor,
		SupportsAttributes: true,
		Source:             "test-tty",
	}
	env := colors.MapEnv(map[string]string{
		"TERM":      "xterm-256color",
		"COLORTERM": "truecolor",
	})

	report, err := RunShowcase(&stdout, &stderr, env, ttyCap)
	if err != nil {
		t.Fatalf("RunShowcase failed: %v", err)
	}

	// 1. Machine-readable stdout must be valid JSON and contain ZERO escape sequences.
	if strings.Contains(stdout.String(), "\x1b") {
		t.Fatalf("stdout JSON must not contain raw ESC sequences: %q", stdout.String())
	}
	var decoded ShowcaseReport
	if err := json.Unmarshal(stdout.Bytes(), &decoded); err != nil {
		t.Fatalf("stdout is not valid JSON: %v (%q)", err, stdout.String())
	}
	if decoded.SanitizedInput != "invoice_2026_spoof.pdf" {
		t.Fatalf("expected sanitized input 'invoice_2026_spoof.pdf', got %q", decoded.SanitizedInput)
	}
	if decoded.PlainStatusBadge != "[OK] all health checks passed" {
		t.Fatalf("expected plain badge '[OK] all health checks passed', got %q", decoded.PlainStatusBadge)
	}
	if decoded.StdoutHasColor {
		t.Fatalf("expected StdoutHasColor=false")
	}
	if decoded.StderrDepth != "truecolor" {
		t.Fatalf("expected StderrDepth='truecolor', got %q", decoded.StderrDepth)
	}

	// 2. Human-readable stderr must contain styled SGR output and nested restoration.
	errStr := stderr.String()
	if !strings.Contains(errStr, "\x1b[") {
		t.Fatalf("expected stderr to contain SGR styling, got %q", errStr)
	}
	// Verify that untrusted OSC 8 hyperlink and clear-screen CSI were stripped from stderr.
	if strings.Contains(errStr, "evil.example") || strings.Contains(errStr, "\x1b[2J") {
		t.Fatalf("untrusted escape sequence leaked into stderr: %q", errStr)
	}

	// 3. Re-run with NO_COLOR=1: stderr color depth becomes "none", while textual labels remain intact.
	var stdoutNC, stderrNC bytes.Buffer
	envNoColor := colors.MapEnv(map[string]string{
		"NO_COLOR": "1",
		"TERM":     "xterm-256color",
	})
	repNC, err := RunShowcase(&stdoutNC, &stderrNC, envNoColor, ttyCap)
	if err != nil {
		t.Fatalf("RunShowcase with NO_COLOR failed: %v", err)
	}
	if repNC.StderrDepth != "none" {
		t.Fatalf("expected NO_COLOR=1 to set StderrDepth='none', got %q", repNC.StderrDepth)
	}
	if !strings.Contains(colors.StripSGR(stderrNC.String()), "[OK] all health checks passed") {
		t.Fatalf("expected '[OK] all health checks passed' in NO_COLOR stderr, got %q", stderrNC.String())
	}
	_ = report
}
