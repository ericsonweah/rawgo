# Publication & Release Readiness Checklist (`rawgo-code-highlighter` `v0.1.0`)

- [x] **Independent Go Module**: `primitives/highlight/go.mod` (`module github.com/ericsonweah/rawgo/primitives/highlight`, `go 1.27`) with zero `require` or `replace` directives.
- [x] **Zero Third-Party & Zero Sibling Dependencies**: Verified via `GOWORK=off go list -m all` and isolated `/tmp` copy build/test.
- [x] **Zero Import Side Effects**: Package initialization starts no goroutines, opens no sockets/files, and mutates no global state.
- [x] **Language Matrix Verified**: Go, HTML (+ embedded JS/JSON/CSS + Blade), CSS, JavaScript, JSON/JSONC, Shell, SQL, and Plain Text verified for contiguous spans and exact source reconstruction.
- [x] **Security & Escaping Verified**: Fuzz-tested (`FuzzRenderHTMLSecurity`) and unit-tested against `<script>`, `</script>`, `onerror=`, `javascript:`, entity double-escaping, and broken custom tokenizers.
- [x] **Modern Web & Accessibility Compliance**: Scoped `.rg-code` CSS with `light-dark()`, `prefers-color-scheme`, `forced-colors: active`, `scrollbar-width: thin`, `>= 24x24px` interactive targets, `:focus-visible`, `aria-live="polite"`, and non-selectable `::before` line numbers.
- [x] **License & Documentation**: `LICENSE` (MIT), `README.md`, `LANGUAGE_MATRIX.md`, `SECURITY.md`, `PERFORMANCE.md`, `CHANGELOG.md`.
- [x] **Local Release Candidate Only**: No remote repository push or external tag publication performed (awaiting owner module namespace decision).
