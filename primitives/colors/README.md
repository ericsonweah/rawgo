# `rawgo-colors` (`github.com/ericsonweah/rawgo/primitives/colors`)

`rawgo-colors` is RawGo's zero-dependency, standalone terminal color, text-styling, output-policy, and terminal-control sanitization primitive for Go 1.27+.

It is designed for CLI output, operator diagnostics, developer tools, and human-readable logging where expressive styling, predictable destination policies, safe handling of untrusted external text, and minimal allocation overhead are required.

---

## Key Capabilities

1. **Colors & Attributes (`color.go`, `style.go`)**:
   - **Foreground & Background Colors**:
     - Standard 8 ANSI colors (`Black`..`White`, SGR `30-37` fg / `40-47` bg).
     - Bright 8 ANSI variants (`BrightBlack`/`Gray`..`BrightWhite`, SGR `90-97` fg / `100-107` bg), kept strictly distinct from `Bold` intensity (`SGR 1`).
     - Indexed 256-color palette (`ANSI256(int)` / `Index256(uint8)`, SGR `38;5;n` / `48;5;n`).
     - 24-bit TrueColor RGB (`RGB(r, g, b)`, `RGBChecked(r, g, b)`, `ParseHex("#RRGGBB" | "#RGB")`, SGR `38;2;r;g;b` / `48;2;r;g;b`).
     - Explicit terminal default restoration (`DefaultColor()`, `Style.DefaultForeground()` SGR `39`, `Style.DefaultBackground()` SGR `49`).
   - **Attributes & Explicit Negation**:
     - `Bold` (`1`), `Dim`/`Faint` (`2`), `Italic` (`3`), `Underline` (`4`), `Inverse`/`Reverse` (`7`), and `Strikethrough` (`9`).
     - Explicit attribute clearing (`NoBold`, `NoDim`, `NormalIntensity`, `NoItalic`, `NoUnderline`, `NoInverse`, `NoStrikethrough`) with deterministic last-call/child-merge precedence.
2. **Nested & Adjacent Composition (`style.go`)**:
   - Immutable, comparable, concurrency-safe `Style` and `Span` values.
   - Ending an inner span restores the exact enclosing foreground, background, and attribute state without emitting a destructive mid-line `\x1b[0m` reset.
   - **Bold + Dim SGR 22 Interaction**: Because ECMA-48 `SGR 22` resets *both* `Bold` (`1`) and `Dim` (`2`), exiting an inner `Dim` span inside an outer `Bold` span automatically emits `\x1b[22;1m` (clearing `Dim` and re-asserting `Bold`).
   - **Multiline Hygiene**: By default (`Profile.ResetPerLine() == true`), multiline styled text closes active SGR state before each `\n` or `\r\n` and re-opens it on the next non-empty line so background colors never bleed across line wraps or pagers (`less -R`).
