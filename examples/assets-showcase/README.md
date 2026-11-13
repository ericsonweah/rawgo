# `examples/assets-showcase` — Standalone `rawgo-assets` Consumer

This ordinary Go application imports `github.com/ericsonweah/rawgo/primitives/assets` directly without RawGo MVC or any other RawGo primitive.

## What It Demonstrates

1. **Reproducible Preparation (`assets.Prepare`)**: Rewrites ES module `import` and CSS `@import`/`url()` graphs, computes SHA-256 content fingerprints, generates W3C Subresource Integrity (`sha256-...`) digests, and writes deterministic `.gz` and `.zz` precompressed sidecars.
2. **Standard `html/template` Integration (`Resolver.FuncMap()`)**: Renders `<link rel="preload" as="font">`, `<link rel="stylesheet" integrity="...">`, and `<script type="module" integrity="...">` tags with contextual escaping.
3. **RFC 9110 HTTP Serving (`assets.Server`)**: Verifies `Accept-Encoding: gzip` negotiation, representation-specific `ETag` `304 Not Modified`, and `206 Partial Content` byte ranges.
4. **Rolling Upgrade & Rollback**: Publishes Release V2, verifies cached V1 HTML can still fetch V1 fingerprinted assets during the transition window, and rolls back to Release V1.

## Run Commands

```bash
cd examples/assets-showcase
GOWORK=off go test -v -race ./...
GOWORK=off go run .
```
