# RawGo — Architecture & Module Boundaries

Current inventory: **301 primitives, one MVC module, 473 examples (775 Go
modules)**; `@rawgo/frontend` 1.15.0 (55 export keys, 44 import aliases) and
`@rawgo/reactive` 2.2.0 (42 export keys). MVC core imports 20 primitives and has
eight opt-in packs: admin, ai, commerce, data, observability, ops, protocol, scicomp.
The versioned descriptions below retain the historical wave snapshot. Consult
[AUDIT.md](AUDIT.md) for current verification rather than treating that snapshot
as an ecosystem-wide readiness assertion. Per-module minimum Go directives vary;
the audit host runs Go 1.27.3. Other versions and platforms require separate evidence.

## 1. Architectural Overview (769 Go Modules + Zero-Dependency Frontend Suite)

RawGo is organized into strictly separated, zero-third-party-dependency layers:

1. **300 Standalone Primitives (`primitives/<name>`)**:
   - Each primitive is an independent Go module (`github.com/ericsonweah/rawgo/primitives/<name>`) with zero `require` and zero `replace` directives in its `go.mod`.
   - Each primitive uses only the Go 1.27 standard library (`go1.27.4`). No primitive imports another RawGo primitive, a shared RawGo runtime, or `github.com/ericsonweah/rawgo/mvc` across any source, test, generator, or `//go:build` platform file.
   - Where a standalone primitive incorporates first-party RawGo code (such as `primitives/unified` incorporating `uhttp`, `utcp`, `uws`, and `uudp`, or `primitives/rawmongo` incorporating BSON 1.1 codecs), the receiving primitive owns and maintains that source independently with documented provenance (`PROVENANCE.md` / `ORIGIN_AND_PROVENANCE.md`).
   - Importing a primitive never starts background goroutines, opens files/sockets, or mutates global application state.
2. **Unified Zero-Dependency Browser Frontend Suite (`frontend/`)**:
   - `@rawgo/frontend` (`v1.2.0`) and `@rawgo/reactive` (`v2.1.0`) provide a 17-package vanilla ES module browser runtime (`reactive`, `view`, `live`, `events`, `editor`, `highlighter`, `ws-client`, `pwa`, `push`, `helpers`, `components`, `sdspa`, `auth`, `ai`, `i18n`, `feature`, `nexos`) served bundler-free via native `<script type="importmap">` (`view.FrontendImportMap` + `view.FrontendImportMapCSPHash`).
   - Both `frontend/package.json` and `frontend/reactive/package.json` carry zero `dependencies`, `devDependencies`, `optionalDependencies`, `peerDependencies`, and `bundledDependencies`, with zero `node_modules`.
3. **MVC Composition, Lean Core Kernel, Domain Packs & CLI Tooling (`mvc` — 1 Go Module)**:
   - Root `github.com/ericsonweah/rawgo/mvc` composes all **300** standalone primitives through their supported public APIs (`mvc.IntegratedPrimitives()`).
   - `github.com/ericsonweah/rawgo/mvc/core` provides a fast-compiling **20-primitive Core MVC Kernel** (`dotenv`, `config`, `observe`, `http`, `router`, `security`, `session`, `auth`, `access`, `jwt`, `validation`, `store`, `cache`, `view`, `assets`, `event`, `queue`, `scheduler`, `mail`, `notify`) leveraging Go 1.27 lazy module pruning, extendable via 6 opt-in domain packs (`mvc/packs/{ai,commerce,data,observability,ops,protocol}`).
   - `github.com/ericsonweah/rawgo/mvc/cmd/rawgo` provides pure-Go developer, boundary-verification, diagnostic, and release tooling (`verify-deps`, `audit`, `release-prepare`, `raft-inspect`, `stream-inspect`, `observe-inspect`, `gossip-inspect`, `actor-inspect`, `tsdb-inspect`, `lsm-inspect`, `mesh-inspect`, `crdt-inspect`, `discovery-inspect`, `sqlite-inspect`, `mcp-inspect`, `h3-inspect`, `lsp`, `typegen`, `dev`, `scaffold`, `staging-check`).
4. **468 Reference Applications & Standalone Showcases (`examples/*` — 468 Go Modules)**:
   - Prove all three consumption models:
     1. Direct ordinary-Go consumption of individual primitives with zero MVC imports (e.g., `examples/observe-showcase`, `examples/raft-showcase`, `examples/stream-showcase`, `examples/gossip-showcase`, `examples/actor-showcase`, `examples/tsdb-showcase`, `examples/sqlite-showcase`, `examples/mcp-showcase`, `examples/quic-showcase`, `examples/rawx-ops`, `examples/rawgo-runtime`).
     2. Lean `mvc/core` + opt-in `mvc/packs/*` composition (`examples/mvc-core-showcase`, `examples/rawdesk`, `examples/rawcommerce`, `examples/rawcloud`).
     3. Full-stack `mvc` & multi-primitive Sovereign Flagships (`examples/opsboard`, `examples/rawpress-forge`, `examples/rawx-console`, `examples/isomorphic-studio`, and 160 Sovereign Flagship applications).

