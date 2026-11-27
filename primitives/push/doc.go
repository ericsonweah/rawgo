// Package push provides RawGo's standalone, zero-third-party-dependency
// standards-based Web Push application-server delivery primitive (rawgo-push).
//
// # Standards Implemented
//
// This package implements the IETF and W3C Web Push specifications using only
// the Go 1.27 standard library:
//   - RFC 8030: Generic Event Delivery Using HTTP Push (HTTPS POST delivery,
//     TTL, Urgency, Topic replacement, and status codes).
//   - RFC 8188: Encrypted Content-Encoding for HTTP (aes128gcm record framing,
//     HKDF-SHA256 CEK/Nonce derivation, delimiter padding, and AES-128-GCM).
//   - RFC 8291: Message Encryption for Web Push (P-256 ECDH key agreement,
//     authentication secret combining via "WebPush: info\x00", and 4096-byte
//     encrypted payload limits).
//   - RFC 8292: Voluntary Application Server Identification (VAPID) for Web
//     Push (ES256 JWS token signing, audience origin binding, max 24-hour
//     expiration, "Authorization: vapid t=..., k=...", and key rotation).
//   - W3C Push API (W3C Working Draft / Candidate Recommendation): browser
//     PushSubscription JSON representation (endpoint, expirationTime,
//     keys.p256dh, keys.auth).
//
// # Ownership Boundaries & Scope
//
// github.com/ericsonweah/rawgo/primitives/push owns:
//   - Web Push subscription representation, normalization, cryptographic key
//     validation (P-256 curve membership and 16-byte auth secret), and
//     secret-safe redaction.
//   - VAPID P-256 key generation, parsing (base64url, PEM, JWK), validation,
//     key-ring rotation, and bounded concurrency-safe JWT caching keyed by
//     (KeyID, AudienceOrigin, Subject).
//   - RFC 8291 / RFC 8188 aes128gcm payload encryption and decryption with
//     pre-transmission payload size enforcement (4096 bytes max encrypted body,
//     3993 bytes max unpadded plaintext).
//   - Outbound HTTPS delivery with socket-level SSRF and DNS-rebinding defense,
//     redirect blocking, bounded worker concurrency, bounded admission queues,
//     partial bulk execution, and honest per-target outcome classification.
//
// Recipient selection, user notification preferences, quiet hours, campaign
// logic, durable job retries, and cross-primitive orchestration belong in
// consuming applications or MVC (for example, rawgo-notify and rawgo-queue).
// This module never imports any sibling RawGo primitive or MVC package.
//
// # Distinction from Other Push Mechanisms & Mobile Provider Status
//
//   - Web Push (this package): Application server -> Browser/OS Push Service
//     (RFC 8030 HTTPS POST) -> Browser Service Worker 'push' event. Works even
//     when the application tab is closed, subject to browser/OS permissions.
//   - WebSocket / SSE (rawgo-ws, rawgo-realtime, rawgo-sdspa): Direct persistent
//     connections between an open browser tab and the application server.
//   - HTTP/2 Server Push: Protocol-level asset preloading on an existing H2
//     connection (deprecated by major browsers; unrelated to notifications).
//   - Native Mobile Provider APIs (APNs binary/HTTP2 provider API for native
//     iOS apps; FCM HTTP v1 OAuth2 API for native Android/iOS SDKs): Treated as
//     deferred extensions outside the RFC 8030 Web Push baseline. Note that
//     Safari on macOS and iOS/iPadOS 16.4+ Home Screen Web Apps use standards
//     RFC 8030 Web Push endpoints hosted at web.push.apple.com, which ARE
//     supported by this package's Web Push baseline. Supporting web.push.apple.com
//     or fcm.googleapis.com Web Push endpoints does not claim support for
//     proprietary native mobile SDK APIs.
//
// # Operational Dependencies Disclosure
//
// While rawgo-push has zero third-party Go or npm code dependencies, delivering
// Web Push notifications to real browsers requires operational connectivity to
// browser-vendor push services (such as fcm.googleapis.com,
// updates.push.services.mozilla.com, web.push.apple.com, and
// *.notify.windows.com) and a browser running in a Secure Context (HTTPS or
// localhost) with user-granted notification permission.
//
// # Explicit Resource Ownership
//
// Importing github.com/ericsonweah/rawgo/primitives/push opens zero network connections, starts
// zero goroutines, and creates zero global mutable state. Call NewSender to
// construct a Sender and Shutdown or Close to drain in-flight work and release
// Sender-owned HTTP connections.
package push
