# Publication & Qualification Checklist — `rawgo-sql`

Per RawGo standing engineering instructions, **no external repository, public module path, license grant, or remote publishing authority has been supplied**. `rawgo-sql` is prepared as a complete local candidate (`github.com/ericsonweah/rawgo/primitives/sql` `v0.2.0`) without pushing or publishing externally.

## 1. Verified Local Gates (`PASS`)

- [x] **100% Zero Third-Party Dependencies**: `go.mod` has zero `require` lines; `go list -deps -test ./...` resolves exclusively to Go standard library + `github.com/ericsonweah/rawgo/primitives/sql/...` (`CGO_ENABLED=0`).
- [x] **Zero Sibling Primitive / MVC Coupling**: Standalone temp-directory copy builds and passes all unit, wire-fault, MySQL 8.4.13, and MariaDB 12.3.3 suites with `GOWORK=off GOPROXY=off GOSUMDB=off` and an empty `GOMODCACHE`.
- [x] **Zero `init()` Side Effects**: Importing `github.com/ericsonweah/rawgo/primitives/sql` opens zero sockets, starts zero goroutines, and executes zero migrations.
- [x] **Live Database End-to-End Verification (`-race`)**:
  - Oracle MySQL `8.4.13` (`TestRealMySQL84EndToEnd` & `BenchmarkMySQL84Layers`)
  - MariaDB `12.3.3` (`TestRealMariaDB12EndToEnd` & `BenchmarkMariaDB12Layers`)
- [x] **Fuzzing & Wire Fault Injection**: `FuzzRebind`, `FuzzSplitStatements`, `FuzzParseDecimal`, `FuzzRedactDSN`, `mysql/wire_fault_test.go`, and `postgres/postgres_test.go`.
- [x] **Standalone Reference App & MVC Composition**: `examples/sql-showcase` and `mvc/sql_mvc.go` (`TestSQLMVCFullCompositionAcrossHTTPCLIAndQueue`) verified under `-race`.

## 2. Unresolved External Decisions & Pre-Publication CI Gates

Before publishing `rawgo-sql` to a public module proxy or tagging a public `v1.0.0`:

1. **Public Module Path & Repository Owner**: Replace `github.com/ericsonweah/rawgo/primitives/sql` with the user-authorized public domain/repository path across `go.mod` and internal subpackage imports (`mysql`, `postgres`, `cmd/rawgo-sql`).
2. **Formal License Confirmation**: Confirm copyright holder and license grant for [`LICENSE`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/sql/LICENSE) (currently local MIT candidate).
3. **Live PostgreSQL Server CI Qualification**: Execute `TestLivePostgresIntegration` (`RAWGO_SQL_TEST_POSTGRES_DSN`) against live PostgreSQL 15/16/17 instances before promoting `github.com/ericsonweah/rawgo/primitives/sql/postgres` from Experimental/Protocol-Verified to Production-Supported.
4. **Cross-Platform CI Matrix**: Run `CGO_ENABLED=0 go test -race ./...` on `linux/amd64`, `linux/arm64`, `darwin/arm64`, and `windows/amd64` runners across all supported Go minor releases.
