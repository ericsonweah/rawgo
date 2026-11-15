# RawGo Flagship Example: Epistemic & Regulated Quantitative Lab (`examples/epistemic-quant-lab`)

Dual-mode RawGo Part VI (`mvc/v1.5.0`) flagship application demonstrating **Standalone Primitive Composition (`0` `mvc` imports)**, **Modular `mvc/core` + Domain Packs (`ai`, `commerce`, `ops`, `scicomp`)**, and **Full `mvc.App` Composition** over a single `rawgo-unified` TCP/UDP/HTTP/WS port with **zero third-party dependencies**.

## Four Formal & Mathematical Pillars + 6-Panel Visual Observatory (`/lab/observatory`)

1. **Philosophy, Real-Cohesive HoTT, Probabilistic DEL & Nelson–Oppen SMT (`gentzen v0.6.0`, `kripke v0.5.0`, `smt v0.3.0`, `belief`, `causal`)**:
   - **Wave V (`v1.5.0`)**: Shulman's 3-modality Real-Cohesive HoTT adjoint triple ($\Pi_{\text{shape}} \dashv \flat \dashv \sharp$ with $\Pi(\text{Bool}) \simeq \text{Bool}$, $\Pi(\mathbb{I}) \simeq \mathbf{1}$, and no-retraction separation), Kooi–van Benthem Probabilistic DEL (`PDEL` Monty Hall `2/3` vs `1/2` latecomer contrast & Glosten–Milgrom noisy market-microstructure spreads), and Nelson–Oppen `QF_UFLRA` + McCarthy `QF_AX` array reasoning.
   - **Waves I–IV**: MLTT/Cubical univalence ($S^1$ winding), Artemov LP & Gettier countermodels, Plaza PAL / BMS action models, AGM-8 belief revision, Pearl Rung-3 counterfactuals, and fail-closed CEGAR Farkas + Deontic `KD` proof gates.
2. **Differential Geometry, 3D Tetrahedral DEC, Rough SDEs & Exact `int64` / ZKP Solvency (`fem v0.3.0`, `sde v0.4.0`, `mehrotra v0.4.0`, `ledger v0.9.0`, `zkp v0.2.0`)**:
   - **Wave V (`v1.5.0`)**: 3D Tetrahedral Discrete Exterior Calculus (`DEC 3D` hollow cavity $\beta_2=1$ $4\pi$ Gauss monopole & 3D `FX × Tenor × Credit` toroidal arbitrage cube), Lyons–Davie & Depth-3 Lie Log-ODE Rough Differential Equations (`RDE`s), Cholesky Fractional Brownian Motion (`fBM`), Rough Bergomi volatility smiles, Basel III MAR21 `FRTB-SBM` capital over 30-digit `math/big`, zero-trusted-setup `GKR` over $\mathbb{F}_{2^{127}-1}$, and NIST P-256 Pedersen + $\Sigma$-OR confidential Proof-of-Solvency over exact `int64` minor units.
   - **Waves I–IV**: 2D DEC FX Hodge decomposition, Cellular Sheaf Cohomology (`H^1`), JKO Wasserstein-2 gradient flows, Koopman EDMD/LQR, Lasserre Moment-SOS hierarchy, Heston COS / American LSM, Wasserstein DRO-CVaR, and Almgren–Chriss exact execution slicing.
3. **Girard Linear-Logic & Multiparty Session-Typed Sagas (`sessiontype`, `workflow`, `mtl`)**:
   - Proves settlement resource contracts in Girard Intuitionistic Linear Logic (`ILL`), checks Multiparty Deadlock-Freedom, isolates faults into `StatusQuarantined`, and certifies quantitative `MTL` robustness $\rho(\varphi, w, 0) > 0$.
4. **Differentiable Scientific Computing, Pontryagin Adjoints & 6-Panel `/lab/observatory` (`tensor`, `sim`, `symplectic`, `live`)**:
   - Combines server-authoritative `primitives/live` WCAG 2.2 AA (`100/100`) Workbench Tabs, Marching-Squares Contours, Hodge Sankey, and Non-Modal Proof Popovers with 6 client-side Vanilla ESM SVG, 2D Canvas, and ES2020 `BigInt` conservation panels (`POST /api/lab/frontier-v150`).

## Commands

```sh
# Run standalone + MVC parity demo across all Frontier Waves (v1.0.0 .. v1.5.0)
CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run . --demo

# Run AST isolation + unified single-port HTTP/TCP/UDP + 6-panel /lab/observatory parity test suite
CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -race -v ./...
```
