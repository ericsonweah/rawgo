# `rawgo.local/primitives/notify`

Standalone, zero-dependency multi-channel notification dispatcher and recipient-isolated in-app notification inbox primitive for Go.

## Capabilities

- **Multi-Channel Dispatch & Retries**: Pluggable `Channel` / `ChannelFunc` interface with configurable retry attempts, backoff, and per-channel `DeliveryReceipt` tracking.
- **Recipient-Isolated Durable Inbox**: Strict access control (`GetForRecipient`, `ListForRecipient`, `MarkReadForRecipient`) ensuring unauthorized users never receive or mutate another user's notifications (`ErrForbiddenRecipient`).
- **Outgoing HMAC-SHA256 Signed Webhook Channel (`WebhookChannel`)**: Delivers notifications via HTTP `POST` JSON requests signed with `X-RawGo-Signature-256: t=<unix>,v1=<hex>` and verified via `VerifyWebhookSignature` with timestamp replay protection.

## Isolated Verification

```sh
GOWORK=off GOPROXY=off go test -race -v ./...
```
