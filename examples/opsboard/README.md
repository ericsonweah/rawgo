# `github.com/ericsonweah/rawgo/examples/opsboard` — RawGo OpsBoard

Flagship full-stack MVC reference application built on `github.com/ericsonweah/rawgo/mvc` and all 15 RawGo standalone primitives.

## Capabilities Demonstrated End-to-End

1. **Configuration & Startup Validation**: Validates `APP_SECRET`, `DATA_DIR`, `HTTP_ADDR`, and redacts secrets in logs.
2. **Authentication & Session Fixation Defense**: PBKDF2-SHA256 password verification, session ID rotation on login (`Regenerate`), and server-side revocation on logout (`Destroy`).
3. **RBAC & Resource Ownership Authorization**: Role permissions (`admin`, `member`, `viewer`) + resource-level ownership policy (`incident.modify`) preventing cross-user edits, deletes, attachment downloads, or notification reads.
4. **Forms, Validation, & Safe Views**: Server-rendered HTML forms with CSRF tokens, `_method` spoofing, field-level validation feedback, safe `Old` input repopulation, `idempotency_key` duplicate-submission defense, and context-aware XSS escaping.
5. **Durable Persistence & Schema Migrations**: 3 versioned migrations on `primitives/store` with WAL crash recovery and checksum verification.
6. **Cache & Authoritative Invalidation**: Dashboard metrics cached via `Cache.Remember` and invalidated via tag `"incidents"` on mutation.
7. **Background Jobs & Periodic Scheduler**: Asynchronous incident digest export (`incident.export_digest`) on `primitives/queue` + scheduled expired-session cleanup on `primitives/queue.Scheduler`.
8. **Domain Events, Multi-Channel Notifications & Native SMTP Mail**: `incident.created` events fan out through `primitives/event` to `primitives/notify` (`in_app`, `mail` over real SMTP wire protocol, and `realtime` SSE).
9. **Real-Time SSE Streaming**: Live updates over `/events/stream` with per-topic authorization and `Last-Event-ID` replay.
10. **Contained File Attachments**: Multipart upload and download streaming with path traversal rejection, size limits, MIME sniffing, and owner authorization.
11. **Full Isomorphic `@rawgo/frontend` Stack**:
    - **Universal View Hydration (`UniversalViewRuntime`)**: SHA-256 verified descriptor and public state envelope (`uv-opsboard-dashboard`).
    - **Shared Isomorphic Validation (`IncidentReportInput` ↔ `SchemaValidator.js`)**: Exported via `/api/opsboard/isomorphic-schema` and embedded on `/dashboard`.
    - **Live Control Plane v5 (`LiveBrowserControlPlane.js` & `LiveFormController.js`)**: Mounted at `#ops-live-cp-incident` alongside WebSocket `@live('ops-live-triage')`.
    - **Rich Incident Postmortem Editor (`<raw-editor>` & `<docs-code>`)**: Collaborative postmortem runbook (`opsboard-postmortem`) backed by `/api/editor/opsboard-postmortem/ops` and syntax-highlighted runbook CLI snippets.
    - **Universal Event Fabric v3 (`BrowserEventFabric.js` & `WebEventCrypto.js`)**: Bidirectional `HMAC-SHA256` event verification between Go `event.Bus` (`/api/opsboard/fabric-handshake`) and browser `WebCrypto` (`POST /api/events/fabric`).

## Running Locally

```sh
cd examples/opsboard
GOWORK=off go run ./cmd/opsboard
```

Default seeded accounts:
- `alice@ops.rawgo.local` / `AlicePassword!123` (`member`)
- `bob@ops.rawgo.local` / `BobPassword!123` (`member`)
- `viewer@ops.rawgo.local` / `ViewerPassword!123` (`viewer`)
- `admin@ops.rawgo.local` / `AdminPassword!123` (`admin`)
