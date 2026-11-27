# `rawgo-pwa` (`github.com/ericsonweah/rawgo/primitives/pwa`)

`rawgo-pwa` is RawGo's zero-dependency Progressive Web Application (PWA) primitive. It provides validated W3C Web App Manifests, deterministic self-contained icon generation, safe Service Worker registration and update lifecycles, bounded offline caching with representation separation, an opt-in browser offline outbox with server-side idempotency and uncertain-outcome reconciliation, and standards-based RFC 8030 / RFC 8188 / RFC 8291 / RFC 8292 Web Push notifications.

- **Module Path**: `github.com/ericsonweah/rawgo/primitives/pwa`
- **Version**: `v0.1.0`
- **Dependencies**: 100% Go standard library (`net/http`, `io/fs`, `crypto/ecdh`, `crypto/ecdsa`, `crypto/aes`, `crypto/cipher`, `crypto/hmac`, `crypto/sha256`, `image/png`) + vanilla ES2022 JavaScript, CSS, and HTML. Zero third-party Go packages, zero `golang.org/x/...` imports, zero sibling RawGo primitive imports, and zero npm/bundler requirements.

---

## What `rawgo-pwa` Adds Beyond Native Go & Browser Facilities

| Capability | Standard Library / Browser Native Foundation | What `rawgo-pwa` Adds |
| :--- | :--- | :--- |
| **Manifest & Icons** | `encoding/json`, `image/png`, `<link rel="manifest">` | Strict W3C Manifest validation, subpath/scope containment checks, unsafe URL/protocol rejection, `AuditInstallability`, deterministic binary PNG (`192x192`, `512x512`, `maskable 512x512`) and SVG generation, ETag/`304` serving. |
| **Install Experience** | `beforeinstallprompt` (Chromium), manual browser menus | Accessible install guidance `<dialog>` modal, `localStorage` dismissal cooldown so users are never nagged repeatedly, and explicit distinction between Service Worker registration and app installation. |
| **Service Worker & Updates** | `navigator.serviceWorker`, Cache Storage API | Existing registration conflict detection (`sw_conflict_detected`) preventing silent replacement of unrelated workers, `no-cache, no-store` worker serving, transactional precache verification, coordinated build hashes, dirty-form reload protection (`hasDirtyForms`), multi-tab `BroadcastChannel` coordination, reload-loop guard, and a runtime kill-switch (`SetKillSwitch`) serving a self-cleaning recovery worker. |
| **Bounded Offline Caching** | Browser `caches.open` / `fetch` | Representation-aware cache keys separating `document`, `partial` (`X-RawGo-SPA` layout/outlets/version/epoch), `asset`, and `api`; default `network-only` for sensitive/auth/admin routes; explicit `Cache-Control: no-store`/`private` enforcement; opt-in identity-scoped private caches purged on account change; resource-specific fallbacks (never returning HTML for failed API requests). |
| **Offline Outbox & Sync** | IndexedDB, Background Sync API | Opt-in operation allowlist, forbidden credential field filtering (`password`, `totp`, `cvv`, `secret`), 8 visible lifecycle states (`pending`, `sending`, `confirmed`, `failed`, `expired`, `canceled`, `conflicted`, `uncertain`), fenced tab/worker leases, server-side `OutboxCoordinator` idempotency deduplication (`X-RawGo-Outbox-ID`), uncertain-outcome reconciliation (`GET /_pwa/outbox/status`), and `409 Conflict` resolution UI. |
| **Web Push** | `crypto/ecdh`, `crypto/ecdsa`, `crypto/aes`, `PushManager` | RFC 8292 VAPID ES256 key generation & JWT signing, RFC 8291 + RFC 8188 `aes128gcm` payload encryption/decryption, SSRF-hardened outbound push client blocking loopback/private IPs and redirects, principal-scoped subscription ownership, and automatic pruning of `404`/`410` expired subscriptions. |

---

## Capability & Platform Support Matrix

| Capability | Online Baseline | Explicitly Supported Offline Behavior | Platform-Dependent Enhancements | Application & Operational Responsibilities |
| :--- | :--- | :--- | :--- | :--- |
| **Server-Rendered Views & Forms** | Standard HTML links & form submissions work without JS or SW | Precached shell & visited `network-first` pages render from Cache Storage; uncached navigations render `offline.html` | Partial navigation caching when paired with `X-RawGo-SPA` headers | Keep core routes functional without client JS; declare explicit precache allowlist |
| **App Installation** | Web app runs in any standard browser tab | Installed app launches into cached shell when offline | Native `beforeinstallprompt` on Chromium; manual Share -> "Add to Home Screen" on iOS/Safari & Firefox | Serve over HTTPS in production (or `localhost` in development) |
| **Offline Outbox Writes** | Forms/mutations submit directly to server | Approved operations queue in IndexedDB (`pending`) with explicit status badges | Chromium Background Sync replays when backgrounded; Safari/Firefox replay via `online` / foreground recovery | Supply stable entity versions (`ETag`/`X-RawGo-Base-Version`) and wrap write routes with `eng.Wrap(...)` |
| **Web Push Notifications** | In-app toasts & server notifications | Push service queues messages while device is offline (up to `TTL`) | Requires user permission gesture; iOS Safari requires Home Screen installation first | Persist VAPID keys across restarts; disclose push vendor endpoints (FCM, Mozilla autopush, APNs) |

---

## Standalone Quick Start (`net/http`)

```go
package main

import (
	"log"
	"net/http"

	"github.com/ericsonweah/rawgo/primitives/pwa"
)

func main() {
	eng, err := pwa.NewEngine(pwa.Config{
		Namespace:  "field-ops",
		AppVersion: "v1.0.0",
		Endpoint:   "/_pwa",
		Manifest: pwa.Manifest{
			Name:        "Field Operations Suite",
			ShortName:   "FieldOps",
			Description: "Offline-capable inspection platform",
			Scope:       "/",
			StartURL:    "/",
			Display:     pwa.DisplayStandalone,
			ThemeColor:  "#0f172a",
		},
		ServiceWorker: pwa.ServiceWorkerConfig{
			Enabled:          true,
			ActivationPolicy: pwa.ActivationPrompt,
			Precache: []pwa.PrecacheEntry{
				{URL: "/", Revision: "v1.0.0", ExpectedType: "text/html"},
			},
		},
		Outbox: pwa.OutboxConfig{
			Enabled: true,
			Operations: []pwa.OutboxOperationSpec{
				{
					Name:        "inspection.submit",
					Method:      http.MethodPost,
					PathPrefix:  "/api/inspections",
					RequireAuth: true,
				},
			},
		},
		Push: pwa.PushConfig{
			Enabled:      true,
			VAPIDSubject: "mailto:ops@example.com",
		},
	})
	if err != nil {
		log.Fatal(err)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte("<!doctype html><html><head>" +
			eng.HeadHTML("") +
			"</head><body>" +
			eng.StatusWidgetHTML() +
			"<h1>Field Operations</h1></body></html>"))
	})

	log.Fatal(http.ListenAndServe(":8080", eng.Wrap(mux)))
}
```

---

## Verification Commands

```bash
cd primitives/pwa
GOWORK=off GOPROXY=off go vet ./...
GOWORK=off GOPROXY=off go test -race -v ./...
GOWORK=off GOPROXY=off go test -bench=. -benchmem -run=^$ ./...
```
