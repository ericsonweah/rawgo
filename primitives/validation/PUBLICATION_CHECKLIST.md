# Publication & Readiness Checklist — `rawgo-validator` (`v0.2.0`)

- [x] **Zero Third-Party Dependencies**: `primitives/validation/go.mod` contains zero `require` or `replace` directives; verified with `GOWORK=off GOPROXY=off GOSUMDB=off CGO_ENABLED=0`.
- [x] **Complete Standalone Isolation**: Verified via `sh scripts/verify_isolation.sh` in a temporary directory outside the repository with an empty `GOMODCACHE` and no sibling modules.
- [x] **100% Backward Compatibility**: Preserves all `v0.1.0` `Errors`, `Validator`, and `SanitizeOldInput` contracts used by `mvc`, `examples/standalone-showcase`, and `examples/opsboard`.
- [x] **Comprehensive Unit, Concurrency, Fuzz & Benchmark Suite**:
  - `validation_test.go` & `fuzz_bench_test.go` covering all formats, struct tags, nested `dive` collections, cross-field/conditional rules, cycle/depth limits, context rules, `StructSchema[T]`, `MapSchema`, localization, and sensitive field redaction.
- [x] **Standalone Reference Showcase**: `examples/validator-showcase` demonstrating direct `net/http` usage without RawGo MVC.
- [x] **RawGo MVC Integration**: Integrated into `mvc` (`mvc/validator_mvc.go`, `mvc/validator_mvc_test.go`) through public APIs only.
- [x] **Documentation & Licensing**: `README.md`, `SECURITY.md`, `PERFORMANCE.md`, `CHANGELOG.md`, `doc.go`, and `LICENSE` included.