```mermaid
flowchart TD
    subgraph ConsumerApps["468 Reference & Consumer Applications (examples/*)"]
        FlagshipApps["MVC & Core+Packs Apps: opsboard, rawdesk, rawcommerce, rawcloud, rawx-console, isomorphic-studio"]
        StandaloneShowcases["Standalone Ordinary-Go Apps: observe-showcase, raft-showcase, stream-showcase, sqlite-showcase, rawx-ops, rawgo-runtime, ..."]
    end

    subgraph MVCLayer["MVC Composition, Core Kernel, 6 Packs & CLI (1 Go Module)"]
        MVC["github.com/ericsonweah/rawgo/mvc + mvc/core + mvc/packs/* + cmd/rawgo"]
    end

    subgraph FrontendSuite["Zero-Dependency Browser ESM Suite (frontend/)"]
        RawGoFrontend["@rawgo/frontend v1.2.0 (17 Subsystems, 0 npm deps)"]
        RawGoReactive["@rawgo/reactive v2.1.0 (37 Entrypoints, SSR & Hydration, 0 npm deps)"]
    end

    subgraph Primitives["300 Self-Contained Standalone Primitives (0 Inter-Dependencies)"]
        Net["Networking & Protocols: http, tcp, udp, ws, quic (v0.2.0), acme, unified (v0.3.0), bridge (v0.2.0), servicemesh (v0.2.0 L7 Proxy + xDS), router, rpc, proxy, mcp, lsp"]
        Dist["Distributed & Messaging: raft (v0.2.0 WAL + RFT1 TCP/HTTP), stream (v0.2.0 WAL + HTTP), gossip (v0.2.0 RGS1 UDP + RGST1 TCP), actor (v0.2.0 RACT1 TCP), discovery (v0.2.0), crdt (v0.2.0 RCRD1 + WAL), microservice, reconcile, pbft"]
        Data["Data & Storage: sqlite (v0.4.0 WITHOUT ROWID + JSON TVFs + R-Tree), sql (v0.2.0 MySQL/PG v3), tsdb (v0.2.0 WAL + Gorilla + HTTP), lsm (v0.2.0 WAL + MVCC + SSTable v2), store (v0.2.0), rawmongo, journal, cache, redis, search, vector"]
        Sec["Security & Identity: security, waf, hash, crypto, vault (v0.2.0), jwt, auth (v0.3.0 Passkeys/SSO), access (v0.3.0), iam, session"]
        Ops["Observability, Runtime & Async: observe (v0.2.0), telemetry, monitor, logger, concurrency, resilience, queue (v0.3.0), scheduler, pm (v0.2.0), deploy (v0.2.0)"]
        Web["Views, Media & Scientific/Domain: view, html, css, assets, js, live (v1.2), editor, i18n, feature, pdf, image, ai, + scientific/formal primitives"]
    end

    FlagshipApps --> MVC
    FlagshipApps --> RawGoFrontend
    StandaloneShowcases --> Net & Dist & Data & Sec & Ops & Web
    MVC --> Net & Dist & Data & Sec & Ops & Web
    MVC --> RawGoFrontend
    RawGoFrontend --> RawGoReactive
```

---

## 2. Native Go, Distributed Systems & Operational Contracts

- **HTTP, Transport & Multiprotocol Boundaries**: HTTP-capable primitives (`router`, `http`, `security`, `session`, `auth`, `observe`, `raft`, `stream`, `tsdb`, `mcp`, `assets`, `css`, `editor`, `proxy`, `view`, `realtime`) expose standard `http.Handler` and `func(http.Handler) http.Handler`, while `tcp`, `udp`, `ws`, `quic`, `rpc`, `raft.TCPTransport`, `gossip.ClusterAgent` (`net.UDPConn` + `net.Listener`), `actor.TCPTransport`, and `unified` operate over standard `net.Listener`, `net.PacketConn`, and `net.Conn`.
- **Separation of Liveness, Readiness & Graceful Drain (`observe` `v0.2.0`, `mvc/core`, `mvc`)**:
  - `HealthChecker.LivenessHandler()` (`/livez`) stays `200 OK` while the Go process is responsive so orchestrators do not prematurely `SIGKILL` draining pods.
  - `HealthChecker.ReadinessHandler()` (`/readyz`) executes registered dependency probes concurrently with panic isolation and immediately flips to `503 Service Unavailable` (`"draining": true`) upon `SetDraining(true)` during `Shutdown(ctx)`.
