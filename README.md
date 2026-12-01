# RawGo

The current evidence-based production assessment is in [the audit ledger and
readiness matrix](docs/AUDIT.md). All reproduced security, isolation, lifecycle,
cross-platform, multi-browser, soak, and public module proxy items (`A01`–`A22`)
are resolved and verified within the scope and operational boundaries recorded there.

**RawGo** extends Go with independent primitives and an opinionated full-stack MVC
framework. Its fixed design requirements are zero third-party code dependencies,
standalone primitive independence, and vanilla JavaScript, CSS, HTML and native
browser APIs on the frontend. The current source contains 616 primitive modules,
788 examples, and one MVC module (`mvc/v1.17.1`), including a 20-primitive core and eight opt-in
packs: admin, ai, commerce, data, observability, ops, protocol and scicomp.
Frontend manifests declare `@rawgo/frontend` 1.15.0 and `@rawgo/reactive` 2.2.0; the
[version inventory](docs/audit/declared-versions.json) distinguishes MVC catalog
metadata from verified publication.

---

## Durable Engineering Records, Handoff Guides & Documentation

- **[Official 7-Volume RawGo Production Manual (`docs/manual/INDEX.md`)](docs/manual/INDEX.md)** — Complete 7-volume engineering reference covering [Part I: Foundations & Boundaries](docs/manual/PART_I_FOUNDATIONS_AND_BOUNDARIES.md), [Part II: Core MVC & Domain Packs](docs/manual/PART_II_CORE_MVC_AND_DOMAIN_PACKS.md), [Part III: Isomorphic Blade, Live & Vanilla ESM](docs/manual/PART_III_ISOMORPHIC_BLADE_LIVE_AND_VANILLA_ESM.md), [Part IV: SQLite Persistence & Distributed Systems](docs/manual/PART_IV_SQLITE_PERSISTENCE_AND_DISTRIBUTED_SYSTEMS.md), [Part V: Zero-Trust Identity, Treasury & RawX Ops](docs/manual/PART_V_ZERO_TRUST_IDENTITY_TREASURY_AND_RAWX_OPS.md), and [Part VI: Philosophical, Quantitative & SciComp Frontiers](docs/manual/PART_VI_PHILOSOPHICAL_QUANTITATIVE_AND_SCICOMP_FRONTIERS.md).
- **[System and MVC Upgrade Guide & Benchmark Evidence](docs/SYSTEM_AND_MVC_UPGRADE_GUIDE.md)** — Capability ownership matrix, standalone vs. MVC usage patterns, live server↔browser conformance, quiescent `-count=3` benchmark medians through `mvc/v1.16.0` & `@rawgo/frontend@1.15.0`, and explicit scope disclosures.
- **[Engineering Progress Record & Capability Ledger](docs/PROGRESS_RECORD.md)** — Canonical record of architecture decisions, module inventory (**1,405 Go modules** + **2 ESM packages**), Go-Strengths `v0.2.0` Waves 1–3, System & MVC Increments 1–16 / Grand Unification VI (`sqlite` `v0.17.0`, `ukkonen` `v0.2.0`, `aho` `v0.2.0`, `bitap` `v0.2.0`, `repair` `v0.2.0`, `arithcode` `v0.2.0`, `networksimplex` `v0.2.0`, `ledger` `v0.14.0`, `jwt` `v0.2.0`, `crypto` `v0.2.0`, `schemareg` `v0.2.0`, `eventsource` `v0.2.0`, `auth` `v0.16.0`, `ldpc` `v0.2.0`, `polar` `v0.2.0`, `graphql` `v0.2.0`, `cache` `v0.3.0`, `reconcile` `v0.3.0`, `resilience` `v0.2.0`, `proxy` `v0.2.0`, `session` `v0.2.0`, `scheduler` `v0.2.0`, `sql` `v0.4.0`, `iam` `v0.2.0`, `access` `v0.3.0`, `deploy` `v0.7.0`, `unified` `v0.12.0`, `queue` `v0.3.0`, `fst` `v0.2.0`, `sais` `v0.2.0`, `csa` `v0.2.0`, `benders` `v0.2.0`, `acme` `v0.2.0`, `waf` `v0.2.0`, `provenance` `v0.2.0`, `compliance` `v0.2.0`, `twopc` `v0.2.0`, `sharding` `v0.2.0`, `netcalc` `v0.2.0`, `webrtc` `v0.2.0`, `lr1` `v0.2.0`, `admin` `v0.4.0`, `olap` `v0.2.0`, `fmindex` `v0.2.0`, `succinct` `v0.2.0`, `mincostflow` `v0.2.0`, `vault` `v0.2.0`, `policy` `v0.2.0`, `bdd` `v0.2.0`, `sbom` `v0.2.0`, `disruptor` `v0.2.0`, `stm` `v0.2.0`, `fountain` `v0.2.0`, `cdcl` `v0.2.0`, `lsp` `v0.2.0`, `parquet` `v0.2.0`, `roaring` `v0.2.0`, `erasure` `v0.2.0`, `orderbook` `v0.2.0`, `auction` `v0.2.0`, `pqc` `v0.2.0`, `oram` `v0.2.0`, `privacy` `v0.2.0`, `egraph` `v0.3.0`, `datalog` `v0.2.0`, `nexosjs` `v0.2.0`, `quic` `v0.3.0`, `cdc` `v0.2.0`, `raft` `v0.3.0`, `dkg`/`mpc`/`fhe`/`ipa`/`zkp` `v0.2.0`, `mcp` `v0.2.0`, `vector` `v0.2.0`, `crdt` `v0.3.0`, `wasm` & `wasi` `v0.2.0`, `smt` `v0.3.0`), Frontier Waves I–X (`gentzen` `v0.11.0`, `angluin` `v0.2.0`, `vass` `v0.2.0`, `admm` `v0.2.0`, `sqp` `v0.2.0`, `lbm` `v0.2.0`, `knuthbendix` `v0.2.0`, `processmine` `v0.2.0`, `sdp` `v0.2.0`, `pdhg` `v0.2.0`, `fvm` `v0.2.0`, `petri` `v0.2.0`, `multigrid` `v0.2.0`, `weno` `v0.2.0`, `grobner` `v0.2.0`, `timedauto` `v0.2.0`, `fmm` `v0.2.0`, `etdrk4` `v0.2.0`, `tucker` `v0.2.0`, `absinterp` `v0.2.0`, `buchi` `v0.2.0`, `dg` `v0.2.0`, `parareal` `v0.2.0`, `kripke` `v0.5.0`, `fem` `v0.3.0`, `sde` `v0.4.0`), matched `-count=3` benchmarks, verification evidence, limitations, and continuation state.
- **[Go-Strengths Engineering Handoff Guide (Archived Nov 5 Cover Sheet)](docs/GO_STRENGTHS_HANDOFF_GUIDE.md)** — Verbatim archived `README.md` cover sheet from the 5 November 2026 Go-Strengths handoff (`SHA256SUMS.txt` SHA-256 `6b8bdd3b7029dcc780e3c326d94ae40072ddab73a8982f40c551ad2ab4b7ab58`).
- **[Architecture & Module Boundaries](docs/ARCHITECTURE.md)** — Specification of standalone primitive independence, native Go contracts, distributed/durability & liveness/readiness semantics, `mvc`/`mvc/core` composition, and cross-tag AST boundary enforcement.
- **[Verification & Qualification Guide](docs/VERIFICATION.md)** — Reproducible commands separating **canonical pure-Go (`CGO_ENABLED=0`) verification** from **supplemental (`-race` CGo, `node` ESM runtime, Linux kernel)** checks.
- **[Multiprotocol Server, Cross-Language Bridge & Application Runtime Report](docs/MULTIPROTOCOL_BRIDGE_AND_RUNTIME_REPORT.md)** — `rawgo-acme` (`v0.1.0`), `rawgo-unified` (`v0.3.0`), `rawgo-bridge` (`v0.2.0`), and `examples/rawgo-runtime` v2 Enterprise Kernel.
- **[RawGo Beyond the Web — RawX Infrastructure Report](docs/RAWX_INFRASTRUCTURE_REPORT.md)** & **[Operator Runbook](docs/RAWX_OPERATOR_RUNBOOK.md)** — `rawx-ops`, `rawx-forge`, `rawx-cloud`, and `rawx-console`.
- **[MVC Authenticated Edit Workflow Report](docs/MVC_WORKFLOW_REPORT.md)** & **[RawPress Forge Capability Map](docs/FORGE_CAPABILITY_MAP.md)**.
- **[Standing Repository Guidance](AGENTS.md)** | **[Standing Project Instructions](RAWGO_ANTIGRAVITY_PROJECT_INSTRUCTIONS.txt)** | **[Engineering Outcomes & Evidence](docs/archive/handoff/ENGINEERING_OUTCOMES_AND_EVIDENCE.md)**

