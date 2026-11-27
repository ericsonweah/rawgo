# `rawgo-pwa` Publication & Release Readiness Checklist

- **Module Path (Local)**: `github.com/ericsonweah/rawgo/primitives/pwa`
- **Target Version**: `v0.1.0`
- **Go Toolchain**: `go 1.27` (`go1.27.3`)

## Verification Evidence

- [x] **Zero Third-Party or Sibling Dependencies**: `go.mod` contains zero `require` and zero `replace` directives.
- [x] **Isolated Build & Vet**: `GOWORK=off GOPROXY=off go vet ./...` passes with exit code `0`.
- [x] **Race-Enabled Unit & Integration Tests**: `GOWORK=off GOPROXY=off go test -race -v ./...` passes all tests (`manifest`, `icons`, `cache_policy`, `sw_script`, `client_runtime`, `outbox`, `vapid`, `webpush`, `io/fs.FS`).
- [x] **Fuzz Corpus Checks**: `FuzzValidateManifest`, `FuzzValidatePushEndpoint`, `FuzzOutboxPayloadSafety`, and `FuzzDecryptWebPush` pass.
- [x] **Benchmarks Recorded**: `PERFORMANCE.md` records measured throughput and allocations.
- [x] **Security & Operational Boundaries Documented**: `SECURITY.md` documents shared-origin storage boundaries, private data opt-in threat model, credential field filtering, and Web Push SSRF protections.

## Unresolved Public Metadata (Local Handoff Constraint)

Per `AGENTS.md`, no remote repository owner, public module path, or license file has been supplied by the user. No remote git push or external module publication has been performed. When public metadata is supplied, replace `github.com/ericsonweah/rawgo/primitives/pwa` with the canonical public module path and tag `v0.1.0`.
