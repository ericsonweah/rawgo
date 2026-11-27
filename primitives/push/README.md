# `rawgo-push` (`github.com/ericsonweah/rawgo/primitives/push`)

`rawgo-push` is RawGo's **100% zero-third-party-dependency, standalone Web Push delivery primitive** (`v0.1.0`). It implements the IETF and W3C Web Push application-server standards using only the Go 1.27 standard library (`crypto/ecdh`, `crypto/ecdsa`, `crypto/elliptic`, `crypto/hkdf`, `crypto/aes`, `crypto/cipher`, `crypto/sha256`, `crypto/rand`, `net/http`, `net/netip`).

---

## 1. Authoritative Specifications & Versions Consulted

| Specification | Role in `rawgo-push` | Notes & Observed Provider Behavior |
|---|---|---|
| **[RFC 8030](https://www.rfc-editor.org/rfc/rfc8030.html)** (Generic Event Delivery Using HTTP Push) | Outbound HTTPS `POST` delivery, `TTL`, `Urgency` (`very-low`, `low`, `normal`, `high`), `Topic` replacement (`1..32` base64url chars), status semantics (`201 Created`, `404`/`410`, `413`, `429`). | Spec requires `201 Created` on acceptance; `Sender` also tolerates `200 OK` and `202 Accepted` observed on some proxy/gateway fronts while preserving the exact `StatusCode`. |
| **[RFC 8188](https://www.rfc-editor.org/rfc/rfc8188.html)** (Encrypted Content-Encoding for HTTP) | `aes128gcm` record framing (`16B salt \|\| 4B rs \|\| 1B idlen \|\| keyid`), `HKDF-SHA256` derivation of `CEK` (16B) and `NONCE` (12B), `0x01`/`0x02` record delimiters, and `AES-128-GCM` sealing. | Incorporates **RFC 8188 Errata ID 5480** (Section 3.1's published base64url vector is 53 octets: `21B header + 15B plaintext + 1B delimiter + 16B tag`, not 54). |
| **[RFC 8291](https://www.rfc-editor.org/rfc/rfc8291.html)** (Message Encryption for Web Push) | P-256 ECDH key agreement between ephemeral sender key (`as_private`) and browser subscription (`p256dh`), combining with 16-byte `auth` secret via `"WebPush: info\x00"`, and enforcing the 4096-byte encrypted body limit (3993-byte max unpadded plaintext). | Rejects legacy pre-RFC `"aesgcm"` content encoding with `ErrUnsupportedEncoding`. Verified byte-for-byte against RFC 8291 §5 and Appendix A. |
| **[RFC 8292](https://www.rfc-editor.org/rfc/rfc8292.html)** (Voluntary Application Server Identification / VAPID) | ES256 (`P-256` + `SHA-256`) JWT signing with `aud` (push service origin), `exp` (`<= 24h`), and `sub` (`mailto:` or `https:` URI), formatted as `Authorization: vapid t=<jwt>, k=<base64url-pub>`. | Verified against RFC 8292 §2.4 test vector. Token cache is strictly isolated by `(KeyID, AudienceOrigin, Subject)` to prevent cross-origin or cross-identity token reuse. |
| **[W3C Push API](https://www.w3.org/TR/push-api/)** (Working Draft / Candidate Recommendation) | Browser `PushSubscriptionJSON` wire format (`endpoint`, nullable `expirationTime`, `keys.p256dh`, `keys.auth`) and Service Worker `push` / `notificationclick` lifecycle. | Requires a browser Secure Context (`https://` or `http://localhost`) and explicit user permission (`userVisibleOnly: true`). |

---

## 2. Scope, Ownership & Distinction from Other Push Mechanisms

### What `rawgo-push` Owns
- **Subscription Representation & Validation**: [`Subscription`](file:///Users/ericsonweah/Sites/projects/GoLang/RawGo/primitives/push/subscription.go), [`ParseSubscriptionJSON`](file:///Users/ericsonweah/Sites/projects/GoLang/RawGo/primitives/push/subscription.go), P-256 curve validation (`DecodeP256DHPublicKey`), 16-byte auth secret validation (`DecodeAuthSecret`), and capability-URL redaction (`RedactedEndpoint`, `Fingerprint`).
- **VAPID Key Management & Rotation**: [`VAPIDKey`](file:///Users/ericsonweah/Sites/projects/GoLang/RawGo/primitives/push/vapid.go), [`VAPIDKeyRing`](file:///Users/ericsonweah/Sites/projects/GoLang/RawGo/primitives/push/vapid.go), base64url/PEM/JWK import & export, key-separation checks, and bounded [`VAPIDTokenCache`](file:///Users/ericsonweah/Sites/projects/GoLang/RawGo/primitives/push/vapid.go).
- **RFC 8291 / RFC 8188 Encryption**: [`EncryptWebPush`](file:///Users/ericsonweah/Sites/projects/GoLang/RawGo/primitives/push/crypto_aes128gcm.go), [`DecryptWebPush`](file:///Users/ericsonweah/Sites/projects/GoLang/RawGo/primitives/push/crypto_aes128gcm.go), pre-transmission payload limit enforcement (`MaxEncryptedBodyBytes = 4096`, `MaxPlaintextBytes = 3993`), and optional record padding.
- **Bounded Outbound Delivery**: [`Sender`](file:///Users/ericsonweah/Sites/projects/GoLang/RawGo/primitives/push/sender_and_bulk.go), single-target `Send`, worker-pooled `SendBulk`, socket-level SSRF & DNS-rebinding [`DestinationPolicy`](file:///Users/ericsonweah/Sites/projects/GoLang/RawGo/primitives/push/security_boundary.go), and honest [`OutcomeStatus`](file:///Users/ericsonweah/Sites/projects/GoLang/RawGo/primitives/push/errors_and_types.go) results.

### What Belongs in Consuming Applications or MVC
- Recipient/audience selection, user notification preferences, quiet hours, and fallback channel policy (`rawgo-notify`).
- Durable background job persistence, multi-hour retry scheduling, and dead-letter queues (`rawgo-queue`).
- Database persistence of user subscriptions (applications own storage directly and pass `push.Subscription` values to `Sender.Send` / `Sender.SendBulk`).

### Distinction Between Push Technologies & Mobile Provider Status
1. **Standards Web Push (`rawgo-push`)**: Application server sends an RFC 8030 encrypted HTTPS `POST` to the browser vendor's push service, which wakes the browser/PWA Service Worker even when the application tab is closed.
2. **WebSocket / SSE (`rawgo-ws`, `rawgo-realtime`, `rawgo-sdspa`)**: Delivers real-time events over an already-open connection to an active browser tab; does not wake closed tabs or use OS push services.
3. **HTTP/2 Server Push**: Deprecated HTTP/2 asset-preloading frame (`PUSH_PROMISE`); unrelated to user notifications.
4. **Native Mobile Provider APIs (APNs HTTP/2 Provider API & FCM HTTP v1 Native API)**:
   - **Status**: **Deferred extensions** outside the RFC 8030 Web Push baseline.
   - **Important Distinction**: Desktop/macOS Safari and iOS/iPadOS 16.4+ Home Screen Web Apps expose standards-based RFC 8030 Web Push endpoints at `https://web.push.apple.com/...`, and Chrome/Firefox/Edge expose RFC 8030 endpoints at `fcm.googleapis.com`, `updates.push.services.mozilla.com`, and `*.notify.windows.com`. All of those **Web Push endpoints ARE supported** by `rawgo-push`. However, supporting `web.push.apple.com` or `fcm.googleapis.com` for Web Push does **not** establish support for Apple's proprietary native iOS app APNs HTTP/2 `.p8` provider API or Google's OAuth2 FCM HTTP v1 mobile SDK API.

### Operational Dependencies Disclosure
`rawgo-push` has **zero third-party Go or npm code dependencies**. In production deployments, delivering Web Push messages to end-user browsers requires **operational network connectivity** over HTTPS (TCP port 443) to the browser vendors' push services (`fcm.googleapis.com`, `updates.push.services.mozilla.com`, `web.push.apple.com`, `*.notify.windows.com`) and a client browser running in a Secure Context (`https://` or `http://localhost`).

---

## 3. Delivery & Failure Semantics

Every `Send` and `SendBulk` target produces a [`DeliveryResult`](file:///Users/ericsonweah/Sites/projects/GoLang/RawGo/primitives/push/errors_and_types.go) with a distinct `OutcomeStatus`:

| `OutcomeStatus` | Trigger | `ShouldDeleteSubscription` | `Retryable` | Meaning & Action |
|---|---|---|---|---|
| `OutcomeAccepted` (`accepted`) | HTTP `201 Created` (or `200`/`202`) | `false` | `false` | Push service accepted the message for delivery. **Does not prove** device receipt, notification display, or user reading. |
| `OutcomeValidationFailed` (`validation_failed`) | Malformed endpoint/keys, expired subscription, `>3993B` plaintext, invalid TTL/Topic/Urgency, expired `Message.ExpiresAt`, or VAPID key mismatch | `false` (`ShouldResubscribe: true` on `ErrVAPIDKeyMismatch`) | `false` | Rejected locally before any network transmission. |
| `OutcomeNotAttempted` (`not_attempted`) | Queue full (`ErrQueueFull`), `MaxBulkTargets` exceeded, sender closed (`ErrSenderClosed`), or context canceled before start | `false` | `true` | Target was never started; zero network traffic sent. |
| `OutcomeRejectedPermanent` (`rejected_permanent`) | HTTP `404 Not Found` or `410 Gone` | **`true`** | `false` | Push service confirmed the subscription is unsubscribed or expired. Delete from application storage. |
| `OutcomeRejectedAuthOrConfig` (`rejected_auth_or_config`) | HTTP `400`, `401`, `403` | **`false`** | `false` | VAPID signature/key mismatch or request header error. **Never auto-delete user subscriptions on `401`/`403`**, as a server config typo would wipe valid subscriptions. |
| `OutcomeRejectedPayloadTooLarge` (`rejected_payload_too_large`) | HTTP `413 Payload Too Large` | `false` | `false` | Payload exceeded push service size limit. |
| `OutcomeThrottled` (`throttled`) | HTTP `429 Too Many Requests` | `false` | `true` | Rate-limited by push service. `RetryAfter` / `RetryAfterAt` populated from `Retry-After` header. |
| `OutcomeFailedTransient` (`failed_transient`) | HTTP `500`, `502`, `503`, `504` | `false` | `true` | Push service temporary server error. |
| `OutcomeTransportFailure` (`transport_failure`) | Pre-transmission DNS, TCP dial, TLS handshake, SSRF block (`ErrSSRFBlocked`), or redirect block (`ErrRedirectBlocked`) | `false` | `false` | Failed before request bytes were transmitted. |
| `OutcomeCanceled` (`canceled`) | Context canceled/expired before request transmission began | `false` | `false` | Canceled prior to wire transmission. |
| `OutcomeUncertain` (`uncertain`) | Timeout, context cancellation, or connection reset **after** request bytes were written to the connection | `false` | `false` (by default) | Push service may or may not have queued the message. Retrying risks duplicate notifications. |

### Topic Replacement Semantics
Setting `Message.Topic` (1..32 URL-safe base64 characters per RFC 8030 §5.4) instructs the push service to replace any **pending undelivered message with the same `Topic` for that single subscription**. It is **not** a multi-recipient broadcast topic, **cannot** recall a notification already delivered to the device, and does **not** provide an exactly-once guarantee.

---

## 4. VAPID Key Rotation & Resubscription

When a browser calls `pushManager.subscribe({ userVisibleOnly: true, applicationServerKey })`, the push service binds that subscription endpoint to that specific VAPID public key:
1. **Gradual Rotation (`VAPIDKeyRing`)**: Configure `NewVAPIDKeyRing(newPrimaryKey, oldHistoricalKey)` and store `Subscription.VAPIDKeyID = sender.VAPIDPrimaryKeyID()` when registering subscriptions. `Sender` automatically signs existing subscriptions with `oldHistoricalKey` and uses `newPrimaryKey` for new subscriptions.
2. **Key Retirement (`RemoveKey`)**: Once `oldHistoricalKey` is removed from `VAPIDKeyRing`, any subscription still bound to that key fails pre-transmission validation with `ErrVAPIDKeyMismatch` (`ShouldResubscribe: true`). When the user next visits the application (`RawGoPush.reconcileSubscription`), the browser unsubscribes the old endpoint and re-subscribes under `newPrimaryKey`.

---

## 5. Browser & OS Compatibility Matrix

| Browser / Platform | Push Service Endpoint Domain | Support Status | Verification & Operational Notes |
|---|---|---|---|
| **Chromium / Google Chrome** (Desktop & Android) | `fcm.googleapis.com` | Supported (Standards RFC 8030/8291/8292) | Protocol conformance verified via RFC vectors & local TLS fixtures; live browser delivery requires manual test with internet access. |
| **Mozilla Firefox** (Desktop & Android) | `updates.push.services.mozilla.com` | Supported (Standards RFC 8030/8291/8292) | Protocol conformance verified via RFC vectors & local TLS fixtures. |
| **Apple Safari 16+** (macOS Ventura+) | `web.push.apple.com` | Supported (Standards RFC 8030/8291/8292) | Requires explicit user gesture before `Notification.requestPermission()`. |
| **Apple Safari iOS / iPadOS 16.4+** | `web.push.apple.com` | Supported **only for Home Screen Web Apps (PWAs)** | Web app must be added to the iOS Home Screen (`display: standalone` in Web App Manifest) and triggered by a user tap. Regular Safari tabs on iOS do not expose `PushManager`. |
| **Microsoft Edge** (Desktop) | `*.notify.windows.com` / `fcm.googleapis.com` | Supported (Standards RFC 8030/8291/8292) | Protocol conformance verified via RFC vectors & local TLS fixtures. |
| **Insecure HTTP Origins** (`http://example.com`) | N/A | **Unsupported by Browser Specs** | W3C Service Workers and `PushManager` require a Secure Context (`https://` or `http://localhost` / `http://127.0.0.1`). |
| **Silent Background Push** (`userVisibleOnly: false`) | N/A | **Unsupported / Prohibited** | Major browsers enforce `userVisibleOnly: true` and penalize or revoke subscriptions that fail to call `self.registration.showNotification(...)` inside the `push` event's `event.waitUntil(...)`. |

---

## 6. Isolated Verification Commands

```sh
cd primitives/push
GOWORK=off GOPROXY=off GOSUMDB=off CGO_ENABLED=0 go vet ./...
GOWORK=off GOPROXY=off GOSUMDB=off CGO_ENABLED=0 go test -race -v ./...
GOWORK=off GOPROXY=off GOSUMDB=off CGO_ENABLED=0 go test -run=^$ -bench=. -benchmem ./...
```
