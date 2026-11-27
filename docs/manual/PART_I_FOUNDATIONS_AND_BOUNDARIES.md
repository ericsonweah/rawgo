# Part I — Architectural Laws, Zero-Dependency Boundary & Standalone Primitive Isolation

[← Back to Documentation Portal (`INDEX.md`)](INDEX.md) | [Next: Part II — Core MVC & Domain Packs →](PART_II_CORE_MVC_AND_DOMAIN_PACKS.md)

RawGo's engineering durability rests on two non-negotiable architectural invariants: **100% zero third-party dependencies** and **physical standalone isolation across all 301 primitives**. Rather than treating these boundaries as aspirational style guidelines, RawGo enforces them mechanically across every source file, build tag, JavaScript module, and release manifest in the **775-module** repository.

---

## 1.1 The Two Hard Project Boundaries

### Boundary 1: Zero Third-Party Dependencies
Every RawGo-owned Go package, CLI tool, code generator, benchmark, fuzz target, test suite, and browser runtime subsystem uses **exclusively**:
1. **The Go `1.27.4` Standard Library and Toolchain** (`CGO_ENABLED=0` for canonical builds and verification).
2. **Vanilla HTML5, CSS3, ES Modules (ESM), and Native Browser Web APIs** (`WebCrypto`, `Origin Private File System` / `OPFS`, `WebSocket`, `BroadcastChannel`, `IndexedDB`, `Navigation` / `History`, `Canvas`, `SVG`, `CustomElements`).
3. **First-Party RawGo Implementations** authored and maintained within this repository.

What is strictly excluded from RawGo's dependency graph:
- **Zero external Go modules**, including `golang.org/x/...` packages (`x/crypto`, `x/net`, `x/sys`, `x/sys/unix`, `x/sync`, `x/text`). Where protocols or cryptographic constructions such as Argon2id, BLAKE2b, ChaCha20-Poly1305, SCRAM-SHA-256-PLUS, QUIC (RFC 9000/9001/9221), HTTP/3 + QPACK (RFC 9114/9204), ACME `tls-alpn-01`/`ARI` (RFC 8737/9773), STUN/ICE-Lite/DCEP WebRTC (RFC 8489/8832), FROST (RFC 9591), RFC 9380/9497/9577 `VOPRF` `PrivacyPass`, RFC 8949 Deterministic CBOR, RFC 9052/9053/9679 `COSE` & RFC 8392/8747 `CWT-PoP`, FAPI 2.0 `JARM`, RFC 9420 `MLS` `TreeKEM` & Signal `DoubleRatchet`, Ring-LWE BFV, NIST FIPS 204/205 (`ML-DSA`/`SLH-DSA`), RFC 9162 Merkle Transparency Logs, SLSA v1.1 DSSE, Path-ORAM, or `QC-LDPC` / `CA-SCL` Polar codes are needed, RawGo implements them directly atop Go standard library primitives (`crypto/*`, `math/big`, `math/bits`, `encoding/binary`, `net`).
- **Zero CGo (`import "C"`)** in any RawGo source or test file across any OS/architecture `//go:build` tag. Even `primitives/sqlite` (`v0.17.0`) is 100% pure Go.
- **Zero vendored, copied, renamed, or relabelled third-party source trees**.
- **Zero npm packages, `node_modules`, bundlers (`webpack`, `vite`, `esbuild`, `rollup`), CSS preprocessors, or CDN runtime scripts**. Both `frontend/package.json` (`@rawgo/frontend` `v1.16.0`, `53` exact package entrypoints, `40` `#imports` aliases) and `frontend/reactive/package.json` (`@rawgo/reactive` `v2.2.0`, `37` exact entrypoints) maintain empty `{}` maps for `dependencies`, `optionalDependencies`, and `peerDependencies`, with `devDependencies` omitted altogether.

> [!NOTE]
> **Consuming Application Freedom**: RawGo's zero-dependency rule governs RawGo's own 775 Go modules and 2 ESM packages. External applications that import RawGo primitives or `mvc` remain completely free to combine RawGo with third-party libraries, cloud SDKs, or operational SaaS accounts in their own `go.mod` files.

