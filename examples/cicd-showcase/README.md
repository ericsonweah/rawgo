# `rawgo-cicd` Standalone Showcase

This directory contains a standalone ordinary Go `net/http` CI/CD server that consumes `github.com/ericsonweah/rawgo/primitives/cicd` (`v0.2.0`) directly without RawGo MVC or any third-party dependency.

## Demonstrated Capabilities

- **Webhook HMAC-SHA256 Verification**: `VerifyWebhookSignature` (`X-Hub-Signature-256`).
- **Matrix DAG Compilation & Parallel Execution**: `CompilePlan`, `ExecutePipeline`, and `SecretScrubber`.
- **Content-Addressable Artifact Storage & SLSA-Aligned Provenance**: `ArtifactStore.Put`/`Get` and `SignProvenanceHMAC` / `VerifyProvenanceHMAC`.
- **Operational Dashboard**: `DashboardHandler` mounted at `GET /_cicd`.

## Verification

```bash
cd examples/cicd-showcase
GOWORK=off GOPROXY=off GOSUMDB=off CGO_ENABLED=0 go test -v -race ./...
```