3. **Output Policy, `NO_COLOR`, & Capability Downgrading (`policy.go`)**:
   - Orthogonal separation of `OutputPolicy` (`PolicyAuto`, `PolicyAlways`, `PolicyNever`, `PolicyPlain`), `ColorDepth` (`DepthNone`, `DepthBasic16`, `DepthANSI256`, `DepthTrueColor`), and `AttributePolicy` (`AttrPolicyAuto`, `AttrPolicyAlways`, `AttrPolicyNever`).
   - Per-destination profile resolution (`stdout` vs. `stderr`, buffers, pipes, files, custom `io.Writer`).
   - Honors the published [`NO_COLOR`](https://no-color.org/) convention: a present, non-empty `NO_COLOR` disables automatic color (`DepthNone`), while an empty `NO_COLOR=""` does not; `NO_COLOR` disables color without inherently disabling non-color attributes (`Bold`, `Underline`) on a capable terminal.
   - Deterministic perceptual RGB -> 256-color -> 16-color -> plain downgrade.
4. **Safe-by-Default External Text & Terminal-Control Sanitization (`sanitize.go`)**:
   - High-level rendering (`Render`, `Sprint`, `Sprintf`, `Fprint`, `Fprintf`, `Fprintln`, `Span`) sanitizes untrusted strings by default.
   - Single-pass $O(N)$ bounded state machine (`Sanitize`, `SanitizeBytes`, `SanitizeSingleLine`, `NewSanitizingWriter`) strips CSI cursor/screen controls, OSC window-title/hyperlink (`OSC 8`)/clipboard (`OSC 52`) payloads, DCS/APC/PM/SOS strings, 2-byte ESC sequences (`ESC c`), 8-bit C1 controls (`U+0080..U+009F`), C0 controls (except `\n`, `\t`, and `\r\n`), bare `\r` line-overwrite attacks, DEL (`0x7f`), and Unicode bidirectional overrides (`U+202A..U+202E`, `U+2066..U+2069`), and replaces invalid UTF-8 with `U+FFFD` without misinterpreting valid UTF-8 continuation bytes (`0x80..0xBF`).
   - Clearly separated `StripSGR`, `StripANSI`, and `Sanitize` functions, plus explicit `Trusted` pass-through.

---

## Installation & Standalone Usage

> **Note on Module Path**: Until the repository owner assigns a public domain/hosting path, this module uses the provisional path `github.com/ericsonweah/rawgo/primitives/colors`.

```go
package main

import (
	"os"

	"github.com/ericsonweah/rawgo/primitives/colors"
)

func main() {
	// Resolve separate profiles for stdout (e.g. plain/piped) and stderr (diagnostics)
	stderrProf := colors.ResolveProfile(colors.ProfileConfig{
		Policy: colors.PolicyAuto,
		Writer: os.Stderr,
		Env:    colors.OSEnv(),
	})
	diag := colors.NewRenderer(stderrProf)

	outer := colors.NewStyle().Foreground(colors.Green).Bold()
	inner := colors.NewStyle().Foreground(colors.RGB(255, 165, 0)).Dim().Underline()

	// Nested composition restores outer Bold+Green when inner Dim+Underline+Orange ends
	_, _ = diag.Fprintln(os.Stderr, outer, "deploy ", inner.Span("canary-v1"), " complete (100%)")
}
```

---

## Deterministic Output-Policy Precedence Table

`ResolveProfile(cfg ProfileConfig)` evaluates inputs once at construction time in the following deterministic order:

| Step | Condition | Resulting `ColorDepth` | Resulting `AllowAttributes` | Rule ID (`Profile.Reason()`) |
|---:|---|---|---|---|
| **1** | `cfg.Policy == PolicyPlain` | `DepthNone` | `false` (zero escape sequences) | `1:policy-plain` |
| **2** | `cfg.Policy == PolicyNever` | `DepthNone` | `cfg.Attributes == AttrPolicyAlways` | `2:policy-never` |
| **3** | `cfg.Policy == PolicyAlways` | `cfg.ColorDepth` (or `Capability.Depth` / env depth / `DepthTrueColor`) | `cfg.Attributes != AttrPolicyNever` | `3:policy-always` |
| **4a** | `PolicyAuto` + `NO_COLOR` present and non-empty (`val != ""`) | `DepthNone` | Capable non-dumb terminal (or `AttrPolicyAlways`) | `4a:env-no-color` |
| **4b** | `PolicyAuto` + `FORCE_COLOR` non-empty (`0`/`false` -> `DepthNone`; `1`/`true` -> `DepthBasic16`; `2` -> `DepthANSI256`; `3` -> `DepthTrueColor`) | Forced depth (capped by `cfg.ColorDepth` if set) | `true` for `1..3` (unless `AttrPolicyNever`) | `4b:env-force-color-*` |
| **4c** | `PolicyAuto` + `CLICOLOR_FORCE` non-empty and `!= "0"` | `DepthBasic16` (or higher from `TERM`/`COLORTERM`) | `true` (unless `AttrPolicyNever`) | `4c:env-clicolor-force` |
| **4d** | `PolicyAuto` + `CLICOLOR == "0"` | `DepthNone` | Capable non-dumb terminal | `4d:env-clicolor-0` |
| **4e** | `PolicyAuto` + `TERM == "dumb"` (case-insensitive) | `DepthNone` | `cfg.Attributes == AttrPolicyAlways` | `4e:env-term-dumb` |
| **4f** | `PolicyAuto` + Destination Terminal Check (`Capability` or `Detector`) | `DepthNone` if `!IsTerminal`; else detected depth (`DepthBasic16`..`DepthTrueColor`) | `IsTerminal` (unless `AttrPolicyNever`) | `4f:terminal(...)` / `4f:non-terminal-fallback(...)` |

---

## Platform & Concurrency Guarantees

- **Linux & macOS**: ECMA-48 SGR sequences are interpreted natively by terminal emulators. `HeuristicStdioDetector` requires both an `*os.File` character device (`os.ModeCharDevice`, excluding `/dev/null`, `/dev/zero`, `/dev/random`, `/dev/urandom`, `/dev/full`) and corroborating `TERM`/`COLORTERM` environment evidence (`IsHeuristic() == true`).
- **Windows**: Modern Windows Terminal (`WT_SESSION`) interprets VT sequences natively. For legacy console hosts, `EnableVirtualTerminal(f *os.File)` explicitly enables `ENABLE_VIRTUAL_TERMINAL_PROCESSING` (`0x0004`) on a caller-owned handle via stdlib `syscall` (`CGO_ENABLED=0`) and returns an idempotent `restore` callback.
- **Concurrency**: `Color`, `Style`, `Span`, `Profile`, `Theme`, and `*Renderer` formatting methods are immutable and concurrency-safe without locks. Wrap shared `io.Writer` destinations in `NewSyncWriter` to serialize complete records across goroutines.