### Boundary 2: Independent Standalone Primitive Architecture
Every directory under `primitives/<name>` (`301` total — `169` upgraded past `v0.1.0` [`167` tagged `> v0.1.0` + `gaussquad`/`sdspa`], `132` at `v0.1.0`) is an independently useful, self-contained Go module (`github.com/ericsonweah/rawgo/primitives/<name>`):
- Its `go.mod` contains **only** `module github.com/ericsonweah/rawgo/primitives/<name>` and `go 1.27.4`—**zero `require` directives** and **zero `replace` directives**.
- A primitive **never** imports, calls, shells out to, or depends on another RawGo primitive (`primitives/*`), a shared RawGo runtime/contracts package, or `github.com/ericsonweah/rawgo/mvc`.
- This prohibition applies equally to production `.go` files, `_test.go` suites, benchmarks, fuzzers, `//go:generate` directives, and inactive platform `//go:build` files.
- RawGo intentionally contains **no `go.work` workspace file** at the repository root so workspace path substitution can never mask undeclared cross-module coupling.

```mermaid
flowchart LR
    subgraph Forbidden["FORBIDDEN Coupling Patterns"]
        direction TB
        Bad1["primitives/auth importing primitives/jwt or primitives/crypto"]
        Bad2["primitives/servicemesh importing primitives/discovery"]
        Bad3["Shared 'primitives/common' or 'rawgo/contracts' base module"]
        Bad4["import 'C' or golang.org/x/crypto under //go:build linux"]
    end

    subgraph Allowed["CANONICAL RawGo Architecture"]
        direction TB
        Std["Go 1.27.4 Standard Library (net/http, context, database/sql, crypto/*, io/fs)"]
        PrimA["primitives/discovery v0.2.0 (0 require, 0 replace)"]
        PrimB["primitives/servicemesh v0.2.0 (0 require, 0 replace)"]
        Composer["mvc v1.15.0 / mvc/packs/* / Ordinary Go App"]
        PrimA --> Std
        PrimB --> Std
        Composer -->|"Coordinates via Public APIs (e.g. SyncClusterFromDiscovery)"| PrimA
        Composer -->|"Coordinates via Public APIs"| PrimB
    end
```

---

## 1.2 Native First-Party Code Incorporation & Provenance Tracking

Occasionally, a standalone primitive benefits from first-party wire framing or codec logic that also exists elsewhere in RawGo—for example:
- `primitives/unified` (`v0.12.0`) owns internal `uhttp`, `utcp`, `uws`, and `uudp` protocol handlers so a single-port multiplexer works standalone without importing `primitives/http`, `primitives/tcp`, `primitives/ws`, or `primitives/udp`.
- `primitives/rawmongo` (`v0.2.0`) owns native BSON 1.1 encoding/decoding internally so MongoDB wire `OP_MSG` drivers work standalone without importing `primitives/bson`.
- `primitives/jwt` (`v0.2.0`) owns RFC 8949 Deterministic CBOR, RFC 9052/9053/9679 `COSE_Sign1`/`COSE_Encrypt0`/`COSEKeyThumbprint`, and RFC 8392/8747 `CWT` alongside JOSE JWT/JWK without importing `primitives/crypto` or `primitives/auth`.
- `primitives/auth` (`v0.16.0`) owns pure-Go Argon2id/BLAKE2b, RFC 8949 Deterministic CBOR & Tag 24 (`mso_mdoc`), `COSE_Sign1`, RFC 8392/8747 `CWT-PoP`, OAuth 2.0 / FAPI 2.0 `JARM`, Synced vs. Hardware-Bound Passkey Policy Engine, JOSE/JWE (`ECDH-ES+A256KW`), RFC 9380 `P256_XMD:SHA-256_SSWU_RO_` + RFC 9497 `VOPRF` + RFC 9577 unlinkable `PrivacyPass`, W3C `DBSC`, PQ-Composite `MLDSA65-Ed25519` RFC 9421 + RFC 9530 `Content-Digest`, WebAuthn Level 3 `prf` DEK envelopes, RFC 9396 `RAR` + `MLDSA65-Ed25519` PQ-`DPoP` transaction binding, `SelectiveMerkleCredential`, NIST FIPS 203 `X25519MLKEM768` envelopes, IETF JOSE Composite PQ (`MLDSA65-Ed25519` over `crypto/mldsa` + `crypto/ed25519`), RFC 9180 `crypto/hpke` token envelopes, SCIM 2.0 recursive-descent filter evaluation, and X.509 attestation verifiers internally without importing `primitives/hash`, `primitives/crypto`, `primitives/pqc`, or `primitives/jwt`.

