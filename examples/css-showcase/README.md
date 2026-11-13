# `examples/css-showcase`

Standalone `net/http` showcase for `github.com/ericsonweah/rawgo/primitives/css` (`v0.1.0`).

Demonstrates:
1. Direct stylesheet serving (`css.NewHandler`) with SHA-256 ETag, immutable fingerprinted URLs, and gzip negotiation.
2. Safe brand theme overrides (`css.BuildThemeCSS`) with `light-dark()` and `@media (prefers-color-scheme: dark)` fallbacks.
3. Simultaneous light (`.raw-theme-light`) and dark (`.raw-theme-dark`) theme scopes on a single page.
4. Accessible form controls, hints above inputs, and late validation (`:user-invalid`, `aria-invalid="true"`).
5. Responsive `@container (width < 600px)` data tables and RTL (`dir="rtl"`) logical properties.
6. Incremental adoption and legacy stylesheet coexistence (`/coexistence` using `rawgo-scoped.css` and `data-raw-coexist="scoped"`).

## Run & Verify

```bash
cd examples/css-showcase
CGO_ENABLED=0 GOWORK=off GOPROXY=off go test -v ./...
GOWORK=off GOPROXY=off go test -race ./...
```
