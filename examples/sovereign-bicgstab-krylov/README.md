# Sovereign Henk van der Vorst ILU(0)-BiCGSTAB & IC(0)-PCG Krylov PDE Studio (`sovereign-bicgstab-krylov`)

Sovereign Flagship Application **#120** (**120 Sovereign Flagship Applications Milestone**), uniting **7 standalone zero-dependency RawGo primitives**:

1. `github.com/ericsonweah/rawgo/primitives/bicgstab` — Henk van der Vorst (1992) right-preconditioned Bi-Conjugate Gradient Stabilized (`BiCGSTAB`) for non-symmetric advection-diffusion PDEs and Hestenes-Stiefel Preconditioned Conjugate Gradient (`PCG`) for symmetric positive-definite Poisson PDEs, with zero-fill Incomplete LU (`ILU(0)`), Incomplete Cholesky (`IC(0)`), `SSOR`, and Jacobi preconditioners.
2. `github.com/ericsonweah/rawgo/primitives/solver` — Exact companion `SolveILU0BiCGSTAB` cross-primitive parity bridge.
3. `github.com/ericsonweah/rawgo/primitives/arnoldi` — DGKS-reorthogonalized Arnoldi Hessenberg & Saad-Schultz `GMRES(m)` solver.
4. `github.com/ericsonweah/rawgo/primitives/lanczos` — Symmetric Lanczos tridiagonalization & Sturm eigenvalue slicing.
5. `github.com/ericsonweah/rawgo/primitives/live` — RawGo Live Thermosphere v0.9 (`RenderHeatmapSVG`, `NewSplitPane`, `ShortcutAttrs`), Exosphere v0.8 (`NewLiveHistory`, `ViewTransitionAttrs`, `IntersectAttrs`), Stratosphere v0.7 (`NewLiveDataGrid`, `RenderSparklineSVG`), and WCAG 2.1 AA `AuditComponentHTML`.
6. `github.com/ericsonweah/rawgo/primitives/router` — Native HTTP routing for `/`, `/api/bicgstab-krylov`, and `/healthz`.
7. `github.com/ericsonweah/rawgo/primitives/view` — Server-rendered HTML and `FrontendImportMapCSPHash`.

## Isolated Verification

```bash
GOWORK=off GOPROXY=off CGO_ENABLED=0 go vet ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go test -count=1 -race -v ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go run .
```