---

## Non-Negotiable Architectural Principles

1. **Zero Third-Party Dependencies**: All RawGo source, runtime, tests, generators, examples, and frontend assets use only the Go standard library/toolchain (`go1.27.4`) and native vanilla HTML, CSS, and JavaScript. No `golang.org/x/...` packages, npm packages, bundlers, CGo libraries, or external helper binaries are required in the canonical build and verification workflow.
2. **Independent, Self-Contained Primitives**: Every standalone primitive under `primitives/<name>` is an independent Go module with zero `require` and zero `replace` directives. No primitive imports or depends on another RawGo primitive, a shared RawGo runtime, or MVC infrastructure across any source, test, example, or `//go:build` tag.
3. **Native Go Interoperability**: Integration boundaries use standard Go contracts (`http.Handler`, `context.Context`, `io.Reader`, `io.Writer`, `log/slog`, `io/fs.FS`, `net.Listener`, `net.Conn`, `database/sql/driver`) and focused consumer-defined interfaces.
4. **MVC Through Composition**: `mvc` (`github.com/ericsonweah/rawgo/mvc`) and `mvc/core` compose standalone primitives through their public APIs without forking primitive implementations.
5. **Explicit Resource Lifecycle & Honest Distributed Semantics**: Importing any primitive never starts background goroutines, opens network sockets, or mutates global state. Durable vs. volatile storage, linearizable quorum replication (`raft`) vs. LWW eventual epidemic convergence (`gossip`), deduplication bounds, overload admission (`429`/`413`), and uncertain outcomes (`504` / `*raft.UncertainProposalError` / `*actor.UncertainDeliveryError`) are explicit.

---

## Repository Structure (`1,405 Go Modules + 2 Zero-Dependency ESM Packages`)