When RawGo-owned code is incorporated into a standalone primitive:
1. All import references to the origin module are removed; the code lives inside the receiving primitive's module (typically in internal packages or dedicated files).
2. Provenance, origin commit/module lineage, and cross-copy security/bugfix obligations are documented explicitly in `PROVENANCE.md` or `ORIGIN_AND_PROVENANCE.md` inside the receiving primitive (e.g., `primitives/unified/PROVENANCE.md`, `primitives/auth/ORIGIN_AND_PROVENANCE.md`, `primitives/sql/ORIGIN_AND_PROVENANCE.md`).

---

## 1.3 The Inert-Import Law & Explicit Lifecycle Ownership

Importing any RawGo package (`_ "github.com/ericsonweah/rawgo/primitives/..."` or `"github.com/ericsonweah/rawgo/mvc"`) is guaranteed to be **100% side-effect-free** with respect to OS and runtime resources:
- **Zero `init()` goroutines**: Importing a package never spawns background ticker, sweeper, compaction, or health-probe goroutines.
- **Zero `init()` I/O**: Importing a package never opens TCP/UDP listeners, dials databases, reads `.env` files, or touches the filesystem. (The sole standard-library registration exception is `database/sql.Register("rawgo-sqlite3", ...)` in `primitives/sqlite`, which registers an in-memory struct pointer in `database/sql` without opening files or starting goroutines.)
- **Zero singleton application state**: Neither `primitives/*`, `mvc/core.App`, nor `mvc.App` uses package-level global state. Tests and multi-tenant hosts routinely instantiate dozens of isolated `mvc.App` or `raft.Node` instances in parallel inside a single OS process.

Every stateful component follows a deterministic three-stage lifecycle:

```mermaid
stateDiagram-v2
    [*] --> Constructed: "New(...) / Open(...)"
    Constructed --> Running: "Start(ctx) / ListenAndServe()"
    Running --> Draining: "SetDraining(true) / Drain(ctx)"
    Draining --> Closed: "Shutdown(ctx) / Close()"
    Constructed --> Closed: "Close() without Start"
    Closed --> [*]
```

| Lifecycle Stage | Resource Guarantee | Representative RawGo APIs |
| :--- | :--- | :--- |
| **1. Construction / Open** | Validates configuration, allocates bounded structures, and (for `Open*`) acquires single-writer `LOCK` + replays WAL without starting network listeners. | `core.New(opts)`, `mvc.New(opts)`, `sql.Open(cfg)`, `sqlite.OpenEngine(path)`, `raft.OpenNode(cfg)`, `unified.NewSubprocessExecutionPool(cfg)` |
| **2. Explicit Start** | Binds `net.Listener` / `net.PacketConn` sockets, spawns bounded worker/compaction/supervision goroutines tied to a cancellation context. | `app.Start(ctx)`, `pool.Start(ctx)`, `srv.Start(ctx)`, `canary.RunCanaryUpgrade(ctx, spec)` |
| **3. Drain & Shutdown** | Flips `/readyz` (`503` `"draining": true`) and `DrainController` (`Connection: close` + `Retry-After`) while keeping `/livez` `200 OK`; drains in-flight requests up to `ctx` deadline, flushes WALs, and releases `LOCK`s. | `app.Health.SetDraining(true)`, `srv.Drain(ctx)`, `app.Shutdown(ctx)`, `eng.Close()` |

---

## 1.4 Native Go Interoperability Contracts

RawGo avoids inventing proprietary universal base structs or mandatory framework wrappers where Go's standard library already provides idiomatic interfaces:

| Boundary Concern | Standard Go Contract Used Across RawGo | Standalone & MVC Interoperability Example |
| :--- | :--- | :--- |
| **HTTP Routing & Middleware** | `http.Handler`, `http.HandlerFunc`, `func(http.Handler) http.Handler`, `*http.Request.PathValue` | Any `net/http` middleware wraps `router.Router`, `servicemesh.SidecarProxy.ProxyHandler()`, `raft.HTTPTransport`, `tsdb.Engine.HTTPHandler()`, `lsm.Engine.HTTPHandler()`, or `mvc.App.Handler()` directly. |
| **Cancellation & Deadlines** | `context.Context` (`context.WithTimeout`, `signal.NotifyContext`) | Propagated end-to-end through `sql.DB.WithTx(ctx, ...)`, `stream.Broker.PollContext(ctx, ...)`, `actor.AskContext(ctx, ...)`, `ai.Client.RunToolLoop(ctx, ...)`, and `sim.SampleNUTS(ctx, ...)`. |
| **Relational Persistence** | `database/sql`, `database/sql/driver`, `sql.Scanner`, `driver.Valuer` | `primitives/sqlite` registers `"rawgo-sqlite3"` for standard `*sql.DB` use, while `primitives/sql.FromSQL(sqlDB, dialect)` wraps caller-owned `*sql.DB` pools as **borrowed** handles (`IsBorrowed() == true`) without closing the caller's pool on `Close()`. |
| **Streaming & Assets** | `io.Reader`, `io.Writer`, `io.ReadSeeker`, `io/fs.FS` (`embed.FS`, `os.DirFS`) | `view.Engine`, `assets.Server`, `storage.Storage`, and `pdf` consume standard `io/fs.FS` and `io.Writer` streams for zero-copy static/embedded delivery. |
| **Sockets & Multiplexing** | `net.Listener`, `net.Conn`, `net.PacketConn`, `*tls.Config` | `unified.Server`, `quic`, `raft.TCPTransport`, `gossip.ClusterAgent`, and `actor.TCPTransport` accept standard listeners and `crypto/tls` configurations (including `deploy.DynamicCertRotator.GetCertificate`). |
| **Structured Diagnostics** | `log/slog` (`slog.Level`, `slog.Attr`) | `observe.Logger` integrates standard `slog` levels with an $O(1)$ bounded circular ring buffer, `MaxRecordBytes` truncation, and automatic secret redaction. |

