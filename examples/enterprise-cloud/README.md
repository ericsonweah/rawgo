# RawGo Enterprise Multi-Tenant Control Plane (`examples/enterprise-cloud`)

Flagship reference application uniting RawGo's Tier 1, Tier 2, and Tier 3 enterprise capabilities in a single zero-third-party-dependency operator console:

1. **NexosJS v0.2.0 Universal Server Components (RSC Flight Wire Protocol), Nested Layouts, Parallel Slots & Out-of-Order Streaming Suspense (`primitives/nexosjs` + `@rawgo/frontend/nexos`)**
2. **Passkeys/Auth + Enterprise IAM SCIM 2.0 & SAML 2.0 JIT Federation (`primitives/auth` + `primitives/iam`)**
3. **Immutable Compliance, PII/PHI Classification, Data Lineage DAG & GDPR Art. 17 Crypto-Shredding (`primitives/compliance`)**
4. **Supply-Chain SPDX 2.3 / CycloneDX 1.5 SBOM & SLSA v1.0 DSSE Admission Gate (`primitives/sbom` + `primitives/cicd`)**
5. **LMAX Disruptor Lock-Free Order-Book & Instant Double-Entry Ledger Settlement (`primitives/disruptor` + `primitives/ledger`)**
6. **Schema Registry + CDC WAL Miner & Multi-Region GeoDB Sovereignty Router (`primitives/schemareg` + `primitives/geodb`)**
7. **Hybrid BM25 (`primitives/search`) + HNSW Vector (`primitives/vector`) Reciprocal Rank Fusion (RRF) Incident RAG**
8. **3f+1 PBFT + Raft Consensus (`primitives/bft` + `primitives/raft`), BPF/CRS WAF (`primitives/waf`), Chaos/Jepsen Verification (`primitives/resilience` + `primitives/test`), and Live Differential Flamegraphs (`primitives/telemetry`)**

## Verification

```bash
GOWORK=off GOPROXY=off CGO_ENABLED=0 go test -race -v ./...
```