```text
RawGo/
├── primitives/           # 616 independent zero-dependency Go modules (zero require/replace)
│   ├── admin/            # v0.5.0+: 1:1 WordPress Core Visual Parity (wp-admin Default + Gutenberg Block Editor + wp-login.php), Full-Site Block Themes + theme.json v3 Global Styles + /admin/site-editor, Block Patterns, Turnkey PublicSiteHandler + Front-End #wpadminbar, Multilingual i18n + hreflang, Privacy Analytics, AI Co-Pilot, Relational Back-Office, Headless/Feeds/Static Exporter, SQL/Raft CMS, CRDT Studio, WASI Custom Blocks & CRC32 Audit
│   ├── observe/          # v0.2.0: O(1) circular log ring, MaxRecordBytes, bounded MaxSeries metrics, rolling P50/P95/P99 Histogram, concurrent panic-safe HealthChecker (/livez, /readyz & SetDraining)
│   ├── raft/             # v0.3.0: Ongaro §6 Joint-Consensus dynamic membership (C_old -> C_old,new -> C_new + Learners), §6.4 lease-free coalesced ReadIndex (2.23 µs/op, 0 WAL writes), Pre-Vote, "RWFTWAL1" CRC32C WAL, "RFT1" TCP/HTTP HMAC-SHA256 & UncertainProposalError
│   ├── stream/           # v0.2.0: Partitioned commit-log broker, "RWSMWAL1" CRC32C WAL + crash-aborted txns, O(1)/O(log N) sparse offset index, MaxPartitionBytes/Records, circular producer sequence window, channel-woken PollContext & standalone HTTPHandler
│   ├── gossip/           # v0.2.0: SWIM + Hayashibara Phi-accrual detector, "RGS1" UDP transport (indirect PING-REQ(k) rescue, MTU piggyback trimming, HMAC-SHA256), incremental dirty-bucket SHA-256 Merkle anti-entropy, LWW tombstones & "RGST1" TCP sync
│   ├── actor/            # v0.2.0: GC-safe ring mailboxes, pooled epoch-guarded Ask, DirectiveEscalate + recursive child stop, deterministic Shutdown, idle grain passivation, bounded dead-letter ring & "RACT1" TCP remoting (UncertainDeliveryError)
│   ├── tsdb/             # v0.2.0: 64-bit word Gorilla codec, "RWTSWAL1" CRC32C WAL + atomic "RWTSSNP1" checkpoints + LOCK fencing, smallest-first postings intersection, O(1) Prometheus exposition, quantile/stddev_over_time, MaxSeries/MaxSamplesPerQuery & HTTPHandler
│   ├── lsm/              # v0.2.0: "RGLSMWL2" CRC32C WAL + LOCK + atomic MANIFEST, v2 SSTables (O(1) footer open, Bloom filter, sharded LRU block cache), streaming k-way merge Iterator, MVCC Snapshots & HTTPHandler
│   ├── discovery/        # v0.2.0: Zero-concat Rendezvous + locality-aware SelectZoneAwareRendezvous, TTL lease fencing, FileStore LOCK & InspectPersistenceDir
│   ├── servicemesh/      # v0.2.0: 0-alloc lock-free RouteRequest, real L7 HTTP ProxyHandler (idempotent-only retries, MaxInFlight bulkhead, async shadow mirroring), /xds/v1/* control plane + LKG NACK preservation & active health prober
│   ├── crdt/             # v0.3.0: PeritextRichText (Fugue + inline mark spans) & Kleppmann cycle-free MoveTree (verified over 7! = 5,040 permutations) + ESM peritext_movetree.js, AWSet, RGAText, "RCRD1" sync & "RWCRDWL1" DocumentStore
│   ├── sqlite/           # v0.17.0: 100% pure-Go (zero-CGo) SQLite 3 B-Tree + WAL engine, SQL QUALIFY post-window filtering, LATERAL correlated joins, FOR+Dict CompressedZoneMapColumn (>99% cold-block pruning & shadow BLOB persistence), AQE, Z-bag IVM (25.87 µs/op), PIVOT/UNPIVOT, MERGE INTO, morsel scan/agg (4.29x), SQL/PGQ, DPccp, Bloom/ASOF joins, STRICT, Expression Indexes, RGW1 WAL streaming, R*-Tree, AES-256-GCM, JSONB & FTS5
│   ├── ukkonen/          # v0.2.0: Online linear-time O(n) Ukkonen Suffix Tree (OnlineSuffixTree) & multi-document GeneralizedSuffixTree k-common LCS
│   ├── aho/              # v0.2.0: CompiledDoubleArrayAC (0 allocs/op, 551 MB/s multi-pattern DFA) & streaming chunk-boundary StreamScanner
│   ├── bitap/            # v0.2.0: WuManberBitap single/multi-word k-edit Levenshtein & wildcard approximate string matcher
│   ├── repair/           # v0.2.0: SLPIndex Larsson-Sadakane grammar compressor w/ O(h) 0-alloc ByteAt & O(h+L) random-access ExtractSubstring
│   ├── arithcode/        # v0.2.0: 4-way interleaved rANS, division-free tANS & 256-context adaptive order-1 arithmetic coder
│   ├── fst/              # v0.2.0: Minimal Acyclic Finite-State Transducer (CompiledFST.Get 88.12 ns/op, 0 allocs/op) & Schulz-Mihov LevenshteinAutomaton (k=1 3.37 µs/op, k=2 58.78 µs/op)
│   ├── sais/             # v0.2.0: Linear-time O(n) Induced-Sorting Suffix Array (BuildSAIS), Karkkainen-Manzini-Puglisi Phi-LCP (BuildLCPPhi 91.78 MB/s) & 0-alloc EnhancedSuffixArray.LCE (70.72 ns/op)
│   ├── csa/              # v0.2.0: Elias-Fano Psi Compressed Suffix Array self-index (zero original text stored: 0-alloc Count 4.46 µs/op & Extract 64B 4.24 µs/op)
│   ├── schemareg/        # v0.2.0: BACKWARD/FORWARD/FULL_TRANSITIVE compatibility lattice, canonical SHA-256 fingerprint dedup, 5-byte wire framing & ProjectRecordBetweenVersions lenses
│   ├── eventsource/      # v0.2.0: SnapshotEventStore (77x delta-from-snapshot replay speedup), UpcasterChain & idempotent ProjectionRunner CQRS checkpoints
│   ├── sharding/         # v0.2.0: Google Maglev 65537-slot O(1) lookup (20.67 ns/op, 0 allocs/op), Lamping-Veach JumpConsistentHashBuckets (43.61 ns/op, 0 allocs/op) & live dual-write ShardSplitOrchestrator
│   ├── twopc/            # v0.2.0: Mohan-Lindsay Presumed-Abort binary WAL 2PC (854.8 ns/op), Skeen non-blocking 3PC & deadlock-free WoundWaitLockManager (1,347 ns/op)
│   ├── olap/             # v0.2.0: Columnar DataCube (GROUPING SETS/ROLLUP/CUBE + Iceberg top-k pruning), mergeable HLLSketch (6.55 ns/op, 0 allocs) & DDSketch quantiles (30.9 ns/op, 0 allocs), and late-materialized SelectionVector (5.09x faster, 10.45x less memory)
│   ├── fmindex/          # v0.2.0: Wavelet-Tree WaveletFMIndex (Count, Locate, Extract) & BidirectionalFMIndex (k-mismatch search & FindMaximalExactMatches)
│   ├── succinct/         # v0.2.0: Inventory-accelerated O(1) CompactRankSelect (35 ns/op, 0 allocs), 2n-bit Cartesian-tree SuccinctRMQ & full LOUDSNavigator (Parent, FirstChild, NextSibling, SubtreeSize, LCA)
│   ├── parquet/          # v0.2.0: Hybrid RLE/Bit-Packing, DELTA_BINARY_PACKED, BYTE_STREAM_SPLIT, SplitBlockBloomFilter row-group pruning & ColumnarTableScanner projection pushdown
│   ├── roaring/          # v0.2.0: 64-bit Roaring64Bitmap (Array/Bitset/Run containers), 0-alloc AndCardinality64/OrCardinality64/JaccardIndex64 & deterministic binary codec
│   ├── erasure/          # v0.2.0: Systematic CauchyRSCodec (935 MB/s, 0 allocs/op), Azure LRCCodec(k, l, g) & ScrubAndLocateCorruptedShard syndrome bit-rot repair
│   ├── fountain/         # v0.2.0: SystematicRaptorCodec (LDPC + HDPC pre-code + peeling + permanent-inactivation GF(256) Gaussian elimination recovering K symbols from any K+2 packets)
│   ├── ldpc/             # v0.2.0: QCLDPCCodec Quasi-Cyclic protograph lifting & TDMP layered Normalized Min-Sum / Sum-Product LLR decoding
│   ├── polar/            # v0.2.0: CASCLPolarCodec Arikan-Tal-Vardy CRC-Aided Successive-Cancellation List (CA-SCL) Polar codes w/ GA & Bhattacharyya design
│   ├── graphql/          # v0.2.0: AnalyzeQuerySecurity static cost/depth/alias analyzer, SHA-256 APQStore & @defer ExecuteIncrementalDefer
│   ├── cdc/              # v0.2.0: DBLog watermark-consistent Snapshot -> Log-Tail incremental Change Data Capture, SchemaEvolutionRegistry & TransactionalOutboxRouter
│   ├── vector/           # v0.2.0: IVFPQIndex (32x compression, O(M) SearchADC), RaBitQIndex (POPCNT + rescore 0.9567 Recall@10), HNSW SearchFiltered pushdown & FuseReciprocalRank
│   ├── sql/              # v0.4.0: Pure-Go MySQL 8.4/MariaDB 12.3 & PostgreSQL v3 wire drivers (Pipeline Mode, pgoutput v1/v2 logical replication codec, SCRAM-SHA-256-PLUS, binary protocol, LISTEN/NOTIFY, COPY), Causal Read-Your-Writes ReplicaRouter, ORM & Migrator
│   ├── unified/          # v0.12.0: Single-port HTTP/WS/TCP/UDP + QUIC demux, CoDel adaptive FIFO/LIFO burst admission, multi-dimensional CostWeightedTokenLimiter, tail-tolerant HedgedExecutor/HedgedRoundTripper + AdaptiveCircuitBreaker, TenantFairQueueScheduler, DeadlineBudgetController, SCM_RIGHTS hitless handoff & cgroup v2 pool
│   ├── netcalc/          # v0.2.0: Le Boudec-Thiran deterministic (min, +) Network Calculus (MinPlusConvolve 6.64 µs/op & 5-hop Pay-Burst-Only-Once AnalyzeTandemNetworkPBOO 31.93 µs/op)
│   ├── webrtc/           # v0.2.0: RFC 8489 STUN (3.44 µs/op), ICE-Lite + RFC 7675 consent freshness, RFC 8832 DCEP (79.65 ns/op) & live UDP UDPDataChannelEndpoint
│   ├── disruptor/        # v0.2.0: Zero-alloc PublishBatch (72 ns/op, 0 allocs/op), LMAX-style DiamondPipeline (177 ns/op, 0 allocs/op) & lock-free WorkPool[T]
│   ├── stm/              # v0.2.0: TL2 global version-clock opacity validation, TVar wait-queue blocking Retry(), AlwaysInvariant, bounded composable TChan[T] & 64-way striped TMap[K,V]
│   ├── bridge/           # v0.2.0: Cross-language SSRF-guarded TCP/UDP/HTTP/FastCGI v1 & bidirectional "RBG1" wire bridge
│   ├── quic/             # v0.3.0: RFC 9000 §9 Connection Migration (PATH_CHALLENGE/RESPONSE + 3x anti-amplification), RFC 9001 0-RTT + AntiReplayStrikeRegister, RFC 9114 HTTP/3, RFC 9204 QPACK, RFC 9221 DATAGRAM & RFC 9297 WebTransport datagrams
│   ├── mcp/              # v0.2.0: Model Context Protocol (2025-06-18 / 2025-03-26) OutputSchema/StructuredContent, elicitation/create, sampling/createMessage, roots/list, resources/subscribe & HMAC CapabilityToken sandboxes
│   ├── lsp/              # v0.2.0: Language Server Protocol (LSP 3.17) AVL UTF-16 incremental TextRope, delta semantic tokens, cross-layer .go + .rawgo.html WorkspaceEdit rename & diagnostic quick-fix code actions
│   ├── lr1/              # v0.2.0: Pager minimal-state CompileLALR1, Menhir-style SynthesizeConflictCounterexamples & Wagner-Graham O(log N) ParseIncremental (158.7 µs/op)
│   ├── auth/             # v0.16.0: RFC 8747 CWT-PoP, OAuth 2.0 / FAPI 2.0 JARM & WebAuthn Synced vs Hardware-Bound Passkey Policy Engine (cose_cwt_jarm.js), RFC 9380/9497/9577 VOPRF PrivacyPass + W3C DBSC + PQ-Composite RFC 9421/9530 HTTP Signatures, WebAuthn L3 PRF Vault + RAR PQ-DPoP, SelectiveMerkleCredential, Composite PQ JWT/HPKE, SCIM 2.0 + SSF/RISC, GNAP + X25519MLKEM768, OpenID4VCI/VP & FAPI 2.0
│   ├── jwt/              # v0.2.0: RFC 8949 Deterministic CBOR, RFC 9052/9053/9679 COSE_Sign1, COSE_Encrypt0, COSEKeyThumbprint & RFC 8392/8747 CWT + JOSE JWT/JWK KeyRing
│   ├── crypto/           # v0.2.0: RFC 9420 MLSGroup TreeKEM left-balanced binary ratchet tree w/ O(log N) CommitUpdatePath FS/PCS + Signal DoubleRatchetSession (mls_treekem_ratchet.js)
│   ├── acme/             # v0.2.0: RFC 8737 tls-alpn-01 (1.54 µs/op), RFC 8738 IP SANs, RFC 9773 ARI renewal windows (1.37 µs/op) & RFC 8555 External Account Binding (EAB)
│   ├── waf/              # v0.2.0: Zero-ReDoS libinjection-class AnalyzeSQLiLexical (5.22 µs/op) & AnalyzeXSSLexical (1.75 µs/op) + OWASP CRS Paranoia PL1-PL4 NewAnomalyWAFMiddleware
│   ├── provenance/       # v0.2.0: SLSA v1.1 in-toto v1 hybrid PQ ML-DSA-65 + Ed25519 DSSE (VerifyProvenanceDSSE), W3C PROV PropagateCompromiseTaint & VerifyHermeticBuildChain
│   ├── compliance/       # v0.2.0: 4-framework OSCAL EvaluateCompliancePosture (SOC2-TSC, ISO-27001:2022, PCI-DSS-v4.0, NIST-800-53r5), DetectConfigurationDrift & Merkle+Ed25519 SealAuditEvidenceBundle
│   ├── vault/            # v0.2.0: Enclave TransitEngine (HKDF-SHA256 AES-256-GCM convergent encryption, zero-plaintext RewrapCiphertext, dual FIPS 204 ML-DSA-65 + Ed25519 signing), Shamir RekeyCeremony w/ SHA-256 commitments & LeaseTreeManager prefix cascade revocation
│   ├── policy/           # v0.2.0: Cedar-style permit/forbid entity-DAG ABAC (EvaluateCedar) & canonical ROBDD symbolic policy equivalence / privilege-escalation witness synthesis (DiffCedarPoliciesSymbolic)
│   ├── bdd/              # v0.2.0: Minato Zero-Suppressed BDDs (ZDDManager, MinimalHittingSets, exact *big.Int 2^80 family counting), symbolic CTL model checker (VerifySymbolicCTL) & Rudell dynamic sifting (-96.6% node reduction)
│   ├── sbom/             # v0.2.0: RFC 9162 SHA-256 Merkle Transparency Log (ProveInclusion, ProveConsistency, cosigned TreeHeadCheckpoint), hybrid PQ ML-DSA-65 + Ed25519 DSSE signing & OpenVEX release admission (EvaluateVEXReleaseGate)
│   ├── pqc/              # v0.2.0: NIST FIPS 204 ML-DSA-44/65/87 (crypto/mldsa + explicit Z_8380417 NTT/Power2Round/Decompose/MakeHint) & pure-Go FIPS 205 SLH-DSA-SHA2-128s/128f (FORS + XMSS + WOTS+)
│   ├── oram/             # v0.2.0: Stefanov et al. RecursivePathORAM (O(1) client root map + AES-256-GCM bucket encryption + stash watermarks) & AuditORAMIndistinguishability
│   ├── privacy/          # v0.2.0: Mironov RDPAccountant (tight BBG ConvertToApproxDP) + exact crypto/rand SampleDiscreteLaplace & SampleDiscreteGaussian (ReleaseDPInt64Sum, ReleaseDPQuantileExponential)
│   ├── dkg/              # v0.2.0: RFC 9591 2-round (t, n) FROST Threshold Schnorr over NIST P-256, Pedersen+Feldman KeyGen + rogue-key PoK, identifiable cheater abort & proactive zero-sum share refresh
│   ├── mpc/              # v0.2.0: Maliciously-secure SPDZ over F_{2^127-1} (SPDZMultiply, Commit-then-Open SPDZMACCheck, ComputeConfidentialNetExposureSPDZ) & commutative P-256 ECDH-PSI
│   ├── fhe/              # v0.2.0: Ring-LWE BFV (N=256/512) with negacyclic O(N log N) NTT, CRT SIMD batching, 192-bit Garner CRT BFVMulRelin & Galois slot rotations / encrypted inner products
│   ├── ipa/              # v0.2.0: Halo-style Inner-Product Argument polynomial commitment folding & accumulation (FoldIPA, VerifyAccumulatedIPA, O(log d) SuccinctChallengePoly, 0 trusted setup)
│   ├── zkp/              # v0.2.0: Multilinear LFKN Sumcheck & zero-trusted-setup GKR layered circuit proofs (F_{2^127-1}), NIST P-256 Pedersen commitments, Sigma-OR range proofs & confidential Proof-of-Solvency
│   ├── ledger/           # v0.14.0: Exact math/big & int64 GL, Basel III CRE40-44 SEC-IRBA & SEC-SA securitization (10%/15% STC/non-STC floors), RBC25 72.5% Output Floor & MDA capital stack, ISO 20022 colr.016.001.05 Triparty Collateral & semt.002.001.11 Custody Recon, CRE30-36 IRB, LEV30/LEX10-40, sese.023/025 DvP, SA-CVA, SMA, IRRBB, LCR/NSFR, FRTB, CLS PvP & SIMM
│   ├── networksimplex/   # v0.2.0: Cunningham strongly-feasible spanning-tree Primal Network Simplex w/ exact math/big.Int zero-duality-gap complementary slackness certificate
│   ├── benders/          # v0.2.0: Two-Stage Stochastic L-Shaped Benders + Magnanti-Wong Pareto-optimal cuts (20 iters/57 cuts -> 7 iters/18 cuts) & OptimizeStochasticCollateralAllocation
│   ├── mincostflow/      # v0.2.0: Goldberg-Tarjan epsilon-cost-scaling SolveCostScalingCirculation w/ price-potential complementary-slackness certificates & OptimizeMultilateralNettingFlow
│   ├── orderbook/        # v0.2.0: Institutional L3 price-time CLOB (1.05 µs/op, GTC/IOC/FOK/PostOnly, FIFO Icebergs, ModifyOrder, 4 STPModes, ComputeL3Microstructure & VWAPExecutionSweep)
│   ├── auction/          # v0.2.0: Budish-Cramton-Shim Frequent Batch Auctions, ClearMultiUnitTreasuryAuction (Uniform/Dutch & Discriminatory + 35% dealer cap) & VerifyVCGProperties (IR + DSIC)
│   ├── wasm/             # v0.2.0: Static single-pass W3C Wasm 1.0 bytecode validator, Table/Element + signature-checked call_indirect, select, bulk memory (memory.copy/fill) & SHA-256 CaptureSnapshot/RestoreSnapshot
│   ├── wasi/             # v0.2.0: Extended wasi_snapshot_preview1 (mkdir/unlink/rename/readdir/filestat/pread/pwrite), capability VFS, hard per-tenant byte/FD/stdout quotas & Merkle SHA-256 StateDigest()
│   ├── access/           # v0.3.0: Parameterized contextual caveats, LeopardGroupIndex bitset reachability, reverse LookupResources/LookupSubjects, scoped RBAC DAG, ABAC, ownership, ReBAC & durable FileStore
│   ├── iam/              # v0.2.0: OpenID Federation 1.0 (entity-statement+jwt, Trust Chain verifier, 7-operator Metadata Policy, trust-mark+jwt), OAuth 2.0 Client Attestation + PoP, SCIM 2.0 & SAML 2.0
│   ├── security/         # BREACH CSRF, CSP nonces, CORS, 32-shard rate/concurrency limits, webhooks & SSRF guard
│   ├── router/           # v0.3.0: Zero-alloc ServeMux/PathValue HTTP router, TrustedHostPolicy & zero-I/O Dispatcher[M]
│   ├── concurrency/      # v0.2.0: Per-worker LIFO/FIFO WorkStealingPool, 0-alloc AgingPriorityQueue, lexically scoped RunNursery, bounded executors, pipelines & budgets
│   ├── journal/          # v0.2.0: Lock-free pread IndexedSegmentReader, RFC 9162 SHA-256 SealSegmentMerkle + InclusionProof, CompactKeyedRecords & CRC32C append-only WAL
│   ├── logger/           # v0.2.0: Trace-aware TailSamplingHandler (0 allocs healthy drop), zero-regex StructuralPIIRedactor (Luhn/JWT/email) & HMAC-SHA256 TamperEvidentAuditLog
│   ├── redis/            # v0.2.0: RESP2/RESP3 client & MiniServer, XAUTOCLAIM JUSTID + Dead-Letter PEL sweeper, Lua-free WATCH/MULTI/EXEC CAS/CAD & 0-alloc RESP3 Push ClientTrackingCache
│   ├── graphql/          # v0.3.0: Apollo Federation v2 (_service/_entities & FederationGateway), static EvaluateASTCost & SHA-256 TrustedDocumentStore, DataLoaders & subscriptions
│   ├── search/           # v0.2.0: Ding-Suel 64-doc BlockMaxWANDIndex, multi-field weighted SearchBM25F, Damerau-Levenshtein <= 1 AutocompleteSuggester, facets & durable WAL
│   ├── crypto/           # v0.3.0: Chunked StreamAEAD ("RGSAEAD1" AES-256-GCM / ChaCha20-Poly1305 w/ final-chunk truncation guard), stdlib crypto/hkdf KeyHierarchy, Shamir & hybrid PQC
│   ├── jwt/              # v0.3.0: RFC 7638 JWK SHA-256 thumbprints, 4-state zero-downtime RotatingKeySet, sender-constrained PoP (cnf.jkt DPoP + x5t#S256 mTLS + ReplayGuard) & JWKS
│   ├── config/           # v0.2.0: Secret-redacting DiffSnapshots, pre-activation GuardedReloader + atomic Rollback, 0-alloc 6.3 ns/op atomic.Pointer LiveStruct[T] & schema validation
│   ├── resilience/       # v0.2.0: Google SRE Ch. 21 AdaptiveThrottle, congestion-aware AIMDBulkhead, replay-safe ExecuteHedged[T], breakers & rate limiters
│   ├── reconcile/        # v0.3.0: Kubernetes-style ResourceStore ResourceVersion CAS, Finalizers, RunGarbageCollector OwnerReference cascading GC & RateLimitingWorkQueue[K] unified atop DurableSagaCoordinator + 2-level SHA-256 MerkleDriftTree (577.9x faster)
│   ├── proxy/            # v0.2.0: Google Maglev O(1) lookup table (16.93 ns/op, 0 allocs), Envoy Z-score/5xx OutlierDetector + panic guard & non-blocking ShadowMirror
│   ├── session/          # v0.2.0: O(1) monotonic per-user SecurityEpoch fleet invalidation, DeviceMetadata fleet management & mid-session AnomalyGuardMiddleware
│   ├── cache/            # v0.3.0: Generic SWRWTinyLFUCache[K, V], SingleflightGroup[K, V] stampede coalescing & SWRLoader[K, V] unified atop segmented Window-TinyLFU, XFetch & 0-alloc 4-slot CuckooFilter
│   ├── scheduler/        # v0.2.0: Monotonic-epoch Memory/FileLeaseCoordinator + FencedTaskGuard, HolidayCalendar business-day shifting & DAG TriggerAfterSuccessOf chains
│   ├── queue/            # v0.3.0: Durable WAL background jobs, topological Diamond/DAG dependencies (EnqueueDAG), per-queue rate pacing, leases, tenant quotas, idempotency & online backup
│   ├── pm/               # v0.2.0: OS process supervisor, DAG startup, PID recovery, resource limits & Linux namespaces/cgroupv2
│   ├── deploy/           # v0.7.0: Multi-window multi-burn-rate progressive traffic-split canary & 0-alloc sticky L7 router, failure-domain placement, Ed25519 fencing leases, multi-shard quorum rollouts, TLS/mTLS rotation & signed ops bundles
│   ├── live/             # Heliosphere v1.2 server-driven Live Components, Sankey/Contour/Sparkline SVG & WCAG 2.2 AA UI
│   ├── nexosjs/          # v0.2.0: ResumableSnapshotCodec (nxrs1 HMAC-SHA256 closure sealing), PlanSelectiveHydration (eager/visible/idle/interaction/media) & BuildViewTransitionManifest + ESM resumable_transitions.js
│   ├── cdcl/             # v0.2.0: Two-Watched-Literals (2WL) + 1-UIP + VSIDS + Luby restarts (SolveCDCL2WL) & machine-checked DRAT RUP/RAT unsatisfiability proof verification (VerifyDRATProof)
│   ├── smt/              # v0.3.0: Exact math/big.Rat QF_LRA Farkas duals, QF_LIA Gomory cuts, bidirectional Nelson-Oppen EUF <-> LRA convex combination & McCarthy extensional Theory of Arrays
│   ├── grobner/          # v0.2.0: Faugere F4-style sparse Macaulay matrix Grobner basis engine over exact *big.Rat (ComputeGrobnerF4, Gebauer-Moller, Rabinowitsch ProveRadicalIdealMembership & AnalyzeQuotientAlgebra)
│   ├── knuthbendix/      # v0.2.0: LPO/KBO reduction orderings, Huet-Levy CompleteEquationalTheory (10-rule confluent group theory) & Bachmair-Dershowitz-Plaisted unfailing abelian completion
│   ├── angluin/          # v0.2.0: Kearns-Vazirani Discrimination-Tree + Rivest-Schapire O(log |w|) active DFA & Mealy protocol learner
│   ├── vass/             # v0.2.0: DecideBackwardCoverabilityVASS exact WSTS antichain coverability, AnalyzeVASSBoundedness Karp-Miller/Rackoff witness & Farkas marking-equation pruning
│   ├── gentzen/          # v0.11.0: MLTT + Cubical + Univalence + Cohesive + Directed + Pushouts/Torus + Hopf/Serre + Freudenthal/Cup-Ring + Alexander-Whitney Cap-Product & Poincare Duality (Z-orientable S^n, T^2, Sigma_2, CP^2_9 vs F_2-only Klein bottle K), Postnikov Towers P_n X k-invariants & Cellular Whitehead Equivalence Verifier
│   ├── processmine/      # v0.2.0: Leemans Inductive Miner (DiscoverProcessTreeInductive 61.94 µs/op), Van der Aalst A* optimal trace alignment (AlignTraceAStar 79.04 µs/op) & EvaluateConformanceSuite
│   ├── petri/            # v0.2.0: Karp-Miller omega-coverability tree (BuildKarpMillerTree, DecideCoverability), Farkas-Fourier-Motzkin minimal semipositive P-/T-invariants & Commoner Siphon-Trap CertifyAtomicSettlementPetriNet
│   ├── timedauto/        # v0.2.0: Alur-Dill ClockZoneDBM NormalizeExtraLUPlus (LU-extrapolation + dead-clock reduction), VerifyTimedSafetyWithWitness + ReplayConcreteTimedTrace, ComposeTimedAutomataProduct & VerifySettlementSLATimedSuite
│   ├── absinterp/        # v0.2.0: Miné Relational Octagon domain (±x_i ± x_j <= c, coherent Z-tight StrongClosure, pre-closure widening & narrowing, VerifyConservationLoopOctagon)
│   ├── buchi/            # v0.2.0: Gerth-Peled-Vardi-Wolper LTL -> GBA -> Büchi tableau + two-color Nested DFS ModelCheckLTL with verified prefix + lasso counterexample synthesis
│   ├── admm/             # v0.2.0: Safeguarded Type-II Anderson-Accelerated AA-ADMM (4.87x Lasso speedup), parallel SolveConsensusADMM & OSQP-style SolveQPBoxADMM
│   ├── sqp/              # v0.2.0: Powell-damped BFGS Filter-SQP w/ Second-Order Correction solving HS71 to 8.88e-15 KKT stationarity & Curved Rosenbrock Maratos
│   ├── lbm/              # v0.2.0: 2D D2Q9 BGK & MRT Lattice-Boltzmann Navier-Stokes solver validated vs Poiseuille & Ghia-Ghia-Shin lid-driven cavity at 3.24e-13 mass conservation
│   ├── sdp/              # v0.2.0: HKM Primal-Dual Semidefinite Programming (SolveSDPPrimalDual 1.79 ms/op), Higham-Qi PSD Correlation Matrix Repair (3.57 ms/op) & CertifyPolynomialSOS
│   ├── pdhg/             # v0.2.0: Applegate-Hinder-Lu-Lubin Restarted Primal-Dual Hybrid Gradient (SolveLPRestartedPDHG 1.82e-11 KKT — 30,070x tighter), SolveBoxQPRestartedPDHG & ROF Denoise2DTVPDHG
│   ├── fvm/              # v0.2.0: 2D MUSCL-Hancock Toro HLLC Compressible Euler (Solve2DEulerMUSCLHLLC < 1e-12 conservation) & Audusse Hydrostatic Well-Balanced 2D Shallow-Water (Solve2DShallowWaterHLLC < 1e-14 Lake-at-Rest)
│   ├── multigrid/        # v0.2.0: Ruge-Stuben Algebraic Multigrid (BuildAMGHierarchy, SolveAMG, SolveAMGCG 4-7 iter convergence < 1e-10 on 10^4x jumping-conductivity PDEs) & geometric Full Multigrid (SolveFMG2D)
│   ├── weno/             # v0.2.0: 5th-order Borges WENO-Z characteristic reconstruction (order 5.09) + compressible 1D Euler w/ Toro HLLC & SSP-RK3 (SolveEuler1DWENOZ, Sod shock-tube L1 rho error 0.22%, conservation 3.8e-14)
│   ├── dg/               # v0.2.0: Hesthaven-Warburton Nodal LGL Discontinuous Galerkin (P in [1,6], Toro HLLC + Cockburn-Shu TVB + Zhang-Shu positivity SSPRK3, 0 allocs/op, SimulateLiquidityShockWaveDG)
│   ├── parareal/         # v0.2.0: Concurrent bounded-worker Parareal + multi-level FAS MGRIT (F- and FCF-relaxation, VerifyPinTContractionSuite)
│   ├── fmm/              # v0.2.0: 3D Adaptive Octree Greengard-Rokhlin & Black-Box Chebyshev Fast Multipole (Solve3DLaplaceFMM, Solve3DScreenedYukawaFMM, Solve3DChebyshevFMM, < 10^-7 L2 error, empirical O(N) scaling)
│   ├── etdrk4/           # v0.2.0: Adaptive IntegrateAdaptiveETDRK43 (Krogstad 4th + 3rd FSAL), 2D periodic Allen-Cahn & Gray-Scott PDEs, and 1D Fourier SolveMertonJumpPIDEETDRK4 (< 10^-5 vs exact Merton)
│   ├── tucker/           # v0.2.0: Oseledets Tensor-Train (TTTensor, TTSVD, TTRound, TTDot, TTOperator & SolveTTALS 6D 16^6 / 10D 16^10 elliptic PDE solver with > 14,500x compression & < 10^-11 error)
│   ├── kripke/           # v0.5.0: Deontic KD / Epistemic S5 + Artemov LP + BMS DEL + Kooi-van Benthem Probabilistic DEL (PDEL: Monty Hall 2/3 vs 1/2 & Glosten-Milgrom adverse selection)
│   ├── fem/              # v0.3.0: 2D P1 Galerkin FEM + 2D & 3D Tetrahedral Simplicial DEC (d_2∘d_1=0, Maxwell 1-form/2-form Hodge decompositions & 3D Cross-Tenor FX-Swap Arbitrage Cube)
│   ├── sde/              # v0.4.0: Heston COS / American LSM + 1D Lasry-Lions MFG + Rough-Path Signatures + Lyons-Davie & Depth-3 Lie Log-ODE RDEs, fractional Brownian motion & Rough Bergomi pricing
│   ├── mehrotra/         # v0.4.0: Wasserstein DRO / Almgren-Chriss + Primal-Dual SDP/SOS + Lasserre Moment-SOS Dual Hierarchies & Curto-Fialkow GNS Global Minimizer Extraction
│   ├── egraph/           # v0.3.0: Lattice EClassAnalysis[D], ConstantAndIntervalAnalysis, MultiPattern, ConditionalRewriteRule[D], ExtractOptimalAST & ExtractDAGSharedSchedule + SMC/Compact-Closed/Frobenius string diagrams
│   ├── datalog/          # v0.2.0: StratifiedProgram (Tarjan SCC ComputeStrata, EvaluateSemiNaive + stratified MIN/MAX/COUNT/SUM), N[X] ExplainWhyProvenance & RewriteMagicSets (4.3x speedup)
│   ├── tda/              # v0.3.0: Vietoris-Rips H_0..H_2 homology, exact Bottleneck d_B / W_p, Landscapes + Hansen-Ghrist Cellular Sheaf Cohomology (H^0/H^1, Mobius/SO(2) holonomy & oracle diffusion)
│   ├── eikonal/          # v0.2.0: Fast-sweeping Eikonal + Crandall-Lions viscosity 2D Hamilton-Jacobi-Bellman (HJB) & zero-sum Hamilton-Jacobi-Isaacs (HJI) Reach-Avoid PDEs
│   ├── control/          # v0.3.0: LQR/MPC/CBF + continuous-time H_inf GARE synthesis + Spectral Koopman Operator EDMD/EDMDc & Lifted Koopman-LQR nonlinear stabilization
│   ├── lattice/          # v0.2.0: Complete Heyting Algebras (Kripke open-set non-LEM & Glivenko), Knaster-Tarski LFP/GFP & Galois (alpha,gamma)
│   ├── ot/               # v0.2.0: Exact 1D W_p & McCann geodesics, exact Network-Simplex Kantorovich OT (0 gap) & Sliced Wasserstein (SWD)
│   ├── sinkhorn/         # v0.3.0: Chizat-Peyre KL-Unbalanced OT, Feydy Debiased Sinkhorn Divergence, log-domain W_2 barycenters & JKO Variational Wasserstein-2 Fokker-Planck/McKean-Vlasov flows
│   ├── infogeo/          # v0.2.0: Multivariate Gaussian SPD Fisher-Rao geodesics, Amari Legendre Pythagorean theorem & Natural Gradient
│   ├── pdr/              # v0.2.0: TLA+-style guarded-action IC3/PDR symbolic safety, minimal inductive cores & SAT temporal k-induction
│   ├── bft/              # v0.2.0: Quorum-Intersection prover, exhaustive HotStuff LockedQC safety model checker & Accountable fork forensics
│   └── ...               # All 616 standalone full-stack, systems, networking, security, data & scientific primitives
├── frontend/             # @rawgo/frontend v1.15.0 (53 package entrypoints, 40 #imports aliases, 0 npm deps) & @rawgo/reactive v2.2.0
├── mvc/                  # Integrated 616-primitive MVC (v1.17.1), lean 20-primitive mvc/core, 8 mvc/packs/* & CLI (mvc/cmd/rawgo)
└── examples/             # 788 standalone showcases & full-stack reference applications
    ├── sovereign-press/  # Flagship turnkey WordPress/Ghost-class multilingual publication, wp-login.php sign-in, Front-End #wpadminbar, member auth/RBAC, workflow-moderated comments, Privacy Analytics & queued Markdown newsletters (Core MVC + mvc/packs/admin v0.5.0)
    ├── admin-showcase/   # Standalone 0-MVC 1:1 wp-admin + Gutenberg Block Studio + Block-Theme PublicSiteHandler over stdlib net/http (primitives/admin v0.5.0)
    ├── epistemic-quant-lab/ # Dual-mode Part VI + Waves I–X flagship & 11-panel /lab/observatory Zero-Dependency Visual Observatory (standalone 0-MVC + MVC v1.15.0 over unified TCP/UDP/HTTP: Panel XI Poincare Duality & Postnikov/Whitehead, Kearns-Vazirani/Rivest-Schapire Active Learning, WSTS VASS Coverability, Anderson AA-ADMM, Filter-SQP & D2Q9 MRT Lattice-Boltzmann CFD, plus Freudenthal, SDP, PDHG, FVM, Hopf, AMG, WENO-Z, FMM & TT-ALS)
    ├── global-fx-treasury/ # Dual-mode CLS Atomic PvP, Securities DvP & Basel III Output-Floor FX Treasury v1.15.0 (Basel III CRE40-44 SEC-IRBA/SEC-SA + RBC25 72.5% Output Floor & MDA + colr.016.001.05 Triparty Collateral & semt.002.001.11 Custody Recon, Primal Network Simplex, CWT-PoP + JARM + Passkey Policy, CRE30-36 IRB, LEV30/LEX10-40, sese.023/025 DvP, Benders & SQLite v0.17.0 QUALIFY/LATERAL/CompressedZoneMapColumn)
    ├── observe-showcase/ # Standalone observe v0.2.0 HTTP service (/livez, /readyz, SetDraining, bounded metrics, P50/P95/P99 & redacting ring)
    ├── raft-showcase/    # Standalone 3-node durable Raft cluster over real "RFT1" TCP sockets with HMAC-SHA256, Joint Consensus, ReadIndex & WAL crash recovery
    ├── stream-showcase/  # Standalone durable commit-log broker ("RWSMWAL1" WAL, crash-aborted txns, compaction, PollContext & HTTP handler)
    ├── gossip-showcase/  # Standalone 3-node "RGS1" UDP SWIM + indirect PING-REQ rescue + "RGST1" TCP Merkle anti-entropy cluster
    ├── actor-showcase/   # Standalone 2-node "RACT1" TCP actor cluster (supervision escalation, grain passivation, pooled Ask & backpressure)
    ├── tsdb-showcase/    # Standalone durable "RWTSWAL1" Gorilla TSDB, crash/checkpoint recovery, quantile/stddev PromQL & HTTP service
    ├── lsm-showcase/     # Standalone durable "RGLSMWL2" LSM engine, MVCC snapshots, streaming k-way iterator, LOCK recovery & HTTP service
    ├── servicemesh-showcase/ # Standalone L7 SidecarProxy + /xds/v1/* control plane, idempotent retry, shadow mirror & active health prober
    ├── crdt-showcase/    # Standalone 3-node "RCRD1" TCP/HTTP CRDT cluster (AWSet, RGAText DeleteText, CompactOpLog & "RWCRDWL1" WAL recovery)
    ├── sqlite-showcase/  # Standalone pure-Go SQLite 3 (WAL, QUALIFY, LATERAL, CompressedZoneMapColumn, AQE, Z-bag IVM, PIVOT/UNPIVOT, MERGE INTO, Morsel scan, SQL/PGQ, STRICT, Expression Indexes, JSONB, R*-Tree & FTS5)
    ├── mvc-core-showcase/# Lean 20-primitive mvc/core + 8 opt-in domain packs showcase (153 across 3-pack; 360 across 6-pack; 461 across 7-pack; 465 across all 8 packs)
    ├── rawx-ops/         # Non-web standalone infrastructure CLI & durable worker (0 MVC imports)
    ├── rawx-forge/       # Multi-ecosystem deployment, TLS RawGo-RPC v1 host agent, zero-downtime cutover & rollback
    ├── rawx-cloud/       # Multi-tenant hosting, untrusted WASI/OCI sandboxes, noisy-neighbor quotas & micro-batched metering
    ├── rawx-console/     # Live WCAG 2.2 AA operator console uniting Forge, Cloud & SSE topology
    ├── rawgo-runtime/    # Multiprotocol polyglot runtime kernel uniting Go, PHP 8.4 & Python 3.12 on one TCP+UDP port
    ├── rawdesk/          # Full-stack mvc/core + packs AI issue & knowledge workspace (SQLite 3, HTTP/3, MCP, Hybrid RAG)
    ├── rawcommerce/      # Full-stack mvc/core + packs multi-currency commerce, SQLite FTS5/triggers & PDF 1.7 platform
    ├── rawcloud/         # Full-stack mvc/core + packs zero-trust cloud control plane, Vault KMS, ACME & HTTP/3
    ├── opsboard/         # Full-stack MVC reference application (Incident & Project Operations)
    └── ...               # All 788 standalone primitive showcases & Sovereign Flagship applications
```

