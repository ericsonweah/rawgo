# Publication Readiness Checklist (`rawgo-hash`)

- [x] **Zero Third-Party Dependencies**: `primitives/hash/go.mod` contains zero `require` and zero `replace` directives.
- [x] **Standalone Primitive Isolation**: Builds, vets, tests, fuzzes, and benchmarks with `GOWORK=off GOPROXY=off GOSUMDB=off`.
- [x] **Standards Conformance**: Verified against NIST FIPS 180-4 (`SHA-2`), FIPS 202 (`SHA-3`/`SHAKE`), SP 800-185 (`cSHAKE`), RFC 7693 (`BLAKE2b`), RFC 4231 (`HMAC`), RFC 5869 (`HKDF`), RFC 6070 / RFC 7914 (`PBKDF2`), and RFC 9106 §5 (`Argon2d`, `Argon2i`, `Argon2id`).
- [x] **Dual Integration Verified**:
  - Standalone consumption demonstrated in `examples/hash-showcase`.
  - MVC composition demonstrated in `mvc/hash_mvc.go` and `mvc/hash_mvc_test.go`.
- [x] **Documentation & License**: Includes `LICENSE` (MIT), `doc.go`, `README.md`, `SECURITY.md`, `PERFORMANCE.md`, and `CHANGELOG.md`.
- [ ] **Public Module Path Replacement**: Replace `github.com/ericsonweah/rawgo/primitives/hash` with the canonical public module path when public repository metadata is finalized.
