# Sovereign Press (`examples/sovereign-press`)

**Sovereign Press** is RawGo's flagship turnkey WordPress/Ghost-class multilingual publication, member community, and newsletter platform composed with **100% zero third-party dependencies**.

## Architecture & Capabilities

- **Core MVC + `mvc/packs/admin` (`v0.4.0`)**: Pure-Go SQLite3 (`CGO_ENABLED=0`), BM25F full-text search, 32-dim HNSW semantic vector recommendations, AI Editorial Co-Pilot, WASI-sandboxed custom blocks, Peritext + MoveTree CRDT collaborative editing, and Model Context Protocol (`/_packs/admin/mcp`).
- **Multilingual Publishing (`en` + `es`)**: Localized slugs, blocks, RFC 9110 `Accept-Language` content negotiation, `hreflang` SEO link tags, OpenGraph + Schema.org JSON-LD, RSS 2.0, Atom 1.0, JSON Feed 1.1, and XML Sitemap 0.9.
- **Session Auth & RBAC**: Argon2id/PBKDF2 password hashing, CSRF-protected login/registration, and seamless principal resolution across both the public storefront and `/admin` Editorial Studio.
- **Workflow-Moderated Reader Comments**: Public comment submissions enter SQLite `comments` in `pending` state and appear publicly only after an Editor transitions them (`pending -> approved`) in `/admin/resources/comments`.
- **Queued Markdown Newsletters & Zero-Cookie Privacy Analytics**: Background `primitives/queue` workers compose responsive HTML + plain-text emails via `primitives/mail`, while daily-salted SHA-256 beacons track views and read-completions with zero cookies or PII.

## Quick Start

```sh
# Run end-to-end selfcheck
CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run . selfcheck

# Launch live server on http://127.0.0.1:8096
CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run . serve
```
