# `rawgo-security` Publication Readiness Checklist (`v0.2.0`)

## 1. Module & Dependency Isolation

- [x] **Module Path**: `github.com/ericsonweah/rawgo/primitives/security` (local pre-publication path; ready for re-homing once a public module owner/repository is designated by the user).
- [x] **Zero Third-Party Dependencies**: `primitives/security/go.mod` contains only `module` and `go 1.27` — zero `require` or `replace` directives, zero `golang.org/x/...` imports, zero CGo, and zero external tools.
- [x] **Zero Sibling Primitive Coupling**: Verified via `GOWORK=off go list -deps .` and isolated temporary-directory copy build/test outside the repository tree.
- [x] **Zero Hidden Global State**: Importing `github.com/ericsonweah/rawgo/primitives/security` starts zero background goroutines, opens zero sockets, and mutates zero global state.

## 2. Verification & Adversarial Evidence

- [x] **Unit & Adversarial Tests (`-race`)**:
  ```bash
  cd primitives/security && GOWORK=off go test -v -race ./...
  ```
- [x] **Native Fuzzers**:
  - `FuzzValidateRedirectTarget`
  - `FuzzValidateSafeRelativePath`
  - `FuzzWebhookSignatureParse`
  - `FuzzCSRFMaskUnmask`
- [x] **Benchmarks (`-benchmem`)**:
  - Documented in [`PERFORMANCE.md`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/security/PERFORMANCE.md).
- [x] **Standalone Consumer Verification**:
  - [`examples/security-showcase`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/examples/security-showcase/main.go) (`GOWORK=off go test -v -race ./...` and `GOWORK=off go run . --smoke`).
- [x] **MVC Composition Verification**:
  - [`mvc/security_mvc.go`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/mvc/security_mvc.go) and [`mvc/security_mvc_test.go`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/mvc/security_mvc_test.go).

## 3. Unresolved Public Metadata (Local Handoff Boundary)

- Public remote module path (currently `github.com/ericsonweah/rawgo/primitives/security`) and SPDX license file await explicit user assignment before external module index publication.
