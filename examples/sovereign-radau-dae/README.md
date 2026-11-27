# Sovereign Ernst Hairer & Gerhard Wanner Radau IIA (RADAU5) Index-1 DAE Studio (`sovereign-radau-dae`)

Sovereign Flagship Application **#122**, uniting **7 standalone zero-dependency RawGo primitives**:

1. `github.com/ericsonweah/rawgo/primitives/radau` — Ernst Hairer & Gerhard Wanner (1996) 3-stage 5th-order $L$-stable Radau IIA implicit collocation Runge-Kutta integration (`RADAU5`, $B(5)/C(3)/D(2)$, $R(\infty)=0$) for stiff ODEs and singular-mass-matrix Index-1 Differential-Algebraic Equations $M y' = f(t, y)$ via decoupled $(n \times n\text{ real}) + (n \times n\text{ complex})$ spectral $A^{-1}$ Newton-LU solving.
2. `github.com/ericsonweah/rawgo/primitives/ode` — Exact companion `IntegrateRadauIIA` cross-primitive parity bridge.
3. `github.com/ericsonweah/rawgo/primitives/bdf` — C. William Gear variable-order `BDF1..BDF5` stiff multistep kinetics solver.
4. `github.com/ericsonweah/rawgo/primitives/rk45` — Dormand-Prince `DOPRI5(4)` adaptive FSAL integrator with $C^1$ quartic dense output.
5. `github.com/ericsonweah/rawgo/primitives/live` — RawGo Live Thermosphere v0.9 (`RenderHeatmapSVG`, `NewSplitPane`, `ShortcutAttrs`), Exosphere v0.8 (`NewLiveHistory`, `ViewTransitionAttrs`, `IntersectAttrs`), Stratosphere v0.7 (`NewLiveDataGrid`, `RenderSparklineSVG`), and WCAG 2.1 AA `AuditComponentHTML`.
6. `github.com/ericsonweah/rawgo/primitives/router` — Native HTTP routing for `/`, `/api/radau-dae`, and `/healthz`.
7. `github.com/ericsonweah/rawgo/primitives/view` — Server-rendered HTML and `FrontendImportMapCSPHash`.

## Isolated Verification

```bash
GOWORK=off GOPROXY=off CGO_ENABLED=0 go vet ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go test -count=1 -race -v ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go run .
```
