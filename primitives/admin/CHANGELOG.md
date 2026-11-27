# Changelog — `github.com/ericsonweah/rawgo/primitives/admin`

## `v0.5.0` (2026-11-16)

- **WordPress-Familiar Admin Shell, Screen Options & Dashboard**: Upgraded admin shell with WordPress-ordered sidebar navigation & contextual submenus, collapsible sidebar, mobile `<dialog closedby="any">` navigation drawer, top admin toolbar (`Visit Site`, `+ New`, pending comments badge, search, Command Palette, live connection pill, user menu), breadcrumbs, undoable notices, Contextual Help drawers, per-user persisted `ScreenPreference` (`Screen Options`), and real-data Dashboard panels (`At a Glance`, `Quick Draft`, `Activity`, `Site Health Status`).
- **Editorial Reliability, Quick/Bulk Edit & Expanded Block Studio**: Added `StatusTrash` (`TrashContent`, `RestoreContent`, `EmptyTrash`), status filter tabs with counts (`All`, `Mine`, `Published`, `Draft`, `Pending`, `Scheduled`, `Trash`), inline `QuickUpdateContent` (`Quick Edit`), `BulkContentAction` (`Bulk Edit`), visibility (`public`, `private`, `password`), sticky posts, comment status, menu order, per-user `SaveAutosave` / `RestoreAutosave`, optimistic concurrency (`BaseRevision` -> HTTP `409 EditConflictError` preserving autosaves), `table`/`button`/`columns`/`markdown` blocks, `/` slash block inserter, Media Library modal picker, and explicit `StartScheduler(ctx, interval)` with startup catch-up recovery.
- **Grid/List Media Library & Resumable Chunked Uploads**: Added Grid/List media views, MIME & month filters, `UpdateMediaDetails` (`Title`, `AltText`, `Caption`, `Description`), `FindMediaUsage` + reference-guarded `SafeDeleteMedia`, and resumable chunked upload sessions (`InitMediaUploadSession`, `GetMediaUploadSession`, `AppendMediaUploadChunk`, `CompleteMediaUploadSession`, `AbortMediaUploadSession`).
- **Users, Roles, Capabilities & Threaded Comments Moderation**: Added WordPress role personas (`Administrator`, `Editor`, `Author`, `Contributor`, `Subscriber` + custom `RoleSpec`s), PBKDF2-HMAC-SHA256 user accounts (`/admin/users`, `/admin/profile`, `/admin/roles`), session epoch revocation, content reassignment on deletion, server-side capability & ownership enforcement, and threaded `Comment` moderation (`/admin/comments`, `PublicCommentHandler`, inline admin replies, honeypot, rate limit, `comment_max_links`, moderation/disallowed keywords).
- **Settings Tabs, WordPress WXR 1.2 Import/Export & Site Health**: Added `General`, `Writing`, `Reading`, `Discussion`, `Media`, and `Permalinks` settings groups, `ExportPortableJSON` / `ImportPortableJSON`, `ExportWXR12XML` / `ImportWXR12XML` (with `DryRun` validation & HTML sanitization), and actionable `RunSiteHealthReport` (`/admin/tools/site-health`).

## `v0.4.0` (2026-11-15)

- **Multilingual `i18n` Publishing & `hreflang` SEO**: Added `LocaleSpec`, `ContentTranslation`, `SaveContentTranslation`, `ResolveContentLocalized`, `RenderHreflangLinksHTML`, in-studio Locale Variant tabs (`?locale=...`), localized Headless Delivery (`?locale=...`), and multi-locale Static Site generation (`/<locale>/posts/<slug>/index.html`).
- **Privacy-First Content Analytics**: Added zero-cookie, daily-salted SHA-256 engagement & read-completion beacon (`POST /admin/beacon`, `RecordAnalyticsEvent`, `AnalyticsReport`), `/admin/analytics` SVG dashboard, and `@rawgo/frontend/admin` `AdminPrivacyBeaconClient`.
- **Pluggable AI Editorial Co-Pilot**: Added `EditorialAssistant` interface, offline `HeuristicEditorialAssistant` (extractive summaries, keyword tags, SEO metadata, starter outlines, readability diagnostics), `POST /admin/api/ai/assist`, and in-studio Editorial Co-Pilot controls.

## `v0.3.0` (2026-11-15)

- **Headless Content Delivery, Feeds, Sitemaps & SEO**: Added stateless HMAC-SHA256 `IssueDeliveryToken` / `VerifyDeliveryToken`, ETag-cached (`304 Not Modified`) read-only `/admin/delivery/...` API, RSS 2.0 (`RenderRSS20Feed`), Atom 1.0 (`RenderAtom10Feed`), JSON Feed 1.1 (`RenderJSONFeed11`), XML Sitemap 0.9 (`RenderXMLSitemap`), `PublicSyndicationHandler`, and OpenGraph/Twitter/JSON-LD `RenderContentSEOHeadHTML`.
- **Relational Back-Office & Form Builder**: Added `BelongsToSpec` foreign-key dropdowns + referential integrity validation (`EnforceExists`), inline `HasManySpec` child sub-tables with 1-click prefill creation links, and first-class `FormSpec` / `FormSubmission` Form Builder (`/admin/forms`, `PublicFormHandler`, honeypot anti-spam trap, sliding-window rate limiter, and CSV submission export).
- **Signed Webhooks & Zero-Dependency Static Site Exporter**: Added SSRF-guarded HMAC-SHA256 outbound webhooks (`RegisterWebhook`, `DispatchWebhooks`, `VerifyWebhookSignature`, `/admin/webhooks`) and pure-Go static HTML/CSS/Media/Feed site compiler (`ExportStaticSite` & `.tar.gz` streaming `ExportStaticSiteTARGZ`).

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
