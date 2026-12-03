// Command rawgo provides developer tooling for the RawGo application ecosystem:
// environment doctor, zero-dependency & standalone-isolation auditing, primitive
// manifest inspection, and policy-compliant application scaffolding.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/ericsonweah/rawgo/mvc"
	"github.com/ericsonweah/rawgo/mvc/core"
	"github.com/ericsonweah/rawgo/primitives/bson"
	"github.com/ericsonweah/rawgo/primitives/concurrency"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/console"
	"github.com/ericsonweah/rawgo/primitives/dotenv"
	"github.com/ericsonweah/rawgo/primitives/event"
	"github.com/ericsonweah/rawgo/primitives/faker"
	"github.com/ericsonweah/rawgo/primitives/hash"
	"github.com/ericsonweah/rawgo/primitives/journal"
	"github.com/ericsonweah/rawgo/primitives/jwt"
	"github.com/ericsonweah/rawgo/primitives/pwa"
	"github.com/ericsonweah/rawgo/primitives/rawmongo"
	"github.com/ericsonweah/rawgo/primitives/reconcile"
	"github.com/ericsonweah/rawgo/primitives/resilience"
	"github.com/ericsonweah/rawgo/primitives/scheduler"
	"github.com/ericsonweah/rawgo/primitives/security"
	rawtest "github.com/ericsonweah/rawgo/primitives/test"
	"github.com/ericsonweah/rawgo/primitives/validation"
	"github.com/ericsonweah/rawgo/primitives/view"
)

func main() {
	os.Exit(Run(os.Args[1:], os.Stdout, os.Stderr))
}

// Run executes the rawgo CLI with the given arguments and output streams.
func Run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		printUsage(stderr)
		return 2
	}

	switch args[0] {
	case "help", "-h", "--help":
		printUsage(stdout)
		return 0
	case "version":
		fmt.Fprintf(stdout, "rawgo v0.1.0 (%s %s/%s)\n", runtime.Version(), runtime.GOOS, runtime.GOARCH)
		return 0
	case "doctor":
		return cmdDoctor(stdout, stderr)
	case "primitives":
		return cmdPrimitives(stdout)
	case "routes":
		return cmdRoutes(args[1:], stdout, stderr)
	case "env-check":
		return cmdEnvCheck(args[1:], stdout, stderr)
	case "config-check":
		return cmdConfigCheck(args[1:], stdout, stderr)
	case "bson-inspect":
		return cmdBSONInspect(args[1:], stdout, stderr)
	case "mongo-ping":
		return cmdMongoPing(args[1:], stdout, stderr)
	case "hash-manifest":
		return cmdHashManifest(args[1:], stdout, stderr)
	case "jwt-inspect":
		return cmdJWTInspect(args[1:], stdout, stderr)
	case "fake-dataset":
		return cmdFakeDataset(args[1:], stdout, stderr)
	case "journal-inspect":
		return cmdJournalInspect(args[1:], stdout, stderr)
	case "schedule-inspect":
		return cmdScheduleInspect(args[1:], stdout, stderr)
	case "reconcile-inspect":
		return cmdReconcileInspect(args[1:], stdout, stderr)
	case "pwa-inspect":
		return cmdPWAInspect(args[1:], stdout, stderr)
	case "test-inspect":
		return cmdTestInspect(args[1:], stdout, stderr)
	case "concurrency-inspect":
		return cmdConcurrencyInspect(args[1:], stdout, stderr)
	case "resilience-inspect":
		return cmdResilienceInspect(args[1:], stdout, stderr)
	case "ai-inspect":
		return cmdAIInspect(args[1:], stdout, stderr)
	case "ai-eval":
		return cmdAIEval(args[1:], stdout, stderr)
	case "search-inspect":
		return cmdSearchInspect(args[1:], stdout, stderr)
	case "i18n-inspect":
		return cmdI18nInspect(args[1:], stdout, stderr)
	case "feature-inspect":
		return cmdFeatureInspect(args[1:], stdout, stderr)
	case "vector-inspect":
		return cmdVectorInspect(args[1:], stdout, stderr)
	case "pdf-inspect":
		return cmdPDFInspect(args[1:], stdout, stderr)
	case "image-inspect":
		return cmdImageInspect(args[1:], stdout, stderr)
	case "storage-inspect":
		return cmdStorageInspect(args[1:], stdout, stderr)
	case "sqlite-inspect":
		return cmdSQLiteInspect(args[1:], stdout, stderr)
	case "mcp-inspect":
		return cmdMCPInspect(args[1:], stdout, stderr)
	case "h3-inspect":
		return cmdH3Inspect(args[1:], stdout, stderr)
	case "raft-inspect":
		return cmdRaftInspect(args[1:], stdout, stderr)
	case "stream-inspect":
		return cmdStreamInspect(args[1:], stdout, stderr)
	case "eventsource":
		return cmdEventSource(args[1:], stdout, stderr)
	case "observe-inspect":
		return cmdObserveInspect(args[1:], stdout, stderr)
	case "flight-recorder":
		return cmdFlightRecorder(args[1:], stdout, stderr)
	case "logger-inspect":
		return cmdLoggerInspect(args[1:], stdout, stderr)
	case "gossip-inspect":
		return cmdGossipInspect(args[1:], stdout, stderr)
	case "actor-inspect":
		return cmdActorInspect(args[1:], stdout, stderr)
	case "tsdb-inspect":
		return cmdTSDBInspect(args[1:], stdout, stderr)
	case "lsm-inspect":
		return cmdLSMInspect(args[1:], stdout, stderr)
	case "mesh-inspect":
		return cmdMeshInspect(args[1:], stdout, stderr)
	case "crdt-inspect":
		return cmdCRDTInspect(args[1:], stdout, stderr)
	case "discovery-inspect":
		return cmdDiscoveryInspect(args[1:], stdout, stderr)
	case "logic-inspect":
		return cmdLogicInspect(args[1:], stdout, stderr)
	case "quant-inspect":
		return cmdQuantInspect(args[1:], stdout, stderr)
	case "scicomp-inspect":
		return cmdSciCompInspect(args[1:], stdout, stderr)
	case "saga-inspect":
		return cmdSagaInspect(args[1:], stdout, stderr)
	case "proof-inspect":
		return cmdProofInspect(args[1:], stdout, stderr)
	case "homotopy-inspect":
		return cmdHomotopyInspect(args[1:], stdout, stderr)
	case "univalence-inspect":
		return cmdUnivalenceInspect(args[1:], stdout, stderr)
	case "cohesive-inspect":
		return cmdCohesiveInspect(args[1:], stdout, stderr)
	case "zkp-inspect":
		return cmdZKPInspect(args[1:], stdout, stderr)
	case "wasm-inspect":
		return cmdWasmInspect(args[1:], stdout, stderr)
	case "real-cohesive-inspect":
		return cmdRealCohesiveInspect(args[1:], stdout, stderr)
	case "frost-mpc-inspect":
		return cmdFROSTMPCInspect(args[1:], stdout, stderr)
	case "mcp-vector-inspect":
		return cmdMCPVectorInspect(args[1:], stdout, stderr)
	case "directed-dg-inspect":
		return cmdDirectedDGInspect(args[1:], stdout, stderr)
	case "pqc-oram-inspect":
		return cmdPQCORAMInspect(args[1:], stdout, stderr)
	case "egraph-datalog-inspect":
		return cmdEGraphDatalogInspect(args[1:], stdout, stderr)
	case "pushout-tt-inspect":
		return cmdPushoutTTInspect(args[1:], stdout, stderr)
	case "orderbook-irrbb-inspect":
		return cmdOrderBookIRRBBInspect(args[1:], stdout, stderr)
	case "olap-succinct-inspect":
		return cmdOLAPSuccinctInspect(args[1:], stdout, stderr)
	case "vault-policy-sbom-inspect":
		return cmdVaultPolicySBOMInspect(args[1:], stdout, stderr)
	case "disruptor-fountain-cdcl-inspect":
		return cmdDisruptorFountainCDCLInspect(args[1:], stdout, stderr)
	case "hopf-amg-weno-inspect":
		return cmdHopfAMGWENOInspect(args[1:], stdout, stderr)
	case "fst-sais-csa-inspect":
		return cmdFSTSAISCSAInspect(args[1:], stdout, stderr)
	case "acme-waf-provenance-inspect":
		return cmdACMEWAFProvenanceInspect(args[1:], stdout, stderr)
	case "twopc-netcalc-lr1-inspect":
		return cmdTwoPCNetCalcLR1Inspect(args[1:], stdout, stderr)
	case "freudenthal-sdp-fvm-inspect":
		return cmdFreudenthalSDPFVMInspect(args[1:], stdout, stderr)
	case "ukkonen-aho-rans-inspect":
		return cmdUkkonenAhoRANSInspect(args[1:], stdout, stderr)
	case "cose-mls-cqrs-inspect":
		return cmdCOSEMLSCQRSInspect(args[1:], stdout, stderr)
	case "ldpc-polar-graphql-inspect":
		return cmdLDPCPolarGraphQLInspect(args[1:], stdout, stderr)
	case "poincare-vass-sqp-lbm-inspect":
		return cmdPoincareVASSSQPLBMInspect(args[1:], stdout, stderr)
	case "lsp":
		return cmdLSP(args[1:], stdout, stderr)
	case "typegen":
		return cmdTypegen(args[1:], stdout, stderr)
	case "dev":
		return cmdDev(args[1:], stdout, stderr)
	case "verify-deps":
		return cmdVerifyDeps(args[1:], stdout, stderr)
	case "audit":
		return cmdAudit(args[1:], stdout, stderr)
	case "scaffold":
		return cmdScaffold(args[1:], stdout, stderr)
	case "make:universal-view":
		return cmdMakeUniversalView(args[1:], stdout, stderr)
	case "make:live":
		return cmdMakeLive(args[1:], stdout, stderr)
	case "export:schemas":
		return cmdExportSchemas(args[1:], stdout, stderr)
	case "studio":
		return cmdStudio(args[1:], stdout, stderr)
	case "release-prepare":
		return cmdReleasePrepare(args[1:], stdout, stderr)
	case "deploy-bundle":
		return cmdDeployBundle(args[1:], stdout, stderr)
	case "deploy-inspect":
		return cmdDeployInspect(args[1:], stdout, stderr)
	case "staging-check":
		return cmdStagingCheck(args[1:], stdout, stderr)
	case "admin-inspect":
		return cmdAdminInspect(args[1:], stdout, stderr)
	case "admin-schema":
		return cmdAdminSchema(args[1:], stdout, stderr)
	case "theme":
		return cmdTheme(args[1:], stdout, stderr)
	case "session-inspect":
		return cmdSessionInspect(args[1:], stdout, stderr)
	case "queue-inspect":
		return cmdQueueInspect(args[1:], stdout, stderr)
	case "booking-inspect":
		return cmdBookingInspect(args[1:], stdout, stderr)
	case "waf-inspect":
		return cmdWAFInspect(args[1:], stdout, stderr)
	case "proxy-inspect":
		return cmdProxyInspect(args[1:], stdout, stderr)
	case "openapi":
		return cmdOpenAPI(args[1:], stdout, stderr)
	case "webhooks":
		return cmdWebhooks(args[1:], stdout, stderr)
	case "federation-canary-inspect":
		return cmdFederationCanaryInspect(args[1:], stdout, stderr)
	case "resilience-proxy-cache-inspect":
		return cmdResilienceProxyCacheInspect(args[1:], stdout, stderr)
	case "concurrency-search-crypto-inspect":
		return cmdConcurrencySearchCryptoInspect(args[1:], stdout, stderr)
	case "completion", "__complete":
		return buildRawGoCompletionMetaApp().Run(context.Background(), args, stdout, stderr)
	default:
		fmt.Fprintf(stderr, "rawgo: unknown command %q\n\n", args[0])
		printUsage(stderr)
		return 2
	}
}

