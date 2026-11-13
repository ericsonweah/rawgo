# `github.com/ericsonweah/rawgo/primitives/view`

Standalone, zero-dependency server-rendered `html/template` view engine, form helper suite, content-hashed static asset server, and vanilla CSS/JS progressive enhancement runtime for Go.

## Capabilities

- **Safe Server-Rendered Views**: Layouts, reusable partials, page compilation, and partial fragment rendering (`X-RawGo-Fragment`) with context-aware `html/template` escaping.
- **Form & Accessibility Helpers**: `csrfField`, `methodField`, `hasError`, `fieldError`, `oldValue`, `ariaInvalid`, and `asset`.
- **Content-Hashed Asset Pipeline (`AssetManager`)**: SHA-256 fingerprinted URLs (`/assets/rawgo.<hash>.css`), `ETag` / `304 Not Modified`, immutable `Cache-Control`, `X-Content-Type-Options: nosniff`, and path traversal containment.
- **Progressive Enhancement (`BuiltinCSS`, `BuiltinJS`, `BuiltinReactiveBootJS`)**: Native `:user-invalid` validation styling with `WeakMap` fallback and `aria-invalid` synchronization, `<dialog closedby="any">` light-dismiss with bounding-rect fallback, `@container` responsive data tables with sticky headers, password visibility toggles, double-post protection, live SSE (`EventSource`) updates, and `[data-raw-form]` View Transition swaps.
- **Isomorphic `@rawgo/reactive` Bridge**: `ReactiveStateEnvelope`, `HydrationBoundary`, `SerializeReactiveState`, `ReactiveStateScript` (`#__RAWNODE_STATE__` with `\u003c`, `\u2028`, `\u2029` escaping and 2 MiB limit), `ReactiveImportMap` (`<script type="importmap">`), `ReactiveImportMapCSPHash`, and `NewModuleDirHandler` for zero-bundler browser ESM serving.
- **Versioned Isomorphic View Language (`ViewContractVersion = "1.0.0"`)**:
  - Canonical view root configuration via `Engine.SetRoot(dir)`, `Engine.Root()`, `Engine.SetDevReload(enabled)`, and `Engine.DevReload()` supporting `.blade.html`, `.blade`, `.raw.html`, and `.html` logical view resolution (`layouts/`, `partials/`, `components/`, and page views) with strict path-traversal containment (`RAWGO_VIEW_PATH_TRAVERSAL`).
  - Deterministic diagnostics (`*ViewDiagnosticError`, `ValidateBladeTemplate`, `RenderBladeStringStrict`) with 1-based line/column source locations and explicit server-owned directive boundaries (`RAWGO_VIEW_SERVER_ONLY_DIRECTIVE` for `@php`, `@do`, `@live`, `@livewire`, `@liveQuery`, `@presence`, `@crdt`, `@liveScripts`, plus `Engine.MarkServerOnly(view, true)`).
  - Transitive browser-safe artifact builder (`Engine.BuildBrowserViewArtifact`, `RenderBrowserViewArtifactScript`, `Engine.BrowserArtifactHandler`) with composite `SHA-256` source revision (`Engine.ViewRevision`), ETag/`304 Not Modified`, `409 Conflict` revision skew detection (`RAWGO_VIEW_REVISION_MISMATCH`), and private hydration state redaction (`Engine.SetAllowedHydrationKeys`, `FilterBrowserHydrationState`).
  - Canonical HTML normalization (`NormalizeViewHTML`) matching browser `normalizeViewHtml` in `@rawgo/reactive`.

## Standalone Usage

```go
eng := view.NewEngine(nil, nil)
eng.SetRoot("resources/views")
eng.SetDevReload(true)
eng.SetAllowedHydrationKeys("incidents/edit", []string{"id", "title", "summary", "severity", "status"})

// Render on the server:
htmlOut, err := eng.RenderBladeFragment("partials/incident-preview-card", state)

// Build a browser-safe artifact with transitive partials/components and SHA-256 revision:
artifact, err := eng.BuildBrowserViewArtifact("partials/incident-preview-card", state)
```

## Isolated Verification

```sh
GOWORK=off GOPROXY=off go test -race -v ./...
GOWORK=off GOPROXY=off go test -bench=. -benchmem ./...
```
