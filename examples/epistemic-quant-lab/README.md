# RawGo Flagship Example: Epistemic & Regulated Quantitative Lab (`examples/epistemic-quant-lab`)

Dual-mode RawGo Part VI (`mvc/v1.7.0`) flagship application demonstrating **Standalone Primitive Composition (`0` `mvc` imports)**, **Modular `mvc/core` + Domain Packs (`ai`, `commerce`, `ops`, `scicomp`)**, and **Full `mvc.App` Composition** over a single `rawgo-unified` TCP/UDP/HTTP/WS port with **zero third-party dependencies**.

## Four Formal & Mathematical Pillars + 8-Panel Visual Observatory (`/lab/observatory`)

1. **Homotopy Pushouts / Torus $T^2$, Alur–Dill Timed Automata, Conditional E-Graphs & Provenance Datalog (`gentzen v0.8.0`, `timedauto v0.2.0`, `egraph v0.3.0`, `datalog v0.2.0`, `absinterp v0.2.0`, `buchi v0.2.0`, `kripke v0.5.0`, `smt v0.3.0`, `belief`, `causal`)**:
   - **Wave VII (`v1.7.0`)**: Homotopy Pushouts ($\Sigma \mathbf{2} \simeq S^1$ winding `1`, 2-Torus $T^2$ `TorusSurf` 2-cell $\pi_1(T^2) \cong \mathbb{Z} \times \mathbb{Z}$ vs non-abelian $S^1 \vee S^1$, Synthetic Mayer–Vietoris Betti numbers $S^1=(1,1)$, $S^2=(1,0,1)$, $T^2=(1,2,1)$, and $\mathbb{R}P^2$ Smith Normal Form torsion `[2]`), Alur–Dill Timed Automata (`ExtraLUPlus` dead-clock zone reduction vs `NormalizeK` + exact rational `301ms` CLS SLA breach replay), conditional interval E-Graph saturation with DAG-shared extraction, and Tarjan-stratified Datalog with $\mathbb{N}[X]$ Why-provenance polynomials + Magic Sets SIPS rewriting.
   - **Waves I–VI**: Riehl–Shulman Directed HoTT, Relational Octagon DBM, LTL-to-Büchi GPVW + NDFS, Shulman's Real-Cohesive HoTT ($\Pi_{\text{shape}} \dashv \flat \dashv \sharp$), `PDEL`, Nelson–Oppen `QF_UFLRA` + `QF_AX`, MLTT/Cubical univalence, Artemov LP & Gettier countermodels, AGM-8 belief revision, Pearl Rung-3 counterfactuals, and fail-closed CEGAR Farkas + Deontic `KD` proof gates.
2. **3D Fast Multipole, Merton Jump PIDE, 6D $16^6$ Tensor-Train PDE, Post-Quantum Cryptography & Basel III `IRRBB`/`LCR`/`NSFR` Ledger (`fmm v0.2.0`, `etdrk4 v0.2.0`, `tucker v0.2.0`, `pqc v0.2.0`, `ledger v0.11.0`, `dg v0.2.0`, `parareal v0.2.0`, `dkg v0.2.0`, `mpc v0.2.0`, `fhe v0.2.0`, `ipa v0.2.0`, `fem v0.3.0`, `sde v0.4.0`, `zkp v0.2.0`)**:
   - **Wave VII (`v1.7.0`)**: 3D adaptive octree screened Yukawa FMM (`N=256`, $< 10^{-6}$ L2 error vs direct $N$-body), Merton jump-diffusion Fourier-`ETDRK4` PIDE ($< 10^{-4}$ vs exact analytical series + adaptive `ETDRK4(3)`), coupled **6D $16^6 = 16,777,216$-node** basket PDE via `MPO` + `TT-ALS` ($> 10,000\times$ compression, $< 10^{-8}$ relative residual), deterministic NIST FIPS 204 `ML-DSA-65` & FIPS 205 `SLH-DSA-SHA2-128f` post-quantum risk attestation, and Basel III `SRP31` `IRRBB` (6 rate shocks across 19 maturity buckets) + `BCP40` `LCR` + `NSF30` `NSFR` posted as an exact rational ceiling `int64` margin hold (`lab:<mode>:v170:<run_id>:cash`).
   - **Waves I–VI**: Nodal DG shock wave, `Parareal` vs 2L/3L-`MGRIT(FCF)`, `(3,5)` `FROST`, maliciously-secure `SPDZ`, Ring-LWE `BFV`, Halo `IPA`, FRTB Pillar-1 (`SBM + DRC + RRAO`), 3D Tetrahedral DEC, Rough Bergomi, `GKR` + P-256 Proof-of-Solvency, 2D DEC FX Hodge, Cellular Sheaf Cohomology, JKO flows, Koopman EDMD/LQR, and Lasserre Moment-SOS.
3. **Girard Linear-Logic & Multiparty Session-Typed Sagas (`sessiontype`, `workflow`, `mtl`)**:
   - Proves settlement resource contracts in Girard Intuitionistic Linear Logic (`ILL`), checks Multiparty Deadlock-Freedom, isolates faults into `StatusQuarantined`, and certifies quantitative `MTL` robustness $\rho(\varphi, w, 0) > 0$.
4. **Differentiable Scientific Computing, Pontryagin Adjoints & 8-Panel `/lab/observatory` (`tensor`, `sim`, `symplectic`, `live`)**:
   - Combines server-authoritative `primitives/live` WCAG 2.2 AA (`100/100`) 7-tab Workbench (`wave7-torus-timed-tt-pqc-irrbb`, Badge `v1.7.0`), Marching-Squares Contours, Hodge Sankey, and Non-Modal Proof Popovers with 8 client-side Vanilla ES2024 SVG, High-DPI 2D Canvas, and `BigInt` conservation panels (`POST /api/lab/frontier-v170`).

## Commands

```sh
# Run standalone + MVC parity demo across all Frontier Waves (v1.0.0 .. v1.7.0)
CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run . --demo

# Run AST isolation + unified single-port HTTP/TCP/UDP + 8-panel /lab/observatory parity test suite
CGO_ENABLED=1 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -race -v ./...
```
