# Sovereign Berge Hypergraph Transversal, Reiter Minimal Hitting-Set Diagnosis & Property-B Fault Engine (`examples/sovereign-hypergraph-diagnosis`)

Flagship #54 in the RawGo Sovereign Application Ecosystem. Unites **7 standalone RawGo primitives** with 100% zero third-party dependencies:

1. **`primitives/hypergraph`**: Berge's incremental hypergraph transversal solver (`AnalyzeHypergraph`) enumerating all minimal hitting sets $\text{Tr}(\mathcal{H})$, minimum hitting set, Lovász Property B 2-colorability backtracking solver, and pairwise Helly intersection verifier.
2. **`primitives/datalog`**: Reiter's model-based diagnosis hitting-set dualization over unsatisfiable Datalog conflict cores (`ComputeMinimalDiagnosisHittingSets`).
3. **`primitives/provenance`**: Stratified Datalog over the commutative provenance semiring $\mathbb{N}[X]$ (`EvaluateStratifiedWithProvenance`, `EvaluateCounterfactualDeletion`) proving that applying a minimum hitting-set repair eliminates all cascading fault derivations.
4. **`primitives/tutte`**: Exact bivariate Tutte polynomial $T_G(x,y)$ and all-terminal reliability $R_G(p)$ (`AnalyzeTutte`) of the repaired mesh topology.
5. **`primitives/live`**: Stratosphere v0.7 Declarative Drag-and-Drop Kanban Board (`NewSortableBoard`, `RenderKanbanHTML`), Server-Driven DataGrid (`NewLiveDataGrid`, `RenderTableHTML`), and Zenith v0.4 WCAG 2.1 AA accessibility auditor (`AuditComponentHTML`).
6. **`primitives/router`**: HTTP control-plane endpoints (`/healthz`, `/api/v1/hypergraph-diagnosis/report`, `/`).
7. **`primitives/view`**: Strict CSP import-map SHA-256 hash (`FrontendImportMapCSPHash`) and SSR dashboard.

## Verification

```bash
GOWORK=off GOPROXY=off CGO_ENABLED=0 go test -race -v ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go run .
```
