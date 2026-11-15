# Part VI — Formal Philosophy, Epistemic/Univalent AI, Regulated Quant Risk, Linear Sagas & Differentiable SciComp

[← Part V: Zero-Trust Identity, Treasury & RawX Ops](PART_V_ZERO_TRUST_IDENTITY_TREASURY_AND_RAWX_OPS.md) | [Back to Documentation Portal (`INDEX.md`) →](INDEX.md)

Autonomous AI tool execution, algorithmic quantitative trading, distributed financial clearing, and physical simulation fail catastrophically when built on unverified heuristics or floating-point ledger mutations. Part VI documents RawGo's **Frontier Waves I–IV (`mvc/v1.0.0` → `mvc/v1.4.0`)**: a cohesive suite of pure-Go (`CGO_ENABLED=0`) mathematical, logical, topological, control-theoretic, and differentiable primitives integrated across `mvc/packs/{ai,commerce,ops,scicomp}` and demonstrated end-to-end in [`examples/epistemic-quant-lab`](../../examples/epistemic-quant-lab).

```mermaid
flowchart TD
    subgraph LogicPillar["1. Constructive, Cohesive Univalent & Dynamic Epistemic AI Guardrails"]
        Gentzen["gentzen v0.5.0: MLTT + CCHM Cubical + Univalence (Glue/ua/S^1) + Crisp-Cohesive Modal HoTT (Box/Dia)"]
        EGraph["egraph v0.2.0: SMC, Compact-Closed Zorro & Frobenius String Diagrams"]
        Epistemic["kripke v0.4.0 (KD, S5, Artemov LP/Gettier + DEL PAL/BMS Product Update/Bisimulation) + belief v0.2.0 + causal v0.2.0"]
        SMT["smt v0.2.0: Exact big.Rat QF_LRA Farkas & QF_LIA Gomory CEGAR Gate"]
    end

    subgraph QuantPillar["2. Continuous-Time, Sheaf-Topological & Moment-SOS Quant Finance"]
        Stoch["sde v0.3.0: Heston COS, Lasry-Lions Mean-Field Games & Chen Rough-Path Signatures"]
        Convex["mehrotra v0.4.0: Wasserstein DRO-CVaR, Primal-Dual SDP/SOS & Lasserre Moment-SOS Global Hierarchies"]
        Transport["ot v0.2.0 + sinkhorn v0.3.0 (Debiased Barycenters & JKO W_2 Flows) + tda v0.3.0 (H_0..H_2 & Cellular Sheaves) + infogeo v0.2.0"]
        DEC["fem v0.2.0: P1/DG/Spectral + DEC Simplicial Hodge Arbitrage Decomposition"]
    end

    subgraph Bridge["Exact Monetary & Linear Saga Boundary"]
        RatBridge["mvc/packs/commerce: Conservative Ceiling big.Rat -> int64 Holds & 0-ULP Execution Slicing"]
        LinearSaga["sessiontype v0.2.0 (Girard ILL + MPST) + workflow v0.2.0 (StatusQuarantined) + mtl v0.2.0"]
        Consensus["pdr v0.2.0 (IC3/PDR + k-Induction) + bft v0.2.0 (HotStuff Safety & Slash Forensics)"]
    end

    subgraph SciCompPillar["3. Differentiable SciComp, Spectral Koopman & Optimal Control"]
        AD["tensor v0.3.0 (Dual, HyperDual Hessians, Implicit LinearSolve/CholeskyLogDet)"]
        Bayes["sim v0.3.0 (O(sqrt(N)) Pontryagin ODE Adjoints & Multi-Chain Hoffman-Gelman NUTS)"]
        Control["symplectic v0.2.0 (Lyapunov) + eikonal v0.2.0 (Viscosity HJB/Isaacs) + control v0.3.0 (H_inf GARE & Koopman EDMD/LQR)"]
    end

    LogicPillar -->|"Proof-Checked Tool Clearances"| Bridge
    QuantPillar --> RatBridge
    SciCompPillar -->|"Calibrated Posterior Parameters"| QuantPillar
    RatBridge --> LinearSaga --> Consensus
```

---

## 6.1 Constructive MLTT, Univalent Cubical HoTT, String-Diagram E-Graphs & Heyting Lattices

