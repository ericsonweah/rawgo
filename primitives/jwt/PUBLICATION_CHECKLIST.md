# `rawgo-jwt` Release & Publication Readiness Checklist

## 1. Verified Local Release Readiness
- [x] **Zero Third-Party Dependencies**: `primitives/jwt/go.mod` contains only `module github.com/ericsonweah/rawgo/primitives/jwt` and `go 1.27` (`0` `require` directives, `0` `replace` directives).
- [x] **Standalone Isolation**: Builds, vets, tests, fuzzes, and benchmarks in complete isolation with `GOWORK=off GOPROXY=off GOSUMDB=off CGO_ENABLED=0`.
- [x] **No Inter-Primitive Dependencies**: Does not import `rawgo-security`, `rawgo-hash`, `rawgo-config`, `rawgo-cache`, or `mvc`.
- [x] **Zero Import Side Effects**: Importing `github.com/ericsonweah/rawgo/primitives/jwt` starts zero goroutines, opens zero network sockets, and mutates zero global state.
- [x] **Standards & Security Hardening**: Verified against RFC 7515, RFC 7517, RFC 7518, RFC 7519, RFC 7638, RFC 7800, RFC 8037, RFC 8725, RFC 9068, and RFC 9864 test vectors and negative security tests.
- [x] **Dual Integration**: Verified in standalone application (`examples/jwt-showcase`) and composed into `github.com/ericsonweah/rawgo/mvc` (`mvc/jwt_mvc.go`, `mvc/jwt_mvc_test.go`, `rawgo jwt-inspect`).

## 2. Unresolved Public Metadata (External Publication Blockers)
Per `AGENTS.md`, no remote owner, public module path, or publishing authority is assumed for public module release:
- **Local Candidate Module Path**: `github.com/ericsonweah/rawgo/primitives/jwt` (replace with final public domain module path prior to tagging `v0.1.0` for public proxy indexing).
- **License**: Local candidate MIT [`LICENSE`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/jwt/LICENSE) included; confirm final copyright holder string before public release.
