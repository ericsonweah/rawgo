# Sovereign Hypersonic Flight-Envelope & Spacecraft Attitude Stability Certifier (`sovereign-lyapunov-flight`)

Flagship #66 in the RawGo sovereign ecosystem. Unites 7 standalone zero-dependency RawGo primitives to certify continuous-time Hurwitz hypersonic flight stability and discrete-time Schur spacecraft attitude stability via exact Lyapunov/Stein equations, compute Controllability and Observability Gramians ($W_c, W_o$) and verify dual $\mathcal{H}_2$ system norms, smooth pitch-altitude flight trajectories via Rauch-Tung-Striebel (RTS) fixed-interval smoothing, and optimize RCS thruster propellant manifolds via minimum-cost maximum flow:

1. **`primitives/lyapunov`** — Continuous-Time ($A^T P + P A = -Q$) and Discrete-Time Stein ($A_d^T P_d A_d - P_d = -Q_d$) Lyapunov Equation Solver (`SolveLyapunovAndGramians`) with Cholesky $P = L L^T$ positive-definiteness certification, Controllability/Observability Gramians ($W_c, W_o$), and exact dual $\mathcal{H}_2$ system norm verification ($\sqrt{\operatorname{tr}(C W_c C^T)} = \sqrt{\operatorname{tr}(B^T W_o B)}$).
2. **`primitives/control`** — Control-Plane Hurwitz Lyapunov Stability Certificate Bridge (`CertifyContinuousLyapunovStability`).
3. **`primitives/kalmansmooth`** — Rauch-Tung-Striebel (RTS) Fixed-Interval Forward-Backward Trajectory Smoother (`RunRTSSmoother2D`).
4. **`primitives/mincostflow`** — Successive Shortest-Path Minimum-Cost Maximum Flow (`SolveMinCostMaxFlow`) for Reaction-Control-System (RCS) propellant allocation.
5. **`primitives/live`** — Exosphere v0.8 `NewLiveHistory`, `ViewTransitionAttrs`, `IntersectAttrs`, Stratosphere v0.7 `RenderSparklineSVG`, `NewLiveDataGrid`, and Zenith v0.4 `AuditComponentHTML`.
6. **`primitives/router`** — Zero-allocation HTTP routing (`/healthz`, `/api/lyapunov-flight/audit`, `/`).
7. **`primitives/view`** — Subresource Integrity & CSP Import-Map SHA-256 hashing (`FrontendImportMapCSPHash`).

## Verification

```bash
GOWORK=off GOPROXY=off CGO_ENABLED=0 go test -race -v ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go run .
```
