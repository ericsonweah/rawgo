# Sovereign Aho-Corasick Multi-Pattern DLP Scanner, Ganter FCA Role Mining & Provenance Semiring Governance (`examples/sovereign-aho-governance`)

Flagship #50 (**50 Sovereign Flagship Applications Milestone**) in the RawGo Sovereign Application Ecosystem. Unites **8 standalone RawGo primitives** with 100% zero third-party dependencies:

1. **`primitives/aho`**: 256-ary Aho-Corasick multi-pattern string matching automaton (`Build`, `ScanMultiPattern`) with BFS failure links, dictionary suffix links, $O(N + Z)$ overlapping secret/PII match enumeration, and longest-leftmost non-overlapping redaction.
2. **`primitives/security`**: Security payload multi-signature Aho-Corasick threat scanner and admission blocker bridge (`ScanPayloadAhoCorasickSignatures`).
3. **`primitives/fca`**: Ganter's Next-Closure Formal Concept Analysis (FCA) Galois lattice solver (`ComputeConceptLattice`), Hasse covering diagram, and canonical Armstrong attribute implications.
4. **`primitives/provenance`**: Stratified semi-naive Datalog evaluation over the commutative provenance semiring $\mathbb{N}[X]$ (`EvaluateStratifiedWithProvenance`, `EvaluateCounterfactualDeletion`), computing How-provenance polynomials, minimal Why-provenance witness sets, and counterfactual token-revocation survival.
5. **`primitives/access`**: Enterprise RBAC FCA role-mining (`MineRBACRoleConcepts`) and provenance semiring access-decision explanation (`ExplainAccessDecisionProvenance`) bridges.
6. **`primitives/live`**: Horizon v0.6 Server-Driven Virtualized Viewport (`NewLiveVirtualViewport`, `RenderGridHTML`), Server-Authoritative Global Command Palette (`NewLiveCommandPalette`), and Zenith v0.4 WCAG 2.1 AA accessibility auditor (`AuditComponentHTML`).
7. **`primitives/router`**: HTTP control-plane endpoints (`/healthz`, `/api/v1/aho-governance/report`, `/`).
8. **`primitives/view`**: Strict CSP import-map SHA-256 hash (`FrontendImportMapCSPHash`) and SSR dashboard.

## Verification

```bash
GOWORK=off GOPROXY=off CGO_ENABLED=0 go test -race -v ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go run .
```
