# Changelog — `rawgo-push` (`github.com/ericsonweah/rawgo/primitives/push`)

## [v0.1.0] - 2026-11-06

### Added
- **Standards-Based Web Push Encryption (`RFC 8291` & `RFC 8188` `aes128gcm`)**:
  - `EncryptWebPush`, `EncryptWebPushDeterministic`, `DecryptWebPush`, `EncryptRFC8188`, `DecryptRFC8188`, and `ValidatePayloadSize` enforcing the 4096-byte encrypted body / 3993-byte unpadded plaintext limit before network transmission.
- **VAPID Authentication, Key Rotation & Origin-Scoped Token Cache (`RFC 8292`)**:
  - `VAPIDKey` (`GenerateVAPIDKey`, `ParseVAPIDKeys`, `ParseVAPIDPEM`, `ParseVAPIDJWK`, `ExportPrivateKeyPEM`, `ExportPublicKeyPEM`, `PublicJWK`), `VAPIDKeyRing` for multi-key rotation and resubscription detection (`ErrVAPIDKeyMismatch`), `SignVAPIDToken`, `VerifyVAPIDToken`, and bounded `VAPIDTokenCache` keyed by `(KeyID, AudienceOrigin, Subject)`.
- **Subscription Representation, Validation & Secret Redaction (`W3C Push API`)**:
  - `Subscription`, `SubscriptionKeys`, `ParseSubscriptionJSON`, P-256 curve validation (`DecodeP256DHPublicKey`), 16-byte auth secret validation (`DecodeAuthSecret`), `RedactedEndpoint`, `Fingerprint`, and redacted `String()`/`GoString()`/`LogValue()`.
- **Bounded Outbound Delivery & Honest Outcome Semantics (`RFC 8030`)**:
  - `Sender` (`Send`, `SendBulk`, `PrepareRequest`, `Shutdown`, `Close`), bounded concurrency and admission queue (`AdmissionWait`, `AdmissionFailFast`), post-transmission ambiguity detection (`OutcomeUncertain`), status classification (`201`, `404`/`410`, `400`/`401`/`403`, `413`, `429` with `Retry-After`, `5xx`), and `DestinationPolicy` SSRF/DNS-rebinding/redirect protection.
- **Native Browser Contract & Scripts**:
  - Versioned `WebPushNotificationPayload` (`rawgo.webpush.v1`), `ValidateSafeClickURL`, `ServiceWorkerScript()`, and `BrowserClientScript()`.
