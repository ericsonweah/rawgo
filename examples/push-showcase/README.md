# `examples/push-showcase` — Standalone Web Push Browser & Server Reference

An ordinary Go `net/http` application consuming **only** [`github.com/ericsonweah/rawgo/primitives/push`](file:///Users/ericsonweah/Sites/projects/GoLang/RawGo/primitives/push) (zero MVC, zero sibling primitives, zero third-party packages) to demonstrate end-to-end standards-based Web Push (`RFC 8030`, `RFC 8188`, `RFC 8291`, `RFC 8292`, and W3C Push API).

## Demonstrated Capabilities

1. **Explicit User Gesture & Feature Detection**: Server-rendered HTML UI (`GET /`) and vanilla JS helper (`/push-client.js`) checking `window.isSecureContext`, `navigator.serviceWorker`, `window.PushManager`, and `window.Notification`, handling `default`/`granted`/`denied`/`unsupported` states cleanly.
2. **Service Worker Lifecycle & Safe Notification Rendering**: Root-scoped `/sw.js` (`Service-Worker-Allowed: /`, `Cache-Control: no-cache`) using `event.waitUntil(...)` for both `push` (`self.registration.showNotification`) and `notificationclick` (same-origin path validation + window focus/open).
3. **Authenticated Tenant/User Binding & CSRF Defense**: Subscriptions are bound to the server-authenticated `(TenantID, UserID)` session cookie; forged `user_id`/`tenant_id` fields and missing `X-CSRF-Token` headers are rejected with `403 Forbidden`.
4. **Automatic Stale Cleanup & Revisit Reconciliation**: Subscriptions returning `404 Not Found` or `410 Gone` are automatically pruned via `SubscriptionLifecycleHook.OnStaleSubscription`. On page revisit, `/api/push/reconcile` detects retired VAPID signing keys and triggers transparent browser resubscription (`should_resubscribe: true`).

## Run & Verify

```sh
cd examples/push-showcase
GOWORK=off GOPROXY=off GOTOOLCHAIN=local go test -race -v ./...
GOWORK=off GOPROXY=off GOTOOLCHAIN=local go run .
```
