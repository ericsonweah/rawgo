# Sovereign Sanjay Mehrotra Predictor-Corrector Interior-Point LP/QP Studio (`sovereign-mehrotra-ipm`)

Sovereign Flagship Application **#116**, uniting **7 standalone zero-dependency RawGo primitives**:

1. `github.com/ericsonweah/rawgo/primitives/mehrotra` — Sanjay Mehrotra's (1992) Predictor-Corrector Primal-Dual Path-Following Interior-Point Method for Linear Programs (`LP`) and Separable Convex Quadratic Programs (`QP`) via Cholesky normal-equation solves, affine-scaling predictor, adaptive cubic centering $\sigma = (\mu_{\text{aff}}/\mu)^3$, second-order $\Delta x \circ \Delta s$ cross-term correction, and formal KKT strong-duality certificates.
2. `github.com/ericsonweah/rawgo/primitives/opt` — Exact companion `SolveLinearProgramMehrotraIPM` cross-primitive parity bridge.
3. `github.com/ericsonweah/rawgo/primitives/frankwolfe` — Projection-free Away-Step Frank-Wolfe optimization over the probability simplex.
4. `github.com/ericsonweah/rawgo/primitives/lbfgs` — Nocedal two-loop L-BFGS with Moré-Thuente Strong Wolfe line search.
5. `github.com/ericsonweah/rawgo/primitives/live` — RawGo Live Thermosphere v0.9 (`RenderHeatmapSVG`, `NewSplitPane`, `ShortcutAttrs`), Exosphere v0.8 (`NewLiveHistory`, `ViewTransitionAttrs`, `IntersectAttrs`), Stratosphere v0.7 (`NewLiveDataGrid`, `RenderSparklineSVG`), and WCAG 2.1 AA `AuditComponentHTML`.
6. `github.com/ericsonweah/rawgo/primitives/router` — Native HTTP routing for `/`, `/api/mehrotra-ipm`, and `/healthz`.
7. `github.com/ericsonweah/rawgo/primitives/view` — Server-rendered HTML engine and `FrontendImportMapCSPHash`.

## Isolated Verification

```bash
GOWORK=off GOPROXY=off CGO_ENABLED=0 go vet ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go test -count=1 -race -v ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go run .
```
