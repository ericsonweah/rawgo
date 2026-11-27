# `examples/search-showcase` — Standalone `github.com/ericsonweah/rawgo/primitives/search` Reference App

Demonstrates direct standalone usage of `github.com/ericsonweah/rawgo/primitives/search` (`v0.1.0`) on Go's standard `net/http` without importing `github.com/ericsonweah/rawgo/mvc`:

- `GET /?q=...&domain=...` — Server-rendered HTML search page with Okapi BM25F ranking, facet filtering, and XSS-safe `<mark>` snippet highlighting.
- `GET /api/search?q=...` — JSON search API returning ranked hits, highlights, and domain/version facet counts.
- `POST /api/documents` — Live document indexing into memory or durable WAL/snapshot storage (`SEARCH_DATA_DIR`).

## Verification

```sh
GOWORK=off GOPROXY=off CGO_ENABLED=0 GOTOOLCHAIN=local go test -race -v ./...
```