func printUsage(w io.Writer) {
	fmt.Fprintln(w, `RawGo Developer CLI (zero third-party dependencies)

Usage:
  rawgo <command> [flags]

Commands:
  version        Print RawGo CLI and Go runtime version
  doctor         Check Go toolchain and workspace environment
  primitives     List all standalone primitives integrated by MVC
  routes         Inspect built-in MVC system routes
  openapi        OpenAPI 3.1 contract self-test, breaking-change diff & Vanilla ESM client generator
  webhooks       Standard Webhooks (v1/v1a), WAL Idempotency-Key & TUS 1.0.0 resumable upload tools
  env-check      Validate .env layers, variable interpolation, permissions & .env.example (--dir <path>)
  config-check   Validate layered MVC configuration, schema & redacted snapshot (--dir <path> --env <profile>)
  bson-inspect   Validate and convert .bson streams <-> Canonical/Relaxed Extended JSON v2 (--in <file>)
  mongo-ping     Verify MongoDB wire handshake, SCRAM-SHA-256 auth & ping (--uri <uri> or --self-test)
  hash-manifest  Generate deterministic cryptographic file integrity manifest (--dir <path> --alg <alg>)
  jwt-inspect    Decode and inspect a compact JWT's JOSE header and claims (--token <jwt>)
  fake-dataset    Generate deterministic synthetic relational dataset (--seed <n> --locale <loc> --format json|jsonl|csv)
  journal-inspect Verify or repair a rawgo-journal directory (--dir <path> --action verify|repair-tail|truncate-after)
  schedule-inspect Validate cron expression & preview occurrences or inspect durable scheduler state (--expr <cron> --tz <iana> | --dir <path>)
  reconcile-inspect Inspect/recover a rawgo-reconcile effect ledger or run a self-test (--ledger <path> | --self-test)
  concurrency-inspect Run a rawgo-concurrency bounded executor, group, pipeline & budget self-test (--self-test)
  resilience-inspect Run a rawgo-resilience retry, uncertain-outcome, breaker, bulkhead & rate self-test (--self-test)
  ai-inspect      Verify rawgo-ai multi-provider schema, tool loop, SSE & Gemini model rules (--self-test)
  ai-eval         Run concurrent AI evaluation suites, failover/guardrail & semantic-cache verification (--suite <file> | --self-test)
  search-inspect  Inspect a durable rawgo-search directory or run a BM25F/WAL self-test (--dir <path> | --self-test)
  i18n-inspect    Run standalone i18n CLDR plural, ICU, RTL/LTR & browser bundle self-test (--self-test | --json)
  feature-inspect Run standalone feature flag, SHA-256 bucketing & WAL self-test (--self-test | --json)
  vector-inspect  Run standalone HNSW vector search, SQ8 quantization & WAL self-test (--self-test | --json)
  pdf-inspect     Run standalone PDF 1.7 layout, FlateDecode & xref inspection self-test (--self-test | --json)
  image-inspect   Run standalone image pipeline, EXIF strip & LCP priority markup self-test (--self-test | --json)
  pwa-inspect     Audit a Web App Manifest JSON file or run a rawgo-pwa self-test (--manifest <path> | --self-test)
  sqlite-inspect  Inspect a pure-Go SQLite3 file, run SQL, or execute B-Tree/sqlite3 interop self-test (--file <path> | --self-test)
  mcp-inspect     Run Model Context Protocol (2025-03-26) Streamable HTTP+SSE & typed tool self-test (--self-test)
  h3-inspect      Run RFC 9001 TLS 1.3 QUIC + RFC 9114 HTTP/3 + RFC 9297 WebTransport UDP self-test (--self-test)
  raft-inspect    Inspect a durable primitives/raft WAL directory or run TCP+HMAC cluster self-test (--dir <path> | --self-test)
  stream-inspect  Inspect a durable primitives/stream directory or run WAL/compaction self-test (--dir <path> | --self-test)
  eventsource     Verify SHA-256 hash-chained durable EventSource WAL or run GDPR crypto-shredding (verify | shred | --self-test)
  observe-inspect Run O(1) log ring, bounded cardinality metrics, P50/P95/P99 & drain probe self-test (--self-test)
  flight-recorder Inspect .rfrec.gz crash bundles or run W3C Baggage + FlightRecorder + OpenMetrics exemplar self-test (--inspect <file> | --self-test)
  logger-inspect  Verify structural PII/secret redaction & tail-sampling slog handler (--self-test | --redact <text>)
  gossip-inspect  Run 3-node RGS1 UDP SWIM PING-REQ rescue, HMAC auth & RGST1 TCP Merkle sync self-test (--self-test)
  actor-inspect   Run RACT1 TCP Ask, DirectiveEscalate, grain passivation & UncertainDeliveryError self-test (--self-test)
  tsdb-inspect    Inspect a durable primitives/tsdb WAL directory or run checkpoint/postings self-test (--dir <path> | --self-test)
  lsm-inspect     Inspect a durable primitives/lsm directory or run WAL/MANIFEST/SSTable/Snapshot self-test (--dir <path> | --self-test)
  mesh-inspect    Run xDS HTTP control plane ACK/NACK LKG, L7 ProxyHandler retry, bulkhead & shadow mirror self-test (--self-test)
  crdt-inspect    Inspect a durable primitives/crdt DocumentStore directory or run RCRD1 TCP/AWSet/WAL self-test (--dir <path> | --self-test)
  discovery-inspect Inspect a durable primitives/discovery persistence directory or run zone-aware Rendezvous self-test (--dir <path> | --self-test)
  logic-inspect   Run SMT Farkas + Deontic/Epistemic Kripke + AGM Belief + Rung-3 Causal + CEGAR self-test (--self-test | --json)
  quant-inspect   Run Heston COS + LSM + Wasserstein DRO CVaR + EVT/Basel + Copula + Exact int64 Ledger self-test (--self-test | --json)
  scicomp-inspect Run HyperDual Hessian + Implicit LinearSolve/CholeskyLogDet + Pontryagin Adjoint + NUTS + Lyapunov self-test (--self-test | --json)
  saga-inspect    Run Girard ILL Sequent + Multiparty Session Projection + Quarantine Saga + MTL SLA self-test (--self-test | --json)
  proof-inspect   Run v1.0.0 MLTT Dependent Types + Heyting/Galois + Exact/Unbalanced OT + InfoGeo + BFT/PDR self-test (--self-test | --json)
  homotopy-inspect Run v1.1.0 CCHM Cubical Homotopy + Categorical String Diagrams + TDA H2/Bottleneck + HJB/Isaacs/H_inf self-test (--self-test | --json)
  univalence-inspect Run v1.3.0 Computational Univalence/S1 + Artemov LP/Gettier + DEC Hodge + Mean-Field/Signatures + SDP/SOS self-test (--self-test | --json)
  cohesive-inspect Run v1.4.0 Cohesive Modal HoTT + DEL/BMS + Cellular Sheaf Cohomology + JKO Wasserstein + Koopman EDMD/LQR + Lasserre Moment-SOS self-test (--self-test | --json)
  zkp-inspect     Run v1.5.0 GKR layered circuit over F_{2^127-1} + NIST P-256 Confidential Solvency & Merkle Liability self-test (--self-test | --json)
  wasm-inspect    Run v1.5.0 WebAssembly 1.0 static validator + call_indirect + snapshot/restore + WASI quotas & StateDigest self-test (--self-test | --json)
  real-cohesive-inspect Run v1.5.0 Shulman Real-Cohesive HoTT + Probabilistic DEL + 3D DEC Arbitrage Cube + Lyons RDE/rBergomi self-test (--self-test | --json)
  frost-mpc-inspect Run v1.6.0 (3,5) FROST Schnorr + SPDZ MACCheck/ECDH-PSI + BFV SIMD FHE + Halo IPA folding self-test (--self-test | --json)
  mcp-vector-inspect Run v1.6.0 MCP capability/elicitation/structured-output + Vector IVF-PQ/RaBitQ/RRF + CRDT Peritext/MoveTree self-test (--self-test | --json)
  directed-dg-inspect Run v1.6.0 Directed HoTT + Octagon abstract domain + Buchi LTL lasso + Nodal LGL DG + MGRIT self-test (--self-test | --json)
  pqc-oram-inspect Run v1.7.0 FIPS 204/205 PQC + MLDSA65-Ed25519/PQ-DPoP/HPKE + RecursivePathORAM + Rényi DP self-test (--self-test | --json)
  egraph-datalog-inspect Run v1.7.0 Analyzed E-Graph DAG + Stratified Datalog/N[X]/Magic Sets + NexosJS nxrs1 + Cauchy/LRC Erasure self-test (--self-test | --json)
  pushout-tt-inspect Run v1.7.0 Homotopy Pushout Torus + Timed Automata ExtraLUPlus + 3D FMM + ETDRK4 PIDE + 6D TT-ALS self-test (--self-test | --json)
  orderbook-irrbb-inspect Run v1.7.0 L3 OrderBook + FBA/Treasury/VCG + Basel IRRBB/LCR/NSFR/pacs.009.001.10 + Parquet/Roaring64 self-test (--self-test | --json)
  olap-succinct-inspect Run v1.8.0 SQLite v0.15.0 MERGE/Morsel/PGQ + OLAP CUBE/HLL++/DDSketch + Wavelet/Bidi FM-Index + Succinct Rank/RMQ/LOUDS self-test (--self-test | --json)
  vault-policy-sbom-inspect Run v1.8.0 Vault Transit/Rekey/LeaseTree + Cedar ROBDD Diff + ZDD/CTL BDD + PQ SBOM/VEX + Petri + Auth v0.14.0 self-test (--self-test | --json)
  disruptor-fountain-cdcl-inspect Run v1.8.0 Systematic Raptor FEC + Disruptor Diamond/WorkPool + TL2 STM + CDCL DRAT + LSP Rope/Rename + SA-CVA/SMA/Netting/camt.053.001.10 self-test (--self-test | --json)
  hopf-amg-weno-inspect Run v1.8.0 Gentzen v0.9.0 Hopf/James/Serre Spectral + Faugere F4 Gröbner + Ruge-Stuben AMG/FMG + WENO-Z 1D Euler Sod self-test (--self-test | --json)
  fst-sais-csa-inspect Run v1.12.0 SQLite v0.16.0 AQE/IVM/PIVOT + FST + SA-IS/ESA + Elias-Fano CSA + Jump/Maglev/ShardSplit self-test (--self-test | --json)
  acme-waf-provenance-inspect Run v1.12.0 ACME v0.2.0 + WAF v0.2.0 + SLSA Provenance + OSCAL Compliance + Auth v0.15.0 PrivacyPass/DBSC/PQ9421 self-test (--self-test | --json)
  twopc-netcalc-lr1-inspect Run v1.12.0 Durable 2PC/3PC/Wound-Wait + Min-Plus NetCalc PBOO + WebRTC DataChannel + LALR(1)/Incremental LR(1) + ProcessMine self-test (--self-test | --json)
  freudenthal-sdp-fvm-inspect Run v1.12.0 Gentzen v0.10.0 Freudenthal/CupRing + Knuth-Bendix + SDP/SOS + rPDHG + 2D FVM Euler/SWE + Benders/IRB/DvP self-test (--self-test | --json)
  federation-canary-inspect Run v1.12.0 SQL v0.4.0 pgoutput/ReplicaRouter + IAM v0.2.0 OpenID Fed + Access v0.3.0 Leopard + Deploy v0.7.0 Canary + Unified v0.12.0 CoDel + Queue v0.3.0 DAG self-test (--self-test | --json)
  resilience-proxy-cache-inspect Run v1.14.0 Reconcile v0.2.0 WAL Saga/Merkle + Resilience v0.2.0 SRE Throttle/AIMD/Hedge + Proxy v0.2.0 Maglev/Outlier/Mirror + Session v0.2.0 Epoch/Anomaly + Cache v0.2.0 W-TinyLFU/XFetch/Cuckoo + Scheduler v0.2.0 Fenced/Calendar/DAG self-test (--self-test | --json)
  ukkonen-aho-rans-inspect Run v1.15.0 SQLite v0.17.0 QUALIFY/LATERAL/ZoneMap + Ukkonen + Double-Array Aho + Wu-Manber Bitap + Re-Pair SLP + 4-Way Interleaved rANS self-test (--self-test | --json)
  cose-mls-cqrs-inspect Run v1.15.0 Auth v0.16.0 CWT-PoP/JARM/Passkey + JWT v0.2.0 COSE/CWT + Cache v0.3.0 W-TinyLFU/Singleflight + Crypto v0.2.0 MLS TreeKEM/Ratchet + Reconcile v0.3.0 GC + SchemaReg/EventSource CQRS self-test (--self-test | --json)
  ldpc-polar-graphql-inspect Run v1.15.0 QC-LDPC Layered Min-Sum + CA-SCL Polar + GraphQL v0.2.0 Security/APQ/@defer + Ledger v0.14.0 SEC-IRBA/72.5% Floor/colr.016/semt.002 + NetworkSimplex v0.2.0 self-test (--self-test | --json)
  poincare-vass-sqp-lbm-inspect Run v1.15.0 Gentzen v0.11.0 Poincare/Postnikov/Whitehead + Angluin v0.2.0 Tree/Mealy + VASS v0.2.0 Coverability/Rackoff + AA-ADMM + Filter SQP + D2Q9 MRT LBM self-test (--self-test | --json)
  lsp             Start LSP 3.17 language server over stdio, check workspace templates/.env, or self-test (--stdio | --check <dir> | --self-test)
  typegen         Generate AOT typed Go route/operation/view helpers & Vanilla JS JSDoc contracts (--dir <path> | --self-test)
  dev             Run native OS file watcher (kqueue/stat), incremental builder, and SSE/CSS live reload server (--dir <path> | --self-test)
  verify-deps     Audit go.mod manifests and package dependency graphs (--root <dir>)
  audit          Run full enterprise security, dependency, redaction & handoff audit (--root <dir>)
  scaffold       Generate a runnable, policy-compliant RawGo starter app (--dir <path> --name <app> --profile stdlib|core|mvc)
  make:universal-view Generate an isomorphic Universal View builder, template & browser companion (--dir <path> --name <view.name>)
  make:live      Generate a server-driven rawgo-live component and browser companion (--dir <path> --name <ComponentName>)
  export:schemas Export portable validation schemas for SchemaValidator.js & LiveFormController.js (--rules <spec> | --preset <name>)
  studio         Run or verify the RawGo Isomorphic Studio inspector (--self-test | --addr <host:port>)
  release-prepare Stage clean distributables, rehearse namespace rewrites & emit RELEASE_MANIFEST.json (--out <dir> | --self-test)
  deploy-bundle   Synthesize & Ed25519-verify containerless systemd/launchd/.env production ops bundles (--preset <name> --out <dir> | --self-test)
  deploy-inspect  Verify streaming OCI rootfs, whiteouts, tar hardening & burn-rate canary rollouts (--self-test | --verify-bundle <dir> | --canary-sim <mode>)
  staging-check   Qualify external staging endpoints: Let's Encrypt v2, OIDC/JWKS, AI, ESMTP & billing (--live | --self-test)
  session-inspect Run multi-node distributed session CAS, SQLite SQLStore & Redis AtomicKVBackend self-test (--self-test | --json)
  queue-inspect   Run multi-node distributed Queue (Redis KVBroker + SQLite SQLBroker) & Fenced Scheduler Lease self-test (--self-test | --json)
  booking-inspect Run Booking, Appointments, Calendars & Events OS self-test, .ics import/export & hold cleanup (--self-test | --state <path>)
  waf-inspect     Run Edge WAF OWASP CRS taint, O(n) lexical SQLi/XSS, sharded 429 cost admission & body-replay self-test (--self-test | --url <url>)
  proxy-inspect   Run EdgeProxy singleflight microcache stampede coalescing, ETag 304 & Stale-If-Error self-test (--self-test | --json)
  theme          Scaffold, inspect/audit WCAG & CSS security, pack .zip, or export Admin themes to Git (init|inspect|pack|export | --self-test)
  completion     Generate shell completion script (bash, zsh, fish) via rawgo-console`)
}

