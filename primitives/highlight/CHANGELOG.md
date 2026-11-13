# Changelog (`rawgo-code-highlighter`)

## [v0.1.0] - 2026-11-06

### Added
- Standalone zero-dependency Go module `github.com/ericsonweah/rawgo/primitives/highlight` (`v0.1.0`).
- First-class lexical tokenizers for Go, HTML (with embedded `<script>` JS/JSON, `<style>` CSS, and RawGo Blade `@directive` / `{{ ... }}` support), CSS, JavaScript, JSON/JSONC, Shell (`sh`/`bash`/`zsh`), SQL, and Plain Text.
- Exact byte-offset (`StartByte`, `EndByte`) and 1-based line/column (`StartLine`, `StartCol`, `EndLine`, `EndCol`) spans with byte-for-byte source reconstruction.
- Explicit language resolution, normalized aliases, filename/extension detection (`DetectByFilename`), and optional bounded heuristic detection (`DetectLanguage`) with uncertainty reporting.
- Custom language extension API (`LanguageTokenizer`, `Registry.RegisterLanguage`) with contiguous span validation.
- Server-rendered HTML (`RenderHTML`, `Highlight`, `HighlightString`, `HighlightInline`) with line numbers, line-range highlighting (`ParseLineRanges`), header bar, copy button, and atomic `io.Writer` semantics.
- Scoped adaptive Light/Dark/Forced-Colors CSS (`BuiltinCSS`, `CSSHandler`) and CSP-safe, idempotent vanilla JS enhancement (`BuiltinJS`, `JSHandler`).