---

## Quick Verification Commands

### 1. Canonical Pure-Go Verification (`CGO_ENABLED=0`, Zero External Binaries)

```sh
# Parallel dependency graph, cross-tag Go AST import/generate & pure-Go frontend zero-deps audit (1,405 Go modules)
cd mvc && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run ./cmd/rawgo verify-deps --root ..

# Enterprise security headers, secret redaction, pure-Go frontend manifest & SHA-256 handoff integrity audit
cd mvc && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run ./cmd/rawgo audit --root ..

# Isolated zero-sibling primitive build & test proof (no Node.js or CGo required)
RAWGO_SKIP_NODE=1 sh scripts/verify_isolation.sh sqlite ukkonen aho bitap repair arithcode networksimplex ledger jwt crypto schemareg eventsource auth ldpc polar graphql cache reconcile gentzen angluin vass admm sqp lbm

# Standalone ordinary-Go showcases & MVC / Core / CLI suites
cd examples/sovereign-press     && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
cd examples/admin-showcase      && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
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
cd examples/global-fx-treasury   && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
cd examples/epistemic-quant-lab  && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
cd mvc && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test ./...

# Operational WAL, cluster, sandbox, ZKP, SQLite, observability & formal frontier CLI inspectors (45+ total)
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
cd mvc && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run ./cmd/rawgo zkp-inspect --self-test
cd mvc && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run ./cmd/rawgo wasm-inspect --self-test
cd mvc && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run ./cmd/rawgo logic-inspect --self-test
cd mvc && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run ./cmd/rawgo quant-inspect --self-test
cd mvc && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run ./cmd/rawgo scicomp-inspect --self-test
cd mvc && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run ./cmd/rawgo saga-inspect --self-test
cd mvc && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run ./cmd/rawgo proof-inspect --self-test
cd mvc && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run ./cmd/rawgo homotopy-inspect --self-test
cd mvc && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run ./cmd/rawgo univalence-inspect --self-test
cd mvc && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run ./cmd/rawgo cohesive-inspect --self-test
cd mvc && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run ./cmd/rawgo real-cohesive-inspect --self-test
cd mvc && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run ./cmd/rawgo frost-mpc-inspect --self-test
cd mvc && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run ./cmd/rawgo mcp-vector-inspect --self-test
cd mvc && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run ./cmd/rawgo directed-dg-inspect --self-test
cd mvc && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run ./cmd/rawgo pqc-oram-inspect --self-test
cd mvc && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run ./cmd/rawgo egraph-datalog-inspect --self-test
cd mvc && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run ./cmd/rawgo pushout-tt-inspect --self-test
cd mvc && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run ./cmd/rawgo orderbook-irrbb-inspect --self-test
cd mvc && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run ./cmd/rawgo admin-inspect --self-test
cd mvc && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run ./cmd/rawgo olap-succinct-inspect --self-test
cd mvc && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run ./cmd/rawgo vault-policy-sbom-inspect --self-test
cd mvc && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run ./cmd/rawgo disruptor-fountain-cdcl-inspect --self-test
cd mvc && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run ./cmd/rawgo hopf-amg-weno-inspect --self-test
cd mvc && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run ./cmd/rawgo fst-sais-csa-inspect --self-test
cd mvc && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run ./cmd/rawgo acme-waf-provenance-inspect --self-test
cd mvc && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run ./cmd/rawgo twopc-netcalc-lr1-inspect --self-test
cd mvc && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run ./cmd/rawgo freudenthal-sdp-fvm-inspect --self-test
cd mvc && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run ./cmd/rawgo federation-canary-inspect --self-test
cd mvc && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run ./cmd/rawgo resilience-proxy-cache-inspect --self-test
cd mvc && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run ./cmd/rawgo concurrency-search-crypto-inspect --self-test
cd mvc && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run ./cmd/rawgo ukkonen-aho-rans-inspect --self-test
cd mvc && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run ./cmd/rawgo cose-mls-cqrs-inspect --self-test
cd mvc && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run ./cmd/rawgo ldpc-polar-graphql-inspect --self-test
cd mvc && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run ./cmd/rawgo poincare-vass-sqp-lbm-inspect --self-test
cd mvc && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run ./cmd/rawgo release-prepare --root .. --mvc-version v1.17.1 --self-test
```