### `primitives/gentzen` (`v0.4.0`): MLTT, CCHM Cubical, Voevodsky Univalence (`Glue`/`ua`) & Circle $S^1$
`primitives/gentzen` provides a small-trusted-core bidirectional kernel (`Infer` / `Check` + Normalization-by-Evaluation `NbE`) spanning three constructive layers:
1. **Intensional Martin-Löf Dependent Type Theory (`MLTT`)**: Dependent products $\Pi(x:A).B(x)$, dependent pairs $\Sigma(x:A).B(x)$, intensional identity $\text{Id}_A(x,y)$ (`refl` + Paulin-Mohring `J`), coproducts $A+B$, $\bot/\top/\mathbb{N}$ (`natRec`), and cumulative Russell-paradox-free universes $\mathcal{U}_0 : \mathcal{U}_1 : \mathcal{U}_2$ (`169.8 µs/op`).
2. **CCHM De Morgan Cubical Type Theory**: Free De Morgan interval algebra $\mathbb{I}$ (`0`, `1`, $1-r$, $r \wedge s$, $r \vee s$) normalized via canonical antichain DNF preserving non-Boolean $i \wedge (1-i) \neq 0$, dependent path types `PathP(i.A, a_0, a_1)`, computational function extensionality (`CubicalFunExt`), strict involutive symmetry $\text{sym}(\text{sym}(p)) \equiv p$, 1-line singleton contractibility $p @ (i \wedge j)$, generalized `Transp`, and Kan open-box composition `CompPath` (`800.4 µs/op`).
3. **Computational Univalence (`Glue` / `ua`) & Higher Inductive Circle $S^1$ (`v0.4.0`)**:
   - Implements Voevodsky's `Glue` types and equivalence-to-path constructor $\text{ua}(e) : \text{Path}_{\mathcal{U}_0}(A, B)$ so transporting along $\text{ua}(e)$ computes directly by applying the underlying equivalence $e.f(a)$ (`transp (i. ua(notEquiv) @ i) 0 true` $\leadsto$ `false` **without stuck axioms**!).
   - Adds the Higher Inductive Circle $S^1$ (`base : S^1`, 1-dimensional path constructor `loop : Path_{S^1}(base, base)`) and helix family $\text{Helix} : S^1 \to \mathcal{U}_0$ mapping $\text{base} \mapsto \mathbb{Z}$ and $\text{loop} \mapsto \text{ua}(\text{succ}\mathbb{Z})$, computing winding numbers $\pi_1(S^1) \cong \mathbb{Z}$ purely by reduction.

### `primitives/egraph` (`v0.2.0`) & `primitives/lattice` (`v0.2.0`)
- **Typed Categorical String Diagrams (`egraph` `v0.2.0`)**: Enforces $(\text{Dom} \to \text{Cod})$ boundary-signature preservation across Symmetric Monoidal Categories (`seq`, `tensor`, `braid`), Compact-Closed dual wires (`cup`, `cap` Zorro Yank/Snake wire straightening), and Special Commutative Frobenius Algebras (spider fusion), emitting step-verified `EquationalProofCertificate` chains (`3.02 ms/op`).
- **Complete Heyting Algebras & Galois Connections (`lattice` `v0.2.0`)**: Verifies intuitionistic Kripke open-set topologies where Excluded Middle fails ($U \vee \neg U \neq \top$) while Glivenko's theorem ($\neg\neg(p \vee \neg p) = \top$) holds, alongside Knaster–Tarski `LFP`/`GFP` fixed points and Cousot–Cousot Galois adjunctions $(\alpha, \gamma)$ (`22.2 µs/op`).

---

## 6.2 Formal Epistemology, Artemov `LP` Justification Logic, Gettier Separation & CEGAR AI Gates

Autonomous agents wired via `mvc/packs/ai` never execute high-impact tool calls on raw LLM token probabilities alone:

