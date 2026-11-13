# Changelog — `rawgo-css`

## `v0.1.0` (2026-11-06)

### Added
- Standalone `github.com/ericsonweah/rawgo/primitives/css` Go module (`go 1.27`) with zero third-party dependencies.
- Modular embedded stylesheets (`stylesheets/01-layers.css` through `07-utilities-and-print.css`) and pre-assembled single-file distributions (`stylesheets/rawgo.css` and `stylesheets/rawgo-scoped.css`).
- Three-tier `--raw-*` design token architecture verified for WCAG AA contrast (`VerifyDefaultTokenContrast`) in both light and dark modes.
- Safe runtime theme override generator (`BuildThemeCSS`, `ValidateTokenName`, `ValidateTokenValue`, `ValidateScopeSelector`) preventing CSS injection.
- Deterministic lexical CSS validator, analyzer, and minifier (`ValidateCSS`, `Minify`, `Analyze`).
- Selective profile and layer bundler (`BuildBundle` with `ProfileFull`, `ProfileScopedCoexistence`, `ProfileTokensOnly`, `ProfileCore`, `ProfileCustom`) with SHA-256 ETag and precomputed gzip payload.
- Standalone `net/http` stylesheet handler (`NewHandler`) with fingerprinted immutable caching, `If-None-Match` (`304 Not Modified`), `X-Content-Type-Options: nosniff`, and `Accept-Encoding: gzip` negotiation.
