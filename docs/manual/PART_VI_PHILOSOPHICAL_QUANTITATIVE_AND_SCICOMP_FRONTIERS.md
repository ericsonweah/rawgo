# Part VI — Formal Philosophy, Poincaré Duality / Postnikov / Whitehead / Freudenthal / Cup-Ring / Hopf / Pushout / Directed / Cohesive HoTT, Active Automaton Learning, Knuth–Bendix, `DRAT` CDCL, Faugère $F_4$ Gröbner, Infinite-State VASS / Petri / Timed / Octagon / Büchi Checking, `AA-ADMM`, Filter-`SQP`, HKM SDP, Restarted PDHG, `D2Q9` `MRT` Lattice-Boltzmann CFD, 2D MUSCL-HLLC Euler & Audusse SWE, AMG, WENO-Z, 3D FMM & Tensor-Train PDEs

[← Part V: Zero-Trust Identity, `COSE`/`CWT-PoP`, `MLS` `TreeKEM`, Treasury & RawX Ops](PART_V_ZERO_TRUST_IDENTITY_TREASURY_AND_RAWX_OPS.md) | [Back to Documentation Portal (`INDEX.md`) →](INDEX.md)

Autonomous AI tool execution, algorithmic quantitative trading, distributed financial clearing, and physical simulation fail catastrophically when built on unverified heuristics or floating-point ledger mutations. Part VI documents RawGo's **Frontier Waves I–X (`mvc/v1.0.0` → `mvc/v1.16.0`)**: a cohesive suite of pure-Go (`CGO_ENABLED=0`) mathematical, logical, active-learning, equational-completion, algebraic-geometric, topological, infinite-state VASS/Petri/process-mining, conic/first-order/SQP/ADMM optimization, rough-analytic, Lattice-Boltzmann CFD, shock-capturing 1D/2D finite-volume, algebraic-multigrid, fast-multipole, tensor-network, parallel-in-time, control-theoretic, and differentiable primitives integrated across `mvc/packs/{ai,commerce,ops,scicomp}` and demonstrated end-to-end in [`examples/epistemic-quant-lab`](../../examples/epistemic-quant-lab).

```mermaid
flowchart TD
    subgraph LogicPillar["1. Poincare Duality/Postnikov/Whitehead/Freudenthal/Hopf/Cohesive HoTT, Angluin, Knuth-Bendix, DRAT CDCL, F4 Grobner, E-Graphs, Datalog & SMT"]
        Gentzen["gentzen v0.11.0: MLTT + Cubical + Univalence + Cohesive + Directed + Pushouts + Hopf/Serre + Freudenthal/Cup-Ring + Poincare Duality, Postnikov Towers & Whitehead"]
        EGraph["knuthbendix v0.2.0 (LPO/KBO & Unfailing) + egraph v0.3.0 + datalog v0.2.0 (Magic Sets 4.3x) + grobner v0.2.0 (Faugere F4) + bdd v0.2.0 (ZDD & CTL)"]
        Epistemic["kripke v0.5.0 (KD, S5, Artemov LP/Gettier, DEL/BMS + PDEL) + angluin v0.2.0 (Kearns-Vazirani + Rivest-Schapire DFA/Mealy) + belief/causal v0.2.0"]
        SMT["cdcl v0.2.0 (2WL+1-UIP+VSIDS+DRAT) + smt v0.3.0 (QF_LRA/LIA, Nelson-Oppen QF_AUFLRA) + mcp v0.2.0 + vector v0.2.0 (IVF-PQ/RaBitQ)"]
    end

    subgraph QuantPillar["2. Rough-Volatility, AA-ADMM, Filter-SQP, HKM SDP, Restarted PDHG, 3D DEC Hodge, Sheaf-Topological & Moment-SOS Quant Finance"]
        Stoch["sde v0.4.0 (Heston COS, Lasry-Lions MFG, Signatures, Log-ODE RDEs & Rough Bergomi) + etdrk4 v0.2.0 (Merton Jump-PIDE)"]
        Convex["admm v0.2.0 (AA-ADMM 4.87x, Consensus & OSQP) + sqp v0.2.0 (Filter-SQP + SOC HS71 8.88e-15 KKT) + sdp v0.2.0 + pdhg v0.2.0 + mehrotra v0.4.0"]
        Transport["ot v0.2.0 + sinkhorn v0.3.0 (Debiased Barycenters & JKO W_2 Flows) + tda v0.3.0 (H_0..H_2 & Cellular Sheaves) + infogeo v0.2.0"]
        DEC["fem v0.3.0: P1/DG/Spectral + 2D & 3D Tetrahedral DEC Maxwell Hodge & Cross-Tenor Arbitrage Cube"]
    end

    subgraph Bridge["Exact Monetary, Threshold/ZK Solvency & Verified VASS/ProcessMine/Petri/Timed/Liveness Boundary"]
        RatBridge["mvc/packs/commerce: Conservative Ceiling big.Rat -> int64 Holds & 0-ULP Execution Slicing"]
        LinearSaga["sessiontype v0.2.0 (Girard ILL + MPST) + workflow v0.2.0 + mtl v0.2.0 + zkp/dkg/mpc/fhe/ipa/pqc/oram/privacy/vault/policy/sbom v0.2.0"]
        Consensus["vass v0.2.0 (WSTS Backward Coverability & Rackoff) + processmine v0.2.0 + petri v0.2.0 (Karp-Miller & Siphon-Trap) + timedauto/pdr/bft/absinterp/buchi v0.2.0"]
    end

    subgraph SciCompPillar["3. Differentiable, D2Q9 MRT LBM Navier-Stokes, 2D MUSCL-HLLC Euler & Audusse SWE, Ruge-Stuben AMG, WENO-Z, 3D FMM, 6D/10D TT-ALS, DG & PinT"]
        AD["tensor v0.3.0 (Dual, HyperDual Hessians, Implicit LinearSolve) + multigrid v0.2.0 (Ruge-Stuben AMG 10^4x & FMG) + tucker v0.2.0 (6D/10D TT-ALS)"]
        Bayes["sim v0.3.0 (O(sqrt(N)) Pontryagin ODE Adjoints & Multi-Chain NUTS) + fmm v0.2.0 (3D Laplace/Yukawa/Chebyshev FMM)"]
        DGPinT["lbm v0.2.0 (2D D2Q9 BGK & MRT Navier-Stokes 3.24e-13 Mass) + fvm v0.2.0 (2D MUSCL-HLLC & Audusse SWE) + weno/dg/parareal/etdrk4 v0.2.0"]
        Control["symplectic v0.2.0 (Lyapunov) + eikonal v0.2.0 (Viscosity HJB/Isaacs) + control v0.3.0 (H_inf GARE & Koopman EDMD/LQR)"]
    end

    LogicPillar -->|"Proof-Checked Tool Clearances"| Bridge
    QuantPillar --> RatBridge
    SciCompPillar -->|"Calibrated Posterior & High-Dim PDE Fields"| QuantPillar
    RatBridge --> LinearSaga --> Consensus
```

---

## 6.1 Constructive MLTT, Univalent Cubical, Cohesive, Directed, Pushout, Hopf, Freudenthal / Cup-Ring & Poincaré Duality / Postnikov / Whitehead HoTT, Knuth–Bendix, `ZDD`/`CTL` BDDs, Lattice E-Graphs & Heyting Lattices

### `primitives/gentzen` (`v0.11.0`): MLTT, CCHM Cubical, Univalence (`Glue`/`ua`), Circle $S^1$, Cohesive, Directed, Pushouts, Hopf/Serre, Freudenthal / Cup-Ring & Poincaré Duality / Postnikov / Whitehead HoTT
`primitives/gentzen` provides a small-trusted-core bidirectional kernel (`Infer` / `Check` + Normalization-by-Evaluation `NbE`) spanning ten constructive layers:
1. **Intensional Martin-Löf Dependent Type Theory (`MLTT`)**: Dependent products $\Pi(x:A).B(x)$, dependent pairs $\Sigma(x:A).B(x)$, intensional identity $\text{Id}_A(x,y)$ (`refl` + Paulin-Mohring `J`), coproducts $A+B$, $\bot/\top/\mathbb{N}$ (`natRec`), and cumulative Russell-paradox-free universes $\mathcal{U}_0 : \mathcal{U}_1 : \mathcal{U}_2$ (`169.8 µs/op`).
2. **CCHM De Morgan Cubical Type Theory (`v0.3.0`)**: Free De Morgan interval algebra $\mathbb{I}$ (`0`, `1`, $1-r$, $r \wedge s$, $r \vee s$) normalized via canonical antichain DNF preserving non-Boolean $i \wedge (1-i) \neq 0$, dependent path types `PathP(i.A, a_0, a_1)`, computational function extensionality (`CubicalFunExt`), strict involutive symmetry $\text{sym}(\text{sym}(p)) \equiv p$, 1-line singleton contractibility $p @ (i \wedge j)$, generalized `Transp`, and Kan open-box composition `CompPath` (`800.4 µs/op`).
3. **Computational Univalence (`Glue` / `ua`) & Higher Inductive Circle $S^1$ (`v0.4.0`)**:
   - Implements Voevodsky's `Glue` types and equivalence-to-path constructor $\text{ua}(e) : \text{Path}_{\mathcal{U}_0}(A, B)$ so transporting along $\text{ua}(e)$ computes directly by applying $e.f(a)$ (`transp (i. ua(notEquiv) @ i) 0 true` $\leadsto$ `false` **without stuck axioms**!), plus Circle $S^1$ (`base`, `loop`) computing winding numbers $\pi_1(S^1) \cong \mathbb{Z}$ purely by reduction (`33.25 ms/op`).
