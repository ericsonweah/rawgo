# RawGo Flagship Example: Epistemic & Regulated Quantitative Lab (`examples/epistemic-quant-lab`)

Dual-mode RawGo Part VI (`mvc/v1.8.0`) flagship application demonstrating **Standalone Primitive Composition (`0` `mvc` imports)**, **Modular `mvc/core` + Domain Packs (`ai`, `commerce`, `ops`, `scicomp`)**, and **Full `mvc.App` Composition** over a single `rawgo-unified` TCP/UDP/HTTP/WS port with **zero third-party dependencies**.

## Four Formal & Mathematical Pillars + 9-Panel Visual Observatory (`/lab/observatory`)

1. **Synthetic Hopf Fibrations & Serre Spectral Sequences, Karp–Miller Petri Nets, Faugère $F_4$ Gröbner Bases, ROBDD/ZDD & 2WL CDCL+DRAT (`gentzen v0.9.0`, `petri v0.2.0`, `grobner v0.2.0`, `policy v0.2.0`, `bdd v0.2.0`, `cdcl v0.2.0`, `timedauto v0.2.0`, `egraph v0.3.0`, `datalog v0.2.0`, `absinterp v0.2.0`, `buchi v0.2.0`, `kripke v0.5.0`, `smt v0.3.0`, `belief`, `causal`)**:
   - **Wave VIII (`v1.8.0`)**: Synthetic Hopf Fibration $S^1 \hookrightarrow S^3 \xrightarrow{\eta} S^2$ ($H(\eta) = 1$, meridian fiber winding transport), James Reduced Product Suspension Splitting ($\Sigma J_3(S^1) \simeq S^2 \vee S^3 \vee S^4$), Serre Spectral Sequence ($E_2 \xrightarrow{d_2} E_3 = E_\infty$, $H^*(S^3)=[1,0,0,1]$ vs $H^*(S^2 \times S^1)=[1,1,1,1]$), Karp–Miller $\omega$-coverability + Farkas minimal $P/T$-invariants + Commoner Siphon-Trap atomic FX PvP settlement proof (catching split-lock unguarded siphon deadlock), Faugère $F_4$ Gröbner Basis + quotient-algebra companion matrices + Rabinowitsch radical ideal membership over exact `*big.Rat`, symbolic Cedar ABAC ROBDD policy diff + Minato ZDD `MinimalHittingSets` fault-tree cut-set enumeration, and 2WL VSIDS+Luby CDCL SAT solver with machine-checked DRAT UNSAT proof verification.
   - **Waves I–VII**: Homotopy Pushouts ($T^2$, $\mathbb{R}P^2$ torsion), Alur–Dill `ExtraLUPlus` Timed Automata (`301ms` CLS SLA breach replay), Conditional E-Graphs, Provenance/Magic Datalog, Riehl–Shulman Directed HoTT, Octagon DBM, LTL-to-Büchi, Real-Cohesive HoTT, `PDEL`, Nelson–Oppen `QF_UFLRA` + `QF_AX`, AGM-8 belief revision, Pearl Rung-3 counterfactuals, and CEGAR Farkas + Deontic `KD` proof gates.
2. **Ruge–Stüben Algebraic Multigrid, 5th-Order `WENO-Z` + `HLLC` Shock Tube & Basel III `MAR50 SA-CVA` / `OPE25 SMA` / `camt.053.001.10` Ledger (`multigrid v0.2.0`, `weno v0.2.0`, `ledger v0.12.0`, `fmm v0.2.0`, `etdrk4 v0.2.0`, `tucker v0.2.0`, `pqc v0.2.0`, `dg v0.2.0`, `parareal v0.2.0`, `dkg v0.2.0`, `mpc v0.2.0`, `fhe v0.2.0`, `ipa v0.2.0`, `fem v0.3.0`, `sde v0.4.0`, `zkp v0.2.0`)**:
   - **Wave VIII (`v1.8.0`)**: Ruge–Stüben Classical Algebraic Multigrid (`AMGCG` on $10^4\times$ jumping-conductivity 2D elliptic diffusion PDE, $< 10^{-10}$ relative residual in $\le 8$ iterations vs `1000+` unpreconditioned CG) + geometric Full Multigrid (`FMG2D`), 5th-order Borges `WENO5-Z` + Toro `HLLC` + `SSP-RK3` compressible Euler Sod shock tube ($N=160$, $L_1(\rho) < 0.01$ vs exact Riemann solution, $< 10^{-11}$ conservation defect), and Basel III `MAR50 SA-CVA` (Delta + Vega across all 6 supervisory risk classes) + `OPE25 SMA` operational risk capital (`BI`/`BIC`/`LC`/`ILM`) reconciled three-way against canonical ISO 20022 `camt.053.001.10` XML and posted as an exact `int64` minor-unit hold (`lab:<mode>:v180:<run_id>:cash`, `0` `float64` rounding).
   - **Waves I–VII**: 3D screened Yukawa FMM, Merton jump PIDE, 6D $16^6$ `TT-ALS` basket PDE, FIPS 204 `ML-DSA-65` & FIPS 205 `SLH-DSA-SHA2-128f`, Basel III `IRRBB`/`LCR`/`NSFR`, Nodal DG shock wave, `MGRIT(FCF)`, `FROST`/`SPDZ`/`BFV`/`Halo`, FRTB Pillar-1 (`SBM + DRC + RRAO`), 3D Tetrahedral DEC, Rough Bergomi, `GKR` + P-256 Solvency ZKP, Cellular Sheaf Cohomology, JKO flows, Koopman EDMD/LQR, and Lasserre Moment-SOS.
3. **Girard Linear-Logic & Multiparty Session-Typed Sagas (`sessiontype`, `workflow`, `mtl`)**:
   - Proves settlement resource contracts in Girard Intuitionistic Linear Logic (`ILL`), checks Multiparty Deadlock-Freedom, isolates faults into `StatusQuarantined`, and certifies quantitative `MTL` robustness $\rho(\varphi, w, 0) > 0$.
4. **Differentiable Scientific Computing, Pontryagin Adjoints & 9-Panel `/lab/observatory` (`tensor`, `sim`, `symplectic`, `live`)**:
   - Combines server-authoritative `primitives/live` WCAG 2.2 AA (`100/100`) 8-tab Workbench (`wave8-hopf-petri-amg-wenoz-sacva`, Badge `v1.8.0`), Marching-Squares Contours, Hodge Sankey, and Non-Modal Proof Popovers with 9 client-side Vanilla ES2024 SVG, High-DPI 2D Canvas, and `BigInt(data.total_v180_capital_hold_minor_str)` conservation panels (`GET` & `POST /api/lab/frontier-v180`).

## Commands

```sh
# Run standalone + MVC parity demo across all Frontier Waves (v1.0.0 .. v1.8.0)
CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run . --demo

# Run AST isolation + unified single-port HTTP/TCP/UDP + 9-panel /lab/observatory parity test suite
CGO_ENABLED=1 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -race -v ./...
```
