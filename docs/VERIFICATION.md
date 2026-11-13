# RawGo — Verification & Qualification Guide

RawGo strictly separates **canonical pure-Go verification** (which requires only the Go 1.27 standard toolchain with `CGO_ENABLED=0` and zero external binaries, C compilers, or network access) from **supplemental verification** (which exercises Go's `-race` detector via host CGo, Node.js ESM runtime tests, or Linux kernel `cgroupv2`/`runc`/`systemd` integration).

---

## 1. Canonical Pure-Go Boundary, AST & Handoff Verification (`CGO_ENABLED=0`, Zero External Binaries)

```sh
# 1. Parallel dependency graph, cross-tag Go AST import/generate & pure-Go frontend zero-deps audit (769 Go modules + 2 ESM packages)
cd mvc && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run ./cmd/rawgo verify-deps --root ..

# 2. Enterprise security headers, secret redaction, pure-Go frontend manifest & SHA-256 handoff integrity audit
cd mvc && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run ./cmd/rawgo audit --root ..

# 3. Offline two-phase topological release rehearsal (GOPROXY=file://)
cd mvc && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run ./cmd/rawgo release-prepare --root .. --self-test
```

What `verify-deps` and `audit` prove without Node.js or CGo:
- Every one of the **300 standalone primitives** (`primitives/<name>`) has zero `require`/`replace` directives and zero non-stdlib dependencies in `go list -deps -test`.
- Every `.go` file across all **769 Go modules** (parsed directly via `go/parser` regardless of `//go:build` OS/arch tags) contains zero `import "C"`, zero `golang.org/x/...` imports, zero third-party domain imports, zero sibling primitive imports inside `primitives/*`, and zero external `//go:generate` tool invocations.
- `frontend/package.json`, `frontend/reactive/package.json`, and all `.js`/`.mjs` sources contain zero npm `dependencies`/`devDependencies`/`peerDependencies`/`optionalDependencies`, zero `node_modules`, and zero third-party/CDN ES module specifiers.
- All preserved handoff files in `HANDOFF_MANIFEST.json` and `SHA256SUMS.txt` (including `docs/GO_STRENGTHS_HANDOFF_GUIDE.md`) match their recorded SHA-256 digests.

---

## 2. Standalone Primitive Isolation Proof (`scripts/verify_isolation.sh`)

To verify that standalone primitives compile, vet, and pass all tests when copied individually outside the repository tree into `mktemp -d` with no sibling directories, an empty `GOMODCACHE`, `GOWORK=off`, `GOPROXY=off`, `GOSUMDB=off`, and `CGO_ENABLED=0`:

```sh
# Pure-Go canonical isolation for targeted primitives (zero Node.js or CGo required)
RAWGO_SKIP_NODE=1 sh scripts/verify_isolation.sh observe raft stream gossip actor tsdb lsm discovery servicemesh crdt sqlite

# Full 300-primitive isolation proof (+ supplemental Node.js ESM checks if `node` is installed)
sh scripts/verify_isolation.sh
```

---

## 3. Canonical Module, CLI Diagnostic & Showcase Verification (`CGO_ENABLED=0`)

```sh
# Standalone primitives (v0.2.0 Go-Strengths Waves 1–3 & SQLite v0.4.0 upgrades)
cd primitives/observe     && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
cd primitives/raft        && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
cd primitives/stream      && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
cd primitives/gossip      && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
cd primitives/actor       && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
cd primitives/tsdb        && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
cd primitives/lsm         && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
cd primitives/discovery   && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
cd primitives/servicemesh && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
cd primitives/crdt        && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
cd primitives/sqlite      && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...

# Ordinary Go applications consuming standalone primitives directly (zero MVC imports)
cd examples/observe-showcase     && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
cd examples/raft-showcase        && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
cd examples/stream-showcase      && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
cd examples/gossip-showcase      && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
cd examples/actor-showcase       && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
cd examples/tsdb-showcase        && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
cd examples/lsm-showcase         && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
cd examples/servicemesh-showcase && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
cd examples/crdt-showcase        && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
cd examples/sqlite-showcase      && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...

# Lean 20-primitive Core MVC Kernel, 6 Domain Packs, full 300-primitive MVC & CLI
cd mvc && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test ./...

# Operational WAL/cluster/broker/gossip/actor/tsdb/lsm/mesh/crdt/discovery/sqlite/observability CLI inspectors
cd mvc && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run ./cmd/rawgo raft-inspect --self-test
cd mvc && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run ./cmd/rawgo stream-inspect --self-test
cd mvc && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run ./cmd/rawgo observe-inspect --self-test
cd mvc && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run ./cmd/rawgo gossip-inspect --self-test
cd mvc && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run ./cmd/rawgo actor-inspect --self-test
cd mvc && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run ./cmd/rawgo tsdb-inspect --self-test
cd mvc && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run ./cmd/rawgo lsm-inspect --self-test
cd mvc && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run ./cmd/rawgo mesh-inspect --self-test
cd mvc && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run ./cmd/rawgo crdt-inspect --self-test
cd mvc && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run ./cmd/rawgo discovery-inspect --self-test
cd mvc && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run ./cmd/rawgo sqlite-inspect --self-test
cd mvc && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run ./cmd/rawgo mcp-inspect --self-test
cd mvc && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run ./cmd/rawgo h3-inspect --self-test

# Full canonical pure-Go repository verification across all 769 Go modules
RAWGO_RACE=0 RAWGO_SKIP_NODE=1 sh scripts/verify_all.sh
```

---

## 4. Supplemental Verification (`-race` CGo, Node.js ESM Runtime & Bounded Fuzzing)

> **Prerequisite Disclosure**: Go's `-race` detector requires `CGO_ENABLED=1` and a host C toolchain; frontend JS execution tests use `node` (`v24+` / `v26+`) as an external test runner without `npm` or `node_modules`. Neither is a build or runtime dependency of RawGo.

```sh
# Supplemental Go race-detector verification on concurrent primitives, showcases & MVC
cd primitives/observe && CGO_ENABLED=1 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -race ./...
cd primitives/raft    && CGO_ENABLED=1 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -race ./...
cd primitives/stream  && CGO_ENABLED=1 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -race ./...
cd primitives/gossip  && CGO_ENABLED=1 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -race ./...
cd primitives/actor   && CGO_ENABLED=1 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -race ./...
cd primitives/tsdb    && CGO_ENABLED=1 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -race ./...
cd examples/observe-showcase && CGO_ENABLED=1 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -race ./...
cd examples/raft-showcase    && CGO_ENABLED=1 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -race ./...
cd examples/stream-showcase  && CGO_ENABLED=1 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -race ./...
cd examples/gossip-showcase  && CGO_ENABLED=1 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -race ./...
cd examples/actor-showcase   && CGO_ENABLED=1 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -race ./...
cd examples/tsdb-showcase    && CGO_ENABLED=1 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -race ./...
cd mvc && CGO_ENABLED=1 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -race ./core/... ./cmd/rawgo/...

# Supplemental Node.js ESM runtime checks (@rawgo/reactive v2.1.0 & @rawgo/frontend v1.2.0)
cd frontend/reactive && node tools/check-zero-deps.js && node tools/check-exports.js
cd frontend && node tools/check-zero-deps.js && node tools/check-exports.js && node tools/test-auth-passkeys.mjs && node tools/test-ai-stream.mjs && node tools/test-i18n.mjs && node tools/test-feature.mjs && node tools/test-nexos.mjs

# Bounded fuzzing examples (CGO_ENABLED=0)
cd primitives/sqlite  && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOTOOLCHAIN=local go test -fuzz=FuzzWALFrameDecoder -fuzztime=3s .
cd primitives/auth    && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOTOOLCHAIN=local go test -fuzz=FuzzWebAuthnCBORAndAuthData -fuzztime=3s .
cd primitives/unified && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOTOOLCHAIN=local go test -fuzz=FuzzClassifyPreface -fuzztime=3s .
cd primitives/bridge  && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOTOOLCHAIN=local go test -fuzz=FuzzDecodeBridgeV1Frame -fuzztime=3s .
```
