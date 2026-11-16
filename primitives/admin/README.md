# `primitives/admin` (`github.com/ericsonweah/rawgo/primitives/admin`)

Zero-third-party-dependency **Application Back-Office & Structured CMS/Publishing Admin Panel** primitive for Go (`v0.1.0`).

## Capabilities

1. **Layer 1 — Universal Application Back-Office**:
   - Typed `ResourceSpec` & `FieldSpec` registry (`text`, `textarea`, `number`, `boolean`, `select`, `email`, `url`, `slug`, `date`, `datetime`, `badge`, `json`, `media`) with server-side validation and accessible WCAG 2.2 AA `aria-invalid` / `aria-describedby` error bags.
   - `DataStore` abstraction with built-in `MemoryDataStore`, atomic `FileDataStore`, and parameterized `SQLDataStore` (`*sql.DB` with strict SQL identifier allowlisting).
   - Search, discrete filters, sortable columns (`aria-sort`), pagination, row & bulk `ActionSpec`s with destructive confirmation, and OWASP formula-safe CSV + JSON exports.
   - Dashboard KPI cards, server-rendered SVG sparklines, typed Settings groups, Global Command Palette search (`Cmd/Ctrl+K`), and fail-closed mandatory `AuditSink` (`MemoryAuditSink` & CRC32-verified `FileAuditSink`).
2. **Layer 2 — First-Class Structured CMS & Publishing Studio**:
   - Structured `ContentTypeSpec` (`post`, `page`, and custom typed schemas — no untyped EAV `wp_postmeta`).
   - Visual & JSON `ContentBlock` Studio (`paragraph`, `heading`, `quote`, `code`, `list`, `callout`, `image`, `divider`) with XSS-safe HTML5 rendering and URL scheme guards.
   - Explicit editorial state machine (`draft -> in_review -> scheduled -> published -> archived`), deterministic `PublishDueScheduled(ctx, pr, now)` runner, immutable `ContentRevision` snapshots, `CompareRevisions` diffs, and audited `RollbackContent`.
   - Cycle-guarded hierarchical & flat Taxonomies, depth-guarded Navigation Menus, and magic-byte MIME + SHA-256 verified Media Library.
3. **Explicit Lifecycle & Security Defaults**:
   - Importing `primitives/admin` starts zero goroutines, opens zero network sockets, and mutates zero global state.
   - Enforces authentication by default (`AllowUnauthenticated: false`), stateless principal-bound HMAC-SHA256 CSRF tokens, strict CSP (`script-src 'self'; style-src 'self'`), request size caps, and bounded concurrency admission (`429 Too Many Requests`).
