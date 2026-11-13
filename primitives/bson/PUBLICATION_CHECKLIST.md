# Standalone Publication Checklist — `rawgo-bson`

Status: **Local Release Candidate (`v0.1.0`) Verified — Awaiting Maintainer Public Metadata**

---

## 1. Completed & Verified Locally

- [x] **Independent Go Module**: `primitives/bson/go.mod` declares `module github.com/ericsonweah/rawgo/primitives/bson` and `go 1.27` with zero `require` or `replace` directives.
- [x] **100% Zero Third-Party Dependencies**: Verified via `go list -deps ./...` and `scripts/verify_isolation.sh` in an isolated temp directory outside the repository with `GOWORK=off GOPROXY=off GOSUMDB=off CGO_ENABLED=0` and an empty `GOMODCACHE`.
- [x] **Zero Sibling / MVC Coupling**: Zero imports of `rawgo.local/*`; zero `init()` side effects; zero background goroutines.
- [x] **Complete Documentation Suite**: `doc.go`, `README.md`, `SPEC_COMPLIANCE_AND_INTEROP.md`, `EXTENDED_JSON.md`, `SECURITY.md`, `PERFORMANCE.md`, `CHANGELOG.md`, `LICENSE`, and runnable `example_test.go` godoc examples.
- [x] **Test, Race, Fuzz & Benchmark Qualification**:
  - `go vet ./...` -> PASS
  - `go test -race ./...` -> PASS
  - Native fuzz targets (`FuzzRawValidateAndDecode`, `FuzzDecimal128ParseAndWire`, `FuzzExtJSONParse`) -> PASS (0 panics/errors across >286,000 combined executions)
  - Benchmark suite (`benchmark_test.go`) -> PASS
- [x] **Standalone Consumer & MVC Verification**:
  - Verified in standalone Go application [`examples/bson-showcase`](file:///Users/ericsonweah/Sites/projects/GoLang/RawGo/examples/bson-showcase/main.go).
  - Verified composed through public APIs in [`mvc/bson_mvc.go`](file:///Users/ericsonweah/Sites/projects/GoLang/RawGo/mvc/bson_mvc.go) and CLI `rawgo bson-inspect`.

---

## 2. Unresolved Public Metadata (Maintainer Action Required Before Public Tagging)

Per `AGENTS.md`, no public Git hosting organization, vanity domain, or legal copyright grant has been supplied in this local workspace. Before publishing `v0.1.0` externally:

1. **Public Module Path**: Replace `module github.com/ericsonweah/rawgo/primitives/bson` in `go.mod` (and internal test imports `github.com/ericsonweah/rawgo/primitives/bson`) with the maintainer-owned public module path (for example, `github.com/<org>/rawgo-bson`).
2. **License Grant Confirmation**: Replace `<COPYRIGHT HOLDER>` in [`LICENSE`](file:///Users/ericsonweah/Sites/projects/GoLang/RawGo/primitives/bson/LICENSE) with the legal copyright owner and confirm the MIT (or chosen) license terms.
3. **Signed Release Tag**: Tag `v0.1.0` on the standalone repository (or `primitives/bson/v0.1.0` if published from a multi-module monorepo) after updating the module path.
