# `rawgo.local/primitives/view`

Standalone, zero-dependency server-rendered `html/template` view engine, form helper suite, content-hashed static asset server, and vanilla CSS/JS progressive enhancement runtime for Go.

## Capabilities

- **Safe Server-Rendered Views**: Layouts, reusable partials, page compilation, and partial fragment rendering (`X-RawGo-Fragment`) with context-aware `html/template` escaping.
- **Form & Accessibility Helpers**: `csrfField`, `methodField`, `hasError`, `fieldError`, `oldValue`, `ariaInvalid`, and `asset`.
- **Content-Hashed Asset Pipeline (`AssetManager`)**: SHA-256 fingerprinted URLs (`/assets/rawgo.<hash>.css`), `ETag` / `304 Not Modified`, immutable `Cache-Control`, `X-Content-Type-Options: nosniff`, and path traversal containment.
- **Progressive Enhancement (`BuiltinCSS`, `BuiltinJS`)**: Native `:user-invalid` validation styling with `WeakMap` fallback and `aria-invalid` synchronization, `<dialog closedby="any">` light-dismiss with bounding-rect fallback, `@container` responsive data tables with sticky headers, password visibility toggles, double-post protection, and live SSE (`EventSource`) updates.

## Isolated Verification

```sh
GOWORK=off GOPROXY=off go test -race -v ./...
```
