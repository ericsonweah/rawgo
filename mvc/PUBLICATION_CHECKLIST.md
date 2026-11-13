# Publication Checklist — `rawgo-mvc` (`github.com/ericsonweah/rawgo/mvc`)

## 1. Current Local Readiness Status

- **Module Path**: `github.com/ericsonweah/rawgo/mvc` (local pre-publication placeholder)
- **Target Version**: `v0.2.0`
- **Go Toolchain**: `go 1.27` (`go1.27.3 darwin/amd64`)
- **Third-Party Dependencies**: `0` (verified via `GOWORK=off GOPROXY=off go run ./cmd/rawgo verify-deps --root ..`)
- **Integrated First-Party Primitives**: `42` standalone modules under `primitives/*`

## 2. Required Release Sequence Before Public Tagging

Because `rawgo-mvc` is the composition framework that imports RawGo's 42 standalone primitives, it **cannot** be published to a public module proxy until the standalone primitives it requires have been tagged and published under the chosen canonical module namespace:

1. **Confirm Public Module Namespace & License**:
   - Replace `github.com/ericsonweah/rawgo/primitives/<name>` and `github.com/ericsonweah/rawgo/mvc` with the owner-authorized public module prefix.
   - Confirm the repository `LICENSE` file at the module root.
2. **Publish Standalone Primitives First (Leaf Modules)**:
   - Tag and publish each of the 42 standalone modules in `primitives/*` (each has zero `require` and zero `replace` directives in its `go.mod`).
3. **Prepare `mvc/go.mod` for Tagging**:
   - Update `require` entries in `mvc/go.mod` to reference the newly published canonical versions of all 42 primitives.
   - Remove the 42 local development `replace github.com/ericsonweah/rawgo/primitives/<name> => ../primitives/<name>` directives from `mvc/go.mod`.
4. **Pre-Tag Verification Gate**:
   ```sh
   cd mvc
   GOWORK=off go vet ./...
   GOWORK=off go test -race ./...
   GOWORK=off go run ./cmd/rawgo audit --root ..
   ```
5. **Tag Release**:
   - Create and push the signed release tag (`mvc/v0.2.0`) only after steps 1–4 succeed and the user grants publishing authorization.
