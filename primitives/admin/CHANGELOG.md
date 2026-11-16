# Changelog — `github.com/ericsonweah/rawgo/primitives/admin`

## `v0.2.1` (2026-11-15)

- Upgraded Visual Block Studio with rich contextual controls (`heading` H2–H4 selector, `code` language selector, `callout` tone selector, `list` ordered `<ol>`/`<ul>` + multi-line items editor, `image` Media Library asset picker, custom block `attrs.input` parameter editor, `Duplicate` block action, live Word Count & Reading Time badge, and clickable Document Outline jump buttons).
- Added in-studio HTML **Revision Diff Inspector** (`?diff_from=...&diff_to=...`) with field/excerpt/ordered-list diff tracking, plus `DeleteContent` (`POST /admin/cms/{type}/{id}/delete` & `DELETE /admin/api/cms/{type}/{id}`).
- Added **Visual Navigation Menu Builder** (`data-rg-menu-builder` + 1-click "Load into Visual Builder"), hierarchical Taxonomy Parent `<select>` dropdown, child-guarded `DeleteTerm`, and exported `ListTerms` / `GetMenu` / `ListMenus` / `GetSettingsValues`.
- Added Command Palette `ArrowUp` / `ArrowDown` / `Enter` keyboard navigation, full query-parameter preservation across sortable columns/pagination/CSV exports, and Audit Trail resource/actor filtering + OWASP formula-safe `GET /admin/api/audit/export.csv`.

## `v0.2.0` (2026-11-15)

- Added relational `SQLCMSBackend` (`admin_cms_content`, `admin_cms_revisions`, `admin_cms_kv` for SQLite/PostgreSQL/MySQL) and `ClusterReplicator` + `SyncFromClusterReplicator` for multi-node linearizable consensus clusters.
- Added `CollabEngine` (`MemoryCollabEngine` & pluggable CRDT adapter) and `/admin/api/cms/{type}/{id}/collab` real-time collaborative editing & presence endpoints.
- Added `ThemeSpec` registry, interactive Light/Dark/Warm workspace switcher, `/admin/themes`, and stateless HMAC-SHA256 signed draft/theme preview URLs (`IssuePreviewToken`, `VerifyPreviewToken`, `GET /admin/preview?token=...`).
- Added `CustomBlockSpec` + strict CSP/XSS allowlist sanitizer `SanitizeCustomBlockHTML` for sandboxed custom block renderers.
- Added `SavedViewSpec` 1-click preset filter tabs and `ResourceWorkflowSpec` (`TransitionRecord`) state machines for any Back-Office Resource.

## `v0.1.0` (2026-11-15)

- Initial release of standalone zero-dependency Back-Office & Structured CMS/Publishing Admin primitive.
