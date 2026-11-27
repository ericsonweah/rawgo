# `rawgo-colors` Origin and Provenance Record

## 1. Implementation Provenance

All code in `primitives/colors` (`github.com/ericsonweah/rawgo/primitives/colors`) is 100% original RawGo-owned implementation written natively against the Go 1.27 standard library and primary public specifications:
- [`NO_COLOR` convention](https://no-color.org/)
- [ECMA-48 Control Functions for Coded Character Sets (5th Edition)](https://ecma-international.org/publications-and-standards/standards/ecma-48/)
- [Microsoft Windows Console Virtual Terminal Sequences](https://learn.microsoft.com/en-us/windows/console/console-virtual-terminal-sequences)

Zero third-party libraries, `golang.org/x/...` packages, CGo bindings, or external code were vendored, copied, or adapted.

## 2. Cross-Primitive Alignment and Fix Tracking

Per `AGENTS.md` (*"RawGo-owned implementation may be incorporated from one primitive into another as native code owned and maintained by the receiving primitive... Track origins so relevant fixes can be evaluated across copies"*):

| Primitive | Related Symbol / File | Relationship & Synchronized Fixes |
|---|---|---|
| `primitives/colors` | `Sanitize`, `SanitizeSingleLine` (`primitives/colors/sanitize.go`) | Canonical terminal-control sanitizer supporting streaming $O(1)$-state sanitization, CSI/OSC/DCS/APC/PM/SOS, 2-byte ESC, C0/C1, bare `\r`, bidi overrides, and invalid UTF-8. |
| `primitives/console` | `SanitizeTerminalText`, `SanitizeSingleLine` (`primitives/console/errors_and_codes.go`), `CommandContext.ColorEnabled` (`primitives/console/execution_and_io.go`) | Independently maintained in `primitives/console` with zero sibling imports. Synchronized during the `rawgo-colors` audit so `console.CommandContext.ColorEnabled` honors explicit `ColorAlways`/`ColorNever` before `NO_COLOR` and requires non-empty `NO_COLOR != ""`, and `console.SanitizeTerminalText` also strips DCS/APC/PM/SOS and 2-byte ESC sequences. |
| `primitives/logger` | `sanitizeString` (`primitives/logger/redact.go`) | Independently maintained log-record control-byte escaper (`\x00-\x1f`, `\x7f` -> `\n`, `\r`, `\t`, `\x1b`). |