1. **Modal Deontic `KD`, Epistemic `S5`, Artemov `LP` Justification Logic & Gettier Countermodels (`primitives/kripke` `v0.3.0`)**:
   - Checks Standard Deontic Logic `KD` (**Chisholm's Contrary-to-Duty Paradox** without normative explosion) and Multi-Agent `S5` **Public Announcement Logic** (`Muddy Children` epistemic convergence).
   - Implements **Artemov's Logic of Proofs (`LP`)** with explicit proof polynomials ($t : F$, application $s \cdot t : B$ from $s : (A \to B)$ and $t : A$, choice $s + t$, and proof-checker verification $!t : (t : F)$), realizing Gödel–McKinsey–Tarski `S4` constructively and solving the logical omniscience problem.
   - Synthesizes and verifies **Gettier Epistemic Countermodels** separating *Justified True Belief* ($B_a \varphi \wedge (t : \varphi) \wedge \varphi$ holding at actual world $w_0$ via fallible evidence) from genuine infallible *Knowledge* ($\neg K_a \varphi$ due to epistemic accessibility to an indistinguishable $t$-consistent world $w_1$ where $\neg \varphi$), preventing AI agents from treating justified-by-lucky-coincidence RAG hits as certified knowledge.
2. **Grove-Sphere AGM 8-Postulate Belief Revision (`primitives/belief` `v0.2.0`) & Pearl Rung-3 Counterfactuals (`primitives/causal` `v0.2.0`)**:
   - `SynthesizeConflictAwareAGMRAG` resolves contradictory policy corpora according to epistemic entrenchment while machine-verifying all 8 Alchourrón–Gärdenfors–Makinson (`K*1`–`K*8`) postulates, paired with twin-network **Abduction–Action–Prediction** structural counterfactuals $P(Y_{do(X=x)} \mid E=e)$.
3. **Exact `math/big.Rat` Farkas / Gomory CEGAR Proof-Gate (`primitives/smt` `v0.2.0`)**:
   - `EvaluateProofGuard` and `ProofGuardedMCPMiddleware` intercept proposed AI/MCP tool arguments (`treasury.allocate`) over `QF_LRA` / `QF_LIA` constraints and `KD` deontic norms. Violating proposals are blocked **before side effects** and return an exact machine-checked **Farkas dual infeasibility certificate** ($y^\top A = 0, y^\top b < 0, y \ge 0$) plus minimal deontic conflict witness so the agent deductively repairs its arguments on the next turn.

```go
// Intercept an autonomous MCP/AI tool call with exact Farkas + KD Deontic CEGAR verification
verdict, err := aipack.EvaluateProofGuard("treasury.allocate", policy, map[string]any{
	"amount_minor": 85000, // 85000 + 30000 existing exposure = 115000 > 100000 cap!
	"approval":     "none",
})
// verdict.Allowed == false
// verdict.FarkasCertificate.Verified == true (exact math/big.Rat contradiction witness)
// verdict.DeonticConflict != nil (missing prerequisite "approval:dual_officer")
```

---

## 6.3 Continuous-Time Quant, Mean-Field Games, Rough Signatures, SDP/SOS, OT/TDA & DEC Hodge

| Primitive & Version | Mathematical Engines & Quantitative Capabilities |
| :--- | :--- |
| **`primitives/sde` (`v0.3.0`)** | Fang–Oosterlee **Heston Fourier-Cosine (`COS`)**, Andersen QE, Merton jump-diffusion, Longstaff–Schwartz American LSM, coupled forward Fokker–Planck / backward HJB **Lasry–Lions Mean-Field Games (`MFG`)** crowd execution Nash equilibria, and **Chen Iterated-Integral Rough-Path Signatures** $\text{Sig}^{(N)}(X) \in T^{(N)}(\mathbb{R}^d)$ satisfying shuffle-product universality $\langle \ell_1, S(X) \rangle \langle \ell_2, S(X) \rangle = \langle \ell_1 \shuffle \ell_2, S(X) \rangle$. |
| **`primitives/mehrotra` (`v0.3.0`)** | Esfahani–Kuhn **Type-1 Wasserstein DRO-CVaR** LP, Markowitz QP, Almgren–Chriss execution, **Primal-Dual Semidefinite Programming (`SDP`)** over the positive semidefinite cone $\mathbb{S}_+^n$ ($X, S \succeq 0$, trace duality gap $< 10^{-8}$), and **Sum-of-Squares (`SOS`) Positivstellensatz** non-negativity certificates $p(x) = z(x)^\top Q z(x)$ ($Q \succeq 0$) guaranteeing arbitrage-free volatility polynomials globally. |
| **`primitives/ot` (`v0.2.0`) & `primitives/sinkhorn` (`v0.2.0`)** | Exact $\varepsilon=0$ Bipartite Network-Simplex Kantorovich OT (`1.62 µs/op`, zero duality gap), McCann geodesics, Sliced Wasserstein (`SWD`), Chizat–Peyré KL-Unbalanced OT, Feydy Debiased Sinkhorn Divergence $S_\varepsilon(a,a)=0$, and underflow-free pure log-domain (`logsumexp`) $W_2$ Frechet barycenters (`1.42 ms/op`). |
| **`primitives/tda` (`v0.2.0`) & `primitives/infogeo` (`v0.2.0`)** | Vietoris–Rips 3-simplex simplicial homology **$H_0, H_1, H_2$** (enclosed $\mathbb{S}^2$ voids + Euler–Poincaré $\chi$), exact Hopcroft–Karp `BottleneckDistance` $d_B$ & Hungarian `DiagramWassersteinDistance` $W_p$ (`41.1 µs/op`), Bubenik Persistence Landscapes, and SPD Fisher–Rao geodesics $\Sigma_1 \#_t \Sigma_2$ + Amari Legendre duality (`4.94 µs/op`). |
| **`primitives/fem` (`v0.2.0`)** | 2D P1 Lagrange FEM, Nodal Discontinuous Galerkin (DG), Chebyshev Spectral + **Discrete Exterior Calculus (`DEC`)** Simplicial Cochain Complex ($d_1 \circ d_0 = 0$) and **Discrete Hodge Decomposition** $\omega = d_0 \phi + \delta_1 \psi + h$ decomposing log-exchange-rate edge 1-forms $\omega_{ij} = \log(R_{ij})$ into exact consistent currency potentials ($d_0 \phi$), local triangular curl ($\delta_1 \psi$), and global topological arbitrage harmonics ($h \in \ker \Delta_1$). |
| **`primitives/evt` (`v0.2.0`) & `primitives/copula` (`v0.2.0`)** | Generalized Pareto Peaks-Over-Threshold (`GPD POT`), Kupiec POF + Christoffersen independence + Basel Traffic-Light VaR backtesting, and Student-$t$ copula tail-dependence $\lambda_L$. |

---

## 6.4 The Exact Monetary Boundary (`math/big.Rat` $\to$ `int64` Minor Units)

> [!IMPORTANT]
> **Hard FinTech Invariant**: IEEE-754 `float64` outputs from stochastic PDEs, interior-point SDP/LP solvers, Sinkhorn barycenters, or TDA diagrams **never** touch `primitives/ledger` account balances directly.

`mvc/packs/commerce` enforces two exact rational conversion laws across the quant-to-ledger boundary:
1. **Conservative Directional Ceiling for Risk & Margin Holds**: Continuous DRO-CVaR, Wasserstein barycenter, and TDA $d_B / W_p$ regime-shift multipliers convert to exact `math/big.Rat` and round toward $+\infty$ (`ceil`) into `int64` minor units—guaranteeing regulatory collateral reserves never under-collateralize by a fractional cent.
2. **Zero-ULP Conservation for Order Slicing**: When slicing an odd prime parent order (e.g., $S_{\text{parent}} = 1{,}000{,}003$ minor units) across $N$ Almgren–Chriss or Lasry–Lions MFG execution buckets, legs $1..N-1$ apply exact `math/big.Rat` **banker's round-half-to-even** and leg $N$ absorbs the exact integer remainder so $\sum_{k=1}^N s_k \equiv S_{\text{parent}}$ identically (independently verified in the browser via ES2020 `BigInt`).

---

## 6.5 Girard `ILL` Linear Sagas, Symbolic IC3/PDR & Accountable HotStuff

### Resource-Sensitive Settlement Sagas (`sessiontype`, `workflow`, `mtl` `v0.2.0`)
Financial escrow tokens must neither leak (Weakening) nor double-spend (Contraction):
- **`sessiontype.ProveLinearSequent`** proves settlement contracts in **Girard's Intuitionistic Linear Logic (`ILL`)** ($A \otimes B, A \multimap B, A \& B, A \oplus B, !A$), rejecting $A \otimes B \vdash A$ and $A \vdash A \otimes A$, while **`VerifyMultipartyChoreography`** checks Honda–Yoshida–Carbone multiparty projection and global deadlock-freedom.
- **Fail-Closed `StatusQuarantined` Recovery (`workflow` `v0.2.0`)**: If a network timeout strikes *after* transmitting a settlement wire instruction, the linear resource token never auto-retries or auto-compensates blindly; it enters **`StatusQuarantined`** until an authoritative out-of-band oracle (`camt.053` statement or dual-officer operator) calls `ResolveQuarantinedToken`, certified under quantitative **Metric Temporal Logic (`mtl`)** SLA robustness $\rho(\varphi, w, 0)$.

### Symbolic Protocol Verification (`pdr` `v0.2.0` & `bft` `v0.2.0`)
- **`primitives/pdr`**: Compiles TLA+-style guarded-action protocols via hash-consed Tseitin encoding into Bradley's **IC3 / Property-Directed Reachability (`ProveProtocolPDR`, `22.05 ms/op`)**, extracts minimal irreducible inductive invariant cores, and verifies temporal $k$-induction.
- **`primitives/bft`**: Proves general Byzantine quorum intersection ($2q - n \ge f+1$), exhaustively model-checks multi-view asynchronous **HotStuff `SafeNode` / `LockedQC` safety** (`2,623` states in `1.85 ms/op`), and extracts cryptographic slashable fork evidence (`ExtractAccountableForkEvidence` $\ge f+1$ double-signers).

---

## 6.6 Differentiable SciComp, NUTS, Symplectic Chaos & Viscosity HJB/Isaacs / $H_\infty$ Games

| Engine | Capabilities & Measured Accuracy / Performance |
| :--- | :--- |
| **`primitives/tensor` (`v0.3.0`)** | Forward-mode `Dual`, step-size-free **Fike–Alonso `HyperDual` exact 2nd-order Hessians** (zero finite-difference cancellation error), reverse-mode Wengert tapes with implicit differentiation through `LinearSolve` ($\bar{A} = -\bar{X} X^\top$) and `CholeskyLogDet`, plus parallel `PrefactoredBatchSolve` (**`8.87x` speedup** at $128 \times 128$, `9.01 µs/op`). |
| **`primitives/sim` (`v0.3.0`)** | **$O(\sqrt{N})$-Checkpointed Hager–Pontryagin Continuous-Time ODE Adjoints** (`98.1 µs/op` storing only 16 checkpoints for $N=256$ RK4 steps) and multi-chain **Hoffman–Gelman No-U-Turn Sampler (`NUTS`)** (`203.2 µs/op`) with Nesterov dual-averaging step-size adaptation, Welford mass matrix warmup, Gelman–Rubin split-$\hat{R}$, and bulk ESS. |
| **`primitives/symplectic` (`v0.2.0`)** | Störmer–Verlet & 4th-order Yoshida symplectic integrators + variational tangent propagation $\dot{\Phi} = J_H(z)\Phi$ + two-pass DGKS **Benettin–QR Lyapunov Spectrum** (`1.20 ms/op` on chaotic Hénon–Heiles, preserving Hamiltonian symplectic pairing $\sum_i \lambda_i = 0$). |
| **`primitives/eikonal` (`v0.2.0`) & `primitives/control` (`v0.2.0`)** | Crandall–Lions monotone 4-order Zhao fast-sweeping 2D **Viscosity Hamilton–Jacobi–Bellman (`HJB`)** & zero-sum **Hamilton–Jacobi–Isaacs (`HJI`) Reach-Avoid** PDEs (`15.35 ms/op`, saddle value $V^+ = V^-$), paired with continuous-time **$H_\infty$ Differential Game Generalized Algebraic Riccati Equations (`GARE`, `1.29 ms/op`)**, Bounded Real Lemma $\gamma^\star$ bisection, and RK4 minimax saddle verification. |

---

## 6.7 Frontier Wave IV (`mvc/v1.4.0`): Crisp-Cohesive Modal HoTT, Dynamic Epistemic Logic (`DEL`), Cellular Sheaf Cohomology, JKO Wasserstein-2 Gradient Flows, Spectral Koopman Control & Lasserre Moment–SOS Global Hierarchies

Wave IV extends all three Part VI pillars with six synergistic pure-Go capabilities (`rawgo cohesive-inspect --self-test [--json]`):

1. **Crisp-Cohesive Modal Homotopy Type Theory (`primitives/gentzen` `v0.5.0`, `5.99 ms/op`)**:
   - Dual-context Pfenning–Davies / Shulman judgment $\Delta \mid \Gamma \vdash t : A$ separating **crisp/necessary** assumptions $\Delta$ from **cohesive** assumptions $\Gamma$.
   - Necessity comonad $\Box A$ (`box`, `let box u := t in e`, Modal K $\Box(A \to B) \to \Box A \to \Box B$, Axiom T $\Box A \to A$, Axiom 4 $\Box A \to \Box\Box A$), Lax Possibility monad $\Diamond A$ (`dia`, modal-target-restricted `let dia x := t in e`), Non-Collapse Refutation (rejecting illicit $A \to \Box A$ and non-modal $\Diamond$-elimination), **Crisp Modal Univalence** ($\text{transp}(\text{box}(\text{ua}(\text{not})), \text{true}) \equiv \text{false}$), and **Modal Path Characterization** (`BoxPathEquiv` $\text{Path}(\Box A, \text{box } a_0, \text{box } a_1) \simeq \Box\,\text{Path}(A, a_0, a_1)$).
2. **Dynamic Epistemic Logic & Action-Model Product Updates (`primitives/kripke` `v0.4.0`, `1.05 ms/op`)**:
   - Plaza's **Public Announcement Logic (`PAL`)** (`[!φ]ψ`) with **Moore's Paradox** self-refuting announcement verification ($p \wedge \neg K_a p$ holds pre-announcement yet becomes false after $[!(p \wedge \neg K_a p)]$!).
   - General $n$-agent, $k$-muddy **Muddy Children** convergence (`16 -> 15 -> 11 -> 5 -> 4` worlds to common knowledge in $k-1$ ignorance rounds), **Baltag–Moss–Solecki (`BMS`) Action Models** & pointed product update $M \otimes \mathcal{A}$ (private vs. wiretap announcements + ontic postconditions), **Paige–Tarjan $O(m \log n)$ Bisimulation Quotient** (`MinimizeBisimulation` preserving modal satisfaction), and **Dynamic Justification Announcements** ($[t!F]\psi$ combining Artemov `LP` evidence updates with domain restriction).
3. **Hansen–Ghrist Cellular Sheaf Cohomology & Network Diffusion (`primitives/tda` `v0.3.0`, `226.5 µs/op`)**:
   - Vector-stalk **Cellular Sheaves** $\mathcal{F}$ over 2-complexes with coboundaries $\delta^0, \delta^1$ ($\delta^1 \circ \delta^0 = 0$), Hodge Sheaf Laplacians $L_{\mathcal{F}}^0, L_{\mathcal{F}}^1$, harmonic sheaf cohomology $H^0(X;\mathcal{F})$ & $H^1(X;\mathcal{F})$ (twisted Möbius & $SO(2)$ holonomy bundles certifying $\dim H^0 = 0, \dim H^1 = 1$), harmonic extension, sheaf heat diffusion $\dot{x} = -L_{\mathcal{F}}^0 x$, and **Multi-Venue / Multi-Oracle Consensus Obstruction** diagnostics (`AnalyzeMultiOracleConsensusSheaf`).
4. **Jordan–Kinderlehrer–Otto (`JKO`) Variational Wasserstein-2 Gradient Flows (`primitives/sinkhorn` `v0.3.0`, `184.61 ms/op`)**:
   - Solves proximal Wasserstein-2 steps $\rho^{k+1} = \arg\min_{\rho \in \Delta_n} \{ \frac{1}{2\tau} W_{2,\varepsilon,\text{deb}}^2(\rho, \rho^k) + \mathcal{F}(\rho) \}$ via log-domain Sinkhorn scaling and Picard linearization for linear Fokker–Planck and nonlinear McKean–Vlasov interaction energies, certifying monotone free-energy dissipation $\mathcal{F}(\rho^{k+1}) \le \mathcal{F}(\rho^k)$ and convergence to the exact Gibbs–Boltzmann stationary distribution $\rho_\infty \propto \exp(-V/D)$.
5. **Spectral Koopman Operator `EDMD` & Lifted Koopman–LQR Control (`primitives/control` `v0.3.0`, `388.9 µs/op`)**:
   - Lifts nonlinear state dynamics $x_{t+1} = F(x_t)$ into observable dictionaries (`FitKoopmanEDMD`, achieving `2.00e-15` exact 24-step prediction on slow-manifold quadratic attractors) and synthesizes Krylov-controllable **Lifted Koopman–LQR** feedback (`FitKoopmanWithControl` + `SynthesizeKoopmanLQR`) stabilizing open-loop unstable nonlinear plants (`16.92` open-loop divergence $\to$ `1.61e-5` closed-loop convergence).
6. **Lasserre Moment–SOS Dual Hierarchies & Global Minimizer Extraction (`primitives/mehrotra` `v0.4.0`, `1.13 ms/op`)**:
   - Constructs dual order-$d$ **Lasserre Moment** ($\min_y \sum_\alpha p_\alpha y_\alpha$ s.t. $M_d(y) \succeq 0, M_{d-d_j}(g_j y) \succeq 0$) and **Putinar SOS** hierarchies via primal-dual interior-point SDP, checks the **Curto–Fialkow Flat Extension Theorem** ($\operatorname{rank} M_d(y^\star) = \operatorname{rank} M_{d-v}(y^\star) = r$), and extracts all $r$ global minimizer atoms $x^{(1)}, \dots, x^{(r)}$ via Henrion–Lasserre GNS multiplication operators (Rank-1, Rank-2, and Rank-4 Himmelblau benchmarks), bridged conservatively into exact `int64` `ledger` reserves via `math/big.Rat` ceiling rounding (`mvc/packs/commerce`).

---

## 6.8 Flagship Observatory (`examples/epistemic-quant-lab`) & Honest Scope Disclosures

Run the complete dual-mode laboratory (proving bit-identical parity between `0`-MVC standalone Go and `mvc.App` over a single `rawgo-unified` HTTP/WS/TCP/UDP port, plus the 5-panel interactive WCAG 2.2 AA SVG/Canvas visual observatory at `/lab/observatory` with independent ES2020 `BigInt` conservation checks across both Wave III and Wave IV):

```sh
cd examples/epistemic-quant-lab
CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run . --demo
CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```

### Explicit Mathematical & Computational Scope Boundaries
1. **Decidable Logic & Small-Trusted-Core Type Theory**: `smt` targets decidable quantifier-free linear rational/integer arithmetic (`QF_LRA`/`QF_LIA`) rather than undecidable non-linear integer arithmetic (`QF_NIA`). `gentzen` (`v0.5.0`) provides MLTT, CCHM De Morgan cubical paths, computational `Glue`/`ua` univalence, circle $S^1$, and Pfenning–Davies / Shulman crisp-cohesive $\Box/\Diamond$ modalities; full 3-modality real-cohesive $(\Pi \dashv \flat \dashv \sharp)$ shape/flat/sharp stacks, arbitrary user-declared higher inductive-recursive schemas, and Coq/Lean-scale tactic automation remain outside in-repo scope.
2. **Bounded Finite-Domain Model Checking & Grid Dimensionality**: `pdr`, `bft`, and `kripke` (`v0.4.0` DEL BMS product updates & Paige–Tarjan bisimulation) verify bounded finite-domain protocol and Kripke-world instantiations (unbounded-$N$ cutoffs and infinite-branching epistemic models require caller-supplied abstraction reductions); `tda` (`v0.3.0`) computes simplicial homology up to $H_2$ over $\mathbb{Z}_2$ and finite-dimensional real vector-stalk cellular sheaf cohomology up to degree 1; `eikonal` solves 2D regular-grid viscosity HJB/Isaacs PDEs (avoiding $d \ge 4$ curse-of-dimensionality grids).
3. **Pure-Go CPU Numerical Computing**: All `tensor`, `mehrotra` (`v0.4.0` dense SDP/SOS & moderate-degree Lasserre moment hierarchies up to $n \le 3, 2d \le 6$), `sinkhorn` (`v0.3.0` discrete-grid JKO $W_2$ flows), `control` (`v0.3.0` finite-dictionary Koopman EDMD/EDMDc), `sde` MFG/COS, `fem` DEC Hodge, and `sim` NUTS/Pontryagin solvers run in 100% portable `CGO_ENABLED=0` CPU Go; chordal-sparse industrial SDPs ($n \ge 50$) and hardware vendor GPU/CUDA/Metal kernels live outside RawGo's zero-third-party-dependency boundary.
