# `rawgo.local/primitives/view`

Standalone, zero-dependency server-rendered `html/template` view engine, form helper suite, content-hashed static asset server, and vanilla CSS/JS progressive enhancement runtime for Go.

## Capabilities

- **Safe Server-Rendered Views**: Layouts, reusable partials, page compilation, and partial fragment rendering (`X-RawGo-Fragment`) with context-aware `html/template` escaping.
- **Form & Accessibility Helpers**: `csrfField`, `methodField`, `hasError`, `fieldError`, `oldValue`, `ariaInvalid`, and `asset`.
- **Content-Hashed Asset Pipeline (`AssetManager`)**: SHA-256 fingerprinted URLs (`/assets/rawgo.<hash>.css`), `ETag` / `304 Not Modified`, immutable `Cache-Control`, `X-Content-Type-Options: nosniff`, and path traversal containment.
- **Progressive Enhancement (`BuiltinCSS`, `BuiltinJS`, `BuiltinReactiveBootJS`)**: Native `:user-invalid` validation styling with `WeakMap` fallback and `aria-invalid` synchronization, `<dialog closedby="any">` light-dismiss with bounding-rect fallback, `@container` responsive data tables with sticky headers, password visibility toggles, double-post protection, live SSE (`EventSource`) updates, and `[data-raw-form]` View Transition swaps.
- **Isomorphic `@rawgo/reactive` Bridge**: `ReactiveStateEnvelope`, `HydrationBoundary`, `SerializeReactiveState`, `ReactiveStateScript` (`#__RAWNODE_STATE__` with `\u003c`, `\u2028`, `\u2029` escaping and 2 MiB limit), `ReactiveImportMap` (`<script type="importmap">`), `ReactiveImportMapCSPHash`, and `NewModuleDirHandler` for zero-bundler browser ESM serving.

## Isolated Verification

```sh
GOWORK=off GOPROXY=off go test -race -v ./...
```
