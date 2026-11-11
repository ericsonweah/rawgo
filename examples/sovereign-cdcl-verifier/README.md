# Sovereign Hardware Equivalence, Zero-Trust Policy SAT & Formal Verification Studio (`sovereign-cdcl-verifier`)

Flagship #63 in the RawGo sovereign ecosystem. Unites 7 standalone zero-dependency RawGo primitives to verify hardware bus-arbitration liveness, prove mutual-exclusion safety via Pigeonhole ($PHP_3^2$) unsatisfiability, certify Zero-Trust policy guard consistency, extract minimal hitting-set diagnosis cores, and verify datapath Boolean idempotence via Buchberger Reduced Gröbner Bases:

1. **`primitives/cdcl`** — Conflict-Driven Clause Learning (CDCL) SAT solver (`SolveCNF`) with Two-Watched-Literal unit propagation, First-UIP (Unique Implication Point) conflict graph resolution, VSIDS activity decay, non-chronological backjumping, and independent model verification (`CertificateVerified`).
2. **`primitives/policy`** — Zero-Trust Policy Guard Consistency Bridge (`VerifyPolicyGuardConsistencyCDCL`) certifying that multi-attribute security policies are free of contradictory deadlocks.
3. **`primitives/hypergraph`** — Berge Hypergraph Transversal & Minimal Hitting-Set Diagnosis (`AnalyzeHypergraph`) over unsatisfiable gate conflict cores.
4. **`primitives/grobner`** — Buchberger Reduced Gröbner Basis (`ComputeReducedGrobnerBasis`) over $\mathbb{Q}[x,y]$ verifying Boolean datapath multiplier idempotence $(xy)^2 - xy \in \langle x^2-x, y^2-y\rangle$.
5. **`primitives/live`** — Exosphere v0.8 `NewLiveHistory`, `ViewTransitionAttrs`, `IntersectAttrs`, Stratosphere v0.7 `RenderSparklineSVG`, `NewLiveDataGrid`, and Zenith v0.4 `AuditComponentHTML`.
6. **`primitives/router`** — Zero-allocation HTTP routing (`/healthz`, `/api/cdcl-verifier/audit`, `/`).
7. **`primitives/view`** — Subresource Integrity & CSP Import-Map SHA-256 hashing (`FrontendImportMapCSPHash`).

## Verification

```bash
GOWORK=off GOPROXY=off CGO_ENABLED=0 go test -race -v ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go run .
```
