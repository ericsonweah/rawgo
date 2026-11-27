// Command colors-showcase is a standalone ordinary Go application that imports
// only github.com/ericsonweah/rawgo/primitives/colors and the Go standard library.
//
// It demonstrates:
//  1. Standard, bright, 256-color, and 24-bit RGB styles and attributes.
//  2. Nested and adjacent style composition with enclosing state restoration.
//  3. Custom io.Writer and concurrency-safe SyncWriter usage.
//  4. Safe-by-default external text rendering (neutralizing CSI, OSC 8, OSC 52,
//     and bare CR attacks) alongside explicit Trusted sequence pass-through.
//  5. Explicit capability configuration and deterministic RGB -> 256 -> 16 -> plain downgrade.
//  6. Disabled styling via NO_COLOR and strict PolicyPlain.
//  7. Separate stdout (machine-parseable JSON) and stderr (styled human diagnostics) policies.
package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"

	"github.com/ericsonweah/rawgo/primitives/colors"
)

// ShowcaseReport is the machine-readable JSON payload written to stdout.
type ShowcaseReport struct {
	Service          string   `json:"service"`
	Status           string   `json:"status"`
	SanitizedInput   string   `json:"sanitized_input"`
	StdoutHasColor   bool     `json:"stdout_has_color"`
	StderrDepth      string   `json:"stderr_depth"`
	DowngradedBasic  string   `json:"downgraded_basic"`
	PlainStatusBadge string   `json:"plain_status_badge"`
	StepsCompleted   []string `json:"steps_completed"`
}

// RunShowcase executes the complete standalone colors workflow against the
// supplied stdout and stderr writers and environment lookup.
func RunShowcase(stdout, stderr io.Writer, env colors.EnvLookup, stderrCap *colors.Capability) (ShowcaseReport, error) {
	// Separate policies per destination:
	// - stdout is reserved for machine-readable JSON (PolicyPlain: never emit escape codes).
	// - stderr is used for human-readable operator diagnostics (PolicyAuto with explicit capability).
	stdoutProfile := colors.ResolveProfile(colors.ProfileConfig{
		Policy: colors.PolicyPlain,
		Writer: stdout,
		Env:    env,
	})
	stderrProfile := colors.ResolveProfile(colors.ProfileConfig{
		Policy:     colors.PolicyAuto,
		Writer:     stderr,
		Capability: stderrCap,
		Env:        env,
	})

	diag := colors.NewRenderer(stderrProfile)
	syncErr := colors.NewSyncWriter(stderr, stderrProfile, colors.NewStyle())

	// 1. Expressive colors & attributes + 2. Nested composition restoring Bold after Dim
	headerStyle := colors.NewStyle().Foreground(colors.BrightCyan).Bold().Underline()
	outerStyle := colors.NewStyle().Foreground(colors.Green).Bold()
	innerStyle := colors.NewStyle().Foreground(colors.RGB(255, 165, 0)).Dim().Italic()

	if _, err := syncErr.Println(headerStyle, "=== RawGo Colors Standalone Showcase ==="); err != nil {
		return ShowcaseReport{}, err
	}
	nestedLine := diag.Sprint(
		outerStyle,
		"deployment ",
		innerStyle.Span("canary-v1.4 (100% traffic)"),
		" verified",
	)
	if _, err := io.WriteString(syncErr, nestedLine+"\n"); err != nil {
		return ShowcaseReport{}, err
	}

	// 3. Untrusted external input sanitization (CSI clear screen, OSC 8 link, bare CR overwrite)
	untrustedFilename := "invoice\x1b[2J\x1b]8;;https://evil.example\x1b\\_2026\r_spoof.pdf"
	safeClean := colors.Sanitize(untrustedFilename)
	if _, err := io.WriteString(syncErr, diag.WarningLine("processed untrusted file: "+untrustedFilename)+"\n"); err != nil {
		return ShowcaseReport{}, err
	}

	// 4. Explicit capability downgrade demonstration (24-bit RGB -> Basic16)
	brandRGB, err := colors.ParseHex("#ff5500")
	if err != nil {
		return ShowcaseReport{}, err
	}
	basic16Prof := colors.NewProfile(colors.DepthBasic16, true)
	downgraded := colors.NewStyle().Foreground(brandRGB).RenderWith(basic16Prof, "brand")

	// 5. Disabled styling & NO_COLOR / PolicyPlain semantic badge preservation
	plainRenderer := colors.NewRenderer(colors.PlainProfile())
	plainBadge := plainRenderer.SuccessLine("all health checks passed")
	if _, err := io.WriteString(syncErr, diag.SuccessLine("all health checks passed")+"\n"); err != nil {
		return ShowcaseReport{}, err
	}

	report := ShowcaseReport{
		Service:          "rawgo-colors-showcase",
		Status:           "ok",
		SanitizedInput:   safeClean,
		StdoutHasColor:   stdoutProfile.ColorEnabled(),
		StderrDepth:      stderrProfile.ColorDepth().String(),
		DowngradedBasic:  downgraded,
		PlainStatusBadge: plainBadge,
		StepsCompleted: []string{
			"styles_and_attributes",
			"nested_composition",
			"custom_sync_writer",
			"external_text_sanitization",
			"capability_downgrade",
			"disabled_styling_plain",
			"separate_stdout_stderr_policies",
		},
	}

	var jsonBuf bytes.Buffer
	enc := json.NewEncoder(&jsonBuf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(report); err != nil {
		return ShowcaseReport{}, fmt.Errorf("encode stdout json: %w", err)
	}
	if _, err := stdout.Write(jsonBuf.Bytes()); err != nil {
		return ShowcaseReport{}, fmt.Errorf("write stdout json: %w", err)
	}
	return report, nil
}

func main() {
	ttyCap := &colors.Capability{
		IsTerminal:         true,
		Depth:              colors.DepthTrueColor,
		SupportsAttributes: true,
		Source:             "showcase-default",
	}
	if _, err := RunShowcase(os.Stdout, os.Stderr, colors.OSEnv(), ttyCap); err != nil {
		fmt.Fprintf(os.Stderr, "[ERR] %v\n", err)
		os.Exit(1)
	}
}
