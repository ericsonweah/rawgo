# `examples/pwa-showcase` — Standalone `rawgo-pwa` Consumer Application

`examples/pwa-showcase` demonstrates consuming `github.com/ericsonweah/rawgo/primitives/pwa` directly inside an ordinary Go `net/http` application without adopting the RawGo MVC framework.

## Demonstrated Workflows

1. **Manifest & Deterministic Icons**: Serves `/_pwa/manifest.webmanifest` and self-contained PNG/SVG icons (`/_pwa/icons/icon-192.png`, `icon-512.png`, `icon-maskable-512.png`, `icon.svg`).
2. **Service Worker & Kill-Switch Recovery**: Serves `/_pwa/sw.js` with `Cache-Control: no-cache, no-store, must-revalidate` and supports runtime recovery toggle via `POST /api/admin/kill-switch?active=1`.
3. **Offline Outbox & Server Reconciliation**:
   - Queues equipment inspection updates (`POST /api/inspections/update`) when offline.
   - Deduplicates replayed operation IDs via `X-RawGo-Outbox-ID`.
   - Reconciles `uncertain` outcomes via `GET /_pwa/outbox/status?ids=...`.
   - Detects concurrent version modifications via `X-RawGo-Base-Version`, returning `409 Conflict` with `pwa.ConflictDetail` and supporting `client-wins` (`X-RawGo-Outbox-Force: true`) or `server-wins` resolution.
4. **Permission-Aware Web Push**: Registers subscriptions at `POST /_pwa/push/subscribe` and dispatches RFC 8291 encrypted notifications at `POST /api/push/notify`.

## Verification

```bash
cd examples/pwa-showcase
GOWORK=off GOPROXY=off go test -race -v ./...
```