### Minimal Standalone Consumption Example (`0` `mvc` Imports)

An ordinary Go binary can combine `primitives/router`, `primitives/observe`, and `primitives/sqlite` using nothing but `net/http` and `database/sql`:

```go
package main

import (
	"context"
	"database/sql"
	"log"
	"net/http"
	"time"

	"github.com/ericsonweah/rawgo/primitives/observe"
	"github.com/ericsonweah/rawgo/primitives/router"
	_ "github.com/ericsonweah/rawgo/primitives/sqlite"
)

func main() {
	db, err := sql.Open("rawgo-sqlite3", "file:app.sqlite?_journal_mode=WAL")
	if err != nil {
		log.Fatal(err)
	}
	defer db.Close()

	health := observe.NewHealthChecker(2 * time.Second)
	health.RegisterLiveness("process", func(context.Context) error { return nil })
	health.Register("sqlite", db.PingContext)

	rt := router.New(router.Options{})
	rt.Get("/livez", health.LivenessHandler())
	rt.Get("/readyz", health.ReadinessHandler())
	rt.Get("/items/{id}", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"` + r.PathValue("id") + `"}`))
	}))

	srv := &http.Server{Addr: "127.0.0.1:8080", Handler: rt}
	log.Fatal(srv.ListenAndServe())
}
```

---

## 1.5 Cross-Platform AST & Isolation Verification

A clean `go.mod` or a passing `go build` on a single host OS (`darwin/amd64` or `linux/amd64`) is **not** sufficient to prove architectural compliance: a developer could accidentally place `import "C"`, `golang.org/x/sys/unix`, or a sibling primitive import inside a `//go:build windows` or `//go:build linux` file that `go list` skips on macOS.

RawGo closes every loophole through three complementary pure-Go verification gates:

### Gate 1: `rawgo verify-deps` (`mvc/cmd/rawgo/verify_and_inspect.go`)
```sh
cd mvc && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local \
  go run ./cmd/rawgo verify-deps --root ..
```
1. **Manifest Directive Check**: Scans all **301** `primitives/*/go.mod` files and fails immediately if any `require`, `replace`, `exclude`, or `retract` directive exists.
2. **Parallel `go list -deps -test` Graph Audit**: Resolves the full transitive test + runtime dependency graph across all **775 Go modules** (`301` primitives + `1` `mvc` + `473` `examples/*`), rejecting any non-stdlib package in `primitives/*` and any external domain outside `github.com/ericsonweah/rawgo/...` in `mvc` and `examples/*`.
3. **Unconditional Cross-Tag `go/parser` AST Walk**: Parses the AST of **every `.go` file on disk** across the entire repository—ignoring `//go:build` OS/arch exclusions—to forbid `import "C"`, `golang.org/x/...`, external domains, cross-primitive imports, and external `//go:generate` commands.
4. **Pure-Go Frontend ESM Zero-Deps Audit**: Inspects `frontend/package.json`, `frontend/reactive/package.json`, confirms absence of `node_modules`, and scans every `.js`/`.mjs` import/export specifier to reject third-party bare specifiers or remote `https://` CDN URLs—without requiring Node.js to be installed.

