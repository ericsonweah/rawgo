# Changelog — `rawgo-colors` (`github.com/ericsonweah/rawgo/primitives/colors`)

## `v0.1.0` (2026-11-06) — Initial Standalone Release Candidate

### Added
- **Colors & Validation (`color.go`)**:
  - `Color` value type supporting `NoColor()`, `DefaultColor()` (SGR `39`/`49`), standard 8 ANSI colors (`Black`..`White`, `30-37`/`40-47`), bright 8 ANSI variants (`BrightBlack`/`Gray`..`BrightWhite`, `90-97`/`100-107`, distinct from `Bold`), 256-color indexed palette (`ANSI256`, `Index256`), and 24-bit RGB (`RGB`, `RGBChecked`, `ParseHex`).
  - Deterministic color-depth downgrading (`Color.Downgrade`) using integer redmean perceptual distance across TrueColor, 256-color (6x6x6 cube + 24 grayscale ramp), 16-color basic ANSI, and plain text.
- **Styles & Nested Composition (`style.go`)**:
  - Immutable, concurrency-safe `Style` and `Span` types with `Bold`, `Dim`/`Faint`, `Italic`, `Underline`, `Inverse`/`Reverse`, and `Strikethrough`, plus explicit attribute clearing (`NoBold`, `NoDim`, `NormalIntensity`, etc.).
  - Exact nested SGR state restoration (`transitionSGR`), including automatic re-assertion of `Bold` (`1`) or `Dim` (`2`) when `SGR 22` resets shared intensity, and per-line SGR reset/re-open across `\n` and `\r\n`.
- **Output Policy & Capability Resolution (`policy.go`, `vt_windows.go`, `vt_other.go`)**:
  - Orthogonal `OutputPolicy` (`PolicyAuto`, `PolicyAlways`, `PolicyNever`, `PolicyPlain`), `ColorDepth`, and `AttributePolicy` resolved via `ResolveProfile` with injectable `EnvLookup`, `Capability`, and `Detector`.
  - Full compliance with `NO_COLOR` (non-empty disables automatic color without inherently disabling non-color attributes), `FORCE_COLOR`, `CLICOLOR_FORCE`, `CLICOLOR`, and `TERM=dumb`.
  - Explicit Windows Virtual Terminal helper `EnableVirtualTerminal(*os.File)` with idempotent mode restoration.
- **External Text & Terminal-Control Sanitization (`sanitize.go`)**:
  - Safe-by-default high-level rendering (`Render`, `Sprint`, `Sprintf`, `Fprint`, `Fprintf`, `Fprintln`, `Span`).
  - Single-pass bounded streaming sanitizer (`Sanitize`, `SanitizeBytes`, `SanitizeSingleLine`, `NewSanitizingWriter`) neutralizing CSI, OSC (including OSC 8 and OSC 52), DCS/APC/PM/SOS, 2-byte ESC, C0/C1 controls, bare `\r`, bidi overrides, and invalid UTF-8.
  - Distinct `StripSGR` and `StripANSI` helpers and explicit `Trusted` pass-through.
- **Writers, Semantic Themes, & Display Width (`writer.go`, `theme.go`, `width.go`)**:
  - `Renderer`, `Writer`, and concurrency-safe `SyncWriter` with `io.ErrShortWrite` and error propagation.
  - Local `Theme` (`DefaultTheme`, `HighContrastTheme`, `PlainTheme`) and accessible status formatters (`[OK]`, `[WARN]`, `[ERR]`, `[INFO]`).
  - ANSI- and grapheme-cluster-aware `DisplayWidth`, `Truncate`, `PadRight`, and `PadLeft`.