func buildRawGoCompletionMetaApp() *console.App {
	root := console.NewCommand("rawgo", "RawGo Developer CLI")
	root.Version = "0.1.0"
	noop := func(c *console.CommandContext) error { return nil }
	for _, spec := range []struct {
		name string
		desc string
	}{
		{"version", "Print RawGo CLI and Go runtime version"},
		{"doctor", "Check Go toolchain and workspace environment"},
		{"primitives", "List all standalone primitives integrated by MVC"},
		{"routes", "Inspect built-in MVC system routes"},
		{"env-check", "Validate .env layers, variable interpolation, permissions & .env.example"},
		{"config-check", "Validate layered MVC configuration, schema & redacted snapshot"},
		{"bson-inspect", "Validate and convert .bson streams <-> Canonical/Relaxed Extended JSON v2"},
		{"mongo-ping", "Verify MongoDB wire handshake, SCRAM-SHA-256 auth & ping"},
		{"hash-manifest", "Generate deterministic cryptographic file integrity manifest"},
		{"jwt-inspect", "Decode and inspect a compact JWT's JOSE header and claims"},
		{"fake-dataset", "Generate deterministic synthetic relational dataset"},
		{"journal-inspect", "Verify or repair a rawgo-journal directory"},
		{"schedule-inspect", "Validate cron expression & preview occurrences or inspect durable scheduler state"},
		{"reconcile-inspect", "Inspect/recover a rawgo-reconcile effect ledger or run a self-test"},
		{"concurrency-inspect", "Run a rawgo-concurrency bounded executor, group, pipeline & budget self-test"},
		{"resilience-inspect", "Run a rawgo-resilience retry, uncertain-outcome, breaker, bulkhead & rate self-test"},
		{"ai-inspect", "Verify rawgo-ai multi-provider schema, tool loop, SSE & Gemini model rules"},
		{"search-inspect", "Inspect a durable rawgo-search directory or run a BM25F/WAL self-test"},
		{"i18n-inspect", "Run standalone i18n CLDR plural, ICU, RTL/LTR & browser bundle self-test"},
		{"feature-inspect", "Run standalone feature flag, SHA-256 bucketing & WAL self-test"},
		{"vector-inspect", "Run standalone HNSW vector search, SQ8 quantization & WAL self-test"},
		{"pdf-inspect", "Run standalone PDF 1.7 layout, FlateDecode & xref inspection self-test"},
		{"image-inspect", "Run standalone image pipeline, EXIF strip & LCP priority markup self-test"},
		{"sqlite-inspect", "Inspect a pure-Go SQLite3 file or run B-Tree/sqlite3 interop self-test"},
		{"mcp-inspect", "Run Model Context Protocol (2025-03-26) Streamable HTTP+SSE & typed tool self-test"},
		{"h3-inspect", "Run RFC 9001 TLS 1.3 QUIC + RFC 9114 HTTP/3 + RFC 9297 WebTransport self-test"},
		{"raft-inspect", "Inspect a durable primitives/raft WAL directory or run TCP+HMAC cluster self-test"},
		{"stream-inspect", "Inspect a durable primitives/stream directory or run WAL/compaction self-test"},
		{"observe-inspect", "Run O(1) log ring, bounded cardinality metrics, P50/P95/P99 & drain probe self-test"},
		{"logger-inspect", "Verify structural PII/secret redaction & tail-sampling slog handler"},
		{"gossip-inspect", "Run 3-node RGS1 UDP SWIM PING-REQ rescue, HMAC auth & RGST1 TCP Merkle sync self-test"},
		{"actor-inspect", "Run RACT1 TCP Ask, DirectiveEscalate, grain passivation & UncertainDeliveryError self-test"},
		{"tsdb-inspect", "Inspect a durable primitives/tsdb WAL directory or run checkpoint/postings self-test"},
		{"lsm-inspect", "Inspect a durable primitives/lsm directory or run WAL/MANIFEST/SSTable/Snapshot self-test"},
		{"mesh-inspect", "Run xDS HTTP control plane ACK/NACK LKG, L7 ProxyHandler retry, bulkhead & shadow mirror self-test"},
		{"crdt-inspect", "Inspect a durable primitives/crdt DocumentStore directory or run RCRD1 TCP/AWSet/WAL self-test"},
		{"discovery-inspect", "Inspect a durable primitives/discovery persistence directory or run zone-aware Rendezvous self-test"},
		{"logic-inspect", "Run SMT Farkas + Deontic/Epistemic Kripke + AGM Belief + Rung-3 Causal + CEGAR self-test"},
		{"quant-inspect", "Run Heston COS + LSM + Wasserstein DRO CVaR + EVT/Basel + Copula + Exact int64 Ledger self-test"},
		{"scicomp-inspect", "Run HyperDual Hessian + Implicit LinearSolve/CholeskyLogDet + Pontryagin Adjoint + NUTS + Lyapunov self-test"},
		{"saga-inspect", "Run Girard ILL Sequent + Multiparty Session Projection + Quarantine Saga + MTL SLA self-test"},
		{"proof-inspect", "Run v1.0.0 MLTT Dependent Types + Heyting/Galois + Exact/Unbalanced OT + InfoGeo + BFT/PDR self-test"},
		{"homotopy-inspect", "Run v1.1.0 CCHM Cubical Homotopy + Categorical String Diagrams + TDA H2/Bottleneck + HJB/Isaacs/H_inf self-test"},
		{"univalence-inspect", "Run v1.3.0 Computational Univalence/S1 + Artemov LP/Gettier + DEC Hodge + Mean-Field/Signatures + SDP/SOS self-test"},
		{"cohesive-inspect", "Run v1.4.0 Cohesive Modal HoTT + DEL/BMS + Cellular Sheaf Cohomology + JKO Wasserstein + Koopman EDMD/LQR + Lasserre Moment-SOS self-test"},
		{"zkp-inspect", "Run v1.5.0 GKR layered circuit over F_{2^127-1} + NIST P-256 Confidential Solvency & Merkle Liability self-test"},
		{"wasm-inspect", "Run v1.5.0 WebAssembly 1.0 static validator + call_indirect + snapshot/restore + WASI quotas & StateDigest self-test"},
		{"real-cohesive-inspect", "Run v1.5.0 Shulman Real-Cohesive HoTT + Probabilistic DEL + 3D DEC Arbitrage Cube + Lyons RDE/rBergomi self-test"},
		{"frost-mpc-inspect", "Run v1.6.0 (3,5) FROST Schnorr + SPDZ MACCheck/ECDH-PSI + BFV SIMD FHE + Halo IPA folding self-test"},
		{"mcp-vector-inspect", "Run v1.6.0 MCP capability/elicitation/structured-output + Vector IVF-PQ/RaBitQ/RRF + CRDT Peritext/MoveTree self-test"},
		{"directed-dg-inspect", "Run v1.6.0 Directed HoTT + Octagon abstract domain + Buchi LTL lasso + Nodal LGL DG + MGRIT self-test"},
		{"pqc-oram-inspect", "Run v1.7.0 FIPS 204/205 PQC + MLDSA65-Ed25519/PQ-DPoP/HPKE + RecursivePathORAM + Rényi DP self-test"},
		{"egraph-datalog-inspect", "Run v1.7.0 Analyzed E-Graph DAG + Stratified Datalog/N[X]/Magic Sets + NexosJS nxrs1 + Cauchy/LRC Erasure self-test"},
		{"pushout-tt-inspect", "Run v1.7.0 Homotopy Pushout Torus + Timed Automata ExtraLUPlus + 3D FMM + ETDRK4 PIDE + 6D TT-ALS self-test"},
		{"orderbook-irrbb-inspect", "Run v1.7.0 L3 OrderBook + FBA/Treasury/VCG + Basel IRRBB/LCR/NSFR/pacs.009.001.10 + Parquet/Roaring64 self-test"},
		{"olap-succinct-inspect", "Run v1.8.0 SQLite v0.15.0 MERGE/Morsel/PGQ + OLAP CUBE/HLL++/DDSketch + Wavelet/Bidi FM-Index + Succinct Rank/RMQ/LOUDS self-test"},
		{"vault-policy-sbom-inspect", "Run v1.8.0 Vault Transit/Rekey/LeaseTree + Cedar ROBDD Diff + ZDD/CTL BDD + PQ SBOM/VEX + Petri + Auth v0.14.0 self-test"},
		{"disruptor-fountain-cdcl-inspect", "Run v1.8.0 Systematic Raptor FEC + Disruptor Diamond/WorkPool + TL2 STM + CDCL DRAT + LSP Rope/Rename + SA-CVA/SMA/Netting/camt.053.001.10 self-test"},
		{"hopf-amg-weno-inspect", "Run v1.8.0 Gentzen v0.9.0 Hopf/James/Serre Spectral + Faugere F4 Gröbner + Ruge-Stuben AMG/FMG + WENO-Z 1D Euler Sod self-test"},
		{"fst-sais-csa-inspect", "Run v1.12.0 SQLite v0.16.0 AQE/IVM/PIVOT + FST + SA-IS/ESA + Elias-Fano CSA + Jump/Maglev/ShardSplit self-test"},
		{"acme-waf-provenance-inspect", "Run v1.12.0 ACME v0.2.0 + WAF v0.2.0 + SLSA Provenance + OSCAL Compliance + Auth v0.15.0 PrivacyPass/DBSC/PQ9421 self-test"},
		{"twopc-netcalc-lr1-inspect", "Run v1.12.0 Durable 2PC/3PC/Wound-Wait + Min-Plus NetCalc PBOO + WebRTC DataChannel + LALR(1)/Incremental LR(1) + ProcessMine self-test"},
		{"freudenthal-sdp-fvm-inspect", "Run v1.12.0 Gentzen v0.10.0 Freudenthal/CupRing + Knuth-Bendix + SDP/SOS + rPDHG + 2D FVM Euler/SWE + Benders/IRB/DvP self-test"},
		{"ukkonen-aho-rans-inspect", "Run v1.15.0 SQLite v0.17.0 QUALIFY/LATERAL/ZoneMap + Ukkonen + Double-Array Aho + Wu-Manber Bitap + Re-Pair SLP + 4-Way rANS self-test"},
		{"cose-mls-cqrs-inspect", "Run v1.15.0 Auth v0.16.0 CWT-PoP/JARM/Passkey + JWT v0.2.0 COSE/CWT + Cache v0.3.0 W-TinyLFU + MLS TreeKEM + Reconcile v0.3.0 GC + CQRS self-test"},
		{"ldpc-polar-graphql-inspect", "Run v1.15.0 QC-LDPC Layered Min-Sum + CA-SCL Polar + GraphQL v0.2.0 Security/APQ/@defer + Ledger v0.14.0 + NetworkSimplex v0.2.0 self-test"},
		{"poincare-vass-sqp-lbm-inspect", "Run v1.15.0 Gentzen v0.11.0 Poincare/Postnikov/Whitehead + Angluin v0.2.0 + VASS v0.2.0 + AA-ADMM + Filter SQP + D2Q9 MRT LBM self-test"},
		{"lsp", "Start LSP 3.17 language server over stdio or run workspace template/.env diagnostics"},
		{"typegen", "Generate AOT typed Go route/operation/view helpers & Vanilla JS JSDoc contracts"},
		{"dev", "Run native OS watcher, incremental builder, and SSE/CSS live reload server"},
		{"verify-deps", "Audit go.mod manifests and package dependency graphs"},
		{"audit", "Run full enterprise security, dependency, redaction & handoff audit"},
		{"scaffold", "Generate a runnable, policy-compliant RawGo starter app"},
		{"make:universal-view", "Generate an isomorphic Universal View builder, template & browser companion"},
		{"make:live", "Generate a server-driven rawgo-live component and browser companion"},
		{"export:schemas", "Export portable validation schemas for SchemaValidator.js & LiveFormController.js"},
		{"studio", "Run or verify the RawGo Isomorphic Studio inspector"},
		{"release-prepare", "Stage clean distributables, rehearse namespace rewrites & emit RELEASE_MANIFEST.json"},
		{"deploy-bundle", "Synthesize & Ed25519-verify containerless systemd/launchd/.env production ops bundles"},
		{"deploy-inspect", "Verify streaming OCI rootfs, whiteouts, tar hardening & burn-rate canary rollouts"},
		{"federation-canary-inspect", "Run SQL v0.4.0 + IAM v0.2.0 + Access v0.3.0 + Deploy v0.7.0 + Unified v0.12.0 + Queue v0.3.0 self-test"},
		{"resilience-proxy-cache-inspect", "Run Reconcile v0.2.0 + Resilience v0.2.0 + Proxy v0.2.0 + Session v0.2.0 + Cache v0.2.0 + Scheduler v0.2.0 self-test"},
		{"concurrency-search-crypto-inspect", "Run Concurrency v0.2.0 + Journal v0.2.0 + Logger v0.2.0 + Redis v0.2.0 + GraphQL v0.2.0 + Search v0.2.0 + Crypto v0.2.0 + JWT v0.2.0 + Config v0.2.0 self-test"},
		{"staging-check", "Qualify external staging endpoints (Let's Encrypt v2, OIDC/JWKS, AI, ESMTP, billing)"},
		{"session-inspect", "Run multi-node distributed session CAS, SQLite SQLStore & Redis AtomicKVBackend self-test"},
		{"queue-inspect", "Run multi-node distributed Queue & Fenced Scheduler Lease self-test"},
		{"booking-inspect", "Run Booking, Appointments, Calendars & Events OS self-test, .ics import/export & hold cleanup"},
		{"waf-inspect", "Run Edge WAF OWASP CRS, O(n) lexical SQLi/XSS & sharded 429 cost admission self-test"},
		{"proxy-inspect", "Run EdgeProxy singleflight microcache stampede coalescing self-test"},
		{"theme", "Scaffold, inspect WCAG & CSS security, pack .zip, or export Admin themes to Git"},
	} {
		cmd := console.NewCommand(spec.name, spec.desc)
		cmd.Handler = noop
		root.AddCommand(cmd)
	}
	return console.NewApp(root)
}

