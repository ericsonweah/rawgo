// Package highlight implements rawgo-code-highlighter, RawGo's zero-dependency,
// standalone syntax-highlighting and lexical tokenization primitive.
//
// Purpose and Boundaries:
//
// Package highlight provides accurate, accessible, and injection-safe source-code
// presentation for RawGo documentation, tutorials, web applications, and developer
// tools. It supports:
//   - Structured lexical token streams with exact byte offsets and 1-based line/column spans.
//   - Byte-for-byte source fidelity: concatenating emitted token values reproduces the
//     exact normalized UTF-8 input source including whitespace, tabs, comments, blank
//     lines, and trailing newlines.
//   - Server-rendered semantic HTML as the functional baseline, safe for untrusted input
//     and compatible with html/template.HTML, io.Writer, and net/http.Handler.
//   - Built-in Light, Dark, and adaptive (light-dark() / prefers-color-scheme / forced-colors)
//     themes with line numbers, line-range emphasis, title/filename headers, language badges,
//     and copy-friendly markup.
//   - Optional, idempotent, CSP-compliant vanilla JavaScript enhancement for clipboard copy
//     with aria-live status announcements, wrap toggling, theme switching, and line-range
//     selection.
//   - First-class lexical tokenizers for Go, HTML (including embedded <script> JS, <style> CSS,
//     and RawGo Blade template directives/expressions), CSS, JavaScript, JSON/JSONC,
//     Shell (sh/bash/zsh), SQL, and explicit Plain Text, plus an application extension API
//     for custom languages with strict token-stream validation.
//
// Non-Goals:
//
// This package is a lexical syntax highlighter and presentation primitive. It is not a
// code editor, language server (LSP), AST type-checker, compiler, code formatter, or
// full Markdown document parser.
//
// Zero Side Effects:
//
// Importing github.com/ericsonweah/rawgo/primitives/highlight starts no goroutines, opens no files or
// network sockets, and mutates no global application state.
package highlight
