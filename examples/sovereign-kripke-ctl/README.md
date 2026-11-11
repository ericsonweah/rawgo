# Sovereign Safety-Critical Avionics & Distributed Consensus Kripke CTL Model Checker (`sovereign-kripke-ctl`)

Flagship #73 in the RawGo sovereign ecosystem. Unites 6 standalone zero-dependency RawGo primitives to verify branching-time Computation Tree Logic (`CTL`) safety and liveness properties over explicit-state Kripke structures via Clarke-Emerson-Sistla Knaster-Tarski fixed-point iteration, enforce Emerson-Lei $\mathsf{GF}$ fairness constraints, verify De Morgan temporal dualities, certify workflow state machines, and prove transition-guard satisfiability via 1-UIP CDCL:

1. **`primitives/kripke`** — Explicit-State Kripke Structure CTL Model Checker (`CheckCTLModel`) evaluating `EX`, `AX`, `EF`, `AF`, `EG`, `AG`, `EU`, `AU` via Knaster-Tarski least/greatest fixed points, Emerson-Lei fairness constraints (`FairStates`), De Morgan temporal duality verification (`AllDualitiesVerified`), and witness/counterexample trace generation.
2. **`primitives/workflow`** — Workflow State-Machine Kripke CTL Safety & Liveness Bridge (`VerifyWorkflowKripkeCTL`).
3. **`primitives/cdcl`** — 1-UIP Conflict-Driven Clause Learning SAT Solver (`SolveCNF`) certifying transition-guard satisfiability.
4. **`primitives/live`** — Exosphere v0.8 `NewLiveHistory`, `ViewTransitionAttrs`, `IntersectAttrs`, Stratosphere v0.7 `RenderSparklineSVG`, `NewLiveDataGrid`, and Zenith v0.4 `AuditComponentHTML`.
5. **`primitives/router`** — Zero-allocation HTTP routing (`/healthz`, `/api/kripke-ctl/audit`, `/`).
6. **`primitives/view`** — Subresource Integrity & CSP Import-Map SHA-256 hashing (`FrontendImportMapCSPHash`).

## Verification

```bash
GOWORK=off GOPROXY=off CGO_ENABLED=0 go test -race -v ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go run .
```