func cmdDoctor(stdout, stderr io.Writer) int {
	goBin, err := exec.LookPath("go")
	if err != nil {
		fmt.Fprintf(stderr, "doctor FAILED: 'go' executable not found in PATH: %v\n", err)
		return 1
	}
	out, err := exec.Command(goBin, "version").CombinedOutput()
	if err != nil {
		fmt.Fprintf(stderr, "doctor FAILED: 'go version' failed: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "Status: OK\nGo Binary: %s\nToolchain: %sHost OS/Arch: %s/%s\nIntegrated Primitives: %d\n",
		goBin, string(out), runtime.GOOS, runtime.GOARCH, len(mvc.IntegratedPrimitives()))
	return 0
}

func cmdPrimitives(stdout io.Writer) int {
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(mvc.IntegratedPrimitives())
	return 0
}

func cmdRoutes(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("routes", flag.ContinueOnError)
	fs.SetOutput(stderr)
	jsonOut := fs.Bool("json", false, "Emit structured route catalog JSON")
	validateOnly := fs.Bool("validate", false, "Validate routes across transports and fail on conflicts")
	allTransports := fs.Bool("all-transports", false, "Include WS, TCP, and UDP transport routes")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	tmpDir, err := os.MkdirTemp("", "rawgo-routes-*")
	if err != nil {
		fmt.Fprintf(stderr, "routes error: %v\n", err)
		return 1
	}
	defer os.RemoveAll(tmpDir)

	cfg := config.New()
	cfg.Set("APP_SECRET", "rawgo-routes-inspection-secret-2026")
	cfg.Set("DATA_DIR", tmpDir)
	app, err := mvc.New(mvc.Options{Config: cfg})
	if err != nil {
		fmt.Fprintf(stderr, "routes error: %v\n", err)
		return 1
	}
	defer func() { _ = app.Shutdown(context.Background()) }()

	if *jsonOut || *validateOnly || *allTransports {
		cat := app.InspectAllTransports()
		if *jsonOut {
			enc := json.NewEncoder(stdout)
			enc.SetIndent("", "  ")
			_ = enc.Encode(cat)
			if *validateOnly && !cat.Valid {
				return 1
			}
			return 0
		}
		for _, rt := range cat.HTTPRoutes {
			name := rt.Name
			if name == "" {
				name = "-"
			}
			scope := ""
			if rt.Domain != "" {
				scope += " domain=" + rt.Domain
			}
			if rt.Version != "" {
				scope += " version=" + rt.Version
			}
			fmt.Fprintf(stdout, "HTTP     %-8s %-28s %s%s\n", rt.Method, rt.Pattern, name, scope)
		}
		if *allTransports {
			for _, mr := range cat.MessageRoutes {
				name := mr.Name
				if name == "" {
					name = "-"
				}
				fmt.Fprintf(stdout, "MSG/WS   %-8s %-28s %s\n", "EVENT", mr.Pattern, name)
			}
			for _, cr := range cat.CommandRoutes {
				name := cr.Name
				if name == "" {
					name = "-"
				}
				fmt.Fprintf(stdout, "TCP/UDP  %-8s %-28s %s\n", "CMD", cr.Pattern, name)
			}
		}
		if *validateOnly {
			if !cat.Valid {
				for _, c := range cat.HTTPConflicts {
					fmt.Fprintf(stderr, "http route conflict: %s\n", c)
				}
				for _, c := range cat.MessageConflicts {
					fmt.Fprintf(stderr, "message route conflict: %s\n", c)
				}
				for _, c := range cat.CommandConflicts {
					fmt.Fprintf(stderr, "command route conflict: %s\n", c)
				}
				for _, ve := range cat.ValidationErrors {
					fmt.Fprintf(stderr, "route validation error: %s\n", ve)
				}
				return 1
			}
			fmt.Fprintf(stdout, "Routes valid: %d HTTP, %d MSG/WS, %d TCP/UDP\n",
				len(cat.HTTPRoutes), len(cat.MessageRoutes), len(cat.CommandRoutes))
		}
		return 0
	}

	for _, rt := range app.Router.Routes() {
		name := rt.Name
		if name == "" {
			name = "-"
		}
		scope := ""
		if rt.Domain != "" {
			scope += " domain=" + rt.Domain
		}
		if rt.Version != "" {
			scope += " version=" + rt.Version
		}
		fmt.Fprintf(stdout, "%-8s %-28s %s%s\n", rt.Method, rt.Pattern, name, scope)
	}
	return 0
}

func cmdEnvCheck(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("env-check", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dir := fs.String("dir", ".", "Directory containing .env files")
	profile := fs.String("env", "", "Environment profile (e.g. development, production, testing)")
	example := fs.String("example", "", "Optional .env.example path to validate against")
	strictPerms := fs.Bool("strict-perms", false, "Fail on group/world-readable .env file permissions")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	permPolicy := dotenv.PermissionWarn
	if *strictPerms {
		permPolicy = dotenv.PermissionStrict
	}
	env, err := dotenv.LoadLayered(dotenv.LayerOptions{
		Dir:                  *dir,
		Environment:          *profile,
		DetectEnvironmentKey: "APP_ENV",
		EnableLocalOverrides: true,
		Options: dotenv.Options{
			PermissionPolicy: permPolicy,
		},
	})
	if err != nil {
		fmt.Fprintf(stderr, "env-check FAILED: %v\n", err)
		return 1
	}

	if *example != "" {
		report, err := dotenv.ValidateExampleFile(env, *example, dotenv.ExampleCheckOptions{
			DisallowEmptyForRequired: true,
		})
		if err != nil {
			fmt.Fprintf(stderr, "env-check FAILED reading example: %v\n", err)
			return 1
		}
		if err := report.Err(); err != nil {
			fmt.Fprintf(stderr, "env-check FAILED example contract: %v\n", err)
			return 1
		}
	}

	fmt.Fprintf(stdout, "env-check OK: %d variables resolved across %d file(s) (%d diagnostic notices)\n",
		env.Len(), len(env.LoadedFiles()), len(env.Diagnostics()))
	return 0
}

func cmdConfigCheck(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("config-check", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dir := fs.String("dir", "", "Optional directory containing config.json / config.<env>.json")
	jsonFile := fs.String("json", "", "Optional explicit JSON configuration file")
	dotEnvDir := fs.String("dotenv-dir", "", "Optional directory containing .env files")
	profile := fs.String("env", "development", "Environment profile (development, test, production)")
	prefix := fs.String("prefix", "RAWGO_", "Environment variable prefix")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	cfg, settings, err := mvc.LoadFrameworkConfig(context.Background(), mvc.ConfigBootstrapOptions{
		Environment: *profile,
		ConfigDir:   *dir,
		JSONFile:    *jsonFile,
		DotEnvDir:   *dotEnvDir,
		EnvPrefix:   *prefix,
	})
	if err != nil {
		fmt.Fprintf(stderr, "config-check FAILED: %v\n", err)
		return 1
	}
	defer cfg.Close()

	out := map[string]any{
		"status":   "ok",
		"app_name": settings.App.Name,
		"env":      settings.App.Environment,
		"http":     settings.HTTP.Addr,
		"snapshot": cfg.RedactedSnapshot(),
	}
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(out)
	return 0
}

func cmdVerifyDeps(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("verify-deps", flag.ContinueOnError)
	fs.SetOutput(stderr)
	rootDir := fs.String("root", ".", "Path to RawGo repository root")
	workers := fs.Int("workers", 0, "Bounded parallel workers for module graph + AST audits (0 = min(NumCPU, 16))")
	checkFrontend := fs.Bool("check-frontend", true, "Audit frontend/examples package.json and JS/MJS specifiers for zero third-party deps")
	asJSON := fs.Bool("json", false, "Emit structured JSON report")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	absRoot, err := filepath.Abs(*rootDir)
	if err != nil {
		fmt.Fprintf(stderr, "verify-deps: invalid root path: %v\n", err)
		return 1
	}

	summary, err := runVerifyDepsAudit(absRoot, *workers, *checkFrontend)
	if err != nil {
		fmt.Fprintf(stderr, "verify-deps FAILED %v\n", err)
		return 1
	}
	if *asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(summary)
		return 0
	}
	fmt.Fprintf(stdout, "verify-deps PASSED (%dms, workers=%d): %d standalone primitives verified with 0 external/sibling dependencies; MVC and %d example modules verified with 0 third-party dependencies (%d .go files AST-audited across all build tags, %d .js/.mjs files audited).\n",
		summary.DurationMS, summary.Workers, summary.PrimitivesVerified, summary.ExamplesVerified, summary.GoFilesASTScanned, summary.JSFilesScanned)
	return 0
}

type goListPkg struct {
	ImportPath string   `json:"ImportPath"`
	Standard   bool     `json:"Standard"`
	Deps       []string `json:"Deps"`
}

const defaultModulePrefix = "github.com/ericsonweah/rawgo"

func readGoModModulePath(goModPath string) string {
	raw, err := os.ReadFile(goModPath)
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(raw), "\n") {
		trimmed := strings.TrimSpace(line)
		if idx := strings.Index(trimmed, "//"); idx >= 0 {
			trimmed = strings.TrimSpace(trimmed[:idx])
		}
		if strings.HasPrefix(trimmed, "module ") {
			fields := strings.Fields(trimmed)
			if len(fields) >= 2 {
				return strings.Trim(fields[1], "\"`")
			}
		}
	}
	return ""
}

func inferRepoPrefixFromModulePath(modPath string) string {
	if strings.HasSuffix(modPath, "/mvc") {
		return strings.TrimSuffix(modPath, "/mvc")
	}
	for _, marker := range []string{"/primitives/", "/examples/", "/generated/"} {
		if idx := strings.Index(modPath, marker); idx > 0 {
			return modPath[:idx]
		}
	}
	return ""
}

func detectRepoModulePrefix(dir string) string {
	if modPath := readGoModModulePath(filepath.Join(dir, "go.mod")); modPath != "" {
		if pref := inferRepoPrefixFromModulePath(modPath); pref != "" {
			return pref
		}
	}
	if root, err := resolveRepoRoot(dir); err == nil {
		if modPath := readGoModModulePath(filepath.Join(root, "mvc", "go.mod")); modPath != "" {
			if pref := inferRepoPrefixFromModulePath(modPath); pref != "" {
				return pref
			}
		}
	}
	return defaultModulePrefix
}

func auditModuleDeps(modDir string, allowFirstPartyPrimitives bool) error {
	goModPath := filepath.Join(modDir, "go.mod")
	declaredMod := readGoModModulePath(goModPath)
	repoPrefix := detectRepoModulePrefix(modDir)

	baseEnv := append(os.Environ(), "CGO_ENABLED=0", "GOWORK=off", "GOPROXY=off", "GOSUMDB=off", "GOTOOLCHAIN=local", "GOMAXPROCS=2")
	cmd := exec.Command("go", "list", "-mod=readonly", "-deps", "-test", "-json", "./...")
	cmd.Dir = modDir
	cmd.Env = baseEnv
	out, err := cmd.CombinedOutput()

	if err != nil {
		return fmt.Errorf("go list failed: %v (%s)", err, strings.TrimSpace(string(out)))
	}

	dec := json.NewDecoder(bytes.NewReader(out))
	for {
		var pkg goListPkg
		if err := dec.Decode(&pkg); err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return err
		}
		if pkg.Standard {
			continue
		}
		if strings.HasPrefix(pkg.ImportPath, "golang.org/x/") {
			return fmt.Errorf("forbidden golang.org/x dependency: %s", pkg.ImportPath)
		}
		if !strings.HasPrefix(pkg.ImportPath, repoPrefix+"/") {
			return fmt.Errorf("forbidden third-party package: %s", pkg.ImportPath)
		}
		if !allowFirstPartyPrimitives {
			// Inside a standalone primitive, only its own declared module path (and subpackages) is allowed
			basePath := strings.Split(pkg.ImportPath, " ")[0]
			basePath = strings.TrimSuffix(basePath, ".test")
			basePath = strings.TrimSuffix(basePath, "_test")
			if declaredMod != "" {
				if basePath != declaredMod && !strings.HasPrefix(basePath, declaredMod+"/") {
					return fmt.Errorf("inter-primitive dependency prohibited: %s imported %s", declaredMod, basePath)
				}
			}
		}
	}
	return nil
}

type scaffoldBuildOptions struct {
	RawgoRoot          string
	ModulePrefix       string
	MVCVersion         string
	StripLocalReplaces bool
	Packs              []string
}

var supportedCorePackPrimitives = map[string][]string{
	"admin":         {"admin", "sqlite", "search", "editor", "image", "storage", "crdt", "raft", "wasm", "wasi", "ai", "mcp", "vector", "i18n"},
	"ai":            {"ai", "mcp", "vector", "search"},
	"booking":       {"booking", "payment", "ledger", "pdf", "scheduler", "queue", "mail", "notify", "push", "webrtc", "hungarian", "galeshapley", "graphql", "search", "mcp"},
	"commerce":      {"payment", "pdf", "i18n", "feature"},
	"data":          {"sql", "sqlite", "rawmongo", "bson"},
	"observability": {"telemetry", "monitor", "waf"},
	"ops":           {"deploy", "pm", "vault", "acme"},
	"protocol":      {"rpc", "graphql", "ws", "quic", "proxy"},
}

func cmdScaffold(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("scaffold", flag.ContinueOnError)
	fs.SetOutput(stderr)
	targetDir := fs.String("dir", "", "Target directory for generated application")
	appName := fs.String("name", "starter", "Application name")
	profile := fs.String("profile", "stdlib", "Starter profile: stdlib (default), core (20-primitive Core Kernel), or mvc (full MVC)")
	rawgoRoot := fs.String("rawgo-root", "", "Optional RawGo repo root for local replace directives in core/mvc profiles")
	modulePrefix := fs.String("module-prefix", defaultModulePrefix, "Module namespace prefix for generated imports and requires")
	mvcVersion := fs.String("mvc-version", "v1.15.0", "Target rawgo mvc module version in generated go.mod")
	stripReplaces := fs.Bool("strip-local-replaces", false, "Omit local replace directives in generated go.mod (post-tag published mode)")
	packsFlag := fs.String("packs", "", "Optional comma-separated domain packs for --profile core (admin,ai,commerce,data,observability,ops,protocol)")
	force := fs.Bool("force", false, "Allow overwriting existing scaffold files")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if strings.TrimSpace(*targetDir) == "" {
		fmt.Fprintln(stderr, "scaffold error: --dir is required")
		return 2
	}
	cleanName := strings.TrimSpace(*appName)
	if cleanName == "" || strings.ContainsAny(cleanName, " \t/\\") {
		fmt.Fprintln(stderr, "scaffold error: --name must be a valid single-word identifier")
		return 2
	}
	prof := strings.ToLower(strings.TrimSpace(*profile))
	if prof == "" {
		prof = "stdlib"
	}
	if prof != "stdlib" && prof != "core" && prof != "mvc" {
		fmt.Fprintf(stderr, "scaffold error: unsupported --profile %q (expected stdlib, core, or mvc)\n", *profile)
		return 2
	}

	var packs []string
	if strings.TrimSpace(*packsFlag) != "" {
		if prof != "core" {
			fmt.Fprintln(stderr, "scaffold error: --packs is only supported with --profile core")
			return 2
		}
		seen := make(map[string]bool)
		for _, rawP := range strings.Split(*packsFlag, ",") {
			p := strings.ToLower(strings.TrimSpace(rawP))
			if p == "" {
				continue
			}
			if _, ok := supportedCorePackPrimitives[p]; !ok {
				fmt.Fprintf(stderr, "scaffold error: unknown domain pack %q (expected admin, ai, commerce, data, observability, ops, or protocol)\n", p)
				return 2
			}
			if !seen[p] {
				seen[p] = true
				packs = append(packs, p)
			}
		}
	}

	absTarget, err := filepath.Abs(*targetDir)
	if err != nil {
		fmt.Fprintf(stderr, "scaffold error: %v\n", err)
		return 1
	}
	if err := os.MkdirAll(absTarget, 0o755); err != nil {
		fmt.Fprintf(stderr, "scaffold error: mkdir %s: %v\n", absTarget, err)
		return 1
	}

	goMod, mainGo, mainTestGo := buildScaffoldFilesWithOptions(cleanName, prof, scaffoldBuildOptions{
		RawgoRoot:          *rawgoRoot,
		ModulePrefix:       strings.Trim(strings.TrimSpace(*modulePrefix), "/"),
		MVCVersion:         strings.TrimSpace(*mvcVersion),
		StripLocalReplaces: *stripReplaces,
		Packs:              packs,
	})

	files := map[string]string{
		"go.mod":       goMod,
		"main.go":      mainGo,
		"main_test.go": mainTestGo,
	}
	if !*force {
		for _, name := range []string{"go.mod", "main.go", "main_test.go"} {
			dst := filepath.Join(absTarget, name)
			if _, err := os.Stat(dst); err == nil {
				fmt.Fprintf(stderr, "scaffold error: file %s already exists (use --force to overwrite)\n", dst)
				return 1
			}
		}
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(absTarget, name), []byte(content), 0o644); err != nil {
			fmt.Fprintf(stderr, "scaffold error writing %s: %v\n", name, err)
			return 1
		}
	}

	fmt.Fprintf(stdout, "Generated RawGo starter application %q (profile=%s) in %s\n", cleanName, prof, absTarget)
	return 0
}

func buildScaffoldFiles(cleanName, profile, rawgoRootFlag string) (string, string, string) {
	return buildScaffoldFilesWithOptions(cleanName, profile, scaffoldBuildOptions{
		RawgoRoot:    rawgoRootFlag,
		ModulePrefix: defaultModulePrefix,
		MVCVersion:   "v1.15.0",
	})
}

