# Publication and Release Readiness Checklist — `rawgo-unified` (`v0.1.0`)

## 1. Module Identity and Dependency Boundary

| Check | Status | Evidence |
| :--- | :--- | :--- |
| Module path declared (`github.com/ericsonweah/rawgo/primitives/unified`) | **PASS** | `primitives/unified/go.mod` |
| Zero `require` or `replace` directives in `go.mod` | **PASS** | `primitives/unified/go.mod` (only `module` and `go 1.27`) |
| Zero `go.sum` or external module fetches (`GOPROXY=off`) | **PASS** | Verified with `GOWORK=off GOPROXY=off go test -race ./...` |
| Zero imports of `rawgo-http`, `rawgo-tcp`, `rawgo-ws`, `rawgo-udp`, or `mvc` | **PASS** | Verified via `go list -deps ./...` and isolated `/tmp` directory build |
| Zero `golang.org/x/...`, CGo, or third-party packages | **PASS** | Standard library + RawGo-owned code only |
| Provenance and cross-copy evaluation documented | **PASS** | `primitives/unified/PROVENANCE.md` |

## 2. Functional and Security Qualification

| Check | Status | Evidence |
| :--- | :--- | :--- |
| Single IP + numeric port serves HTTP, WebSocket, Custom TCP, and UDP simultaneously | **PASS** | `TestFourProtocolsSamePortSimultaneous` (`unified_test.go`) |
| Ephemeral `:0` port discovery + atomic rollback when UDP port is occupied | **PASS** | `TestUDPBindConflictRollbackAndCallerSuppliedEndpoints` (`unified_test.go`) |
| IPv4 (`127.0.0.1`), IPv6 (`[::1]`), and Dual-Stack wildcard (`:0`) bindings | **PASS** | `TestIPv6AndWildcardBindings` (`unified_test.go`) |
| Fragmented `1..3` byte TCP classification with 100% byte preservation (`PrebufferedConn`) | **PASS** | `TestFragmentedClassificationAndBytePreservation` & `FuzzClassifyTCPStreamAndBytePreservation` |
| Ambiguous prefix / conflict rejection at startup | **PASS** | `TestProtocolMatcherConflictAndAmbiguity` (`unified_test.go`) |
| TLS 1.2/1.3 ALPN (`h2`, `http/1.1`, `rawgo-tcp-v1`, custom ALPN), mTLS, and no-silent-downgrade | **PASS** | `TestTLSRequiredALPNMixedModeAndUDPSecurityBoundary` (`unified_test.go`) |
| Separate UDP security (`CookieProtector` + AES-256-GCM `PacketProtector`) on the unified port | **PASS** | `TestTLSRequiredALPNMixedModeAndUDPSecurityBoundary` (`unified_test.go`) |
| Mixed-traffic anti-starvation and deadline-bounded `Shutdown(ctx)` | **PASS** | `TestMixedTrafficAntiStarvationAndShutdownTimeout` (`unified_test.go`) |
| Standalone consumer + browser verification (`examples/unified-showcase`) | **PASS** | `examples/unified-showcase/main_test.go` + headless Chromium verification |
| MVC integration using the public `unified` API (`mvc/unified_mvc.go`) | **PASS** | `mvc/unified_mvc_test.go` |

## 3. Unresolved Public Metadata (External Publication Blockers)

Per `AGENTS.md`:
- **Public Module Path**: Currently uses local placeholder `github.com/ericsonweah/rawgo/primitives/unified`. Before pushing to a public VCS host, replace `github.com/ericsonweah/rawgo/primitives/unified` with the user-authorized domain/repository path across `go.mod` and internal subpackage imports (`uhttp`, `utcp`, `uws`, `uudp`).
- **License Owner / Copyright Year**: Placeholder MIT license in `primitives/unified/LICENSE` awaits final legal owner metadata from the user.
- **Remote VCS / Tagging**: No remote git repository or credentials have been supplied; `v0.1.0` is prepared locally.
