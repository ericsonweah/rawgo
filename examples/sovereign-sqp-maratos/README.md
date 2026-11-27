# Sovereign Flagship #148 — `sovereign-sqp-maratos`

**Sovereign Sequential Quadratic Programming (Active-Set Convex QP, Powell Damped-BFGS & Maratos Second-Order Correction) Constrained NLP Lab** uniting **7 standalone zero-dependency RawGo primitives** with **RawGo Live Magnetosphere v1.1 (`v0.11.0`)**:

1. `github.com/ericsonweah/rawgo/primitives/sqp` — Sequential Quadratic Programming solving Hock-Schittkowski #71 (`f(x*) = 17.0140173` from infeasible `(1, 5, 5, 1)`) and Curved-Manifold Rosenbrock ($x_0^2 + x_1^2 = 2$) with Powell Damped-BFGS Lagrangian Hessian updates, Han-Powell $\ell_1$ exact merit line search, Maratos Second-Order Correction (`SOC`), and KKT + LICQ singular-value verification.
2. `github.com/ericsonweah/rawgo/primitives/opt` — Companion `MinimizeConstrainedSQP` parity check on Curved-Manifold Rosenbrock.
3. `github.com/ericsonweah/rawgo/primitives/broyden` — C. G. Broyden Rank-1 Sherman-Morrison Quasi-Newton nonlinear solver.
4. `github.com/ericsonweah/rawgo/primitives/pade` — Higham `[13/13]` scaling-and-squaring matrix exponential $\exp(tA)$ & $\varphi_1(tA)b$ propagator.
5. `github.com/ericsonweah/rawgo/primitives/live` (`v0.11.0` Magnetosphere v1.1) — 2D Marching-Squares `RenderContourSVG`, WAI-ARIA `role="treegrid"` `TreeGridInspector`, Declarative Invoker `<dialog>` `RenderCommandDialogHTML`, Exobase v1.0 & Thermosphere v0.9.
6. `github.com/ericsonweah/rawgo/primitives/router` — Radix HTTP router (`/`, `/api/sqp-maratos`, `/healthz` on `127.0.0.1:8159`).
7. `github.com/ericsonweah/rawgo/primitives/view` — Subresource Integrity & CSP `script-src` import-map SHA-256 hashing.

## Isolated Verification

```bash
GOWORK=off GOPROXY=off CGO_ENABLED=0 go vet ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go test -count=1 -race -v ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go run . > /dev/null
```
