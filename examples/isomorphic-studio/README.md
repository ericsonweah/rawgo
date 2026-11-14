# RawGo Isomorphic Studio (`examples/isomorphic-studio`)

`isomorphic-studio` is RawGo's full-stack isomorphic showcase demonstrating Coherent Workflows 1 & 2 of the RawGo System and MVC Upgrade Program. It composes RawGo's standalone Go primitives, the integrated `mvc` framework, and the zero-dependency `@rawgo/frontend` ES module runtime with zero third-party packages, zero CGo (`CGO_ENABLED=0`), and zero bundlers.

## Architecture & Coherent Workflows Demonstrated

### Workflow 1 — Unified Blade Views, Epoch-Scoped SDSPA, Live Actions, Auth/Sanctum/OAuth2 & Admin Resources
1. **Canonical Shared Blade Templates (`resources/views/`)**:
   - `layouts/studio.blade.html`, `components/badge.blade.html`, and `studio/workspace.blade.html` exercising object-arrow (`{{ $user->name }}`), null-safe (`{{ $user?->profile?->bio ?? 'No bio' }}`), `<x-badge>`, `@if` / `@foreach`, and sanitized `@markdown ... @endmarkdown` directives.
   - Published deterministically via `GET /_view/manifest` with lossless `$rawgo_type` (`"money"` and `"int64"`) portable state encoding (`view.EncodePortableState` / `view.DecodePortableState`).
2. **Expressive Fluent Routing, `rawgo-sdspa` & `rawgo-live`**:
   - Fluent `/studio/...` route group with named routes (`studio.workspace`, `studio.live.counter`, `studio.proposals.store`, `studio.proposals.show`), parameter regex constraints, and `mvc.BindAuthorizedModel`.
   - `GET /studio/workspace` serves full HTML SSR on initial loads and minimal `X-RawGo-SPA-Partial: 1` outlet fragments on `rawgo-sdspa` navigations.
   - `GET /studio/live-counter` + `POST /_live/action` execute server-authoritative `StudioProposalCounterComponent` state transitions with signed snapshots and CSRF protection.
3. **Starter Auth, Sanctum PATs, OAuth2/OIDC Discovery & Permission-Scoped Admin**:
   - Registration (`/auth/register`), signed email verification (`/auth/email/verify`), password login, Sanctum personal access tokens (`/api/auth/tokens`) enforced by `app.TokenCan("studio:read" | "studio:write")`, and RFC 9700 OAuth2 PKCE `S256` + OIDC discovery (`/.well-known/openid-configuration`).
   - `studio_proposals` `AdminResourceRegistry` enforcing RBAC (`admin.studio_proposals`), mass-assignment allowlisting, `confirm=true` destructive delete guards, and a custom `approve` action recording secret-redacted mandatory audit entries in `app.Journal`.
4. **Markdown Mail, Durable Notification Inbox & Authorized Realtime**:
   - Branded Markdown email rendering (`mail.RenderMarkdownLayout` + `app.EnqueueMarkdownMail`), recipient-isolated `app.NotificationInbox` (`/api/notifications/inbox`), and `app.AuthorizeRealtimeTopic`-guarded `PublishRealtimeUpdate`.

### Workflow 2 — Persistent Hybrid SQLite + `rawmongo` Outbox, Drift Reconciliation & Durable Queue
1. **Typed Changesets & Query Plan Inspection**:
   - `store.Changeset[StudioHybridProposal]` blocks guarded/unknown fields (`store.ErrMassAssignmentBlocked`).
   - `GET /studio/query-plan` inspects both pure-Go SQLite `EXPLAIN QUERY PLAN` (`idx_studio_hybrid_tenant_status`) and `store.Model[StudioHybridProposal].InspectPlan`.
2. **Transactional Outbox & Read-Model Reconciliation**:
   - `CommitHybridProposal` atomically commits authoritative rows in pure-Go SQLite alongside `app.HybridOutbox.EnqueueInSQLTx` (verifying zero leaked outbox rows or `AfterCommit` callbacks on rollback).
   - `FlushHybridOutboxOnce` (`POST /studio/outbox/flush`) projects pending entries idempotently into `rawmongo`, and `ReconcileHybridProjections` (`POST /studio/outbox/reconcile?repair=true`) detects and repairs drifted or orphaned documents.
3. **Durable Background Queue & Progressive Browser Baseline**:
   - Background `studio.proposal.index` jobs execute on `app.Queue` with WAL crash/reopen recovery, while `GET /` preserves 100% of the Universal View, SchemaValidator, RawGoEditor, UniversalEventFabric v3, Zenith WCAG 2.2 AA, and Headless Chrome checks.

## Running & Testing

```sh
# Run the complete end-to-end test suite (standalone hermetic mode, zero CGo)
cd examples/isomorphic-studio
CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...

# Launch the interactive server on http://127.0.0.1:8095
CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run .
```