- **Explicit Durability, Consensus & Uncertain-Outcome Semantics (`raft` `v0.2.0` & `stream` `v0.2.0`)**:
  - **Consensus (`primitives/raft` `v0.2.0`)**: Supports both volatile (`NewNode` / `NewCluster`) and crash-durable (`OpenNode` / `OpenDurableCluster` backed by `"RWFTWAL1"` CRC32C-framed `raft.wal` + atomic `snapshot.json` + single-writer `LOCK`) modes. `HardState` and `LogEntry` mutations persist before RPC responses or replication broadcasts (`SyncAlways` fsyncs per write; `SyncBatch` flushes to OS page cache until explicit `Sync()`/`CreateSnapshot()`/`Close()`). Replicated `(ClientID, SequenceNum)` session deduplication prevents duplicate state-machine execution on retry, and post-append quorum timeouts return `*UncertainProposalError` (`IsUncertainProposal`, HTTP `504` `outcome_unknown: true`) rather than masking unknown commit outcomes.
  - **Commit-Log Broker (`primitives/stream` `v0.2.0`)**: Supports volatile (`NewBroker`) and crash-durable (`OpenBroker` backed by `"RWSMWAL1"` CRC32C-framed `stream.wal` + atomic `snapshot.json` + single-writer `LOCK`) modes. Crash recovery automatically truncates torn tail frames, rejects mid-file corruption (`ErrCorruptWAL`), and aborts uncommitted `TxStatusInFlight` transactions on reopen so `IsolationReadCommitted` consumers never observe uncommitted records. Partitions enforce bounded `MaxRecordBytes`, `MaxPartitionRecords`, and `MaxPartitionBytes` (`OverflowReject` vs. `OverflowDropOldest`) with $O(1)$ dense / $O(\log N)$ sparse offset indexing across compaction and retention truncation.
  - **Epidemic Membership & Anti-Entropy (`primitives/gossip` `v0.2.0`)**: Provides **eventual consistency** (LWW timestamp + origin tie-breaking with tombstone retention/pruning) and weakly-consistent SWIM membership—distinct from `raft`'s linearizable quorum consensus. `"RGS1"` UDP datagram `ClusterAgent` enforces MTU-bounded piggyback trimming (`MaxDatagramBytes`) without burning transmit budgets on dropped items, rescues asymmetric packet loss via indirect `PING-REQ(k)` relays before marking `StatusSuspect` -> `StatusDead`, and performs bounded push-pull `"RGST1"` TCP Merkle sync (`SyncAntiEntropyTCP`) that short-circuits in $O(1)$ when 16-bucket dirty-tracked root digests match.
  - **Actor Runtime & Remote Delivery (`primitives/actor` `v0.2.0`)**: Uses GC-safe circular `envelopeRing` mailboxes (zeroing dequeued slots immediately), pooled epoch-guarded `Ask` waiters/timers, recursive bottom-up child termination, `DirectiveEscalate` parent failure propagation, deterministic `System.Shutdown(ctx)` (`ErrSystemShuttingDown`), idle virtual grain passivation (`Passivating{}`), and `"RACT1"` framed TCP remoting (`TCPTransport`) with synchronous transport ACKs propagating remote `ErrMailboxFull`/`ErrActorNotFound` (`429`/`404`) and returning `*UncertainDeliveryError` (`ErrUncertainDelivery`) if a socket drops after frame write before ACK receipt.
  - **Time-Series Database (`primitives/tsdb` `v0.2.0`)**: Supports volatile (`NewEngine` / `NewEngineWithOptions`) and crash-durable (`OpenEngine` backed by `"RWTSWAL1"` 29-byte CRC32C sample frames + atomic `"RWTSSNP1"` Gorilla binary checkpoints + single-writer `LOCK`) modes. Crash recovery truncates torn EOF tails while rejecting mid-file bitrot (`ErrCorruptWAL`). Queries execute smallest-first inverted postings intersections with bounded `MaxSeries` (`ErrMaxSeriesExceeded` -> `429`) and `MaxSamplesPerQuery` (`ErrQueryBudgetExceeded` -> `422`), $O(1)$ cached latest-sample Prometheus exposition, and standalone `Engine.HTTPHandler()`.
  - **LSM-Tree Key-Value Storage (`primitives/lsm` `v0.2.0`)**: Enforces single-writer directory `LOCK` fencing (`ErrDirLocked`), crash-safe atomic `MANIFEST` (`"RGLSMMF1"`), `"RGLSMWL2"` Castagnoli CRC32C batch WAL (`SyncAlways` / `SyncBatch` / `SyncNone`, torn-tail EOF truncation vs. mid-file `ErrCorruptWAL`), `v2` SSTables (`"RGLSMST2"` with $O(1)$ `MinKey`/`MaxKey` footer open, Bloom filters, and 16-shard LRU decoded-block cache), streaming min-heap $k$-way merge `NewIterator(lower, upper)`, pin-safe MVCC `NewSnapshot()` isolation across concurrent background compactions, and standalone `Engine.HTTPHandler()`.
  - **Service Discovery & L7 Service Mesh (`primitives/discovery` `v0.2.0` + `primitives/servicemesh` `v0.2.0`)**: Kept strictly independent with zero imports between them and coordinated in `mvc` (`SyncClusterFromDiscovery`). `discovery` provides zero-concat Rendezvous (`SelectRendezvousInstances`), locality-aware `SelectZoneAwareRendezvous`, TTL lease/generation fencing, and `LOCK`-fenced `FileStore` (`InspectPersistenceDir`). `servicemesh` compiles immutable snapshots for lock-free `0`-alloc `RouteRequest`, serves a real L7 HTTP `ProxyHandler` (`MaxInFlight` bulkhead -> `503`, idempotent-only `GET`/`HEAD`/`OPTIONS` retries so non-idempotent `POST` mutations never duplicate on uncertain upstream failures, and bounded async shadow traffic mirroring), runs a networked `/xds/v1/*` control plane with LKG snapshot preservation on NACK, and runs an active health prober.
  - **Delta-State CRDT Replication (`primitives/crdt` `v0.2.0`)**: Provides Strong Eventual Consistency (SEC) via per-node indexed causal logs ($O(\log N_r + \Delta)$ `ExportDeltaSince`), dirty-tracked incremental SHA-256 `MerkleDigest`, tombstone-free `AWSet` (`CausalContext`), `RGAText` `DeleteText`, `CompactOpLog` with automatic full-state fallback for lagging peers, `"RCRD1"` framed TCP & HTTP push-pull wire anti-entropy (`SyncNode` short-circuiting in 1 RTT when digests match, optional HMAC-SHA256 auth), and durable `"RWCRDWL1"` CRC32C `DocumentStore` (`LOCK` fencing).
  - **Pure-Go SQLite 3 Engine (`primitives/sqlite` `v0.4.0`)**: 100% pure-Go (`CGO_ENABLED=0`) SQLite format 3 (`readVersion=1/2, writeVersion=1/2`) B-Tree + `<db>-wal` engine supporting `WITHOUT ROWID` clustered Index B-Tree tables (`0x0a`/`0x02` root pages, `[PK cols..., non-PK cols...]` record layout, composite `ASC`/`DESC` PKs), SQLite JSON scalar/aggregate functions + `->`/`->>` + correlated `json_each` / `json_tree` table-valued functions, multi-dimensional Guttman `R-Tree` spatial virtual tables (`USING rtree(...)`), `FTS5`, triggers/views, CTEs/window functions, FKs, and `ATTACH DATABASE`, verified against both `Engine.IntegrityCheck()` and `/usr/bin/sqlite3 PRAGMA integrity_check == "ok"`.
  - **Platform File-Lock Scope**: On Unix (`darwin`, `linux`, BSDs), `LOCK` files enforce both in-process path registry locks and cross-process kernel `syscall.Flock(LOCK_EX|LOCK_NB)` locks. On `!unix` targets (`windows`), `flock_other.go` enforces in-process exclusivity and atomic `O_CREATE|O_EXCL` lockfile creation without OS-kernel advisory flock inheritance.

---

## 3. First-Party Module Resolution & Boundary Enforcement

- **Public Module Namespace**: All **769 Go modules** use `github.com/ericsonweah/rawgo/...` under SPDX `MIT` licensing.
- **No Hidden Workspace Trick**: RawGo contains no `go.work` file. Every primitive's `go.mod` contains zero `require` and zero `replace` directives, while `mvc/go.mod` and `examples/*/go.mod` use explicit local `replace` directives (`../primitives/<name>`, `../../primitives/<name>`, `../../mvc`) that `rawgo release-prepare --strip-local-replaces` strips cleanly for tagged proxy distribution.
- **Cross-Platform AST & Dependency Graph Enforcement**: `rawgo verify-deps` executes parallel `go list -deps -test` verification alongside a pure-Go `go/parser` AST import & `//go:generate` audit across **every** `.go` file in the repository regardless of OS/arch `//go:build` tags, ensuring no inactive platform file can hide `import "C"`, `golang.org/x/...`, third-party domains, or inter-primitive imports.