4. **Crisp-Cohesive (`v0.5.0`), Real-Cohesive ($\Pi_{\text{shape}} \dashv \flat \dashv \sharp$, `v0.6.0`), Directed Simplicial HoTT (`v0.7.0`), Pushouts / Torus $T^2$ / Mayer–Vietoris (`v0.8.0`), Synthetic Hopf / James / Serre Spectral Sequence (`v0.9.0`), Freudenthal Suspension / $K(G,n)$ / Cup-Product Ring $H^*(X;\mathbb{Z})$ (`v0.10.0`) & Alexander–Whitney Cap-Product / Poincaré Duality, Postnikov Towers $P_n X$ & Cellular Whitehead Equivalence (`v0.11.0`)**: Detailed in Sections 6.7–6.13 below.

### `primitives/egraph` (`v0.3.0`), `primitives/bdd` (`v0.2.0`) & `primitives/lattice` (`v0.2.0`)
- **Lattice `EClassAnalysis`, Conditional Rewrites, DAG Extraction & String Diagrams (`egraph` `v0.3.0`, `rawgo egraph-datalog-inspect --self-test`)**:
  - Combines join-semilattice `EClassAnalysis[D]` (`ConstantAndIntervalAnalysis` propagating `[lo, hi]` bounds, parity, and exact constants across `Merge` fixpoints), conjunctive `MultiPattern`, soundness-guarded `ConditionalRewriteRule[D]` (e.g., rewriting `x / x -> 1` *only* when $0 \notin [lo, hi]$ and $|x| \to x$ when $lo \ge 0$), `ExtractOptimalAST`, and common-subexpression `ExtractDAGSharedSchedule` (`1.22 ms/op`) alongside Typed Symmetric Monoidal, Compact-Closed (`cup`/`cap` Zorro Yank/Snake), and Special Commutative Frobenius string diagrams (`3.02 ms/op`).
- **Minato Zero-Suppressed BDDs (`ZDD`), Symbolic `CTL` Model Checking & Rudell Sifting (`bdd` `v0.2.0`, `rawgo vault-policy-sbom-inspect --self-test`)**:
  - Pairs canonical ROBDDs with Minato `ZDDManager` (`MinimalHittingSets`, exact `*big.Int` $2^{80}$ sparse combinatorial family counting), symbolic Computation Tree Logic `VerifySymbolicCTL` (`EX`, `EG`, `EU`, `AG`, `AF`), and Rudell dynamic variable sifting (`SiftVariableOrder`, **`-96.6%` node reduction** on an 8-bit comparator).
- **Complete Heyting Algebras & Galois Connections (`lattice` `v0.2.0`)**: Verifies intuitionistic Kripke open-set topologies where Excluded Middle fails ($U \vee \neg U \neq \top$) while Glivenko's theorem ($\neg\neg(p \vee \neg p) = \top$) holds, alongside Knaster–Tarski `LFP`/`GFP` fixed points and Cousot–Cousot Galois adjunctions $(\alpha, \gamma)$ (`22.2 µs/op`).

---

## 6.2 Formal Epistemology, `DRAT`-Certified `CDCL`, Faugère $F_4$ Gröbner Bases, Stratified Datalog & Nelson–Oppen `QF_AUFLRA` SMT Gates

Autonomous agents wired via `mvc/packs/ai` never execute high-impact tool calls on raw LLM token probabilities alone:

