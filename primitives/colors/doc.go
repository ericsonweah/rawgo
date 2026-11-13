// Package colors implements rawgo-colors, RawGo's zero-dependency, standalone
// terminal color, text-styling, output-policy, and terminal-control sanitization
// primitive.
//
// Purpose and Scope:
//
// Package colors provides expressive terminal styling, deterministic output policy
// resolution, automatic color-depth downgrading, safe untrusted text rendering,
// and low-overhead writer adapters for CLI tools, diagnostics, developer tooling,
// and human-readable logging.
//
// It owns:
//   - Terminal color representation: explicit Default reset (SGR 39/49), 16 basic
//     ANSI colors (standard 30-37/40-47 and bright 90-97/100-107 kept distinct from
//     bold intensity SGR 1), 256-color indexed palette (38;5;n / 48;5;n), and
//     24-bit TrueColor RGB (38;2;r;g;b / 48;2;r;g;b) with hex parsing and validation.
//   - Text attributes: Bold (1), Dim/Faint (2), Italic (3), Underline (4),
//     Inverse/Reverse (7), and Strikethrough (9), with explicit negation and
//     accurate state restoration across nested spans (including re-asserting Bold
//     or Dim when SGR 22 resets shared intensity).
//   - Output policy and capability resolution: orthogonal control over OutputPolicy
//     (PolicyAuto, PolicyAlways, PolicyNever, PolicyPlain), ColorDepth
//     (DepthNone, DepthBasic16, DepthANSI256, DepthTrueColor), and non-color
//     attribute permission (AttributePolicy).
//   - Safe-by-default external text rendering: single-pass O(N) terminal-control
//     sanitization stripping ESC/CSI/OSC/DCS/APC/PM/SOS sequences, C0/C1 controls,
//     bare carriage returns (\r), DEL (0x7f), and invalid UTF-8 before styling,
//     while keeping raw escape pass-through explicit via the Trusted type.
//
// Output Policy Precedence Table:
//
// ResolveProfile evaluates configuration, environment, and destination capability
// in one deterministic order:
//
//  1. PolicyPlain: emits zero escape sequences (DepthNone, AllowAttributes=false),
//     overriding all environment variables and capabilities.
//  2. PolicyNever: disables color (DepthNone); AllowAttributes is false unless
//     AttrPolicyAlways is explicitly set.
//  3. PolicyAlways: enables color regardless of NO_COLOR or non-terminal writers;
//     uses explicit ColorDepth if provided, environment depth hint if present, or
//     DepthTrueColor default; AllowAttributes is true unless AttrPolicyNever is set.
//  4. PolicyAuto (default):
//     a. Explicit Capability.IsTerminal or Detector(Writer) is evaluated together
//     with environment variables.
//     b. NO_COLOR (https://no-color.org/): when present and non-empty (val != ""),
//     disables automatic color (DepthNone). An empty NO_COLOR="" does not disable
//     color. NO_COLOR affects color only; non-color attributes remain governed by
//     terminal capability and AttributePolicy.
//     c. FORCE_COLOR / CLICOLOR_FORCE: when NO_COLOR is not active, FORCE_COLOR="0"
//     or "false" disables color; FORCE_COLOR="1"/"true" forces DepthBasic16;
//     FORCE_COLOR="2" forces DepthANSI256; FORCE_COLOR="3" forces DepthTrueColor;
//     non-empty CLICOLOR_FORCE != "0" forces color on non-TTY writers.
//     d. CLICOLOR="0": disables automatic color (DepthNone).
//     e. TERM="dumb" (case-insensitive): disables unforced terminal color and
//     attributes (DepthNone, AllowAttributes=false).
//     f. Destination Terminal Check: an unverified io.Writer (buffers, pipes,
//     files, /dev/null) is never assumed to be a terminal. Support is never
//     inferred merely from CI=true, a terminal-looking TERM value without a
//     terminal destination, or a bare character-device bit without terminal
//     evidence.
//
// Zero Side Effects:
//
// Importing github.com/ericsonweah/rawgo/primitives/colors does not print, start goroutines,
// inspect or mutate terminal modes, read process environment variables at import
// time, open files, or create global mutable application state.
package colors
