# Publication Checklist — `rawgo-dotenv`

## Verified Engineering Gates

- [x] **100% Zero Third-Party Dependencies**: `primitives/dotenv/go.mod` contains zero `require` and zero `replace` directives; verified with `go list -deps -test -json ./...` under `GOWORK=off GOPROXY=off CGO_ENABLED=0`.
- [x] **Standalone Primitive Isolation**: Verified in a temporary directory outside the repository root with an empty `GOMODCACHE` and no sibling primitives (`sh scripts/verify_isolation.sh`).
- [x] **Zero Sibling Coupling**: `primitives/dotenv` does not import `primitives/config` or `mvc`; `primitives/config` remains untouched and backward-compatible.
- [x] **No Import-Time Side Effects**: Importing `github.com/ericsonweah/rawgo/primitives/dotenv` reads no files, mutates no environment variables, and starts no goroutines.
- [x] **Formatting, Vet & Race Suite**: `gofmt`, `go vet ./...`, and `go test -race ./...` pass with zero warnings or data races.
- [x] **Fuzzing & Adversarial Resilience**: `FuzzParseAndResolverSafety` and `FuzzFormatMapRoundTrip` executed with multi-worker Go fuzzing; Billion-Laughs expansion bombs, deep chains, cycles, invalid encodings, and secret-leakage error paths verified.
- [x] **Standalone & MVC Demonstrations**: Verified in standalone `examples/dotenv-showcase` (`net/http` + `log/slog`, zero MVC) and integrated into `mvc` (`mvc.Options{DotEnvDir, DotEnvExampleFile}`, `mvc.WithDotEnv`, and `rawgo env-check` CLI).
- [x] **Documentation Suite**: `README.md`, `SYNTAX_AND_PRECEDENCE.md`, `SECURITY.md`, `PERFORMANCE.md`, `CHANGELOG.md`, and `PUBLICATION_CHECKLIST.md` completed and synchronized with actual public APIs.

## Owner Decisions Required Before External Tagging / Publication

1. **Public Module Path**: Replace local placeholder `github.com/ericsonweah/rawgo/primitives/dotenv` in `go.mod` and imports with the owner-authorized domain/repository path (for example `github.com/<owner>/rawgo-dotenv` or monorepo subpath).
2. **License Grant**: Add the owner-selected `LICENSE` file (no license was invented under local standing instructions).
3. **Release Tagging**: Tag `v0.1.0` (or `primitives/dotenv/v0.1.0` for multi-module repository publishing) once public repository hosting and module path are finalized.
