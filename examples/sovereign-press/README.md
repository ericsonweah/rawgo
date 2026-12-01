# Sovereign Press (`examples/sovereign-press`)

**Sovereign Press** is RawGo's flagship turnkey WordPress/Ghost-class multilingual publication, member community, research document library, and newsletter platform composed with **100% zero third-party dependencies**.

## Architecture & Capabilities

- **Core MVC + `mvc/packs/admin` (`v0.5.0`)**: Pure-Go SQLite3 (`CGO_ENABLED=0`), 1:1 WordPress `wp-admin` + Gutenberg Block Editor + `wp-login.php` sign-in, V8 Server-Driven SPA (`X-RawGo-SPA`) + SSE live presence, Enterprise CPT Pro + ACF Pro Suite (`Investigative Dossiers` CPT, `Research Topics` taxonomy, Sortable Repeater Primary Sources, and `Editorial Policy` Options Page), Full-Site Block Theme Global Styles (`theme.json` v3) + `/admin/site-editor`, logged-in front-end `#wpadminbar`, BM25F full-text media & article search, 32-dim HNSW semantic vector recommendations, AI Editorial Co-Pilot, WASI-sandboxed custom blocks, Peritext + MoveTree CRDT collaborative editing, and Model Context Protocol (`/_packs/admin/mcp`).
- **V10 Continuity Backups, Editorial CoW Staging & Surrogate-Key Edge Cache**:
  - `PackContinuityEdgeBridge` composing `primitives/cache` (`PolicyWTinyLFU` + durable CRC32 `FileBackend` L2 cache + 32-shard `O(K)` tag invalidation), `primitives/assets` (`ReleaseID` + `sha256-...` SRI release attestation), Ed25519 RFC 9162 Signed Tree Head (`STH`) signatures, Myers `O(ND)` line diffs, and online consistent `primitives/sqlite` (`VACUUM INTO`) hot snapshot backups.
  - Seeded **Initial Edition Baseline** Merkle-verified snapshot (`/admin/tools-backups`) and **Next Edition Editorial Desk** (`next-edition-desk`) Copy-on-Write staging sandbox (`/admin/tools-staging`) with selective promotion preserving live reader comments and member accounts.
  - Public publication routes (`/`, `/posts/:slug`, `/pages/:slug`) wrapped with `panel.WrapPublicEdgeCache(...)` + `RecordEdgeSurrogateKeys` (`archive:home`, `post:<id>`, `type:post|page`, `theme:active`, `resource:comments`) delivering anonymous `HIT`/`MISS`/`ETag` `304`/LCP `fetchpriority="high"` hints, strict Web-Cache-Deception session cookie `BYPASS` for signed-in members, and surgical cache invalidation on article publish or comment moderation (`/admin/settings-performance`).
- **V9 Enterprise Storage, Virtual Folders/Versioning & Member Document Library**:
  - `PackStorageBridge` backed by `primitives/storage` (`rawgo-fs` `MountManager`, `S3Disk`, `CASDisk`, `EncryptedDisk`, `TieredDisk`, `ReplicatedDisk`, `VersionedDisk`, `QuotaDisk`) + authenticated RFC 4918 WebDAV Drive (`/_packs/admin/webdav/*`).
  - Automatic 64-bit wavelet/DCT perceptual hashing (`wph:<hex>`) and multi-size responsive PNG derivatives (`thumb` `320px`, `medium` `768px`) via `primitives/image`.
  - Seeded **Member Whitepapers & Briefings** Document Library (`/admin/dl/member-whitepapers`) with hierarchical virtual folders (`Press Media & Briefings` -> `Research Whitepapers`), `v1 -> v2` versioned PDF whitepapers inside an AES-256-GCM encrypted vault, RBAC role gating (`reader`/`editor`/`admin`), expiring HMAC signed download links, RFC 9110 `206 Partial Content` byte-range streaming, and bulk `.zip` bundles.
- **Multilingual Publishing (`en` + `es`)**: Localized slugs, blocks, RFC 9110 `Accept-Language` content negotiation, `hreflang` SEO link tags, OpenGraph + Schema.org JSON-LD, RSS 2.0, Atom 1.0, JSON Feed 1.1, and XML Sitemap 0.9.
- **Session Auth, RBAC, Moderated Reader Comments, Queued Markdown Newsletters & Zero-Cookie Privacy Analytics.**

## Quick Start

```sh
# Run end-to-end selfcheck
CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run . selfcheck

# Run full race test suite
CGO_ENABLED=0 go test -race -count=1 ./...

# Launch live server on http://127.0.0.1:8096
CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run . serve
```
