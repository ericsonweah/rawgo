# Changelog — `github.com/ericsonweah/rawgo/primitives/admin`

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
