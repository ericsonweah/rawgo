# `rawgo-colors` Security & Terminal-Control Safety

## 1. Threat Model: Untrusted External Text in Terminal Output

CLI tools, loggers, and developer diagnostics routinely format external inputs (filenames, Git refs, HTTP paths, remote error messages, container logs). If rendered without sanitization, untrusted text can inject:
- **CSI sequences (`\x1b[...` / `U+009B`)**: Cursor movement, screen clearing (`\x1b[2J`), line deletion, and terminal mode changes.
- **OSC sequences (`\x1b]...` / `U+009D`)**: Window title spoofing (`OSC 0`/`2`), deceptive clickable hyperlinks (`OSC 8`), and clipboard read/write execution (`OSC 52`).
- **Control Strings (`DCS`, `APC`, `PM`, `SOS`) & Full Reset (`ESC c`)**: Emulator-specific macro or status-line reprogramming.
- **Bare Carriage Returns (`\r`)**: Returning the cursor to column 0 to overwrite preceding trusted output on the same line.
- **Truncated UTF-8 Lead Bytes Before `ESC`**: Placing an incomplete UTF-8 starter byte (such as `0xC2`) immediately before `0x1B` (`\x1b`) to trick naive UTF-8 decoders into consuming `\x1b` as part of an invalid rune or misaligning sequence parsers.
- **Bidirectional Text Overrides (`U+202A..U+202E`, `U+2066..U+2069`)**: Reversing displayed character order (Trojan Source).

## 2. Safe-by-Default Guarantees

1. **Default Sanitization**: `Style.Render`, `Style.Sprint`, `Style.Sprintf`, `Renderer.Render`, `Renderer.Sprint`, `Renderer.Sprintf`, `Renderer.Fprint`, `Renderer.Fprintf`, `Renderer.Fprintln`, and `Span` sanitize all ordinary `string` inputs automatically via `Sanitize`.
2. **Explicit Trust Boundary (`Trusted`)**: Only values explicitly wrapped in `colors.Trusted(...)` and passed to `RenderTrusted` or `TrustedSpan` bypass `Sanitize`.
3. **Separated Operations**:
   - `StripSGR(s)`: Removes only `\x1b[...m` SGR codes (for width/plain-text inspection of trusted styled strings).
   - `StripANSI(s)`: Removes ANSI escape sequences while preserving C0 bytes.
   - `Sanitize(s)` / `SanitizeBytes(b)` / `NewSanitizingWriter(w)`: Full terminal-control, C0/C1, bare-`\r`, bidi-override, and invalid-UTF-8 sanitization.
4. **Scope Limits**: Terminal sanitization does not prevent visual lookalike (homoglyph) spoofing and does not escape HTML, SQL, JSON, or shell command arguments.
