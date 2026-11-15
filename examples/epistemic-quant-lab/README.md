# RawGo Flagship Example: Epistemic & Regulated Quantitative Lab (`examples/epistemic-quant-lab`)

Dual-mode RawGo Part VI (`mvc/v1.6.0`) flagship application demonstrating **Standalone Primitive Composition (`0` `mvc` imports)**, **Modular `mvc/core` + Domain Packs (`ai`, `commerce`, `ops`, `scicomp`)**, and **Full `mvc.App` Composition** over a single `rawgo-unified` TCP/UDP/HTTP/WS port with **zero third-party dependencies**.

## Four Formal & Mathematical Pillars + 7-Panel Visual Observatory (`/lab/observatory`)

1. **Philosophy, Simplicial/Directed & Real-Cohesive HoTT, Relational Abstract Interpretation, LTL-to-Büchi & SMT (`gentzen v0.7.0`, `absinterp v0.2.0`, `buchi v0.2.0`, `kripke v0.5.0`, `smt v0.3.0`, `belief`, `causal`)**:
   - **Wave VI (`v1.6.0`)**: Riehl–Shulman Simplicial / Directed HoTT (monotone cube maps, cosimplicial face identities, inner-horn Segal composition $\Lambda^2_1 \to \Delta^2$ for non-invertible `Pending -> Settled -> Archived` vs reversible `Pending <-> OnHold` Kan groupoid core $A^\simeq$, and Directed Yoneda bijection), Miné's Relational Octagon DBM abstract interpretation (certifying dual-account loop conservation $a + b == S_0$ where non-relational Interval analysis fails), and LTL-to-Büchi GPVW + Courcoubetis NDFS model checking (certifying `G(submitted -> F(settled || refunded))` on fair settlement while synthesizing the exact $\omega$-lasso starvation counterexample when timeout/fairness is removed).
   - **Waves I–V**: Shulman's 3-modality Real-Cohesive HoTT ($\Pi_{\text{shape}} \dashv \flat \dashv \sharp$), Kooi–van Benthem `PDEL`, Nelson–Oppen `QF_UFLRA` + McCarthy `QF_AX`, MLTT/Cubical univalence ($S^1$ winding), Artemov LP & Gettier countermodels, AGM-8 belief revision, Pearl Rung-3 counterfactuals, and fail-closed CEGAR Farkas + Deontic `KD` proof gates.
2. **Nodal Discontinuous Galerkin, Parallel-in-Time `MGRIT`, Confidential Cryptography & Unified Basel III Pillar-1 Ledger (`dg v0.2.0`, `parareal v0.2.0`, `dkg v0.2.0`, `mpc v0.2.0`, `fhe v0.2.0`, `ipa v0.2.0`, `ledger v0.10.0`, `fem v0.3.0`, `sde v0.4.0`, `zkp v0.2.0`)**:
   - **Wave VI (`v1.6.0`)**: High-order Nodal LGL Discontinuous Galerkin (`HLLC` + Cockburn–Shu `TVB` + Zhang–Shu positivity) 1D order-book liquidity dam-break shock wave vs exact Stoker analytical Riemann solution, Parallel-in-Time `Parareal` vs 2-level & 3-level `MGRIT` (`FCF`-relaxation) space-time contraction, RFC 9591 `(3, 5)` `FROST` threshold Schnorr custody + proactive share refresh, maliciously-secure `SPDZ` multiparty net exposure & HHI concentration with Commit-then-Open MAC verification, Ring-LWE `BFV` ($N=256$) SIMD encrypted risk inner product, trustless Halo-style `IPA` polynomial opening accumulation, and unified Basel III Pillar-1 Market Risk (`FRTB SBM + DRC + RRAO`) posted as an exact `int64` minor-unit margin hold (`lab:<mode>:v160:<run_id>:cash`).
   - **Waves I–V**: 3D Tetrahedral DEC ($\beta_2=1$ Gauss monopole & 3D `FX × Tenor × Credit` cube), Log-ODE Rough Differential Equations & Rough Bergomi smiles, `GKR` + P-256 confidential Proof-of-Solvency, 2D DEC FX Hodge, Cellular Sheaf Cohomology (`H^1`), JKO Wasserstein-2 flows, Koopman EDMD/LQR, and Lasserre Moment-SOS hierarchy.
3. **Girard Linear-Logic & Multiparty Session-Typed Sagas (`sessiontype`, `workflow`, `mtl`)**:
   - Proves settlement resource contracts in Girard Intuitionistic Linear Logic (`ILL`), checks Multiparty Deadlock-Freedom, isolates faults into `StatusQuarantined`, and certifies quantitative `MTL` robustness $\rho(\varphi, w, 0) > 0$.
4. **Differentiable Scientific Computing, Pontryagin Adjoints & 7-Panel `/lab/observatory` (`tensor`, `sim`, `symplectic`, `live`)**:
   - Combines server-authoritative `primitives/live` WCAG 2.2 AA (`100/100`) 6-tab Workbench (`wave6-directed-dg-pint-fhe`, Badge `v1.6.0`), Marching-Squares Contours, Hodge Sankey, and Non-Modal Proof Popovers with 7 client-side Vanilla ESM SVG, 2D Canvas, and ES2020 `BigInt` conservation panels (`POST /api/lab/frontier-v160`).

## Commands

```sh
# Run standalone + MVC parity demo across all Frontier Waves (v1.0.0 .. v1.6.0)
CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run . --demo

# Run AST isolation + unified single-port HTTP/TCP/UDP + 7-panel /lab/observatory parity test suite
CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -race -v ./...
```