func buildScaffoldFilesWithOptions(cleanName, profile string, opts scaffoldBuildOptions) (string, string, string) {
	modPrefix := strings.Trim(strings.TrimSpace(opts.ModulePrefix), "/")
	if modPrefix == "" {
		modPrefix = defaultModulePrefix
	}
	mvcVer := strings.TrimSpace(opts.MVCVersion)
	if mvcVer == "" {
		mvcVer = "v1.15.0"
	}

	if profile == "stdlib" {
		goMod := fmt.Sprintf("module %s/generated/%s\n\ngo 1.27\n", modPrefix, cleanName)
		mainGo := fmt.Sprintf(`package main

import (
	"fmt"
	"html/template"
	"net/http"
	"os"
)

func NewHandler() http.Handler {
	mux := http.NewServeMux()
	tmpl := template.Must(template.New("index").Parse("<!DOCTYPE html><html lang=\"en\"><head><meta charset=\"utf-8\"><title>{{.Name}}</title></head><body><h1>{{.Name}}</h1><p>Zero-dependency RawGo starter application ready.</p></body></html>"))
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		_ = tmpl.Execute(w, map[string]string{"Name": %q})
	})
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_, _ = fmt.Fprint(w, "{\"status\":\"ok\"}")
	})
	return mux
}

func main() {
	addr := os.Getenv("HTTP_ADDR")
	if addr == "" {
		addr = "127.0.0.1:8080"
	}
	_ = http.ListenAndServe(addr, NewHandler())
}
`, cleanName)
		mainTestGo := fmt.Sprintf(`package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestGeneratedStarterApp(t *testing.T) {
	h := NewHandler()

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), %q) {
		t.Fatalf("GET / status=%%d body=%%s", rec.Code, rec.Body.String())
	}

	hRec := httptest.NewRecorder()
	h.ServeHTTP(hRec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if hRec.Code != http.StatusOK || !strings.Contains(hRec.Body.String(), "\"status\":\"ok\"") {
		t.Fatalf("GET /healthz status=%%d body=%%s", hRec.Code, hRec.Body.String())
	}
}
`, cleanName)
		return goMod, mainGo, mainTestGo
	}

	repoRoot := strings.TrimSpace(opts.RawgoRoot)
	if !opts.StripLocalReplaces {
		if repoRoot == "" {
			if detected, err := resolveRepoRoot("."); err == nil {
				repoRoot = detected
			}
		} else if absR, err := filepath.Abs(repoRoot); err == nil {
			repoRoot = absR
		}
	}

	versionByPrim := make(map[string]string)
	for _, p := range mvc.IntegratedPrimitives() {
		versionByPrim[p.Name] = p.Version
	}
	modLookupRoot := strings.TrimSpace(opts.RawgoRoot)
	if modLookupRoot == "" {
		modLookupRoot = repoRoot
	}
	if modLookupRoot != "" {
		for k, v := range parseGoModPrimitiveVersions(filepath.Join(modLookupRoot, "mvc", "go.mod")) {
			versionByPrim[k] = v
		}
	}

	var modBuf strings.Builder
	fmt.Fprintf(&modBuf, "module %s/generated/%s\n\ngo 1.27\n\nrequire (\n\t%s/mvc %s\n", modPrefix, cleanName, modPrefix, mvcVer)
	if profile == "core" {
		reqSeen := make(map[string]bool)
		for _, p := range core.CorePrimitives() {
			reqSeen[p.Name] = true
			ver := versionByPrim[p.Name]
			if ver == "" {
				ver = p.Version
			}
			fmt.Fprintf(&modBuf, "\t%s/primitives/%s %s\n", modPrefix, p.Name, ver)
		}
		for _, pk := range opts.Packs {
			for _, primName := range supportedCorePackPrimitives[pk] {
				if reqSeen[primName] {
					continue
				}
				reqSeen[primName] = true
				ver := versionByPrim[primName]
				if ver == "" {
					ver = "v0.1.0"
				}
				fmt.Fprintf(&modBuf, "\t%s/primitives/%s %s\n", modPrefix, primName, ver)
			}
		}
	} else {
		cfgVer := versionByPrim["config"]
		if cfgVer == "" {
			cfgVer = "v0.1.0"
		}
		fmt.Fprintf(&modBuf, "\t%s/primitives/config %s\n", modPrefix, cfgVer)
	}
	modBuf.WriteString(")\n")

	if !opts.StripLocalReplaces && repoRoot != "" {
		modBuf.WriteString("\nreplace (\n")
		fmt.Fprintf(&modBuf, "\t%s/mvc => %s\n", modPrefix, filepath.ToSlash(filepath.Join(repoRoot, "mvc")))
		if profile == "core" && len(opts.Packs) == 0 {
			for _, p := range core.CorePrimitives() {
				fmt.Fprintf(&modBuf, "\t%s/primitives/%s => %s\n", modPrefix, p.Name, filepath.ToSlash(filepath.Join(repoRoot, "primitives", p.Name)))
			}
			fmt.Fprintf(&modBuf, "\t%s/primitives/booking => %s\n", modPrefix, filepath.ToSlash(filepath.Join(repoRoot, "primitives", "booking")))
		} else {
			for _, p := range mvc.IntegratedPrimitives() {
				fmt.Fprintf(&modBuf, "\t%s/primitives/%s => %s\n", modPrefix, p.Name, filepath.ToSlash(filepath.Join(repoRoot, "primitives", p.Name)))
			}
			fmt.Fprintf(&modBuf, "\t%s/primitives/booking => %s\n", modPrefix, filepath.ToSlash(filepath.Join(repoRoot, "primitives", "booking")))
		}
		modBuf.WriteString(")\n")
	}

	if profile == "core" {
		var packImports strings.Builder
		var packExprs []string
		hasAdminPack := false
		for _, pk := range opts.Packs {
			alias := pk + "pack"
			fmt.Fprintf(&packImports, "\t%s %q\n", alias, modPrefix+"/mvc/packs/"+pk)
			if pk == "admin" {
				hasAdminPack = true
				packExprs = append(packExprs, alias+`.New(`+alias+`.Options{BrandTitle: `+fmt.Sprintf("%q", cleanName)+`, AllowUnauthenticated: os.Getenv("APP_ENV") != "production"})`)
			} else {
				packExprs = append(packExprs, alias+".New()")
			}
		}
		coreOptsBody := "Config: cfg"
		if len(packExprs) > 0 {
			coreOptsBody = fmt.Sprintf("Config: cfg, Extensions: []core.Extension{%s}", strings.Join(packExprs, ", "))
		}
		homeBody := fmt.Sprintf("<h1>%s (Core Kernel)</h1>", cleanName)
		var adminTestBlock string
		if hasAdminPack {
			homeBody = fmt.Sprintf("<h1>%s (Core Kernel + Admin Studio)</h1><p><a href=\"/admin\">Open Admin &amp; Block Studio</a></p>", cleanName)
			adminTestBlock = `
	aRec := httptest.NewRecorder()
	app.ServeHTTP(aRec, httptest.NewRequest(http.MethodGet, "/_packs/admin/status", nil))
	if aRec.Code != http.StatusOK || !strings.Contains(aRec.Body.String(), "\"pack\":\"admin\"") {
		t.Fatalf("GET /_packs/admin/status status=%d body=%s", aRec.Code, aRec.Body.String())
	}
	uRec := httptest.NewRecorder()
	app.ServeHTTP(uRec, httptest.NewRequest(http.MethodGet, "/admin", nil))
	if uRec.Code != http.StatusOK || !strings.Contains(uRec.Body.String(), "Command Palette") {
		t.Fatalf("GET /admin status=%d body=%s", uRec.Code, uRec.Body.String())
	}
`
		}

		mainGo := fmt.Sprintf(`package main

import (
	"context"
	"net/http"
	"os"

	%q
%s	%q
)

func NewCoreApp(dataDir string) (*core.App, error) {
	cfg := config.New()
	cfg.Set("APP_NAME", %q)
	cfg.Set("APP_SECRET", "generated-core-starter-secret-key-2026")
	cfg.Set("DATA_DIR", dataDir)
	app, err := core.New(core.Options{%s})
	if err != nil {
		return nil, err
	}
	app.Router.Get("/", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(%q))
	}).Name("home")
	return app, nil
}

func main() {
	dataDir := os.Getenv("DATA_DIR")
	if dataDir == "" {
		dataDir = "./tmp/data"
	}
	app, err := NewCoreApp(dataDir)
	if err != nil {
		panic(err)
	}
	ctx := context.Background()
	if err := app.Start(ctx); err != nil {
		panic(err)
	}
	defer app.Shutdown(ctx)
	_ = http.ListenAndServe("127.0.0.1:8080", app.Handler())
}
`, modPrefix+"/mvc/core", packImports.String(), modPrefix+"/primitives/config", cleanName, coreOptsBody, homeBody)

		mainTestGo := fmt.Sprintf(`package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestGeneratedCoreStarterApp(t *testing.T) {
	app, err := NewCoreApp(t.TempDir())
	if err != nil {
		t.Fatalf("NewCoreApp: %%v", err)
	}
	if err := app.Start(context.Background()); err != nil {
		t.Fatalf("Start: %%v", err)
	}
	defer app.Shutdown(context.Background())

	rec := httptest.NewRecorder()
	app.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), %q) {
		t.Fatalf("GET / status=%%d body=%%s", rec.Code, rec.Body.String())
	}

	mRec := httptest.NewRecorder()
	app.ServeHTTP(mRec, httptest.NewRequest(http.MethodGet, "/_core/manifest", nil))
	if mRec.Code != http.StatusOK || !strings.Contains(mRec.Body.String(), "\"core_primitives\":21") {
		t.Fatalf("GET /_core/manifest status=%%d body=%%s", mRec.Code, mRec.Body.String())
	}%s
}
`, cleanName, adminTestBlock)
		return modBuf.String(), mainGo, mainTestGo
	}

	// profile == "mvc"
	mainGo := fmt.Sprintf(`package main

import (
	"context"
	"net/http"
	"os"

	%q
	%q
)

func NewMVCApp(dataDir string) (*mvc.App, error) {
	cfg := config.New()
	cfg.Set("APP_NAME", %q)
	cfg.Set("APP_SECRET", "generated-mvc-starter-secret-key-2026")
	cfg.Set("DATA_DIR", dataDir)
	app, err := mvc.New(mvc.Options{Config: cfg})
	if err != nil {
		return nil, err
	}
	app.Router.Get("/", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte("<h1>" + %q + " (Full MVC)</h1>"))
	}).Name("home")
	return app, nil
}

func main() {
	dataDir := os.Getenv("DATA_DIR")
	if dataDir == "" {
		dataDir = "./tmp/data"
	}
	app, err := NewMVCApp(dataDir)
	if err != nil {
		panic(err)
	}
	ctx := context.Background()
	if err := app.Start(ctx); err != nil {
		panic(err)
	}
	defer app.Shutdown(ctx)
	_ = app.ListenAndServeGraceful(ctx, "127.0.0.1:8080")
}
`, modPrefix+"/mvc", modPrefix+"/primitives/config", cleanName, cleanName)

	mainTestGo := fmt.Sprintf(`package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestGeneratedMVCStarterApp(t *testing.T) {
	app, err := NewMVCApp(t.TempDir())
	if err != nil {
		t.Fatalf("NewMVCApp: %%v", err)
	}
	if err := app.Start(context.Background()); err != nil {
		t.Fatalf("Start: %%v", err)
	}
	defer app.Shutdown(context.Background())

	rec := httptest.NewRecorder()
	app.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), %q) {
		t.Fatalf("GET / status=%%d body=%%s", rec.Code, rec.Body.String())
	}
}
`, cleanName)
	return modBuf.String(), mainGo, mainTestGo
}

func cmdAudit(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("audit", flag.ContinueOnError)
	fs.SetOutput(stderr)
	rootDir := fs.String("root", ".", "Path to RawGo repository root")
	workers := fs.Int("workers", 0, "Bounded parallel workers for module graph + AST audits")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	// 1. Dependency, cross-tag AST, and frontend zero-third-party isolation audit
	var depBuf bytes.Buffer
	verifyArgs := []string{"--root", *rootDir}
	if *workers > 0 {
		verifyArgs = append(verifyArgs, "--workers", fmt.Sprintf("%d", *workers))
	}
	if code := cmdVerifyDeps(verifyArgs, &depBuf, stderr); code != 0 {
		return code
	}

	// 2. Configuration secret redaction audit
	cfg := config.New()
	cfg.Set("APP_SECRET", "audit-super-secret-value-123456")
	cfg.Set("APP_PREVIOUS_SECRET", "audit-old-secret-value-123456")
	cfg.Set("DATA_DIR", "/tmp/rawgo-audit")
	if err := cfg.Validate(mvc.DefaultSchema()...); err != nil {
		fmt.Fprintf(stderr, "audit FAILED: default MVC schema validation error: %v\n", err)
		return 1
	}
	snap := cfg.RedactedSnapshot()
	if snap["APP_SECRET"] != "[REDACTED]" || snap["APP_PREVIOUS_SECRET"] != "[REDACTED]" {
		fmt.Fprintf(stderr, "audit FAILED: sensitive keys not redacted in snapshot: %+v\n", snap)
		return 1
	}

	// 3. Default HTTP security headers audit
	rec := httptest.NewRecorder()
	security.SecurityHeadersMiddleware(security.SecurityHeadersOptions{})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	for _, hdr := range []string{"Content-Security-Policy", "X-Content-Type-Options", "X-Frame-Options", "Referrer-Policy", "Permissions-Policy"} {
		if strings.TrimSpace(rec.Header().Get(hdr)) == "" {
			fmt.Fprintf(stderr, "audit FAILED: missing default security header %s\n", hdr)
			return 1
		}
	}

	// 4. Handoff manifest & SHA256SUMS.txt checksum audit
	absRoot, _ := filepath.Abs(*rootDir)
	handoffChecked, err := verifyAllHandoffChecksums(absRoot)
	if err != nil {
		fmt.Fprintf(stderr, "audit FAILED: %v\n", err)
		return 1
	}

	// 5. Frontend @rawgo/frontend & @rawgo/reactive zero-dependency summary
	frontendChecked, _, feErr := auditFrontendZeroThirdParty(absRoot)
	if feErr != nil {
		fmt.Fprintf(stderr, "audit FAILED: %v\n", feErr)
		return 1
	}
	reactiveStatus := "not present"
	if len(frontendChecked) > 0 {
		reactiveStatus = strings.Join(frontendChecked, ", ")
	}

	fmt.Fprintf(stdout, "audit PASSED: %saudit PASSED: secret redaction verified, 5 HTTP security header defaults verified, %d handoff files verified unmodified, frontend=%s.\n",
		depBuf.String(), handoffChecked, reactiveStatus)
	return 0
}

func cmdBSONInspect(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("bson-inspect", flag.ContinueOnError)
	fs.SetOutput(stderr)
	inPath := fs.String("in", "", "Input .bson or .json/.ejson file path")
	mode := fs.String("mode", "canonical", "Output mode: canonical, relaxed, or bson")
	pretty := fs.Bool("pretty", false, "Pretty-print Extended JSON output")
	strict := fs.Bool("strict", false, "Enforce StrictLimits validation")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if strings.TrimSpace(*inPath) == "" {
		fmt.Fprintln(stderr, "bson-inspect error: --in is required")
		return 2
	}
	rawIn, err := os.ReadFile(*inPath)
	if err != nil {
		fmt.Fprintf(stderr, "bson-inspect error: %v\n", err)
		return 1
	}

	lim := bson.DefaultLimits()
	if *strict {
		lim = bson.StrictLimits()
	}

	trimmed := bytes.TrimSpace(rawIn)
	if *mode == "bson" || (len(trimmed) > 0 && trimmed[0] == '{' && *mode == "bson") {
		rawDoc, err := bson.ParseExtJSONToRawWithLimits(trimmed, true, lim)
		if err != nil {
			fmt.Fprintf(stderr, "bson-inspect FAILED: %v\n", err)
			return 1
		}
		_, _ = stdout.Write(rawDoc)
		return 0
	}

	canonical := *mode != "relaxed"
	dec := bson.NewDecoder(bytes.NewReader(rawIn))
	dec.SetLimits(lim)
	count := 0
	for {
		doc, err := dec.ReadRaw()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			fmt.Fprintf(stderr, "bson-inspect FAILED at document %d: %v\n", count, err)
			return 1
		}
		var out []byte
		if *pretty {
			out, err = doc.ToExtJSONIndent(canonical, "", "  ")
		} else {
			out, err = doc.ToExtJSON(canonical)
		}
		if err != nil {
			fmt.Fprintf(stderr, "bson-inspect FAILED formatting document %d: %v\n", count, err)
			return 1
		}
		fmt.Fprintln(stdout, string(out))
		count++
	}
	return 0
}