1. **Modal Deontic `KD`, Epistemic `S5`, Artemov `LP` Justification Logic & Gettier Countermodels (`primitives/kripke` `v0.3.0`–`v0.5.0`)**:
   - Checks Standard Deontic Logic `KD` (**Chisholm's Contrary-to-Duty Paradox** without normative explosion), Multi-Agent `S5` **Public Announcement Logic**, **Artemov's Logic of Proofs (`LP`)** (`t : F` proof polynomials solving logical omniscience), **Gettier Stopped-Clock Countermodels** separating *Justified True Belief* from infallible *Knowledge*, **Baltag–Moss–Solecki `DEL`** (Section 6.7), and **Kooi–van Benthem Probabilistic DEL (`PDEL`)** (Section 6.8).
2. **Grove-Sphere AGM 8-Postulate Belief Revision (`primitives/belief` `v0.2.0`) & Pearl Rung-3 Counterfactuals (`primitives/causal` `v0.2.0`)**:
   - `SynthesizeConflictAwareAGMRAG` resolves contradictory policy corpora while machine-verifying all 8 AGM (`K*1`–`K*8`) postulates, paired with twin-network **Abduction–Action–Prediction** counterfactuals $P(Y_{do(X=x)} \mid E=e)$.
3. **Two-Watched-Literals `CDCL` + Machine-Checked `DRAT` Proofs (`primitives/cdcl` `v0.2.0`, `rawgo disruptor-fountain-cdcl-inspect --self-test`) & Faugère $F_4$ Sparse Matrix Gröbner Bases (`primitives/grobner` `v0.2.0`, `rawgo hopf-amg-weno-inspect --self-test`)**:
   - `cdcl.SolveCDCL2WL` pairs Two-Watched-Literals (`2WL`) unit propagation, `1-UIP` conflict-clause learning, `VSIDS` exponential decay branching, and Luby restarts with `DRAT` (`RUP`/`RAT`) unsatisfiability proof emission independently verified by `VerifyDRATProof`.
   - `grobner.ComputeGrobnerF4` executes Faugère $F_4$-style symbolic preprocessing + sparse Macaulay matrix row-echelon reduction over exact `*big.Rat` with Gebauer–Möller pair pruning, Rabinowitsch-trick `ProveRadicalIdealMembership` Nullstellensatz certificates, and finite-dimensional `AnalyzeQuotientAlgebra` ($\dim_{\mathbb{Q}} \mathbb{Q}[x]/I$).
4. **Stratified Semi-Naive Datalog, $\mathbb{N}[X]$ Why-Provenance & Magic-Sets Rewriting (`primitives/datalog` `v0.2.0`, `rawgo egraph-datalog-inspect --self-test`)**:
   - `StratifiedProgram` partitions negated and aggregated rules via Tarjan strongly-connected-components (`ComputeStrata`, rejecting unstratifiable negative cycles), evaluates `EvaluateSemiNaive` ($\Delta R_i \bowtie \dots$) with stratified `MIN`/`MAX`/`COUNT`/`SUM` aggregations, computes Green–Karvounarakis–Tannen $\mathbb{N}[X]$ provenance semiring polynomials (`ExplainWhyProvenance`: $+ = \text{alternative derivations}$, $\times = \text{joint EDB premises}$), and applies Beeri–Ramakrishnan `RewriteMagicSets` goal-directed sideways information passing (**`4.3x` faster** and **`4.57x` less RAM**: `8.06 ms/op`, `3.55 MB/op` vs. `34.86 ms/op`, `16.25 MB/op` full bottom-up).
5. **Exact `big.Rat` Farkas, Bidirectional Nelson–Oppen `QF_UFLRA` & McCarthy Extensional Arrays (`primitives/smt` `v0.3.0`)**:
   - **Linear CEGAR Gates (`v0.2.0`)**: `SolveLRA` (`21.6 µs/op`) and `SolveLIA` (`98.2 µs/op`) intercept proposed AI/MCP tool calls (`EvaluateProofGuard`, `ProofGuardedMCPMiddleware`), blocking policy violations before side effects with machine-checked **Farkas dual infeasibility certificates** ($y^\top A = 0, y^\top b < 0, y \ge 0$).
   - **Bidirectional Nelson–Oppen `QF_UFLRA` & Extensional Arrays `QF_AUFLRA` (`v0.3.0` — `23,195,643 ns/op`, `23,543,088 B/op`, `525,421 allocs/op`)**:
     - `SolveUFLRA` performs Oppen variable purification across arbitrarily nested linear arithmetic and uninterpreted function terms, discovers implied interface equalities $u = v$ via dual Farkas refutations of $u - v > 0$ and $v - u > 0$, propagates `EUF ⇄ LRA` congruence equalities to fixed point, and emits either a collision-free `(RatModel, FuncInterpretation)` checked by `VerifyUFLRAModel` or a step-checked `UFLRAUnsatCertificate` verified by `VerifyUFLRAUnsatCertificate`.
     - `SolveArrayUFLRA` (`Select`, `Store`, `VerifyArrayUFLRAModel`, `VerifyArrayUFLRAUnsatCertificate`) lazily instantiates McCarthy's Read-Over-Write and Array Extensionality axioms to prove multi-account ledger map-update conservation and non-interference invariants.
6. **Sovereign Agentic `MCP` (`2025-06-18`) & Quantized Vector Retrieval (`primitives/mcp` `v0.2.0` & `primitives/vector` `v0.2.0`, `rawgo mcp-vector-inspect --self-test`)**:
   - **`primitives/mcp` (`v0.2.0`)**: Upgrades Model Context Protocol (`2025-06-18` / `2025-03-26`) with typed `OutputSchema` + `StructuredContent` (`RegisterTypedTool[In, Out]`, `ValidateStructuredOutput`), bidirectional `elicitation/create` (`CallContext.Elicit`, `109.8 µs/op`) + `sampling/createMessage` + `roots/list`, live `SubscriptionRegistry` (`resources/subscribe`), and HMAC-SHA256 `CapabilityToken` (`AttenuateCapabilityToken`, `WithCapabilityGuard`: **`6.80 µs/op`**, `38 allocs`) enforcing monotonic tool/URI attenuation across sub-agents.
   - **`primitives/vector` (`v0.2.0`)**: Pairs HNSW with `IVFPQIndex` (**`32x` compression** on `128-D` `float32`, zero-mul $O(M)$ `SearchADC`: `280.6 µs/op`), `RaBitQIndex` (`bits.OnesCount64` POPCNT `100.2 µs/op` + two-stage exact rescore `158.8 µs/op` achieving **`0.9567` Recall@10** and **`4.45x`–`7.06x` speedup** vs. float32 scan), inline HNSW predicate pushdown `SearchFiltered` (`167.0 µs/op`), and `FuseReciprocalRank` (`RRF`) hybrid BM25+Vector ranking.
7. **Kearns–Vazirani Discrimination-Tree & Rivest–Schapire $O(\log |w|)$ Active Automaton & Mealy Protocol Learning (`primitives/angluin` `v0.2.0`, `rawgo poincare-vass-sqp-lbm-inspect --self-test`)**:
   - Replaces $O(|w|)$ suffix-closed observation tables with Kearns–Vazirani binary discrimination trees + Rivest–Schapire $O(\log |w|)$ binary-search counterexample breakpoint decomposition, actively inferring canonical minimal DFAs and reactive I/O **Mealy state machines** from black-box protocol / tool-guard oracles.

```go
// Verify a multi-account ledger transfer invariant over McCarthy Arrays + Uninterpreted Fees (QF_AUFLRA)
// bal1 = store(store(bal0, src, select(bal0, src) - amt - fee(amt)), dst, select(bal0, dst) + amt)
res, err := smt.SolveArrayUFLRA([]smt.UFLRAConstraint{
	smt.UGt(smt.UVar("amt"), smt.UInt(0)),
	smt.UGe(smt.UApp("fee", smt.UVar("amt")), smt.UInt(0)),
	smt.UNeq(smt.UVar("src"), smt.UVar("dst")),
	smt.UEq(smt.UVar("bal1"), smt.Store(
		smt.Store(smt.UVar("bal0"), smt.UVar("src"),
			smt.USub(smt.USub(smt.Select(smt.UVar("bal0"), smt.UVar("src")), smt.UVar("amt")), smt.UApp("fee", smt.UVar("amt")))),
		smt.UVar("dst"),
		smt.UAdd(smt.Select(smt.UVar("bal0"), smt.UVar("dst")), smt.UVar("amt")),
	)),
	// Assert conservation violation (select(bal1,src)+select(bal1,dst)+fee(amt) != select(bal0,src)+select(bal0,dst)):
	smt.UNeq(
		smt.UAdd(smt.Select(smt.UVar("bal1"), smt.UVar("src")), smt.Select(smt.UVar("bal1"), smt.UVar("dst")), smt.UApp("fee", smt.UVar("amt"))),
		smt.UAdd(smt.Select(smt.UVar("bal0"), smt.UVar("src")), smt.Select(smt.UVar("bal0"), smt.UVar("dst"))),
	),
})
// res.Sat == false && smt.VerifyArrayUFLRAUnsatCertificate(res.UnsatCertificate) == nil!
_ = err
```

---

## 6.3 Continuous-Time & Rough-Path Quant, `AA-ADMM`, Filter-`SQP`, Moment–SOS, OT/Sheaves & 2D/3D DEC Hodge

| Primitive & Version | Mathematical Engines & Quantitative Capabilities |
| :--- | :--- |
| **`primitives/sde` (`v0.4.0`)** | Fang–Oosterlee **Heston `COS`** (`0 allocs`), Andersen QE, Merton jump-diffusion, American LSM, **Lasry–Lions 1D Mean-Field Games**, **Chen Rough-Path Signatures** $S^{\le M}(X)$, **Lyons–Davie & Depth-3 Lie Log-ODE Rough Differential Equations (`SolveRDEDavie`, `SolveRDELogODE`)**, exact Cholesky fractional Brownian motion, and **Rough Bergomi (`PriceRoughBergomiCall`)**. |
| **`primitives/admm` (`v0.2.0`) & `primitives/sqp` (`v0.2.0`)** | Safeguarded Type-II **Anderson-Accelerated `AA-ADMM`** (**`4.87x` Lasso speedup**), multi-agent parallel `SolveConsensusADMM`, OSQP-style `SolveQPBoxADMM`, and **Powell-damped BFGS Filter-`SQP` with Second-Order Correction (`SOC`)** solving Hock–Schittkowski `HS71` to **`8.88e-15` KKT stationarity** and Curved Rosenbrock without the Maratos effect. |
| **`primitives/mehrotra` (`v0.4.0`), `primitives/sdp` (`v0.2.0`) & `primitives/pdhg` (`v0.2.0`)** | Esfahani–Kuhn **Wasserstein DRO-CVaR** LP, Markowitz QP, Almgren–Chriss execution, **HKM Primal-Dual SDP & Higham–Qi PSD Correlation Repair**, **Restarted `PDHG`** (`1.82e-11` KKT, `30,070x` tighter), **SOS Positivstellensatz** certificates, and **Lasserre Moment–SOS Dual Hierarchies** with Curto–Fialkow flat-extension GNS global minimizer extraction. |
| **`primitives/ot` (`v0.2.0`) & `primitives/sinkhorn` (`v0.3.0`)** | Exact $\varepsilon=0$ Bipartite Network-Simplex Kantorovich OT (`1.62 µs/op`), McCann geodesics, `SWD`, Chizat–Peyré KL-Unbalanced OT, Feydy Debiased Sinkhorn Divergence, log-domain $W_2$ barycenters, and **JKO Variational Wasserstein-2 Fokker–Planck / McKean–Vlasov Flows**. |
| **`primitives/tda` (`v0.3.0`) & `primitives/infogeo` (`v0.2.0`)** | Vietoris–Rips 3-simplex **$H_0..H_2$**, exact Hopcroft–Karp `BottleneckDistance` $d_B$ & Hungarian $W_p$, Persistence Landscapes, **Hansen–Ghrist Cellular Sheaf Cohomology ($H^0/H^1$)**, and SPD Fisher–Rao geodesics $\Sigma_1 \#_t \Sigma_2$ + Amari Legendre duality. |
| **`primitives/fem` (`v0.3.0`)** | 2D P1 Lagrange FEM, Nodal DG, Chebyshev Spectral + **2D & 3D Tetrahedral Discrete Exterior Calculus (`DEC`)** ($d_1 \circ d_0 = 0, d_2 \circ d_1 = 0$, $\star_0..\star_3$), Maxwell curl-div Hodge decompositions (`Decompose3D1Form`, `Decompose3D2Form`), and 3D `(FX × Tenor × Credit)` arbitrage cube analysis. |
| **`primitives/evt` (`v0.2.0`) & `primitives/copula` (`v0.2.0`)** | Generalized Pareto Peaks-Over-Threshold (`GPD POT`), Kupiec POF + Christoffersen + Basel Traffic-Light VaR backtesting, and Student-$t$ copula tail-dependence $\lambda_L$. |

---

## 6.4 The Exact Monetary Boundary (`math/big.Rat` $\to$ `int64` Minor Units)

> [!IMPORTANT]
> **Hard FinTech Invariant**: IEEE-754 `float64` outputs from stochastic/rough PDEs, interior-point SDP/Lasserre/SQP/ADMM solvers, Sinkhorn JKO flows, TDA sheaves, or 3D DEC cubes **never** touch `primitives/ledger` account balances directly.

`mvc/packs/commerce` enforces two exact rational conversion laws across the quant-to-ledger boundary:
1. **Conservative Directional Ceiling for Risk & Margin Holds**: Continuous DRO-CVaR, Rough Bergomi, Lasserre SOS, Wasserstein barycenter, Cellular Sheaf, and 3D DEC arbitrage metrics convert to exact `math/big.Rat` and round toward $+\infty$ (`ceil`) into `int64` minor units—guaranteeing regulatory collateral reserves never under-collateralize by a fractional cent.
2. **Zero-ULP Conservation for Order Slicing**: When slicing an odd prime parent order ($S_{\text{parent}} = 1{,}000{,}003$ minor units) across $N$ execution buckets, legs $1..N-1$ apply exact `math/big.Rat` **banker's round-half-to-even** and leg $N$ absorbs the exact integer remainder so $\sum_{k=1}^N s_k \equiv S_{\text{parent}}$ identically (independently verified in the browser via ES2020 `BigInt`).

---

## 6.5 Girard `ILL` Linear Sagas, Exact WSTS `VASS` Coverability, Karp–Miller / Siphon-Trap Petri Net Settlement, Timed Automata `ExtraLUPlus`, Octagon Abstract Interpretation, LTL Büchi Lasso Checking & Accountable HotStuff

- **Resource-Sensitive Settlement Sagas, Exact WSTS Infinite-State `VASS` & Karp–Miller / Siphon-Trap Petri Net Certification (`sessiontype`, `workflow`, `mtl`, `vass`, `petri` `v0.2.0`)**: `sessiontype.ProveLinearSequent` proves settlement contracts in **Girard's Intuitionistic Linear Logic (`ILL`)** (forbidding Weakening leaks and Contraction double-spends) with Honda–Yoshida–Carbone MPST deadlock-freedom; `vass` (`v0.2.0`) decides exact infinite-state **Well-Structured Transition System (`WSTS`) upward-closed antichain backward coverability** (`DecideBackwardCoverabilityVASS`), Karp–Miller/Rackoff boundedness witnesses (`AnalyzeVASSBoundedness`), and Farkas marking-equation infeasibility pruning; `petri` (`v0.2.0`) constructs finite **Karp–Miller $\omega$-coverability trees** (`BuildKarpMillerTree`, `DecideCoverability`), extracts **Farkas–Fourier–Motzkin minimal semipositive $P$- and $T$-invariants** (`ComputeMinimalPInvariants`), and applies **Commoner's Siphon-Trap Theorem** (`CertifyAtomicSettlementPetriNet`) to prove deadlock-freedom and token conservation on atomic CLS PvP settlement nets; post-send network ambiguity transitions tokens fail-closed into **`StatusQuarantined`** awaiting out-of-band oracle (`camt.053.001.10` / dual-officer) reconciliation under quantitative **Metric Temporal Logic (`mtl`)** SLA robustness.
- **Symbolic Protocol Verification, Timed Automata `ExtraLUPlus`, Relational Octagons & LTL Büchi Model Checking (`pdr`, `bft`, `timedauto`, `absinterp`, `buchi` `v0.2.0`)**: `ProveProtocolPDR` (`22.05 ms/op`) synthesizes minimal inductive invariants and $k$-induction proofs; `bft` model-checks multi-view **HotStuff `SafeNode` / `LockedQC` safety** (`2,623` states in `1.85 ms/op`) and extracts slashable fork culprits (`ExtractAccountableForkEvidence` $\ge f+1$ double-signers); `timedauto` (`v0.2.0`) verifies real-time SLA automata over Alur–Dill `ClockZoneDBM` zones with Behrmann–Bouyer–Larsen–Pelánek `NormalizeExtraLUPlus` (`LU`-extrapolation + dead-clock reduction: **`314 µs/op`**) and synthesizes concrete rational delay counterexamples (`VerifyTimedSafetyWithWitness` + `ReplayConcreteTimedTrace`); `absinterp` (`v0.2.0`) proves two-variable conservation invariants via Miné's Relational Octagon domain ($\pm x_i \pm x_j \le c$, `StrongClosure` `2.27 µs/op`); and `buchi` (`v0.2.0`) compiles arbitrary LTL (`U`, `R`, `G`, `F`, `X`) to Büchi automata and runs two-color Nested DFS (`ModelCheckLTL` `238.7 µs/op`) synthesizing verified **prefix + lasso** starvation counterexamples.

---

## 6.6 Differentiable SciComp, `D2Q9` `MRT` Lattice-Boltzmann CFD, Ruge–Stüben `AMG`, 5th-Order Borges `WENO-Z` Euler, 3D Octree `FMM`, Adaptive `ETDRK4`, 6D/10D Tensor-Train `TT-ALS`, Nodal `DG`, `MGRIT`, NUTS & Optimal Control

| Engine | Capabilities & Measured Accuracy / Performance |
| :--- | :--- |
| **`primitives/tensor` (`v0.3.0`)** | Forward-mode `Dual`, step-size-free **Fike–Alonso `HyperDual` exact 2nd-order Hessians**, reverse-mode Wengert tapes with implicit differentiation through `LinearSolve` ($\bar{A} = -\bar{X} X^\top$) and `CholeskyLogDet`, plus parallel `PrefactoredBatchSolve` (**`8.87x` speedup** at $128 \times 128$, `9.01 µs/op`). |
| **`primitives/lbm` (`v0.2.0`) & `primitives/fvm` (`v0.2.0`)** | **2D `D2Q9` BGK & Multiple-Relaxation-Time (`MRT`) Lattice-Boltzmann Navier–Stokes** validated against analytical Poiseuille channel flow and Ghia–Ghia–Shin lid-driven cavity vortex benchmarks at **`3.24e-13` mass conservation**, plus 2D MUSCL–Hancock Toro `HLLC` compressible Euler (`< 1e-12` conservation) & Audusse well-balanced 2D Shallow-Water (`< 1e-14` Lake-at-Rest). |
| **`primitives/multigrid` (`v0.2.0`) & `primitives/weno` (`v0.2.0`)** | **Ruge–Stüben Algebraic Multigrid (`BuildAMGHierarchy`, `SolveAMG`, `SolveAMGCG`)** achieving mesh-independent **4–7 iteration convergence to `< 1e-10`** residual on $10^4\times$ discontinuous jumping-conductivity elliptic PDEs + geometric Full Multigrid (`SolveFMG2D`) + **5th-order Borges `WENO-Z` (`order 5.09`)** characteristic reconstruction with Toro **`HLLC`** Riemann solver & `SSP-RK3` (`SolveEuler1DWENOZ`, Sod shock-tube $L^1$ $\rho$ error **`0.22%`**, conservation defect **`3.8e-14`**). |
| **`primitives/fmm` (`v0.2.0`) & `primitives/tucker` (`v0.2.0`)** | 3D Adaptive Octree Greengard–Rokhlin & Black-Box Chebyshev Fast Multipole (`Solve3DLaplaceFMM`, `Solve3DScreenedYukawaFMM`, `Solve3DChebyshevFMM` with `P2M`/`M2M`/`M2L`/`L2L`/`L2P`, **`15.6 ms/op`** on 1,024 bodies, $< 10^{-7}$ relative $L^2$ error, empirical $O(N)$ scaling) + Oseledets **Tensor-Train (`TTTensor`, `TTSVD`, `TTRound`, `TTDot`, `TTOperator`, `SolveTTALS`)** solving 6D $16^6$ (**`218 ms/op`**) & 10D $16^{10}$ elliptic/basket PDEs with **`> 14,500x` compression** and **`< 10^{-11}`** relative Frobenius error. |
| **`primitives/etdrk4` (`v0.2.0`)** | Adaptive **Krogstad `IntegrateAdaptiveETDRK43`** (4th-order + embedded 3rd-order `FSAL`, complex contour $\varphi_1..\varphi_3$), 2D periodic `Solve2DAllenCahnETDRK4` & `Solve2DGrayScottETDRK4`, and 1D Fourier **`SolveMertonJumpPIDEETDRK4`** (**`8.72 ms/op`**, $< 10^{-5}$ vs. exact Merton jump-diffusion series). |
| **`primitives/dg` (`v0.2.0`) & `primitives/parareal` (`v0.2.0`)** | Hesthaven–Warburton **Nodal LGL Discontinuous Galerkin** ($P \in [1,6]$, Toro `HLLC` + Cockburn–Shu `TVB` + Zhang–Shu positivity `SSPRK3`: **`70.1 µs/op`, `0 B/op`, `0 allocs/op`** per step; `SimulateLiquidityShockWaveDG`) + concurrent **Parareal** (`14.30 ms/op`, bit-exact across worker counts) and multi-level **`FAS` `MGRIT`** (`F`/`FCF`-relaxation, `28.70 ms/op`). |
| **`primitives/sim` (`v0.3.0`)** | **$O(\sqrt{N})$-Checkpointed Hager–Pontryagin Continuous-Time ODE Adjoints** (`98.1 µs/op` storing 16 checkpoints for $N=256$ RK4 steps) and multi-chain **Hoffman–Gelman `NUTS`** (`203.2 µs/op`) with split-$\hat{R}$ and bulk ESS. |
| **`primitives/symplectic` (`v0.2.0`)** | Störmer–Verlet & 4th-order Yoshida symplectic integrators + variational tangent propagation + two-pass DGKS **Benettin–QR Lyapunov Spectrum** (`1.20 ms/op` on chaotic Hénon–Heiles, $\sum_i \lambda_i = 0$). |
| **`primitives/eikonal` (`v0.2.0`) & `primitives/control` (`v0.3.0`)** | Crandall–Lions monotone 4-order Zhao fast-sweeping 2D **Viscosity `HJB` & `HJI` Reach-Avoid** PDEs (`15.35 ms/op`), continuous-time **$H_\infty$ Differential Game `GARE`** (`1.29 ms/op`), and **Spectral Koopman `EDMD`/`EDMDc` + Lifted Koopman–LQR** (`388.9 µs/op`). |

---

## 6.7 Frontier Wave IV (`mvc/v1.4.0`): Crisp-Cohesive Modal HoTT, `DEL`/`BMS`, Cellular Sheaves, JKO $W_2$ Flows, Koopman Control & Lasserre Moment–SOS

Wave IV (`rawgo cohesive-inspect --self-test [--json]`) delivers:
1. **Crisp-Cohesive Modal HoTT (`gentzen` `v0.5.0`, `5.99 ms/op`)**: Dual-context $\Delta \mid \Gamma \vdash t : A$, necessity comonad $\Box A$ (Modal K/T/4), lax possibility $\Diamond A$, non-collapse refutation ($A \not\to \Box A$), crisp modal univalence ($\text{transp}(\text{box}(\text{ua}(\text{not})), \text{true}) \equiv \text{false}$), and `BoxPathEquiv`.
2. **Dynamic Epistemic Logic & BMS Product Updates (`kripke` `v0.4.0`, `1.05 ms/op`)**: Plaza `PAL` + Moore's Paradox, $n$-agent $k$-muddy Muddy Children (`16 -> 15 -> 11 -> 5 -> 4`), Baltag–Moss–Solecki $M \otimes \mathcal{A}$ private/wiretap updates, Paige–Tarjan bisimulation quotient (`6 -> 2`), and dynamic justification $[t!F]\psi$.
3. **Hansen–Ghrist Cellular Sheaf Cohomology (`tda` `v0.3.0`, `226.5 µs/op`)**: $\delta^1 \circ \delta^0 = 0$, Hodge sheaf Laplacians $L_{\mathcal{F}}^0, L_{\mathcal{F}}^1$, twisted Möbius & $SO(2)$ holonomy ($\dim H^0 = 0, \dim H^1 = 1$), sheaf heat diffusion, and multi-oracle consensus obstructions.
4. **JKO Wasserstein-2 Flows (`sinkhorn` `v0.3.0`, `184.61 ms/op`), Koopman `EDMD`/LQR (`control` `v0.3.0`, `388.9 µs/op`) & Lasserre Moment–SOS (`mehrotra` `v0.4.0`, `1.13 ms/op`)**: Monotone free-energy Fokker–Planck/McKean–Vlasov flows, `2.00e-15` slow-manifold Koopman prediction + nonlinear stabilization, and Curto–Fialkow flat-extension Henrion–Lasserre GNS global minimizer extraction.

---

## 6.8 Frontier Wave V (`mvc/v1.5.0`): Real-Cohesive HoTT Adjoint Triple, Probabilistic DEL (`PDEL`), 3D Tetrahedral DEC Hodge & Rough Differential Equations / Rough Bergomi

Wave V (`rawgo real-cohesive-inspect --self-test [--json]`) elevates RawGo's mathematical foundations to smooth/discrete cohesion, Bayesian epistemic-market microstructure, 3D differential-form electromagnetism/arbitrage, and rough-path stochastic analysis:

1. **Shulman's 3-Modality Real-Cohesive HoTT Adjoint Triple ($\Pi_{\text{shape}} \dashv \flat \dashv \sharp$, `primitives/gentzen` `v0.6.0` — `10,716,243 ns/op`, `17,604,050 B/op`, `92,336 allocs/op`)**:
   - Extends the dual-context cubical univalent kernel with cohesive **Shape** (`ShapeType` $\Pi_{\text{shape}} A$), coreflective discrete **Flat** (`FlatType` $\flat A$), and codiscrete **Sharp** (`SharpType` $\sharp A$, crisp-only `Unsharp` / `LetSharpCrisp` rejecting illicit cohesive $\sharp A \to A$ with `ErrSharpCohesiveElimForbidden`).
   - Machine-checks **Adjunction 1** $(\Pi_{\text{shape}} A \to \flat B) \simeq (A \to \flat B)$ (`ShapeFlatAdjunctionEquiv`), **Adjunction 2** $(\flat A \to B) \simeq_{\text{crisp}} (A \to \sharp B)$ (`FlatSharpCrispHomEquiv`), discrete preservation $\Pi_{\text{shape}}(\text{Bool}) \simeq \text{Bool}$ (`ShapeBoolEquiv`), **Real-Cohesion Interval Contraction** $\Pi_{\text{shape}}(\mathbb{I}) \simeq \mathbf{1}$ (`ShapeIntervalContractibleEquiv`), and no-retraction separation (`VerifyRealCohesiveSuite`).
2. **Kooi–van Benthem Probabilistic Dynamic Epistemic Logic (`PDEL`, `primitives/kripke` `v0.5.0` — `90,469 ns/op`, `62,096 B/op`, `822 allocs/op`)**:
   - Evaluates Fagin–Halpern–Megiddo / Kooi linear probability inequalities $\sum_k c_k P_a(\varphi_k) \ge b$ (`PDELLinearProb`), zero-division-free polynomial conditional probability operators (`PDELCondProbAtLeast` / `PDELCondProbEquals`), and van Benthem–Gerbrandy–Kooi three-factor Bayesian action-model product updates (`ProbabilisticProductUpdate`: $\mu'_{a,(w,e)}(u,f) \propto \mu_{a,w}(u)\cdot\text{preProb}(f,u)\cdot\Phi_{a,e}(f)$).
   - Certifies **Monty Hall PDEL** (`VerifyMontyHallPDEL`: $P_{\text{player}}(\text{switch\_wins}) = 2/3$ vs. protocol-blind `Latecomer` $1/2$) and **Glosten–Milgrom (1985) Adverse-Selection Market Microstructure** (`VerifyGlostenMilgromPDEL`: monotone bid-ask spread widening with insider fraction $\alpha$ and Bayesian martingale conservation $\mathbb{E}[\mu_{\text{post}}] = \mu_{\text{prior}}$).
3. **3D Tetrahedral Discrete Exterior Calculus (`DEC 3D`, `primitives/fem` `v0.3.0` — `501,937 ns/op`, `99,840 B/op`, `52 allocs/op`)**:
   - Oriented 3D tetrahedral meshes (`SimplicialComplex3D`) with exact discrete exterior derivatives $\|d_1 \circ d_0\|_\infty = 0$ and $\|d_2 \circ d_1\|_\infty = 0$, strictly positive $\star_0..\star_3 > 0$ with entropic SPD calibration, 3D Maxwell curl-div Hodge decompositions (`Decompose3D1Form` isolating the $\beta_1 = 1$ harmonic handle circulation on `BuildSolidTorusComplex3D`, and `Decompose3D2Form` isolating the $\beta_2 = 1$ harmonic trapped cavity flux on `BuildHollowCavityShellComplex3D`), and `Analyze3DCrossTenorArbitrageCube` over 3D `(FX × Tenor × Credit-Tier)` tetrahedral lattices.
4. **Lyons–Davie & Lie Log-ODE Rough Differential Equations & Rough Bergomi (`primitives/sde` `v0.4.0` — `4,934,749 ns/op`, `1,666,051 B/op`, `68,493 allocs/op`)**:
   - Solves $dY_t = V_0(Y_t)\,dt + \sum_{i=1}^d V_i(Y_t)\,d\mathbf{X}_t^i$ via Step-2/3 `SolveRDEDavie` and Depth-3 Dynkin–Hall Lie-algebraic `SolveRDELogODE`, certifying `VerifyPureLevyAreaRDEConvergence` where pure Lévy-area oscillations drive nontrivial Lie-bracket $[V_1, V_2]$ drift while naive Euler–Maruyama remains stuck at zero!
   - Adds exact Mandelbrot–Van Ness Cholesky fractional Brownian motion (`SimulateFractionalBrownianMotion`, $H \in (0,1)$) and Romano–Touzi variance-reduced **Rough Bergomi (`PriceRoughBergomiCall`)** capturing steep short-dated rough volatility smiles ($H \approx 0.14$).

---

## 6.9 Frontier Wave VI (`mvc/v1.6.0`): Riehl–Shulman Directed Simplicial HoTT, Miné Relational Octagons, LTL Büchi Lasso Checking, Shock-Capturing Nodal `DG` & Parallel-in-Time `MGRIT`

Wave VI (`rawgo directed-dg-inspect --self-test [--json]`) extends RawGo to irreversible causal state transitions, relational static loop analysis, $\omega$-regular liveness counterexample synthesis, shock-capturing hyperbolic conservation laws, and parallel-in-time PDE integration:

1. **Riehl–Shulman Simplicial / Directed Type Theory (`primitives/gentzen` `v0.7.0` — `4,931,574 ns/op`, `756,409 B/op`, `3,635 allocs/op`)**:
   - Introduces the strict bounded distributive lattice **directed interval** $\mathbb{2}$ (`0 <= 1` with **no** involution $1-i$, rejecting time-reversal maps via `ErrNonMonotoneDirectedMap`), simplices $\Delta^1, \Delta^2, \Delta^3$ (`VerifyCosimplicialIdentities` $\delta^j \circ \delta^i = \delta^i \circ \delta^{j-1}$), inner-horn **Segal composition** $\Lambda^2_1(A) \to \Delta^2(A)$ (`ComposeDirected`, `VerifySegalCondition`, associative 3-simplex `ComposeDirected3`), maximal reversible groupoid core $A^\simeq \subseteq A$ (`ExtractReversibleCore` isolating unidirectional settlement finality from reversible holds), and `CovariantFibration` + `VerifyDirectedYoneda` (`46.1 µs/op`).
2. **Miné's Relational Octagon Abstract Interpretation (`primitives/absinterp` `v0.2.0` — `2,274 ns/op` closure / `49,641 ns/op` conservation loop)**:
   - Tracks two-variable invariants $\pm x_i \pm x_j \le c$ over $2n \times 2n$ coherent DBMs (`OctagonState`), enforcing exact integer tightening $\lfloor m_{i,\bar{i}}/2 \rfloor + \lfloor m_{\bar{j},j}/2 \rfloor$ (`StrongClosure`), Miné Theorem 5 pre-closure widening $\nabla$ (`WidenOctagon` preventing non-terminating oscillation) & narrowing $\Delta$ (`NarrowOctagon`), and `VerifyConservationLoopOctagon` certifying $a + b = C \wedge a \ge 0 \wedge b \ge 0$ across unbounded transfer loops where non-relational intervals lose conservation completely.
3. **LTL-to-Büchi Tableau & Two-Color Nested DFS Lasso Synthesis (`primitives/buchi` `v0.2.0` — `90,440 ns/op` tableau / `238,670 ns/op` settlement suite)**:
   - Compiles arbitrary LTL (`U`, `R`, `G`, `F`, `X`) via Gerth–Peled–Vardi–Wolper on-the-fly tableau (`BuildGPVWTableau` + counting `DegeneralizeGBA` $\to$ `LTLToBuchi`) and checks synchronous product $K \otimes \mathcal{A}_{\neg\varphi}$ using Courcoubetis–Vardi–Wolper–Yannakakis Blue/Red **Nested DFS** (`ModelCheckLTL`), synthesizing machine-verified **prefix + cyclic lasso** counterexamples (`VerifyLassoCounterexample`) on unscheduled settlement queues (`VerifySettlementLivenessSuite`).
4. **Hesthaven–Warburton Nodal LGL Discontinuous Galerkin (`primitives/dg` `v0.2.0` — `70,119 ns/op`, `0 B/op`, `0 allocs/op` per step)**:
   - High-order $P \in [1,6]$ Legendre–Gauss–Lobatto nodal basis (`BuildReferenceElement`, Vandermonde $\mathcal{V}$, $D_r = \mathcal{V}_r \mathcal{V}^{-1}$, `LIFT`), Toro two-shock **`HLLC`** contact-preserving Riemann flux, Cockburn–Shu **`TVB` `minmod`** slope limiter, Zhang–Shu **positivity-preserving** limiter + 3-stage **`SSPRK3`**, and `SimulateLiquidityShockWaveDG` benchmarked against exact Stoker dam-break Riemann solutions with exact mass conservation ($10^{-15}$).
5. **Concurrent Parareal & Multi-Level `FAS` `MGRIT` (`primitives/parareal` `v0.2.0` — `14,299,134 ns/op` Parareal / `28,701,338 ns/op` `MGRIT`)**:
   - Bounded-worker `SolvePararealConcurrent` (bit-exact deterministic slice updates independent of worker count, converging to machine precision in $\le K$ iterations at $k=N_t$) and nonlinear **Full Approximation Scheme (`FAS`) `MGRIT`** (`SolveMGRITTwoLevel`, `SolveMGRITMultiLevel` with `F`- and `FCF`-relaxation, `VerifyPinTContractionSuite` demonstrating strict `FCF < F` residual contraction).

---

## 6.10 Frontier Wave VII (`mvc/v1.7.0`): Homotopy Pushouts, Torus $T^2$ & Mayer–Vietoris Cohomology, Timed Automata `ExtraLUPlus`, 3D Octree `FMM`, Adaptive `ETDRK4` Merton Jump-PIDE & 6D/10D Tensor-Train `TT-ALS` PDEs

Wave VII (`rawgo pushout-tt-inspect --self-test [--json]`) extends RawGo's formal-methods and scientific-computing stack across synthetic higher-inductive cohomology, real-time clock-zone model checking, linear-scaling 3D $N$-body solvers, stiff jump-diffusion PIDEs, and curse-of-dimensionality-breaking tensor networks:

1. **Homotopy Pushouts, Suspension $\Sigma A$, Torus $T^2$ & Mayer–Vietoris Torsion (`primitives/gentzen` `v0.8.0` — `319,000 ns/op` (`319 µs/op`) Mayer–Vietoris)**:
   - Extends the cubical univalent kernel with general Higher Inductive **Homotopy Pushouts** $A \xleftarrow{f} C \xrightarrow{g} B$ (`PushoutType`, `PushInl`, `PushInr`, `PushGlue(c, i)`, dependent `ElimPushout` reducing strictly on endpoints and `apd` along `push(c)`), **Suspension** $\Sigma A := \mathbf{1} \sqcup^A \mathbf{1}$ (`SuspNorth`, `SuspSouth`, `SuspMerid`, constructively proving $\Sigma\mathbf{2} \simeq S^1$ via `SuspensionBoolS1Equiv`), and the **2-Torus** $T^2$ (`TorusBase`, `TorusLoopP`, `TorusLoopQ`, 2-cell `TorusSurf(i, j)` proving $\pi_1(T^2) \cong \mathbb{Z} \times \mathbb{Z}$ commutativity vs. the non-abelian figure-eight wedge $S^1 \vee S^1$ over $D_4$ via `VerifyTorusVsFigureEightWedge`).
   - Computes integral homology and torsion of glued CW complexes via **Smith Normal Form** (`ComputeMayerVietorisPushout`, certifying $S^2$, $T^2$, and $\mathbb{R}P^2$ $\mathbb{Z}/2\mathbb{Z}$ torsion in `VerifyHomotopyPushoutTorusSuite`).
2. **Alur–Dill Timed Automata `ExtraLUPlus` & Concrete Rational Counterexamples (`primitives/timedauto` `v0.2.0` — `314,000 ns/op` (`314 µs/op`))**:
   - Upgrades `ClockZoneDBM` symbolic reachability with Behrmann–Bouyer–Larsen–Pelánek location-sensitive lower/upper bound **`NormalizeExtraLUPlus`** (plus dead-clock elimination, achieving dramatic zone-graph reduction while remaining 100% sound & complete for safety), concrete rational delay trace synthesis (`VerifyTimedSafetyWithWitness` + `ReplayConcreteTimedTrace`), multi-component `ComposeTimedAutomataProduct`, and `VerifySettlementSLATimedSuite`.
3. **3D Adaptive Octree Greengard–Rokhlin & Black-Box Chebyshev Fast Multipole (`primitives/fmm` `v0.2.0` — `15,600,000 ns/op` (`15.6 ms/op`) on 1,024 bodies)**:
   - Implements adaptive 8-child octree partitioning (Morton `uint64` Z-order keys, 26-neighbor `U`-list & 189-cell `V`-list MAC separation) with full `P2M` $\to$ `M2M` $\to$ `M2L` $\to$ `L2L` $\to$ `L2P + P2P` operators (`Solve3DLaplaceFMM`, `Solve3DScreenedYukawaFMM`, kernel-independent `Solve3DChebyshevFMM`) over a bounded worker pool, achieving **$< 10^{-7}$ relative $L^2$ error** against exact $O(N^2)$ sums and verified empirical $O(N)$ scaling.
4. **Adaptive Krogstad `ETDRK43`, 2D Periodic PDEs & 1D Merton Jump-Diffusion PIDE (`primitives/etdrk4` `v0.2.0` — `8,720,000 ns/op` (`8.72 ms/op`))**:
   - Evaluates $\varphi_1, \varphi_2, \varphi_3$ stably near $z \to 0$ via 32-point complex contour integration, pairing adaptive step-size `IntegrateAdaptiveETDRK43` (4th-order Krogstad + embedded 3rd-order `FSAL`), 2D spectral `Solve2DAllenCahnETDRK4` (monotone Ginzburg–Landau energy decay) & `Solve2DGrayScottETDRK4` reaction-diffusion Turing patterns, and 1D Fourier `SolveMertonJumpPIDEETDRK4` (**$< 10^{-5}$ error** vs. analytical Merton series).
5. **Oseledets Tensor-Train (`TT`) & 6D/10D `TT-ALS` Elliptic PDE Solver (`primitives/tucker` `v0.2.0` — `218,000,000 ns/op` (`218 ms/op`) 6D $16^6$)**:
   - Represents $d$-dimensional arrays as rank-$(r_{k-1}, n_k, r_k)$ core chains (`TTTensor`, `TTSVD`, $O(d n r^3)$ `TTRound`, exact Krylov-ready `TTDot`, matrix-product `TTOperator`), enabling alternating linear scheme **`SolveTTALS`** to solve 6D ($16^6 = 16.7\text{M}$ grid points) and 10D ($16^{10} \approx 1.1 \times 10^{12}$ grid points) coupled elliptic/basket PDEs with **`> 14,500x` memory compression** and **`< 10^{-11}` relative Frobenius error**.

---

## 6.11 Frontier Wave VIII (`mvc/v1.8.0`): Synthetic Hopf Fibration, James Construction & Serre Spectral Sequence, Karp–Miller / Siphon-Trap Petri Net Settlement, Ruge–Stüben `AMG`, 5th-Order Borges `WENO-Z` 1D Euler & Faugère $F_4$ Gröbner Bases

Wave VIII (`rawgo hopf-amg-weno-inspect --self-test [--json]`) extends RawGo's mathematical and scientific frontier across synthetic unstable homotopy & spectral sequences, vector-addition/Petri atomic settlement invariants, mesh-independent algebraic multigrid on $10^4\times$ discontinuous media, 5th-order shock-capturing gas dynamics, and sparse matrix computational algebraic geometry:

1. **Synthetic Hopf Fibration $S^1 \hookrightarrow S^3 \xrightarrow{\eta} S^2$, James Reduced Product $J(A)$ & Serre Spectral Sequence (`primitives/gentzen` `v0.9.0`)**:
   - Constructs the synthetic **Hopf fibration** $S^1 \hookrightarrow S^3 \xrightarrow{\eta} S^2$ via univalent $S^1$-principal fiber transport over $\Sigma S^1 \simeq S^2$ with Hopf invariant $H(\eta) = 1$ ($\pi_3(S^2) \cong \mathbb{Z}$), **James reduced product** $J(A)$ verifying the suspension splitting $\Sigma J_m(S^1) \simeq \bigvee_{k=1}^m S^{k+1}$, and an exact `*big.Rat` **Serre / filtered cochain spectral sequence engine** (`ComputeSpectralSequence`: $E_r^{p,q} \Rightarrow H^{p+q}(E;\mathbb{Q})$) separating $S^3$ (`[1, 0, 0, 1]` via nontrivial transgression $d_2 : E_2^{0,1} \xrightarrow{\sim} E_2^{2,0}$) from the trivial product $S^2 \times S^1$ (`[1, 1, 1, 1]` where $d_2 = 0$) and quaternionic Hopf $S^3 \hookrightarrow S^7 \to S^4$ via nontrivial $d_4$.
2. **Karp–Miller $\omega$-Coverability, Farkas $P$-/$T$-Invariants & Commoner Siphon-Trap Atomic PvP (`primitives/petri` `v0.2.0`)**:
   - Builds finite **Karp–Miller $\omega$-coverability trees** (`BuildKarpMillerTree`, `DecideCoverability` over unbounded VASS/Petri nets), computes exact **Farkas–Fourier–Motzkin minimal semipositive $P$- and $T$-invariants** (`ComputeMinimalPInvariants`), and certifies deadlock-free atomic PvP settlement nets via **Commoner's Siphon-Trap Theorem** (`CertifyAtomicSettlementPetriNet`: every minimal nonempty siphon contains a marked trap).
3. **Ruge–Stüben Algebraic Multigrid (`AMG`) & Geometric Full Multigrid (`FMG`) (`primitives/multigrid` `v0.2.0`)**:
   - Implements classical Ruge–Stüben C/F strength-of-connection splitting, direct/standard Galerkin coarse-grid operators $A_c = R A_f P$, and V-cycle / preconditioned CG solvers (`BuildAMGHierarchy`, `SolveAMG`, `SolveAMGCG`) achieving **mesh-independent 4–7 iteration convergence to `< 1e-10` residual** on $10^4\times$ jumping-conductivity elliptic PDEs where geometric smoothers stall, alongside $O(N)$ geometric Full Multigrid (`SolveFMG2D`).
4. **5th-Order Borges `WENO-Z` Characteristic Reconstruction & 1D Compressible Euler `HLLC` Shock-Tube (`primitives/weno` `v0.2.0`)**:
   - Pairs 5th-order Borges–Carmona–Costa–Don **`WENO-Z`** (`$\tau_5 = |\beta_0 - \beta_2|$`, verified smooth convergence **`order 5.09`** without critical-point order loss) in local Roe characteristic variables with Toro's contact-preserving **`HLLC`** Riemann solver and 3-stage `SSP-RK3` (`SolveEuler1DWENOZ`), resolving the Sod shock tube (rarefaction + contact discontinuity + shock) with **`0.22%` $L^1$ density error** and **`3.8e-14` mass/momentum/energy conservation defect**.
5. **Faugère $F_4$-Style Sparse Macaulay Matrix Gröbner Bases & Quotient Algebras (`primitives/grobner` `v0.2.0`)**:
   - Executes symbolic S-polynomial preprocessing and sparse Macaulay matrix Gaussian elimination over exact `*big.Rat` (`ComputeGrobnerF4` with Gebauer–Möller criteria), Rabinowitsch-trick radical ideal membership proofs (`ProveRadicalIdealMembership`), and quotient-algebra basis/multiplication-table extraction (`AnalyzeQuotientAlgebra`).

---

## 6.12 Frontier Wave IX (`mvc/v1.13.0`): Freudenthal Suspension, $K(G,n)$ & Cup-Product Cohomology Ring, Knuth–Bendix Completion, Inductive/$A^*$ Process Mining, HKM `SDP`, Restarted `PDHG` & 2D MUSCL-HLLC Euler / Audusse Well-Balanced `SWE`

Wave IX (`rawgo freudenthal-sdp-fvm-inspect --self-test [--json]`) crowns RawGo's mathematical, logical, operational-mining, optimization, and scientific-computing stack across stable homotopy & multiplicative cohomology rings, equational completion, event-log conformance mining, conic/first-order optimization, and 2D shock-capturing / well-balanced finite-volume conservation laws:

1. **Freudenthal Suspension Theorem ($\pi_n(S^n)\cong\mathbb{Z}$, $\pi_4(S^3)\cong\mathbb{Z}/2\mathbb{Z}$), Eilenberg–MacLane $K(G,n)$ & Alexander–Whitney Cup-Product Cohomology Ring $H^*(X;\mathbb{Z})$ (`primitives/gentzen` `v0.10.0`)**:
   - Certifies the synthetic **Freudenthal Suspension Theorem** (`2n`-connected suspension map $\sigma : \pi_k(X) \to \pi_{k+1}(\Sigma X)$, constructively proving $\pi_n(S^n) \cong \mathbb{Z}$ and the first stable stem $\pi_4(S^3) \cong \mathbb{Z}/2\mathbb{Z}$ generated by $\Sigma\eta$), **Eilenberg–MacLane spaces** $K(G,n)$ (**`10.89 ms/op`**), and the **Alexander–Whitney cellular diagonal & graded cup-product cohomology ring** $H^*(X;\mathbb{Z})$ (**`186.6 µs/op`**) separating the complex projective plane $\mathbb{C}P^2$ ($x^2 = y$, non-trivial Hopf attaching map) from the wedge $S^2 \vee S^4$ ($x^2 = 0$) despite identical additive homology groups $H_k \cong (\mathbb{Z}, 0, \mathbb{Z}, 0, \mathbb{Z})$.
2. **Lexicographic/Knuth–Bendix Reduction Orderings (`LPO`/`KBO`) & Standard/Unfailing Equational Completion (`primitives/knuthbendix` `v0.2.0`)**:
   - Implements `CompareLPO` and weight-consistent `CompareKBO` (**`3.17 µs/op`**), Huet–Lévy interreduced `CompleteEquationalTheory` automatically deriving the **10-rule convergent canonical group rewrite system** from the 3 group axioms in **`5.00 ms/op`**, and Bachmair–Dershowitz–Plaisted **unfailing completion** handling unorientable commutativity $x \cdot y = y \cdot x$ (**`28.97 ms/op`**).
3. **Leemans Inductive Miner & Van der Aalst $A^*$ Optimal Trace Alignment (`primitives/processmine` `v0.2.0`)**:
   - Discovers sound block-structured process trees (`seq`, `xor`, `parallel`, `loop`) from operational/settlement event logs via `DiscoverProcessTreeInductive` (**`61.94 µs/op`**), computes provably minimal-cost synchronous/model/log move alignments against Petri nets via $A^*$ search (`AlignTraceAStar`: **`79.04 µs/op`**), and scores fitness/precision/simplicity via `EvaluateConformanceSuite` (**`322.6 µs/op`**).
4. **Helmberg–Rendl–Vanderbei–Wolkowicz (`HKM`) Primal-Dual `SDP`, PSD Correlation Repair & SOS Certificates (`primitives/sdp` `v0.2.0`)**:
   - Solves primal-dual semidefinite programs via Mehrotra predictor-corrector `HKM` scaling (`SolveSDPPrimalDual`: **`1.79 ms/op`**), repairs broken non-PSD empirical market correlation matrices to the nearest unit-diagonal PSD correlation matrix (`RepairCorrelationMatrixSDP`: **`3.57 ms/op`**), and extracts Gram-matrix polynomial non-negativity witnesses (`CertifyPolynomialSOS`: **`4.04 ms/op`**).
5. **Applegate–Hinder–Lu–Lubin Adaptive Restarted `PDHG` for Large-Scale LP, Box-QP & 2D ROF Total-Variation (`primitives/pdhg` `v0.2.0`)**:
   - Eliminates $O(n^3)$ Cholesky/LU matrix factorizations via matrix-free Chambolle–Pock primal-dual steps with normalized-duality-gap **adaptive Halpern/average restarts**, solving LPs in **`1.31 ms/op`** to **`1.82e-11` KKT residual — `30,070x` tighter** than un-restarted PDHG at 1,500 iterations (`SolveLPRestartedPDHG`), alongside `SolveBoxQPRestartedPDHG` (**`220.5 µs/op`**) and 2D Rudin–Osher–Fatemi `Denoise2DTVPDHG` (**`4.81 ms/op`**).
6. **2D MUSCL–Hancock Toro `HLLC` Compressible Euler & Audusse Well-Balanced 2D Shallow-Water (`primitives/fvm` `v0.2.0`)**:
   - Solves 2D compressible ideal-gas Euler equations via 2nd-order van Leer/minmod MUSCL–Hancock reconstruction and contact-preserving **`HLLC`** fluxes (`Solve2DEulerMUSCLHLLC`: **`16.38 ms/op`, `18 allocs/op`, `< 1e-12` mass/momentum/energy conservation defect**), paired with Audusse–Bouchut–Bristeau–Klein–Perthame hydrostatic reconstruction for 2D Shallow-Water Equations over non-flat bathymetry $z(x,y)$ (`Solve2DShallowWaterHLLC`: **`17.78 ms/op`, `19 allocs/op`**, preserving the exact **`< 1e-14` Lake-at-Rest C-property** $h + z = \text{const}, u = v = 0$ without spurious topographic waves).

---

## 6.13 Frontier Wave X (`mvc/v1.16.0`): Alexander–Whitney Cap-Product & Poincaré Duality, Postnikov Towers & Cellular Whitehead (`gentzen v0.11.0`), Kearns–Vazirani / Rivest–Schapire Active Learning (`angluin v0.2.0`), Exact WSTS `VASS` Coverability (`vass v0.2.0`), Anderson-Accelerated `AA-ADMM` (`admm v0.2.0`), Filter-`SQP` + SOC (`sqp v0.2.0`) & `D2Q9` `MRT` Lattice-Boltzmann CFD (`lbm v0.2.0`)

Wave X (`rawgo poincare-vass-sqp-lbm-inspect --self-test [--json]`) extends RawGo's mathematical, active-learning, infinite-state verification, nonlinear/distributed optimization, and computational-fluid-dynamics stack across six standalone primitives:

1. **Alexander–Whitney Cap-Product & Poincaré Duality, Postnikov Towers $P_n X$ & Cellular Whitehead Equivalence (`primitives/gentzen` `v0.11.0`)**:
   - **Alexander–Whitney Cap-Product & Poincaré Duality**: Evaluates $\frown : H^p(X; R) \otimes H_n(X; R) \to H_{n-p}(X; R)$ (`[X] \frown - : H^p(M; R) \xrightarrow{\sim} H_{n-p}(M; R)`), constructively certifying **$\mathbb{Z}$-orientable Poincaré duality** on spheres $S^n$, 2-torus $T^2$, genus-2 surface $\Sigma_2$, and 9-vertex triangulation $\mathbb{C}P^2_9$, while refuting $\mathbb{Z}$-orientability and certifying **$\mathbb{F}_2$-only Poincaré duality** on the non-orientable Klein bottle $K$.
   - **Postnikov Towers $P_n X$ & Cohomological $k$-Invariants**: Constructs stage-by-stage truncations $\cdots \to P_n X \to P_{n-1} X \xrightarrow{k_{n+1}} K(\pi_n X, n+1)$ tracking canonical Eilenberg–MacLane $k$-invariant obstructions.
   - **Cellular Whitehead Equivalence Verifier**: Certifies that cellular maps between simply-connected CW complexes inducing $\pi_k$ / integral homology isomorphisms lift to genuine homotopy equivalences.
2. **Kearns–Vazirani Discrimination-Tree & Rivest–Schapire $O(\log |w|)$ Active Automaton & Mealy Learner (`primitives/angluin` `v0.2.0`)**:
   - Replaces $O(|w|)$ suffix-closed table expansion with Kearns–Vazirani binary discrimination trees and Rivest–Schapire $O(\log |w|)$ binary-search counterexample breakpoint decomposition, inferring minimal deterministic DFAs and reactive I/O **Mealy protocol machines** with zero redundant suffix columns.
3. **Exact WSTS Backward Coverability, Karp–Miller / Rackoff Boundedness & Farkas Pruning (`primitives/vass` `v0.2.0`)**:
   - Implements **Well-Structured Transition System (`WSTS`) upward-closed antichain backward coverability** (`DecideBackwardCoverabilityVASS`), Karp–Miller / Rackoff boundedness witness extraction (`AnalyzeVASSBoundedness`), and exact Farkas linear-programming marking-equation pruning over unbounded Vector Addition Systems with States.
4. **Safeguarded Type-II Anderson-Accelerated `AA-ADMM`, Parallel Consensus & OSQP Box-QP (`primitives/admm` `v0.2.0`)**:
   - Accelerates fixed-point operator splitting via safeguarded Type-II Anderson acceleration (**`4.87x` Lasso speedup**), multi-agent parallel consensus (`SolveConsensusADMM`), and OSQP-style operator-splitting quadratic programming with box constraints (`SolveQPBoxADMM`).
5. **Powell-Damped BFGS Filter-`SQP` with Second-Order Correction (`primitives/sqp` `v0.2.0`)**:
   - Pairs Powell-damped BFGS quasi-Newton Hessians with Fletcher–Leyffer Fletcher-filter step acceptance (eliminating penalty-parameter tuning) and **Second-Order Correction (`SOC`)** arcs, solving nonconvex Hock–Schittkowski **`HS71` to `8.88e-15` KKT stationarity** and Curved Rosenbrock without the Maratos effect.
6. **2D `D2Q9` BGK & Multiple-Relaxation-Time (`MRT`) Lattice-Boltzmann Navier–Stokes (`primitives/lbm` `v0.2.0`)**:
   - Solves 2D mesoscopic incompressible Navier–Stokes dynamics on a 9-velocity `D2Q9` lattice under both single-relaxation BGK and Gram–Schmidt moment-space **Multiple-Relaxation-Time (`MRT`)** collision operators with bounce-back/Zou–He boundaries, validated against analytical parabolic **Poiseuille channel flow** and **Ghia–Ghia–Shin lid-driven cavity** primary/corner vortex benchmarks at **`3.24e-13` mass conservation**.

---

## 6.14 Flagship 11-Panel Observatory (`examples/epistemic-quant-lab` Panel XI) & Honest Scope Disclosures

Run the complete dual-mode laboratory—verifying bit-identical parity between `0`-MVC standalone Go and `mvc.App` (`mvc/v1.16.0`) over a single `rawgo-unified` HTTP/WS/TCP/UDP port, plus the **11-panel interactive WCAG 2.2 AA SVG/Canvas visual observatory** at `/lab/observatory` (**Panel XI**: Alexander–Whitney Cap-Product & Poincaré Duality certifying $\mathbb{Z}$-orientable $S^n, T^2, \Sigma_2, \mathbb{C}P^2_9$ vs. $\mathbb{F}_2$-only Klein bottle $K$, Postnikov Towers $P_n X$ & Cellular Whitehead Equivalence, Kearns–Vazirani + Rivest–Schapire DFA/Mealy Active Learning, Exact WSTS `VASS` Coverability, Safeguarded `AA-ADMM` `4.87x` Lasso, Filter-`SQP` + SOC `HS71` `8.88e-15` KKT, and 2D `D2Q9` `MRT` Lattice-Boltzmann Poiseuille & Ghia–Ghia–Shin Cavity CFD with ES2020 `BigInt` conservation checks across Waves III–X):

```sh
cd examples/epistemic-quant-lab
CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run . --demo
CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```

### Explicit Mathematical & Computational Scope Boundaries
1. **Decidable SMT / `DRAT` CDCL / Active Learning / Knuth–Bendix / $F_4$ Gröbner, E-Graphs / Datalog & Small-Trusted-Core Poincaré Duality / Postnikov / Whitehead / Freudenthal / Cup-Ring / Hopf / Pushout / Cohesive HoTT**: `cdcl` (`v0.2.0`) and `smt` (`v0.3.0`) implement `2WL`+`1-UIP`+`VSIDS`+`DRAT` SAT and exact `math/big.Rat` `QF_LRA`/`QF_LIA` + Nelson–Oppen `QF_AUFLRA` targeted at moderate verification workloads rather than million-clause hardware bit-blasting; `angluin` (`v0.2.0`) infers finite-state DFAs and Mealy machines under exact membership/equivalence teachers; `knuthbendix` (`v0.2.0`) and `grobner` (`v0.2.0`) execute LPO/KBO/unfailing completion and exact `*big.Rat` Faugère $F_4$ sparse Macaulay reduction on moderate equational/polynomial systems; `egraph` (`v0.3.0`) and `datalog` (`v0.2.0`) run in-memory; and `gentzen` (`v0.11.0`) implements Alexander–Whitney cap-product & Poincaré duality ($\mathbb{Z}$ vs. $\mathbb{F}_2$ non-orientable manifolds), Postnikov towers $P_n X$ $k$-invariants, cellular Whitehead equivalence, Freudenthal suspension ($\pi_4(S^3)\cong\mathbb{Z}/2\mathbb{Z}$), $K(G,n)$, cup-product rings $H^*(X;\mathbb{Z})$, Synthetic Hopf fibrations, James reduced products, Serre spectral sequences, Pushouts/Torus/Mayer–Vietoris, Real-Cohesive ($\Pi_{\text{shape}} \dashv \flat \dashv \sharp$), and Directed HoTT without Lean/Coq-scale tactic automation or Chromatic/Morava $E_\infty$-ring spectra.
2. **Bounded Finite-World `PDEL`, `ZDD`/`CTL` BDDs, Infinite-State WSTS `VASS`, Process Mining, Karp–Miller Petri Nets, Clock-Zone `ExtraLUPlus`, Octagons & LTL Model Checking**: `vass` (`v0.2.0` WSTS upward-closed antichain backward coverability, Karp–Miller/Rackoff boundedness & Farkas marking-equation pruning — deciding coverability/boundedness rather than Ackermann-hard general VASS reachability), `processmine` (`v0.2.0` Inductive Miner & $A^*$ Petri trace alignment), `bdd` (`v0.2.0` ROBDD/ZDD + symbolic `CTL` + Rudell sifting), `petri` (`v0.2.0` Karp–Miller $\omega$-trees, Farkas $P$-/$T$-invariants & Commoner Siphon-Trap PvP certification), `pdr`, `bft`, `buchi` (`v0.2.0`), `timedauto` (`v0.2.0` dense-time Alur–Dill DBM `ExtraLUPlus`), and `kripke` (`v0.5.0`) operate over discrete/zone/token models; `absinterp` (`v0.2.0`) implements $O(n^3)$ Relational Octagons.
3. **`AA-ADMM`, Filter-`SQP` + SOC, HKM `SDP`, Restarted `PDHG`, `D2Q9` `MRT` `LBM`, 2D MUSCL-HLLC & Audusse `FVM`, Ruge–Stüben `AMG`, Borges `WENO-Z`, 3D DEC, 3D `FMM`, `ETDRK4`, Tensor-Train `TT-ALS`, Nodal `DG`, `MGRIT` & Pure-Go CPU Numerics**: `admm` (`v0.2.0`) and `sqp` (`v0.2.0`) solve medium-scale operator-splitting (`AA-ADMM`, consensus, box-QP) and dense Powell-BFGS Filter-`SQP` + SOC nonlinear programs; `sdp` (`v0.2.0`) solves small-to-medium dense HKM primal-dual SDPs and SOS certificates while `pdhg` (`v0.2.0`) scales matrix-free first-order LP/QP/TV optimization via adaptive restarts; `lbm` (`v0.2.0`) simulates 2D low-Mach isothermal `D2Q9` BGK & `MRT` Navier–Stokes flows (`3.24e-13` mass conservation) rather than 3D turbulent `D3Q27` thermal/multiphase LES; `fvm` (`v0.2.0`) solves 2D Cartesian MUSCL–Hancock HLLC compressible Euler (`< 1e-12` conservation) and Audusse well-balanced 2D shallow-water equations (`< 1e-14` Lake-at-Rest); `multigrid` (`v0.2.0`) implements shared-memory Ruge–Stüben `AMG` & 2D `FMG`; `weno` (`v0.2.0`) solves 1D Euler via 5th-order `WENO-Z` + `HLLC`; and `fem` (`v0.3.0`), `fmm` (`v0.2.0`), `etdrk4` (`v0.2.0`), `tucker` (`v0.2.0`), `dg` (`v0.2.0`), and `parareal` (`v0.2.0`) execute on shared-memory CPU goroutines rather than multi-node MPI/RDMA or GPU/CUDA/Metal kernels, remaining strictly within RawGo's zero-dependency `CGO_ENABLED=0` stdlib boundary.