### 2. Supplemental Verification (`-race` Requires Host CGo; Frontend JS Runtime Tests Use `node`)

```sh
# Go race-detector verification across concurrent primitives, showcases & MVC core/CLI
cd primitives/observe && CGO_ENABLED=1 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -race ./...
cd primitives/raft    && CGO_ENABLED=1 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -race ./...
cd primitives/unified && CGO_ENABLED=1 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -race ./...
cd primitives/stream  && CGO_ENABLED=1 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -race ./...
cd primitives/gossip  && CGO_ENABLED=1 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -race ./...
cd primitives/actor   && CGO_ENABLED=1 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -race ./...
cd primitives/tsdb    && CGO_ENABLED=1 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -race ./...
cd mvc && CGO_ENABLED=1 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -race ./core/... ./cmd/rawgo/...

# Zero-dependency ESM runtime verification (@rawgo/reactive v2.2.0 & @rawgo/frontend v1.15.0)
cd frontend/reactive && node tools/check-zero-deps.js && node tools/check-exports.js
cd frontend && node tools/check-zero-deps.js && node tools/check-exports.js && node tools/test-auth-passkeys.mjs && node tools/test-gnap-pqhybrid.mjs && node tools/test-scim-ssf-and-crdt.mjs && node tools/test-pqc-hybrid-and-resumable.mjs && node tools/test-admin.mjs && node tools/test-prf-stepup-and-opfs-wal.mjs && node tools/test-privacy-pass-dbsc-httpsig.mjs && node tests/cose_mls_wave10.test.mjs && node tools/test-ai-stream.mjs && node tools/test-i18n.mjs && node tools/test-feature.mjs && node tools/test-nexos.mjs
```