func cmdMongoPing(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("mongo-ping", flag.ContinueOnError)
	fs.SetOutput(stderr)
	uri := fs.String("uri", "", "MongoDB connection string (mongodb:// or mongodb+srv://)")
	selfTest := fs.Bool("self-test", false, "Run an ephemeral in-process MiniMongo SCRAM-SHA-256 + Ping + CRUD check")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	ctx := context.Background()
	targetURI := strings.TrimSpace(*uri)
	if *selfTest {
		mini, err := rawmongo.StartMiniMongo()
		if err != nil {
			fmt.Fprintf(stderr, "mongo-ping FAILED starting MiniMongo: %v\n", err)
			return 1
		}
		defer func() { _ = mini.Close() }()
		mini.AddUser("cli_admin", "cli_secret_2026")
		targetURI = "mongodb://cli_admin:cli_secret_2026@" + mini.Addr() + "/cli_test?authMechanism=SCRAM-SHA-256&replicaSet=rs0"
	}
	if targetURI == "" {
		fmt.Fprintln(stderr, "mongo-ping error: --uri <mongodb-uri> or --self-test is required")
		return 2
	}

	client, err := rawmongo.Connect(ctx, targetURI)
	if err != nil {
		fmt.Fprintf(stderr, "mongo-ping FAILED connecting: %v\n", err)
		return 1
	}
	defer func() { _ = client.Close(ctx) }()

	if err := client.Ping(ctx); err != nil {
		fmt.Fprintf(stderr, "mongo-ping FAILED ping: %v\n", err)
		return 1
	}

	topo := client.TopologyDescription()
	fmt.Fprintf(stdout, "mongo-ping OK: uri=%s replica_set=%q servers=%d\n",
		client.RedactedURI(), topo.SetName, len(topo.Servers))
	return 0
}

