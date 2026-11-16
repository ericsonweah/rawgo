# `primitives/admin` (`github.com/ericsonweah/rawgo/primitives/admin`)

Zero-third-party-dependency **Application Back-Office, Relational Admin, Form Builder, Multilingual Headless/Static CMS, Privacy Analytics & Collaborative Publishing Studio** primitive for Go (`v0.4.0`).

## Capabilities

1. **Layer 1 — Universal Application Back-Office**:
   - Typed `ResourceSpec` & `FieldSpec` registry (`text`, `textarea`, `number`, `boolean`, `select`, `email`, `url`, `slug`, `date`, `datetime`, `badge`, `json`, `media`) with server-side validation and accessible WCAG 2.2 AA `aria-invalid` / `aria-describedby` error bags.
   - 1-click `SavedViewSpec` preset filter/sort tabs and typed `ResourceWorkflowSpec` state machines (`TransitionRecordWorkflow` + `/transition` endpoints) on any Back-Office resource.
   - `DataStore` abstraction with built-in `MemoryDataStore`, atomic `FileDataStore`, and parameterized `SQLDataStore` (`*sql.DB` with strict SQL identifier allowlisting).
   - Search, discrete filters, sortable columns (`aria-sort`), pagination, row & bulk `ActionSpec`s with destructive confirmation, Light/Dark/Warm workspace theme switcher, and OWASP formula-safe CSV + JSON exports.
   - Dashboard KPI cards, server-rendered SVG sparklines, typed Settings groups, Global Command Palette search (`Cmd/Ctrl+K`), and fail-closed mandatory `AuditSink` (`MemoryAuditSink` & CRC32-verified `FileAuditSink`).
2. **Layer 2 — First-Class Structured CMS, Distributed Persistence & Collaborative Studio**:
   - Structured `ContentTypeSpec` (`post`, `page`, and custom typed schemas — no untyped EAV `wp_postmeta`).
   - Visual & JSON `ContentBlock` Studio (`paragraph`, `heading`, `quote`, `code`, `list`, `callout`, `image`, `divider`, plus extensible `CustomBlockSpec` renderers guarded by strict CSP/XSS HTML allowlist `SanitizeCustomBlockHTML`), live Document Outline jump rail, and multi-author `CollabEngine` presence/operation APIs.
   - Relational `SQLCMSBackend` (`SQLite`/`PostgreSQL`/`MySQL`) and linearizable multi-node `ClusterReplicator` (`ProposeAdminState` / `LinearizableReadAdminState`) for Raft-replicated CMS clusters.
   - Visual `ThemeSpec` registry (`/admin/themes`) and stateless HMAC-SHA256 signed Draft/Revision Preview tokens (`IssuePreviewToken` + `GET /admin/preview?token=...`).
   - Explicit editorial state machine (`draft -> in_review -> scheduled -> published -> archived`), deterministic `PublishDueScheduled(ctx, pr, now)` runner, immutable `ContentRevision` snapshots, `CompareRevisions` diffs, and audited `RollbackContent`.
   - Cycle-guarded hierarchical & flat Taxonomies, depth-guarded Navigation Menus, and magic-byte MIME + SHA-256 verified Media Library.
3. **Explicit Lifecycle & Security Defaults**:
   - Importing `primitives/admin` starts zero goroutines, opens zero network sockets, and mutates zero global state.
   - Enforces authentication by default (`AllowUnauthenticated: false`), stateless principal-bound HMAC-SHA256 CSRF tokens, strict CSP (`script-src 'self'; style-src 'self'`), request size caps, and bounded concurrency admission (`429 Too Many Requests`).