### Gate 2: `scripts/verify_isolation.sh` (Physical Directory Isolation)
```sh
# Test targeted primitives or omit arguments to isolate all 301 primitives sequentially
RAWGO_SKIP_NODE=1 sh scripts/verify_isolation.sh sqlite ukkonen aho bitap repair arithcode networksimplex ledger jwt crypto schemareg eventsource auth ldpc polar graphql cache reconcile gentzen angluin vass admm sqp lbm
```
Copies each primitive out of the repository into an isolated `mktemp -d` directory with **no sibling `primitives/`**, **no `mvc/`**, an **empty `GOMODCACHE`**, `GOWORK=off`, `GOPROXY=off`, `GOSUMDB=off`, and `CGO_ENABLED=0`, then executes `go vet ./...` and `go test ./...`.

### Gate 3: Canonical vs. Supplemental Verification Split
RawGo explicitly discloses tool prerequisites in [`docs/VERIFICATION.md`](../VERIFICATION.md):
- **Canonical Verification (`CGO_ENABLED=0`, `RAWGO_SKIP_NODE=1`)**: Requires *only* the Go `1.27.4` toolchain; zero C compiler, zero Node.js, zero network access.
- **Supplemental Verification**: Go's `-race` detector (`CGO_ENABLED=1`, requires host C toolchain), browser ESM execution suites (`node v24+/v26+` running `frontend/tools/test-*.mjs` & `frontend/tests/cose_mls_wave10.test.mjs` with zero `npm`/`node_modules`), `/usr/bin/sqlite3 PRAGMA integrity_check` cross-engine verification, and Linux kernel `cgroup v2` / `SCM_RIGHTS` integration tests.

---

## 1.6 Two-Phase Multi-Module Release Engineering (`rawgo release-prepare`)

Because `primitives/*` have zero dependencies while `mvc` (`github.com/ericsonweah/rawgo/mvc`) and `examples/*` depend on `primitives/*` via local `replace ../primitives/<name>` directives during in-tree development, publishing tagged Go modules to a Git remote and Go module proxy (`proxy.golang.org` or private enterprise proxy) requires topological two-phase release staging (`301` Phase 1 leaf primitive tags—including `169` upgraded past `v0.1.0` [`167` tagged `> v0.1.0` + `gaussquad`/`sdspa`] with `24` upgraded in `v1.16.0`—plus `1` Phase 2 `mvc/v1.16.0` tag = **`302` total tags**).

`rawgo release-prepare` (`mvc/cmd/rawgo/release_prepare.go`) automates and rehearses this entire flow non-destructively without mutating `--root`:

```mermaid
sequenceDiagram
    participant Dev as Release Engineer
    participant Tool as rawgo release-prepare
    participant Git as Git Remote / Tags
    participant Proxy as Go Module Proxy (or file:// Rehearsal)

    Dev->>Tool: Phase 1: --root .. --out /tmp/stage-p1 --mvc-version v1.15.0
    Tool-->>Dev: Validates 301 primitives, emits topological tag manifest (302 total tags)
    Dev->>Git: Push Phase 1 tags: primitives/<name>/vX.Y.Z (all 301 modules, 24 upgraded in v1.15.0)
    Git->>Proxy: Proxy indexes primitives/<name>@vX.Y.Z
    Dev->>Tool: Phase 2: --root .. --out /tmp/stage-p2 --mvc-version v1.15.0 --strip-local-replaces --verify
    Tool->>Proxy: Verifies staged mvc/go.mod & starter templates compile with 0 local replaces
    Dev->>Git: Commit stripped go.mod on release tag & push mvc/v1.16.0
```

### Key `release-prepare` Commands

```sh
# 1. Self-contained end-to-end offline rehearsal (synthesizes local GOPROXY=file:// module zip archive,
#    strips local replace directives, and proves post-tag compilation completely offline)
cd mvc && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local \
  go run ./cmd/rawgo release-prepare --root .. --mvc-version v1.15.0 --self-test

# 2. Ephemeral dry-run staging manifest preview (never writes to --root)
cd mvc && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local \
  go run ./cmd/rawgo release-prepare --root .. --mvc-version v1.15.0 --dry-run

# 3. Stage Phase 2 proxy-ready tree into an external directory with replace directives stripped
cd mvc && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local \
  go run ./cmd/rawgo release-prepare --root .. --out /tmp/rawgo-v1.15.0-stage \
  --mvc-version v1.15.0 --strip-local-replaces --verify
```

> [!WARNING]
> `rawgo release-prepare` refuses `--out` paths pointing inside live repository roots (`.`, `primitives`, `mvc`, `frontend`) with exit code `2` so staging operations can never accidentally strip development `replace` directives in your working tree.
