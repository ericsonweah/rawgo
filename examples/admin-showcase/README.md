# `examples/admin-showcase`

Standalone ordinary-Go reference application demonstrating `github.com/ericsonweah/rawgo/primitives/admin` (`v0.5.0`) mounted directly on standard library `net/http.ServeMux` with **zero MVC imports** and **zero third-party dependencies** — featuring:

- **1:1 WordPress `wp-admin` + Gutenberg Block Editor + `wp-login.php` + V8 Server-Driven SPA (`X-RawGo-SPA`)**: Persistent `#wpadminbar` shell (with live Production/Staging sandbox indicator and Edge Cache meter), multi-outlet navigation (`#adminmenu`, `#wpbody-content`), content edit locks, and SSE real-time updates (`/admin/api/events`).
- **V10 Enterprise Backups, 3-Way CoW Staging & Surrogate-Key Edge Performance OS**:
  - **Tools → Backups & Continuity (`/admin/tools-backups`)**: Seeded `Initial Launch Baseline` + `V9 Storage & Docs Incremental` RFC 9162 Merkle-verified S3 snapshots showing content-addressed leaf deduplication (`0` bytes transferred for unchanged chunks), live integrity probes, non-destructive restore dry-runs, and `<1ms` off-lock staged atomic restore + one-step undo.
  - **Tools → Staging & Cloning (`/admin/tools-staging`)**: Seeded `q4-launch-sandbox` Copy-on-Write sandbox staging a modified headline/callout post, a dedicated Q4 enterprise landing page, `Midnight Ops` theme activation, and header navigation edits with 3-way structural line-hunk diffs, conflict guards, selective promotion preserving live comments/users, and portable `.zip` clone bundles.
  - **Settings → Performance & Edge Cache (`/admin/settings-performance`)**: Public storefront wrapped with `panel.WrapPublicEdgeCache(...)` and `admin.RecordEdgeSurrogateKeys(...)` (`archive:home`, `post:<id>`, `type:<slug>`, `theme:active`) delivering `X-RawGo-Edge-Cache: HIT|MISS|STALE|BYPASS`, `Cache-Tag`, strong `ETag` (`304`), `gzip`, LCP `fetchpriority="high"` + `Link: rel=preload; as=image` hints, conservative Speculation Rules, Web-Cache-Deception session cookie `BYPASS`, and pre-warmed KPI telemetry.
- **V9 Enterprise Storage Offload, Virtual Folders/Versioning & Document Libraries**:
  - In-process AWS Signature V4 S3 endpoint (`admin.NewS3MockHandler()`) with seeded `Local Primary`, `Cloud S3 Offload + CDN` (`tiered_offload`), and `AES-256-GCM Encrypted Legal Vault` storage profiles plus live SigV4 connection probes (`/admin/settings-storage`).
  - Priority storage routing rules, hierarchical virtual `MediaFolder`s (`Brand Assets` -> `Press Kits`, `Legal & Architecture`) + dynamic Smart Views (`Cloud Offloaded Media`, `Encrypted Vault Files`), CSP-safe SVG focal-point picker, and immutable `v1 -> v2` file version history & rollback (`/admin/media-folders`).
  - Curated `Public Press Kit` (`/admin/dl/public-press-kit`) and role/signed-link gated `Subscriber Research Vault` (`/admin/dl/subscriber-research-vault`) Document Libraries with reactive search/sort, RFC 9110 `206 Partial Content` byte-range streaming, expiring HMAC download links, and Zip-Slip-safe bulk `.zip` bundles.
- **V7 Enterprise CPT Pro + ACF Pro Suite**: `Customers` & `Case Studies` CPTs, `Industries` taxonomy, Sortable Repeaters, Flexible Content layouts, Bidirectional Relationships, Conditional Logic, Field-Level RBAC, and `Brand & CTA` Options Page.
- **Full-Site Block Theme (`theme.json` v3), Multilingual `i18n` (`/?lang=es`), Zero-Cookie Privacy Analytics, Editorial Co-Pilot, Relational Resources (`services` -> `deployments`), Forms, RSS/Atom/JSON Feeds, Headless Delivery API, and `.tar.gz` Static Site Exporter.**

## Run Tests

```sh
CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -race -count=1 ./...
```
