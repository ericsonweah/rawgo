# `rawgo-faker` (`v0.2.0`) — Publication & Release Readiness Checklist

- [x] **Zero Third-Party Dependencies**: `primitives/faker/go.mod` contains zero `require` and zero `replace` directives.
- [x] **Zero Sibling Primitive Coupling**: Verified via `sh scripts/verify_isolation.sh` in a temporary directory outside the repository tree with `GOWORK=off GOPROXY=off GOSUMDB=off CGO_ENABLED=0` and an empty `GOMODCACHE`.
- [x] **Cross-Platform Determinism**: Verified bit-exact seed reproducibility across `NewSeeded`, `SaveState`/`RestoreState`, `Fork`, and `Factory.Make` == `Factory.MakeParallel`.
- [x] **Safe-by-Default Synthetic Identifiers**: Verified RFC 2606 domains, RFC 5737/3849 IP ranges, IEEE 802 locally-administered MAC bit, reserved telephone ranges, and non-live sandbox financial prefixes (`VerifyLuhn`, `VerifyIBAN`, `900-XX-XXXX`).
- [x] **Unit, Race, Fuzz, and Benchmark Verification**: All unit tests, `-race` tests, fuzz targets (`FuzzBothifyAndTemplate`, `FuzzVerifyLuhnAndIBAN`, `FuzzNumericAndTimeRanges`), and benchmarks pass.
- [x] **Standalone & MVC Composition Verified**: Verified in `examples/faker-showcase` and `mvc` (`mvc/faker_mvc_test.go`, `rawgo fake-dataset`).
- [x] **Unresolved Public Metadata Disclosed**: Module path remains `github.com/ericsonweah/rawgo/primitives/faker` locally pending user supply of a public repository/domain owner. No remote tags or packages were published.
