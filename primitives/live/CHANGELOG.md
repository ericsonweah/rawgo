# Changelog

All notable changes to `github.com/ericsonweah/rawgo/primitives/live` are documented in this file.

The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and this module adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [0.1.0] - 2026-11-02

### Added
- **Standalone `github.com/ericsonweah/rawgo/primitives/live` Module**: Independent Go 1.27 primitive with zero third-party dependencies and zero sibling RawGo imports.
- **Component Model & Composition**: `Component`, `StatelessComponent`, `Mounter`, `Hydrater`, `Dehydrater`, `Updater`, `Unmounter`, `ActionAuthorizer`, `ConflictResolver`, `RoomSubscriber`, `ComponentBase`, and nested child composition via `RenderChild`.
- **Cached Reflection Metadata Engine**: Per-`reflect.Type` field & method signature caching (`typeMetaCache`) for fast state serialization, coercion, and action dispatch.
- **Self-Contained Client Runtime (`/_live/client.js`, `/_live/client.css`)**: Vanilla ES2022 keyed DOM morpher preserving input focus/selection/IME/scroll, native `<dialog closedby="any">` modals with light-dismiss fallback, `popover="manual"` toasts, centralized polite/assertive ARIA live regions, and `@container` responsive sticky data tables.
- **Multi-Transport Communication**: Native RFC 6455 WebSocket (`/_live`) with read/write deadlines and heartbeats, Server-Sent Events (`/_live/sse`) with `Last-Event-ID` bounded ring replay, stateless/recoverable HTTP JSON fallback (`POST /_live/action`), and non-JavaScript progressive-enhancement HTML `<form>` fallback (`POST /_live/action`).
- **Security Hardening**: Context-bound `HMAC-SHA256` + optional `AES-256-GCM` snapshot sealing (`SessionID`, `UserID`, `TenantID`, `Revision`, `ExpiresAt`), `PreviousSecrets` key rotation, CSRF protection, `Origin`/`Sec-Fetch-Site` validation, per-session token-bucket `RateLimiter`, 128-entry `IdempotencyRing`, and `SanitizeError` redaction.
- **Interactive Workflows & Real-Time Coordination**: `ErrorBag` & fluent `Validator`, generic `QueryTable[T]` (`DataTableState`), bounded `UploadRegistry`, `PresenceTracker`, scoped broadcasting (`BroadcastRoom`, `BroadcastUser`, `BroadcastSession`, `BroadcastComponentRefresh`, `BroadcastRoomRefresh`), race-free async `StartTask` + `Mutate`, and optional `PubSubAdapter` / `StateStore` extension interfaces.

### Migration & Compatibility Notes (`realtime.LiveHub` -> `live.Engine`)
- Existing `github.com/ericsonweah/rawgo/primitives/realtime` (`LiveHub`) contracts remain intact and hardened (`AuthorizeRoom`, `ExpiresAt`) so existing applications (`examples/opsboard`) require zero code changes.
- New applications and MVC components can adopt `github.com/ericsonweah/rawgo/primitives/live` (`mvc.App.LiveEngine` / `mvc.App.RegisterLiveComponent`) for standalone client assets, AEAD-sealed session-bound snapshots, SSE/HTTP/non-JS fallbacks, nested components, uploads, and presence.
