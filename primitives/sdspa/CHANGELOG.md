# Changelog — `rawgo-sdspa`

## `v0.1.0` (2026-11-02)

Initial production-grade standalone primitive release candidate (`github.com/ericsonweah/rawgo/primitives/sdspa`):

- **Standalone Zero-Dependency Engine (`Engine`, `Config`)**:
  - `Engine.Wrap` HTTP middleware providing automatic HTML5 outlet extraction, `Vary` cache-safety headers, `Sec-Fetch-Site` Fetch Metadata defense, safe redirect validation, and session-epoch tracking.
  - `Engine.RenderPage` structured multi-outlet rendering skipping outer layout shell execution on same-layout SDSPA navigations (`ShouldRenderShell`).
  - Built-in serving of embedded vanilla ES2022 `client.js` and compositor-only `client.css` with SHA-256 `ETag` and `304 Not Modified` caching.
- **High-Efficiency Pure-Go HTML5 Scanner (`htmlscan.go`)**:
  - Handles HTML comments, void elements, `<script>`/`<style>`/`<textarea>`/`<title>` raw-text regions, `<head>` metadata/asset extraction, named outlets (`data-sdspa-outlet` & `data-raw-spa-outlet`), and `<template data-sdspa-oob>` swaps (`70.2 µs/op`, `50 allocs/op` on 17.5 KiB pages).
- **Resilient Vanilla Browser Runtime (`client.go`)**:
  - Same-origin link & progressive form interception (including `multipart/form-data` uploads, `422` validation focus/live-region announcements, `:user-invalid` -> `aria-invalid` bridge, and duplicate-submit protection).
  - Monotonic sequence IDs + `AbortController` cancellation preventing stale navigation races.
  - Keyed deterministic DOM morphing preserving focus, selection, scroll, `[data-sdspa-permanent]` elements, and bounded LRU `[data-sdspa-keep-alive]` subtrees (`content-visibility: hidden` + `inert`).
  - Pre-swap stylesheet/script asset gate with deterministic fallback to full browser navigation on asset load failure, network failure, or deployment version skew.
  - Directional View Transitions (`back`/`forward`), `popstate` scroll restoration, and bounded hover/viewport prefetching (`30` entries / `2 MiB`, `no-store` compliant).
- **Optional Real-Time SSE Broker (`sse.go`)**:
  - Opt-in `/_sdspa/events` endpoint supporting fail-closed `TopicAuthorizer`, `PushOOB`, `Invalidate`, `NotifyVersion`, `PushNavigate`, 128-event `Last-Event-ID` replay, heartbeats, and graceful `Shutdown(ctx)`.
