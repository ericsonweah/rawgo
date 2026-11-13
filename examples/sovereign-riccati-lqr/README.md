# Sovereign Jacopo Riccati & Rudolf Kalman CARE / DARE Infinite-Horizon LQR Studio (`sovereign-riccati-lqr`)

Sovereign Flagship Application **#112**, uniting **7 standalone zero-dependency RawGo primitives**:

1. `github.com/ericsonweah/rawgo/primitives/riccati` — Continuous-time Algebraic Riccati Equation (`CARE`) via Roberts Frobenius-scaled $2n \times 2n$ Hamiltonian matrix sign iteration, discrete-time `DARE` via inversion-free Chu-Fan-Lin Symplectic Doubling (`SDA`) handling singular state-delay modes, optimal LQR feedback synthesis, Hurwitz/Schur spectral stability certificates, and Bellman quadratic cost-to-go rollout identity.
2. `github.com/ericsonweah/rawgo/primitives/control` — Exact companion `SolveInfiniteHorizonLQRCARE` cross-primitive parity bridge.
3. `github.com/ericsonweah/rawgo/primitives/rk45` — Dormand-Prince `DOPRI5(4)` adaptive FSAL integration with Hairer-Wanner $C^1$ quartic dense output.
4. `github.com/ericsonweah/rawgo/primitives/kalmansmooth` — Rauch-Tung-Striebel (`RTS`) forward-backward Kalman state smoother (LQG separation principle).
5. `github.com/ericsonweah/rawgo/primitives/live` — RawGo Live Thermosphere v0.9 (`RenderHeatmapSVG`, `NewSplitPane`, `ShortcutAttrs`), Exosphere v0.8 (`NewLiveHistory`, `ViewTransitionAttrs`, `IntersectAttrs`), Stratosphere v0.7 (`NewLiveDataGrid`, `RenderSparklineSVG`), and WCAG 2.1 AA `AuditComponentHTML`.
6. `github.com/ericsonweah/rawgo/primitives/router` — Native HTTP routing for `/`, `/api/riccati-lqr`, and `/healthz`.
7. `github.com/ericsonweah/rawgo/primitives/view` — Server-rendered HTML engine and `FrontendImportMapCSPHash`.

## Isolated Verification

```bash
GOWORK=off GOPROXY=off CGO_ENABLED=0 go vet ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go test -count=1 -race -v ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go run .
```