func cmdHashManifest(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("hash-manifest", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dir := fs.String("dir", ".", "Directory to generate and verify cryptographic manifest for")
	algName := fs.String("alg", "sha256", "Digest algorithm (sha256, sha384, sha512, sha3-256, blake2b-256, blake2b-512)")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	alg, err := hash.ParseAlgorithm(*algName)
	if err != nil {
		fmt.Fprintf(stderr, "hash-manifest FAILED: %v\n", err)
		return 1
	}

	ctx := context.Background()
	manifest, err := hash.GenerateManifest(ctx, *dir, hash.WalkOptions{
		Algorithm:  alg,
		SkipHidden: true,
	})
	if err != nil {
		fmt.Fprintf(stderr, "hash-manifest FAILED generating manifest: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "# TreeDigest: %s (%d files)\n", manifest.TreeDigest.Prefixed(), len(manifest.Entries))
	_, _ = io.WriteString(stdout, manifest.FormatChecksums())
	return 0
}

func cmdJWTInspect(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("jwt-inspect", flag.ContinueOnError)
	fs.SetOutput(stderr)
	tokenFlag := fs.String("token", "", "Compact JWT string to inspect")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	rawTok := strings.TrimSpace(*tokenFlag)
	if rawTok == "" && fs.NArg() > 0 {
		rawTok = strings.TrimSpace(fs.Arg(0))
	}
	if rawTok == "" {
		fmt.Fprintln(stderr, "jwt-inspect error: --token <jwt> is required")
		return 2
	}
	inspected, err := jwt.InspectUnverified[map[string]any](rawTok)
	if err != nil {
		fmt.Fprintf(stderr, "jwt-inspect FAILED: %v\n", err)
		return 1
	}
	out := map[string]any{
		"verified": false,
		"warning":  "UNVERIFIED TOKEN: signature and temporal claims have not been verified",
		"header":   inspected.UnverifiedHeader(),
		"claims":   inspected.UnverifiedClaims(),
	}
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(out)
	return 0
}

func cmdFakeDataset(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("fake-dataset", flag.ContinueOnError)
	fs.SetOutput(stderr)
	seed := fs.Uint64("seed", faker.DefaultSeed, "Deterministic 64-bit PRNG seed")
	locale := fs.String("locale", faker.LocaleEnUS, "Locale catalog code (en_US, en_GB, fr_FR, de_DE, es_ES, ja_JP)")
	format := fs.String("format", "json", "Output format: json, jsonl, or csv")
	count := fs.Int("count", 5, "Record count for jsonl/csv streaming")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	cfg := faker.DefaultConfig()
	cfg.Seed = *seed
	cfg.Locale = *locale
	f := faker.NewWithConfig(cfg)
	ctx := context.Background()

	switch strings.ToLower(strings.TrimSpace(*format)) {
	case "jsonl", "ndjson":
		if err := faker.StreamJSONLines(ctx, stdout, *count, func(seq int) (faker.PersonProfile, error) {
			return f.Fork(uint64(seq)).Person(), nil
		}); err != nil {
			fmt.Fprintf(stderr, "fake-dataset FAILED: %v\n", err)
			return 1
		}
		return 0
	case "csv":
		headers := []string{"id", "full_name", "email", "city", "country_code"}
		if err := faker.StreamCSV(ctx, stdout, headers, *count, func(seq int) ([]string, error) {
			p := f.Fork(uint64(seq)).Person()
			return []string{p.ID, p.FullName, p.Email, p.Address.City, p.Address.CountryCode}, nil
		}); err != nil {
			fmt.Fprintf(stderr, "fake-dataset FAILED: %v\n", err)
			return 1
		}
		return 0
	default:
		ds, err := faker.BuildRelationalDataset(ctx, f, faker.DefaultDatasetSpec())
		if err != nil {
			fmt.Fprintf(stderr, "fake-dataset FAILED: %v\n", err)
			return 1
		}
		if err := ds.VerifyIntegrity(); err != nil {
			fmt.Fprintf(stderr, "fake-dataset integrity FAILED: %v\n", err)
			return 1
		}
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(ds)
		return 0
	}
}

func cmdJournalInspect(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("journal-inspect", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dir := fs.String("dir", "", "Path to rawgo-journal directory")
	action := fs.String("action", "verify", "Operation: verify, repair-tail, or truncate-after")
	targetSeq := fs.Uint64("target-seq", 0, "Target sequence number for destructive truncate-after")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if strings.TrimSpace(*dir) == "" {
		fmt.Fprintln(stderr, "journal-inspect error: --dir <path> is required")
		return 2
	}

	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")

	switch strings.ToLower(strings.TrimSpace(*action)) {
	case "verify", "":
		rep, err := journal.Verify(*dir)
		_ = enc.Encode(rep)
		if err != nil {
			fmt.Fprintf(stderr, "journal-inspect verify FAILED: %v\n", err)
			return 1
		}
		return 0
	case "repair-tail":
		rep, err := journal.RepairUncommittedTail(*dir)
		if err != nil {
			fmt.Fprintf(stderr, "journal-inspect repair-tail FAILED: %v\n", err)
			return 1
		}
		_ = enc.Encode(rep)
		return 0
	case "truncate-after":
		rep, err := journal.TruncateAfter(*dir, *targetSeq)
		if err != nil {
			fmt.Fprintf(stderr, "journal-inspect truncate-after FAILED: %v\n", err)
			return 1
		}
		_ = enc.Encode(rep)
		return 0
	default:
		fmt.Fprintf(stderr, "journal-inspect error: unknown --action %q\n", *action)
		return 2
	}
}

func cmdScheduleInspect(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("schedule-inspect", flag.ContinueOnError)
	fs.SetOutput(stderr)
	expr := fs.String("expr", "", "Cron expression to validate and preview")
	tz := fs.String("tz", "UTC", "IANA time zone or fixed offset for evaluation")
	count := fs.Int("count", 5, "Number of upcoming occurrences to preview")
	dir := fs.String("dir", "", "Optional durable rawgo-scheduler directory to inspect")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")

	if strings.TrimSpace(*dir) != "" {
		rep, err := scheduler.InspectPersistedDirectory(*dir)
		if err != nil {
			fmt.Fprintf(stderr, "schedule-inspect FAILED: %v\n", err)
			return 1
		}
		_ = enc.Encode(rep)
		return 0
	}

	if strings.TrimSpace(*expr) == "" {
		fmt.Fprintln(stderr, "schedule-inspect error: --expr <cron> or --dir <path> is required")
		return 2
	}
	loc, err := scheduler.ResolveLocation(*tz)
	if err != nil {
		fmt.Fprintf(stderr, "schedule-inspect FAILED resolving time zone: %v\n", err)
		return 1
	}
	cs, err := scheduler.ParseCronWithOptions(*expr, scheduler.CronOptions{Location: loc})
	if err != nil {
		fmt.Fprintf(stderr, "schedule-inspect FAILED parsing cron: %v\n", err)
		return 1
	}
	preview := cs.Preview(time.Now().UTC(), *count)
	formatted := make([]string, len(preview))
	for i, t := range preview {
		formatted[i] = t.Format(time.RFC3339)
	}
	_ = enc.Encode(map[string]any{
		"expression": cs.String(),
		"time_zone":  loc.String(),
		"upcoming":   formatted,
	})
	return 0
}

func cmdReconcileInspect(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("reconcile-inspect", flag.ContinueOnError)
	fs.SetOutput(stderr)
	ledgerPath := fs.String("ledger", "", "Path to durable rawgo-reconcile FileEffectLedger (.ndjson)")
	selfTest := fs.Bool("self-test", false, "Run an in-process reconciliation convergence self-test")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")

	if strings.TrimSpace(*ledgerPath) != "" {
		ledger, err := reconcile.OpenFileEffectLedger(reconcile.FileEffectLedgerOptions{
			Path: *ledgerPath,
		})
		if err != nil {
			fmt.Fprintf(stderr, "reconcile-inspect FAILED opening ledger: %v\n", err)
			return 1
		}
		defer func() { _ = ledger.Close() }()
		uncertain, err := ledger.Recover(context.Background())
		if err != nil {
			fmt.Fprintf(stderr, "reconcile-inspect FAILED recovering ledger: %v\n", err)
			return 1
		}
		_ = enc.Encode(map[string]any{
			"ledger_path":       *ledgerPath,
			"uncertain_count":   len(uncertain),
			"uncertain_records": uncertain,
		})
		return 0
	}

	if !*selfTest {
		fmt.Fprintln(stderr, "reconcile-inspect error: --ledger <path> or --self-test is required")
		return 2
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	key := reconcile.NewKey("default", "SelfTestResource", "probe")
	cfg := reconcile.DefaultConfig(func(_ context.Context, attempt *reconcile.Attempt) (reconcile.Result, error) {
		return reconcile.Converged("rev-1",
			reconcile.WithDesiredRevision(attempt.KnownDesiredRevision),
			reconcile.WithResultIncarnation(attempt.KnownIncarnation),
			reconcile.WithNote("reconcile-inspect self-test converged"),
		), nil
	})
	eng, err := reconcile.NewEngine(cfg)
	if err != nil {
		fmt.Fprintf(stderr, "reconcile-inspect FAILED creating engine: %v\n", err)
		return 1
	}
	if err := eng.Start(ctx); err != nil {
		fmt.Fprintf(stderr, "reconcile-inspect FAILED starting engine: %v\n", err)
		return 1
	}
	sum, err := eng.ReconcileSync(ctx, key,
		reconcile.WithTriggerDesiredRevision("rev-1"),
		reconcile.WithTriggerIncarnation("inc-1"),
	)
	shRep, shErr := eng.Shutdown(ctx)
	if err != nil || shErr != nil {
		fmt.Fprintf(stderr, "reconcile-inspect FAILED self-test: syncErr=%v shutdownErr=%v\n", err, shErr)
		return 1
	}
	_ = enc.Encode(map[string]any{
		"self_test": "PASS",
		"summary":   sum,
		"shutdown":  shRep,
	})
	return 0
}

func cmdPWAInspect(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("pwa-inspect", flag.ContinueOnError)
	fs.SetOutput(stderr)
	manifestPath := fs.String("manifest", "", "Path to a Web App Manifest JSON file to validate and audit")
	selfTest := fs.Bool("self-test", false, "Run an in-process rawgo-pwa verification self-test")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")

	if strings.TrimSpace(*manifestPath) != "" {
		raw, err := os.ReadFile(*manifestPath)
		if err != nil {
			fmt.Fprintf(stderr, "pwa-inspect FAILED reading manifest: %v\n", err)
			return 1
		}
		var m pwa.Manifest
		if err := json.Unmarshal(raw, &m); err != nil {
			fmt.Fprintf(stderr, "pwa-inspect FAILED decoding manifest JSON: %v\n", err)
			return 1
		}
		valErr := pwa.ValidateManifest(m)
		audit := pwa.AuditInstallability(m)
		_ = enc.Encode(map[string]any{
			"manifest_path":  *manifestPath,
			"valid":          valErr == nil,
			"installability": audit,
		})
		if valErr != nil {
			fmt.Fprintf(stderr, "pwa-inspect manifest validation FAILED: %v\n", valErr)
			return 1
		}
		return 0
	}

	if !*selfTest {
		fmt.Fprintln(stderr, "pwa-inspect error: --manifest <path> or --self-test is required")
		return 2
	}

	eng, err := pwa.NewEngine(pwa.Config{
		Namespace:  "rawgo-cli-probe",
		AppVersion: "v0.1.0",
		Manifest: pwa.Manifest{
			Name:      "RawGo PWA Probe",
			ShortName: "PWAProbe",
		},
		ServiceWorker: pwa.ServiceWorkerConfig{
			Enabled:          true,
			ActivationPolicy: pwa.ActivationPrompt,
		},
		Outbox: pwa.OutboxConfig{
			Enabled: true,
			Operations: []pwa.OutboxOperationSpec{
				{Name: "probe.write", Method: http.MethodPost, PathPrefix: "/api/probe"},
			},
		},
		Push: pwa.PushConfig{
			Enabled:      true,
			VAPIDSubject: "mailto:probe@rawgo.local",
		},
	})
	if err != nil {
		fmt.Fprintf(stderr, "pwa-inspect FAILED creating engine: %v\n", err)
		return 1
	}
	defer func() { _ = eng.Shutdown(context.Background()) }()

	m := eng.Manifest()
	_ = enc.Encode(map[string]any{
		"self_test":      "PASS",
		"build_hash":     eng.BuildHash(),
		"installability": pwa.AuditInstallability(m),
		"stats":          eng.Stats(),
	})
	return 0
}

func cmdTestInspect(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("test-inspect", flag.ContinueOnError)
	fs.SetOutput(stderr)
	streamPath := fs.String("stream", "", "Path to a go test -json NDJSON file to parse and audit")
	selfTest := fs.Bool("self-test", false, "Run an in-process rawgo-test verification self-test")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")

	if strings.TrimSpace(*streamPath) != "" {
		f, err := os.Open(*streamPath)
		if err != nil {
			fmt.Fprintf(stderr, "test-inspect FAILED opening stream: %v\n", err)
			return 1
		}
		defer f.Close()
		rep, err := rawtest.ParseTestJSONStream(f, rawtest.ReportParseOptions{
			ProcessExitCode: 0,
		})
		if err != nil {
			fmt.Fprintf(stderr, "test-inspect FAILED parsing stream: %v\n", err)
			return 1
		}
		_ = enc.Encode(rep)
		if !rep.OverallPassed {
			return 1
		}
		return 0
	}

	if !*selfTest {
		fmt.Fprintln(stderr, "test-inspect error: --stream <path> or --self-test is required")
		return 2
	}

	okEq, _ := rawtest.DeepCompare([]int(nil), []int{}, rawtest.WithEquateEmpty())
	diff := rawtest.DiffStrings("line A\nline B", "line A\nline C", 1024)
	stream := strings.Join([]string{
		`{"Action":"start","Package":"github.com/ericsonweah/rawgo/primitives/test"}`,
		`{"Action":"run","Package":"github.com/ericsonweah/rawgo/primitives/test","Test":"TestProbe"}`,
		`{"Action":"pass","Package":"github.com/ericsonweah/rawgo/primitives/test","Test":"TestProbe","Elapsed":0.001}`,
		`{"Action":"pass","Package":"github.com/ericsonweah/rawgo/primitives/test","Elapsed":0.002}`,
	}, "\n")
	rep, err := rawtest.ParseTestJSONStream(strings.NewReader(stream), rawtest.ReportParseOptions{ProcessExitCode: 0})
	if err != nil || !rep.OverallPassed || !okEq || !strings.Contains(diff, "+ line C") {
		fmt.Fprintf(stderr, "test-inspect self-test FAILED\n")
		return 1
	}
	_ = enc.Encode(map[string]any{
		"self_test":    "PASS",
		"equate_empty": okEq,
		"report":       rep,
	})
	return 0
}

func cmdConcurrencyInspect(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("concurrency-inspect", flag.ContinueOnError)
	fs.SetOutput(stderr)
	selfTest := fs.Bool("self-test", false, "Run an in-process rawgo-concurrency verification self-test")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if !*selfTest {
		fmt.Fprintln(stderr, "concurrency-inspect error: --self-test is required")
		return 2
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	budget, err := concurrency.NewBudget(concurrency.BudgetConfig{
		Name:       "cli-probe-budget",
		Capacity:   16,
		MaxWaiters: 32,
	})
	if err != nil {
		fmt.Fprintf(stderr, "concurrency-inspect FAILED creating budget: %v\n", err)
		return 1
	}
	defer budget.Close()

	exec, err := concurrency.NewExecutor(concurrency.ExecutorConfig{
		Name:          "cli-probe-executor",
		MaxWorkers:    4,
		QueueCapacity: 16,
		MaxWaiters:    32,
		Budget:        budget,
		NestedPolicy:  concurrency.NestedPolicyInlineOnSaturation,
	})
	if err != nil {
		fmt.Fprintf(stderr, "concurrency-inspect FAILED creating executor: %v\n", err)
		return 1
	}

	rg, err := concurrency.NewResultGroup[int](ctx, concurrency.ResultGroupConfig[int]{
		GroupConfig: concurrency.GroupConfig{
			Name:     "cli-probe-group",
			Mode:     concurrency.CancelOnError,
			Executor: exec,
		},
		MaxRetainedResults: 16,
	})
	if err != nil {
		fmt.Fprintf(stderr, "concurrency-inspect FAILED creating group: %v\n", err)
		return 1
	}
	for _, n := range []int{1, 2, 3, 4} {
		v := n
		if err := rg.Submit(ctx, func(_ context.Context) (int, error) {
			return v * v, nil
		}); err != nil {
			fmt.Fprintf(stderr, "concurrency-inspect FAILED submitting group task: %v\n", err)
			return 1
		}
	}
	squares, _, err := rg.Wait(ctx)
	if err != nil {
		fmt.Fprintf(stderr, "concurrency-inspect FAILED waiting group: %v\n", err)
		return 1
	}

	src := concurrency.SourceFromSlice(ctx, []int{10, 20, 30}, 4)
	out, handle, err := concurrency.Pipe(ctx, src, concurrency.StageConfig{
		Name:             "cli-probe-stage",
		Workers:          2,
		OutputBuffer:     4,
		Order:            concurrency.OrderPreserveInput,
		MaxReorderBuffer: 8,
		Budget:           budget,
		ItemWeight:       1,
	}, func(_ context.Context, item int) (int, error) {
		return item + 5, nil
	})
	if err != nil {
		fmt.Fprintf(stderr, "concurrency-inspect FAILED creating pipeline: %v\n", err)
		return 1
	}
	pipeRes, err := concurrency.CollectStream(ctx, out, 16, handle)
	if err != nil {
		fmt.Fprintf(stderr, "concurrency-inspect FAILED collecting pipeline: %v\n", err)
		return 1
	}

	shRep, shErr := exec.Shutdown(ctx)
	if shErr != nil {
		fmt.Fprintf(stderr, "concurrency-inspect FAILED executor shutdown: %v\n", shErr)
		return 1
	}

	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(map[string]any{
		"self_test":       "PASS",
		"group_squares":   squares,
		"pipeline_output": pipeRes,
		"executor_stats":  exec.Stats(),
		"budget_stats":    budget.Stats(),
		"shutdown":        shRep,
	})
	return 0
}

func cmdResilienceInspect(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("resilience-inspect", flag.ContinueOnError)
	fs.SetOutput(stderr)
	selfTest := fs.Bool("self-test", false, "Run an in-process rawgo-resilience verification self-test")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if !*selfTest {
		fmt.Fprintln(stderr, "resilience-inspect error: --self-test is required")
		return 2
	}

	clk := resilience.NewFakeClock(time.Date(2026, 11, 6, 12, 0, 0, 0, time.UTC))
	clk.SetAutoAdvance(true)

	rCfg := resilience.DefaultRetryConfig("cli-probe-retry")
	rCfg.MaxAttempts = 3
	rCfg.BaseDelay = 10 * time.Millisecond
	rCfg.Jitter = resilience.JitterNone
	rCfg.Clock = clk
	retryer, err := resilience.NewRetryer(rCfg)
	if err != nil {
		fmt.Fprintf(stderr, "resilience-inspect FAILED creating retryer: %v\n", err)
		return 1
	}

	// 1. Verify uncertain outcome refuses automatic replay
	uncertainAttempts := 0
	uncertainErr := retryer.Execute(context.Background(), func(attemptCtx context.Context) error {
		uncertainAttempts++
		resilience.RecordAttemptDispatched(attemptCtx, "reconcile probe_01")
		return io.ErrUnexpectedEOF
	})
	if uncertainAttempts != 1 || !errors.Is(uncertainErr, resilience.ErrUncertainOutcome) || !errors.Is(uncertainErr, resilience.ErrUnsafeReplay) {
		fmt.Fprintf(stderr, "resilience-inspect FAILED uncertain outcome check: attempts=%d err=%v\n", uncertainAttempts, uncertainErr)
		return 1
	}

	// 2. Verify composed Pipeline (Retryer -> CircuitBreaker -> RateLimiter -> Bulkhead)
	cbCfg := resilience.DefaultCircuitBreakerConfig("cli-probe-cb")
	cbCfg.ConsecutiveFailureThreshold = 3
	cbCfg.Clock = clk
	cb, err := resilience.NewCircuitBreaker(cbCfg)
	if err != nil {
		fmt.Fprintf(stderr, "resilience-inspect FAILED creating circuit breaker: %v\n", err)
		return 1
	}

	bhCfg := resilience.DefaultBulkheadConfig("cli-probe-bh")
	bhCfg.MaxConcurrent = 4
	bhCfg.Clock = clk
	bh, err := resilience.NewBulkhead(bhCfg)
	if err != nil {
		fmt.Fprintf(stderr, "resilience-inspect FAILED creating bulkhead: %v\n", err)
		return 1
	}

	rlCfg := resilience.DefaultRateLimiterConfig("cli-probe-rl")
	rlCfg.Rate = 100
	rlCfg.Burst = 10
	rlCfg.Clock = clk
	rl, err := resilience.NewRateLimiter(rlCfg)
	if err != nil {
		fmt.Fprintf(stderr, "resilience-inspect FAILED creating rate limiter: %v\n", err)
		return 1
	}

	pipe, err := resilience.NewPipeline(resilience.PipelineConfig{
		Name:           "cli-probe-pipeline",
		Order:          resilience.OrderStandard,
		Retryer:        retryer,
		CircuitBreaker: cb,
		RateLimiter:    rl,
		Bulkhead:       bh,
		Clock:          clk,
	})
	if err != nil {
		fmt.Fprintf(stderr, "resilience-inspect FAILED creating pipeline: %v\n", err)
		return 1
	}

	calls := 0
	val, err := resilience.ExecutePipelineValue(pipe, context.Background(), func(_ context.Context) (string, error) {
		calls++
		if calls == 1 {
			return "", resilience.MarkRetryable(errors.New("transient pre-dispatch error"), resilience.EffectNotStarted)
		}
		return "recovered-ok", nil
	}, resilience.WithReplayMode(resilience.ReplayIdempotent))
	if err != nil || val != "recovered-ok" || calls != 2 {
		fmt.Fprintf(stderr, "resilience-inspect FAILED pipeline execution: val=%q calls=%d err=%v\n", val, calls, err)
		return 1
	}

	if shErr := pipe.Shutdown(context.Background()); shErr != nil {
		fmt.Fprintf(stderr, "resilience-inspect FAILED pipeline shutdown: %v\n", shErr)
		return 1
	}

	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(map[string]any{
		"self_test":                "PASS",
		"uncertain_replay_refused": true,
		"uncertain_attempts":       uncertainAttempts,
		"pipeline_recovered_value": val,
		"pipeline_attempts":        calls,
		"pipeline_snapshot":        pipe.Snapshot(),
	})
	return 0
}

func toSlugIdentifier(raw string) string {
	trimmed := strings.TrimSpace(raw)
	runes := []rune(trimmed)
	var b strings.Builder
	lastUnderscore := false
	for i, r := range runes {
		isUpper := r >= 'A' && r <= 'Z'
		isLower := r >= 'a' && r <= 'z'
		isDigit := r >= '0' && r <= '9'
		if isUpper {
			if i > 0 && !lastUnderscore {
				prev := runes[i-1]
				prevLowerOrDigit := (prev >= 'a' && prev <= 'z') || (prev >= '0' && prev <= '9')
				nextLower := i+1 < len(runes) && (runes[i+1] >= 'a' && runes[i+1] <= 'z')
				if prevLowerOrDigit || (prev >= 'A' && prev <= 'Z' && nextLower) {
					b.WriteByte('_')
				}
			}
			b.WriteRune(r + ('a' - 'A'))
			lastUnderscore = false
		} else if isLower || isDigit {
			b.WriteRune(r)
			lastUnderscore = false
		} else if !lastUnderscore && b.Len() > 0 {
			b.WriteByte('_')
			lastUnderscore = true
		}
	}
	return strings.Trim(b.String(), "_")
}

func toPascalIdentifier(raw string) string {
	slug := toSlugIdentifier(raw)
	parts := strings.Split(slug, "_")
	var b strings.Builder
	for _, p := range parts {
		if p == "" {
			continue
		}
		b.WriteString(strings.ToUpper(p[:1]))
		if len(p) > 1 {
			b.WriteString(p[1:])
		}
	}
	if b.Len() == 0 {
		return "UniversalItem"
	}
	out := b.String()
	if out[0] >= '0' && out[0] <= '9' {
		return "View" + out
	}
	return out
}

func cmdMakeUniversalView(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("make:universal-view", flag.ContinueOnError)
	fs.SetOutput(stderr)
	targetDir := fs.String("dir", "", "Target directory for generated Universal View files")
	viewName := fs.String("name", "", "Logical Universal View name (e.g. studio.workspace or orders.summary)")
	viewID := fs.String("id", "", "Optional DOM root ID (defaults to slugified --name)")
	pkgName := fs.String("package", "main", "Go package name for generated builder file")
	force := fs.Bool("force", false, "Allow overwriting existing generated files")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if strings.TrimSpace(*targetDir) == "" || strings.TrimSpace(*viewName) == "" {
		fmt.Fprintln(stderr, "make:universal-view error: --dir <path> and --name <view.name> are required")
		return 2
	}

	cleanViewName := strings.TrimSpace(*viewName)
	slug := toSlugIdentifier(cleanViewName)
	if slug == "" {
		fmt.Fprintln(stderr, "make:universal-view error: --name must contain alphanumeric characters")
		return 2
	}
	pascal := toPascalIdentifier(cleanViewName)
	rootID := strings.TrimSpace(*viewID)
	if rootID == "" {
		rootID = "uv-" + strings.ReplaceAll(slug, "_", "-")
	}
	cleanPkg := strings.TrimSpace(*pkgName)
	if cleanPkg == "" {
		cleanPkg = "main"
	}

	absDir, err := filepath.Abs(*targetDir)
	if err != nil {
		fmt.Fprintf(stderr, "make:universal-view error: %v\n", err)
		return 1
	}
	if err := os.MkdirAll(absDir, 0o755); err != nil {
		fmt.Fprintf(stderr, "make:universal-view error creating directory: %v\n", err)
		return 1
	}

	goFile := slug + "_universal_view.go"
	tmplFile := slug + ".rawgo.html"
	jsFile := slug + ".companion.js"

	if !*force {
		for _, f := range []string{goFile, tmplFile, jsFile} {
			dst := filepath.Join(absDir, f)
			if _, err := os.Stat(dst); err == nil {
				fmt.Fprintf(stderr, "make:universal-view error: file %s already exists (use --force to overwrite)\n", dst)
				return 1
			}
		}
	}

	tmplContent := fmt.Sprintf(`<section id="%s" data-rawgo-view-root="%s" data-rv-view="%s">
  <header>
    <h2><!--rv:t:1-->{{.Title}}<!--/rv:t:1--></h2>
  </header>
  <div data-rv-slot="body">
    <p><!--rv:t:2-->{{.Summary}}<!--/rv:t:2--></p>
  </div>
</section>
`, rootID, rootID, cleanViewName)

	goContent := fmt.Sprintf(`package %s

import (
	"github.com/ericsonweah/rawgo/primitives/view"
)

// Build%sUniversalView constructs a verified UniversalViewBundle for %q
// with SHA-256 integrity metadata for UniversalViewRuntime.js.
func Build%sUniversalView(publicState map[string]any, cspNonce string) (*view.UniversalViewBundle, error) {
	desc := view.UniversalViewDescriptor{
		ID:           %q,
		View:         %q,
		RootSelector: "[data-rawgo-view-root=%q]",
		CSPNonce:     cspNonce,
	}
	return view.BuildUniversalViewBundle(desc, publicState)
}
`, cleanPkg, pascal, cleanViewName, pascal, rootID, cleanViewName, rootID)

	jsContent := fmt.Sprintf(`// Isomorphic browser companion for Universal View %q (%s)
import { UniversalViewRuntime } from "/_frontend/view/universal/index.js";

export async function mount%sUniversalView(descriptor, rootDocument = document) {
  const runtime = new UniversalViewRuntime({ strictIntegrity: true });
  await runtime.verifyDescriptor(descriptor);
  const state = await runtime.readState(descriptor, rootDocument);
  return { view: %q, rootId: %q, state };
}
`, cleanViewName, rootID, pascal, cleanViewName, rootID)

	// Build an in-process preview bundle to verify SHA-256 state & descriptor generation
	previewBundle, err := view.BuildUniversalViewBundle(view.UniversalViewDescriptor{
		ID:           rootID,
		View:         cleanViewName,
		RootSelector: fmt.Sprintf(`[data-rawgo-view-root=%q]`, rootID),
	}, map[string]any{
		"Title":   pascal + " Universal View",
		"Summary": "Verified SSR + CSR isomorphic view bundle.",
	})
	if err != nil {
		fmt.Fprintf(stderr, "make:universal-view FAILED building bundle preview: %v\n", err)
		return 1
	}

	files := map[string]string{
		goFile:   goContent,
		tmplFile: tmplContent,
		jsFile:   jsContent,
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(absDir, name), []byte(content), 0o644); err != nil {
			fmt.Fprintf(stderr, "make:universal-view error writing %s: %v\n", name, err)
			return 1
		}
	}

	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(map[string]any{
		"status":       "OK",
		"view_name":    cleanViewName,
		"view_id":      rootID,
		"files":        []string{goFile, tmplFile, jsFile},
		"state_sha256": previewBundle.Descriptor.PublicState.SHA256,
		"descriptor":   previewBundle.Descriptor,
	})
	return 0
}

func cmdMakeLive(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("make:live", flag.ContinueOnError)
	fs.SetOutput(stderr)
	targetDir := fs.String("dir", "", "Target directory for generated rawgo-live component files")
	compName := fs.String("name", "", "Live component name (e.g. ProposalCounter or OrderStatus)")
	pkgName := fs.String("package", "main", "Go package name for generated component file")
	force := fs.Bool("force", false, "Allow overwriting existing generated files")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if strings.TrimSpace(*targetDir) == "" || strings.TrimSpace(*compName) == "" {
		fmt.Fprintln(stderr, "make:live error: --dir <path> and --name <ComponentName> are required")
		return 2
	}

	slug := toSlugIdentifier(*compName)
	if slug == "" {
		fmt.Fprintln(stderr, "make:live error: --name must contain alphanumeric characters")
		return 2
	}
	pascal := toPascalIdentifier(*compName)
	cleanPkg := strings.TrimSpace(*pkgName)
	if cleanPkg == "" {
		cleanPkg = "main"
	}

	absDir, err := filepath.Abs(*targetDir)
	if err != nil {
		fmt.Fprintf(stderr, "make:live error: %v\n", err)
		return 1
	}
	if err := os.MkdirAll(absDir, 0o755); err != nil {
		fmt.Fprintf(stderr, "make:live error creating directory: %v\n", err)
		return 1
	}

	goFile := slug + "_live.go"
	jsFile := slug + "_live.companion.js"
	if !*force {
		for _, f := range []string{goFile, jsFile} {
			dst := filepath.Join(absDir, f)
			if _, err := os.Stat(dst); err == nil {
				fmt.Fprintf(stderr, "make:live error: file %s already exists (use --force to overwrite)\n", dst)
				return 1
			}
		}
	}

	goContent := fmt.Sprintf(`package %s

import (
	"context"
	"fmt"
	"html"
)

// %sLiveComponent is a server-driven rawgo-live component with progressive enhancement.
type %sLiveComponent struct {
	ComponentID string
	Title       string
	Count       int
}

func New%sLiveComponent(id, title string) *%sLiveComponent {
	if id == "" {
		id = %q
	}
	if title == "" {
		title = %q
	}
	return &%sLiveComponent{
		ComponentID: id,
		Title:       title,
	}
}

func (c *%sLiveComponent) ID() string {
	return c.ComponentID
}

func (c *%sLiveComponent) Mount(_ context.Context, params map[string]string) error {
	if t := params["title"]; t != "" {
		c.Title = t
	}
	return nil
}

func (c *%sLiveComponent) Action(_ context.Context, action string, _ map[string]any) error {
	switch action {
	case "increment":
		c.Count++
	case "reset":
		c.Count = 0
	default:
		return fmt.Errorf("unknown live action %%q", action)
	}
	return nil
}

func (c *%sLiveComponent) Render(_ context.Context) (string, error) {
	return fmt.Sprintf(
		"<div data-live-id=%%q data-live-component=%q><h3>%%s</h3><output data-live-count>%%d</output><button type=\"button\" data-live-action=\"increment\">+1</button><button type=\"button\" data-live-action=\"reset\">Reset</button></div>",
		html.EscapeString(c.ComponentID),
		html.EscapeString(c.Title),
		c.Count,
	), nil
}
`, cleanPkg, pascal, pascal, pascal, pascal, "live-"+strings.ReplaceAll(slug, "_", "-"), pascal, pascal, pascal, pascal, pascal, pascal, slug)

	jsContent := fmt.Sprintf(`// Progressive-enhancement browser companion for %sLiveComponent (%s)
import { createSignal } from "/_frontend/reactive/index.js";

export function enhance%sLiveComponent(rootElement) {
  if (!rootElement) return null;
  const countEl = rootElement.querySelector("[data-live-count]");
  const initial = countEl ? Number.parseInt(countEl.textContent || "0", 10) || 0 : 0;
  const [count, setCount] = createSignal(initial);
  return { component: %q, count, setCount };
}
`, pascal, slug, pascal, pascal)

	for name, content := range map[string]string{goFile: goContent, jsFile: jsContent} {
		if err := os.WriteFile(filepath.Join(absDir, name), []byte(content), 0o644); err != nil {
			fmt.Fprintf(stderr, "make:live error writing %s: %v\n", name, err)
			return 1
		}
	}

	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(map[string]any{
		"status":    "OK",
		"component": pascal + "LiveComponent",
		"slug":      slug,
		"actions":   []string{"increment", "reset"},
		"files":     []string{goFile, jsFile},
	})
	return 0
}

func cmdExportSchemas(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("export:schemas", flag.ContinueOnError)
	fs.SetOutput(stderr)
	schemaName := fs.String("name", "IsomorphicFormSchema", "Logical schema/form name")
	locale := fs.String("locale", "en", "Validation message locale (en, es, fr)")
	rulesSpec := fs.String("rules", "", "Semicolon-separated field rules (e.g. 'title=required,min=4,max=80;email=required,email')")
	preset := fs.String("preset", "", "Built-in schema preset: proposal, auth, or checkout")
	outPath := fs.String("out", "", "Optional output file path (writes to stdout if omitted)")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	spec := strings.TrimSpace(*rulesSpec)
	presetName := strings.ToLower(strings.TrimSpace(*preset))
	if spec == "" && presetName == "" {
		presetName = "proposal"
	}

	if spec == "" {
		switch presetName {
		case "proposal":
			spec = "title=required,min=4,max=80;slug=required,slug,min=3,max=48;author_email=required,email;category=required,oneof=architecture|primitives|frontend|persistence;priority=required,numeric,between=1..5"
		case "auth":
			spec = "email=required,email;password=required,password_strength"
		case "checkout":
			spec = "username=required,slug,min=3,max=24;email=required,email;quantity=required,numeric,between=1..10;country=required,iso3166_alpha2;currency=required,iso4217"
		default:
			fmt.Fprintf(stderr, "export:schemas error: unknown --preset %q (supported: proposal, auth, checkout)\n", *preset)
			return 2
		}
	}

	eng := validation.NewEngine(validation.EngineOptions{
		Locale: strings.TrimSpace(*locale),
	})
	ms := validation.NewMapSchema(eng)
	fieldOrder := make([]string, 0, 8)
	for _, entry := range strings.Split(spec, ";") {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		eqIdx := strings.IndexByte(entry, '=')
		if eqIdx <= 0 {
			fmt.Fprintf(stderr, "export:schemas error: invalid field rule entry %q (expected field=rule1,rule2)\n", entry)
			return 2
		}
		field := strings.TrimSpace(entry[:eqIdx])
		ruleTag := strings.TrimSpace(entry[eqIdx+1:])
		label := toPascalIdentifier(field)
		if err := ms.Field(field, label, ruleTag); err != nil {
			fmt.Fprintf(stderr, "export:schemas FAILED compiling field %q (%s): %v\n", field, ruleTag, err)
			return 1
		}
		fieldOrder = append(fieldOrder, field)
	}
	if len(fieldOrder) == 0 {
		fmt.Fprintln(stderr, "export:schemas error: no fields defined")
		return 2
	}

	cleanName := strings.TrimSpace(*schemaName)
	if cleanName == "" {
		cleanName = "IsomorphicFormSchema"
	}
	iso := ms.ExportIsomorphicSchema().WithName(cleanName)
	liveFormsAttr, err := iso.LiveFormsAttributeJSON(cleanName)
	if err != nil {
		fmt.Fprintf(stderr, "export:schemas FAILED generating data-live-forms JSON: %v\n", err)
		return 1
	}

	html5Attrs := make(map[string]map[string]string, len(fieldOrder))
	html5AttrStrings := make(map[string]string, len(fieldOrder))
	for _, f := range fieldOrder {
		html5Attrs[f] = iso.HTMLAttributesFor(f)
		html5AttrStrings[f] = iso.HTMLAttributesString(f)
	}

	payload := map[string]any{
		"name":                    cleanName,
		"locale":                  iso.Locale,
		"schema":                  iso,
		"data_live_forms_json":    liveFormsAttr,
		"html5_attributes":        html5Attrs,
		"html5_attribute_strings": html5AttrStrings,
	}
	rawJSON, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		fmt.Fprintf(stderr, "export:schemas FAILED marshaling JSON: %v\n", err)
		return 1
	}
	rawJSON = append(rawJSON, '\n')

	if strings.TrimSpace(*outPath) != "" {
		if err := os.WriteFile(*outPath, rawJSON, 0o644); err != nil {
			fmt.Fprintf(stderr, "export:schemas FAILED writing %s: %v\n", *outPath, err)
			return 1
		}
	}
	_, _ = stdout.Write(rawJSON)
	return 0
}

func cmdStudio(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("studio", flag.ContinueOnError)
	fs.SetOutput(stderr)
	selfTest := fs.Bool("self-test", false, "Run an in-process full-stack Isomorphic Studio verification self-test")
	addr := fs.String("addr", "", "HTTP listen address to serve the interactive Isomorphic Studio (e.g. 127.0.0.1:8095)")
	dataDir := fs.String("dir", "", "Optional data directory for Studio persistence")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if !*selfTest && strings.TrimSpace(*addr) == "" {
		fmt.Fprintln(stderr, "studio error: --self-test or --addr <host:port> is required")
		return 2
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	workDir := strings.TrimSpace(*dataDir)
	if workDir == "" {
		tmp, err := os.MkdirTemp("", "rawgo-studio-*")
		if err != nil {
			fmt.Fprintf(stderr, "studio FAILED creating temp dir: %v\n", err)
			return 1
		}
		defer func() { _ = os.RemoveAll(tmp) }()
		workDir = tmp
	}

	miniMongo, err := rawmongo.StartMiniMongo()
	if err != nil {
		fmt.Fprintf(stderr, "studio FAILED starting MiniMongo: %v\n", err)
		return 1
	}
	defer func() { _ = miniMongo.Close() }()

	cfg := config.New()
	cfg.Set("APP_NAME", "rawgo-cli-studio")
	cfg.Set("APP_SECRET", "rawgo-cli-studio-secret-key-at-least-32-bytes")
	cfg.Set("MONGO_URI", miniMongo.URI())

	app, err := mvc.New(mvc.Options{
		Config:        cfg,
		DataDir:       workDir,
		MongoDatabase: "studio_cli_db",
	})
	if err != nil {
		fmt.Fprintf(stderr, "studio FAILED initializing MVC app: %v\n", err)
		return 1
	}
	if err := app.Start(ctx); err != nil {
		fmt.Fprintf(stderr, "studio FAILED starting MVC app: %v\n", err)
		return 1
	}
	defer func() { _ = app.Shutdown(ctx) }()

	if !*selfTest {
		fmt.Fprintf(stdout, "RawGo Isomorphic Studio listening on http://%s\n", strings.TrimSpace(*addr))
		if err := http.ListenAndServe(strings.TrimSpace(*addr), app.Router); err != nil && !errors.Is(err, http.ErrServerClosed) {
			fmt.Fprintf(stderr, "studio server error: %v\n", err)
			return 1
		}
		return 0
	}

	// Self-test verification across all 5 isomorphic pillars:
	// 1. /_frontend/index.js & /api/editor/definitions/article HTTP endpoints
	for _, ep := range []string{"/_frontend/index.js", "/_frontend/view/universal/index.js", "/api/editor/definitions/article"} {
		rec := httptest.NewRecorder()
		app.Router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, ep, nil))
		if rec.Code != http.StatusOK {
			fmt.Fprintf(stderr, "studio self-test FAILED GET %s: status=%d\n", ep, rec.Code)
			return 1
		}
	}

	// 2. Universal View bundle + SHA-256 public state digest
	uvBundle, err := view.BuildUniversalViewBundle(view.UniversalViewDescriptor{
		ID:           "uv-cli-studio",
		View:         "studio.inspector",
		RootSelector: `[data-rawgo-view-root="uv-cli-studio"]`,
	}, map[string]any{
		"app":     "rawgo-cli-studio",
		"version": 1,
	})
	if err != nil || uvBundle.Descriptor.PublicState.SHA256 == "" {
		fmt.Fprintf(stderr, "studio self-test FAILED building UniversalViewBundle: %v\n", err)
		return 1
	}

	// 3. Shared validation schema export
	type studioProbeInput struct {
		Title string `json:"title" validate:"required,min=4,max=80"`
		Email string `json:"email" validate:"required,email"`
	}
	isoSchema, err := app.ExportStructValidationSchema(studioProbeInput{})
	if err != nil || len(isoSchema.Rules["title"]) == 0 {
		fmt.Fprintf(stderr, "studio self-test FAILED exporting validation schema: %v\n", err)
		return 1
	}

	// 4. Unified SQL + NoSQL Isomorphic mutations & queries across store, sql, and mongo
	backendDigests := make(map[string]string, 3)
	for _, backend := range []string{"store", "sql", "mongo"} {
		mutRes, err := app.ExecuteIsomorphicMutation(ctx, mvc.IsomorphicMutationSpec{
			Backend:    backend,
			Collection: "studio_probe_" + backend,
			Action:     "insert",
			ID:         "probe-" + backend + "-1",
			Record: map[string]any{
				"id":     "probe-" + backend + "-1",
				"title":  "Studio Probe " + strings.ToUpper(backend),
				"status": "verified",
			},
		})
		if err != nil || mutRes.StateSHA256 == "" {
			fmt.Fprintf(stderr, "studio self-test FAILED mutation on %s: %v\n", backend, err)
			return 1
		}
		qRes, err := app.ExecuteIsomorphicQuery(ctx, mvc.IsomorphicQuerySpec{
			Backend:    backend,
			Collection: "studio_probe_" + backend,
			Filters:    map[string]any{"status": "verified"},
			SortField:  "id",
			Page:       1,
			PerPage:    10,
		})
		if err != nil || qRes.Total != 1 || qRes.StateSHA256 == "" {
			fmt.Fprintf(stderr, "studio self-test FAILED query on %s: total=%v err=%v\n", backend, qRes, err)
			return 1
		}
		backendDigests[backend] = qRes.StateSHA256
	}

	// 5. Universal Event Fabric v3 signed envelope creation
	env, err := app.ExportUniversalEventEnvelope(event.Event{
		Name:           "studio.self_test.completed",
		Broadcast:      true,
		BroadcastTopic: "studio",
		Payload: map[string]any{
			"status": "PASS",
		},
	})
	if err != nil || env.Security.Signature == nil || *env.Security.Signature == "" {
		fmt.Fprintf(stderr, "studio self-test FAILED creating signed UniversalEventEnvelope: %v\n", err)
		return 1
	}

	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(map[string]any{
		"self_test":             "PASS",
		"universal_view_sha256": uvBundle.Descriptor.PublicState.SHA256,
		"validation_fields":     len(isoSchema.Fields),
		"backend_state_sha256":  backendDigests,
		"event_envelope_id":     env.ID,
		"event_key_id":          env.Security.KeyID,
	})
	return 0
}
