# Changelog — `github.com/ericsonweah/rawgo/primitives/admin`

## `v0.1.0` (2026-11-15)

- Initial release of standalone zero-dependency Back-Office & Structured CMS/Publishing Admin primitive.
- Added typed `ResourceSpec` CRUD, `MemoryDataStore`, atomic `FileDataStore`, and parameterized `SQLDataStore`.
- Added structured Block Studio CMS (`ContentItem`, `ContentBlock`, `ContentRevision`, `CompareRevisions`, `RollbackContent`, `PublishDueScheduled`), Taxonomies, Navigation Menus, Settings, and magic-byte MIME Media Library.
- Added WCAG 2.2 AA server-rendered HTML shell + strict-CSP zero-dependency CSS & ES module assets, HMAC-SHA256 CSRF, RBAC/tenant isolation, concurrency admission bulkhead, and fail-closed CRC32 NDJSON `FileAuditSink`.
