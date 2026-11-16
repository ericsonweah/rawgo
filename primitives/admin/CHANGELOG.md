# Changelog — `github.com/ericsonweah/rawgo/primitives/admin`

## `v0.2.0` (2026-11-15)

- Added relational `SQLCMSBackend` (`admin_cms_content`, `admin_cms_revisions`, `admin_cms_kv` for SQLite/PostgreSQL/MySQL) and `ClusterReplicator` + `SyncFromClusterReplicator` for multi-node linearizable consensus clusters.
- Added `CollabEngine` (`MemoryCollabEngine` & pluggable CRDT adapter) and `/admin/api/cms/{type}/{id}/collab` real-time collaborative editing & presence endpoints.
- Added `ThemeSpec` registry, interactive Light/Dark/Warm workspace switcher, `/admin/themes`, and stateless HMAC-SHA256 signed draft/theme preview URLs (`IssuePreviewToken`, `VerifyPreviewToken`, `GET /admin/preview?token=...`).
- Added `CustomBlockSpec` + strict CSP/XSS allowlist sanitizer `SanitizeCustomBlockHTML` for sandboxed custom block renderers.
- Added `SavedViewSpec` 1-click preset filter tabs and `ResourceWorkflowSpec` (`TransitionRecord`) state machines for any Back-Office Resource.

## `v0.1.0` (2026-11-15)

- Initial release of standalone zero-dependency Back-Office & Structured CMS/Publishing Admin primitive.
