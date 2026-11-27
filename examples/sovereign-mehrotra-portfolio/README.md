# Sovereign Quantitative Treasury, Mehrotra Predictor-Corrector QP & Riccati LQR Studio (Flagship #124)

Unites seven standalone zero-dependency RawGo primitives:
- `primitives/mehrotra` — Sanjay Mehrotra (1992) predictor-corrector primal-dual path-following interior-point LP & Markowitz simplex convex QP solver.
- `primitives/opt` — `SolveLinearProgramMehrotraIPM` companion bridge cross-verifier.
- `primitives/riccati` — Continuous-time `CARE` (Roberts matrix sign function + Kleinman quadratic Newton) infinite-horizon LQR Bellman controller.
- `primitives/arnoldi` — Walter Arnoldi DGKS Hessenberg reduction & Saad-Schultz `GMRES(m)` Krylov linear solver.
- `primitives/live` (**Exobase v1.0**), `primitives/router`, and `primitives/view`.

```sh
GOWORK=off GOPROXY=off go test -race -v .
```
