# RawGo — System and MVC Upgrade Guide, Supported Contracts & Benchmark Evidence

This guide documents the public APIs, capability ownership, standalone vs. MVC usage patterns, migration guidance, live server↔browser conformance proofs, `-count=3` benchmark medians, and explicit scope boundaries delivered by the **RawGo System and MVC Upgrade Program** through **`mvc/v1.8.0`** and **`@rawgo/frontend@1.13.0`** (`13–15 November 2026`).

---

## 1. Capability Ownership Matrix (Standalone Primitives vs. Browser ESM vs. MVC)

Every RawGo primitive under `primitives/*` remains an independent, zero-third-party-dependency Go module (`CGO_ENABLED=0`, standard library only, zero sibling imports). `mvc` and consuming applications compose them exclusively through their public contracts.

| Outcome | Standalone Go Primitive Owner(s) | Browser Vanilla ESM Owner(s) | MVC Composition & Pack Owner(s) |
| :--- | :--- | :--- | :--- |
| **1. System-Wide Observability, Events & Realtime** | [`primitives/event`](../primitives/event) (`EventKind`, `AuditSink`, `TopicMetricsLimiter`, `SanitizeEnvelopeForRealtime`), [`primitives/telemetry`](../primitives/telemetry) | [`frontend/live`](../frontend/live), [`frontend/sdspa`](../frontend/sdspa) | [`mvc/observability_and_realtime_mvc.go`](../mvc/observability_and_realtime_mvc.go), [`mvc/telemetry_mvc.go`](../mvc/telemetry_mvc.go) |
| **2. Native Go Routing + Expressive MVC Routing** | [`primitives/router`](../primitives/router) (`.Default()`, `.Name()`, `.Where()`, `.Middleware()`, zero-map-alloc radix match) | — | [`mvc/routing_fluent_mvc.go`](../mvc/routing_fluent_mvc.go) (`app.Routes()`), [`mvc/cmd/rawgo/main.go`](../mvc/cmd/rawgo/main.go) (`rawgo route:list`) |
| **3. Server-Authoritative `rawgo-live`** | [`primitives/live`](../primitives/live) (versioned ACKs, `ActionLedger`, replay window + snapshot resync, session-epoch revalidation) | [`frontend/live/reactive/LiveReactiveAdapter.js`](../frontend/live/reactive/LiveReactiveAdapter.js), [`frontend/live/tabs/LiveTabCoordinator.js`](../frontend/live/tabs/LiveTabCoordinator.js) | [`mvc/live_mvc.go`](../mvc/live_mvc.go) (`MVCLiveStore`, `AuthorizeLiveRoom`, `ValidateLivePrincipal`) |
| **4 & 14. Unified Isomorphic Blade, Markdown & 5-Tier State Authority** | [`primitives/view`](../primitives/view) (`Engine`, `BuildViewManifest`, `BrowserArtifactHandler`, `RenderMarkdownHTML`, `EncodePortableState`) | [`frontend/reactive/isomorphic/IsomorphicBladeEngine.js`](../frontend/reactive/isomorphic/IsomorphicBladeEngine.js), [`MarkdownRenderer.js`](../frontend/reactive/isomorphic/MarkdownRenderer.js), [`PortableValues.js`](../frontend/reactive/isomorphic/PortableValues.js), [`StatePrecedence.js`](../frontend/reactive/isomorphic/StatePrecedence.js), [`hydrateBladeView.js`](../frontend/reactive/isomorphic/hydrateBladeView.js) | [`mvc/mvc.go`](../mvc/mvc.go) (`/_view/manifest`, `/_view/artifacts`), [`mvc/isomorphic_events_and_data_mvc.go`](../mvc/isomorphic_events_and_data_mvc.go) |
| **5. Coherent `rawgo-sdspa` Navigation** | [`primitives/sdspa`](../primitives/sdspa) (`SessionEpochProvider`, `Wrap` stream/tunnel bypass, `NotifyVersion`, outlet responses) | [`frontend/sdspa/index.js`](../frontend/sdspa/index.js) (`SdspaRuntime`, `${epoch}\|${layout}\|${url}` cache, sequence teardown) | [`mvc/mvc.go`](../mvc/mvc.go) (`RegisterSDSPAPageRoute`, `/_sdspa`) |
| **6. Explicit SQL/NoSQL ORM, Changesets, `sqlite v0.15.0`, Columnar `olap`/`fmindex`/`succinct v0.2.0`, Lakehouse `parquet`/`roaring`/`erasure v0.2.0`, Watermark `cdc v0.2.0` & Hybrid Outbox** | [`primitives/sql`](../primitives/sql), [`primitives/sqlite`](../primitives/sqlite) (`v0.15.0`: SQL:2016 `MERGE INTO` + `RETURNING`, adaptive morsel-driven parallel scan/aggregates `ExecuteMorselParallelScanAgg` `4.29x` 8-worker speedup, SQL/PGQ `MATCH` `ExecuteGraphPathMatch`; Selinger/`DPccp` join optimizer, Split-Block Bloom hash-joins, temporal `ASOF JOIN`; `VectorizedBatch`; Window `EXCLUDE`; row-value seeks; Expression Indexes; `STRICT` tables; `PERCENTILE_CONT`; `RGW1` WAL streaming; `R*-Tree`; `CUBE`; `AES-256-GCM`; `JSONB`; `FTS5`), [`primitives/olap`](../primitives/olap) (`v0.2.0`: `DataCube`, `0`-alloc `HLLSketch`/`DDSketch`, `SelectionVector` `5.09x`), [`primitives/fmindex`](../primitives/fmindex) & [`primitives/succinct`](../primitives/succinct) (`v0.2.0`), [`primitives/parquet`](../primitives/parquet), [`primitives/roaring`](../primitives/roaring), [`primitives/erasure`](../primitives/erasure), [`primitives/cdc`](../primitives/cdc) (`v0.2.0`), [`primitives/store`](../primitives/store), [`primitives/rawmongo`](../primitives/rawmongo) | [`frontend/storage/opfs_wal_sync.js`](../frontend/storage/opfs_wal_sync.js) (`OPFSWALJournal` `RGWL` CRC-32 frames + RFC 9162 SHA-256 Merkle root: `24,395 B` raw / `6,439 B` gzip) | [`mvc/eloquent_mvc.go`](../mvc/eloquent_mvc.go), [`mvc/sqlite_mvc.go`](../mvc/sqlite_mvc.go), [`mvc/cdc_mvc.go`](../mvc/cdc_mvc.go), [`mvc/hybrid_data_outbox_mvc.go`](../mvc/hybrid_data_outbox_mvc.go), [`mvc/packs/data`](../mvc/packs/data), `rawgo sqlite-inspect`, `rawgo olap-succinct-inspect` |
| **7. Starter Auth, Sanctum SPA/PAT, WebAuthn L3 `PRF` Envelope Vault, RFC 9396 `RAR` + `MLDSA65-Ed25519` PQ-`DPoP`, `SelectiveMerkleCredential`, Composite PQ JWT/JWKS, RFC 9180 `crypto/hpke`, `SCIM 2.0`, OpenID `SSF`/`RISC`/`CAEP`, RFC 9635 `GNAP`, FIPS 203 `X25519MLKEM768`, FAPI 2.0, OpenID4VCI/VP, `mso_mdoc`, `statuslist+jwt`, RFC 9470 Step-Up, RFC 9421 & Admin** | [`primitives/auth`](../primitives/auth) (`v0.14.0`: WebAuthn L3 `prf` DEK wrap/unwrap/rotation, RFC 9396 `RAR` + `MLDSA65-Ed25519` PQ-`DPoP` transaction binding & RFC 9470 Step-Up policy, OpenID `CAEP` continuous evaluation, `SelectiveMerkleCredential`; Composite PQ `MLDSA65-Ed25519` JWT/JWKS, RFC 9180 `crypto/hpke`; `SCIM 2.0` + `SSF`/`RISC`; RFC 9635 `GNAP` + `X25519MLKEM768`; OpenID4VCI/VP, `mso_mdoc`, `statuslist+jwt`, RFC 9421, WebAuthn + FAPI 2.0) | [`frontend/auth/prf_stepup_rar.js`](../frontend/auth/prf_stepup_rar.js) (`31,719 B` raw / `8,361 B` gzip in `@rawgo/frontend@1.13.0`: `48` entrypoints, `35` `#imports`), [`pqc_hybrid.js`](../frontend/auth/pqc_hybrid.js) (`44,868 B` / `12,318 B` gzip), [`scim_ssf.js`](../frontend/auth/scim_ssf.js), [`gnap_pqhybrid.js`](../frontend/auth/gnap_pqhybrid.js), [`openid4vci_tokenexchange_caep.js`](../frontend/auth/openid4vci_tokenexchange_caep.js), [`mdoc_statuslist_stepup.js`](../frontend/auth/mdoc_statuslist_stepup.js), [`openid4vp_httpsig_attestation.js`](../frontend/auth/openid4vp_httpsig_attestation.js), [`jwe_sdjwt_passkey.js`](../frontend/auth/jwe_sdjwt_passkey.js), [`rar_jar.js`](../frontend/auth/rar_jar.js), [`ciba.js`](../frontend/auth/ciba.js), [`dpop.js`](../frontend/auth/dpop.js) | [`mvc/auth_mvc.go`](../mvc/auth_mvc.go), [`mvc/auth_openid4vci_tokenexchange_caep_mvc.go`](../mvc/auth_openid4vci_tokenexchange_caep_mvc.go), [`mvc/auth_mdoc_statuslist_stepup_mvc.go`](../mvc/auth_mdoc_statuslist_stepup_mvc.go), [`mvc/auth_sanctum_oauth_admin_mvc.go`](../mvc/auth_sanctum_oauth_admin_mvc.go) |
| **8 & 9. Safe Markdown Mail & Durable Realtime Notifications** | [`primitives/mail`](../primitives/mail) (`MarkdownTemplate`, `SuppressionList`, DSN bounce parser), [`primitives/notify`](../primitives/notify) (`InboxStore`, channel prefs, dedup keys) | — | [`mvc/mail_mvc.go`](../mvc/mail_mvc.go), [`mvc/notify_mvc.go`](../mvc/notify_mvc.go) |
| **10 & 11. Scientific Computing & Simulation / Calibration** | [`primitives/tensor`](../primitives/tensor) (LU, Cholesky, QR, Jacobi eigen, SVD, special functions), [`primitives/gaussquad`](../primitives/gaussquad) (Brent, adaptive Simpson, cubic spline), [`primitives/sim`](../primitives/sim) (SI units, LHS/Sobol sweeps, Nelder-Mead / Gauss-Newton calibration) | — | [`mvc/scicomp_mvc.go`](../mvc/scicomp_mvc.go), [`mvc/sim_mvc.go`](../mvc/sim_mvc.go) |
| **12. Double-Entry Accounting, Basel III `MAR50` `SA-CVA` & `OPE25` `SMA` OpRisk, ISO 20022 `camt.053.001.10` 3-Way Reconciliation, Cost-Scaling Multilateral Netting, `SRP31` `IRRBB`, `BCP40` `LCR` & `NSF30` `NSFR`, `pacs.009.001.10`, L3 `CLOB` & Auctions, Unified `FRTB` Pillar-1, CLS PvP & UMR SIMM** | [`primitives/ledger`](../primitives/ledger) (`v0.12.0`: Basel III `MAR50` `ComputeBaselSACVA`, `OPE25` `ComputeBaselSMAOpRisk`, ISO 20022 `camt.053.001.10` `ReconcileCamt053V10Statement`; `SRP31` `ComputeIRRBBStandardized`, `BCP40` `ComputeBaselLCR`, `NSF30` `ComputeBaselNSFR`, `pacs.009.001.10` `SettlePacs009V10FITransfer`; Unified `FRTB` Pillar-1 `SBM + DRC + RRAO`; `camt.054.001.08` & BCBS 248; `pacs.004.001.09`; `SA-CCR`/`BA-CVA`; UMR SIMM; CLS `pacs.009`), [`primitives/mincostflow`](../primitives/mincostflow) (`v0.2.0`: Goldberg–Tarjan `SolveCostScalingCirculation` & `OptimizeMultilateralNettingFlow`), [`primitives/orderbook`](../primitives/orderbook) (`v0.2.0`), [`primitives/auction`](../primitives/auction) (`v0.2.0`) | — | [`mvc/ledger_mvc.go`](../mvc/ledger_mvc.go), [`mvc/packs/commerce`](../mvc/packs/commerce), `rawgo orderbook-irrbb-inspect`, `rawgo frtb:inspect` |
| **13. `rawgo-unified` Multi-Protocol Server, `quic v0.3.0` Migration/`0-RTT`/WebTransport Datagrams, Tail-Tolerant Outbound Request Hedging & `AdaptiveCircuitBreaker`, Multi-Tenant `WFQ`, Deadline-Budget Admission, Drain Load Shedding, `SCM_RIGHTS` Hitless Handoff & `cgroup v2` Subprocess Supervision** | [`primitives/unified`](../primitives/unified) (`v0.11.0`: `HedgedExecutor[T]`, `HedgedRoundTripper`, `10%` `HedgeBudgetBucket`, `AdaptiveCircuitBreaker`, `TenantFairQueueScheduler`, `DeadlineBudgetController`, `DrainController`, `SCM_RIGHTS` `HitlessHandoffCoordinator`, `SubprocessExecutionPool`), [`primitives/quic`](../primitives/quic) (`v0.3.0`: RFC 9000 §9 `PATH_CHALLENGE`/`PATH_RESPONSE` + `3x` anti-amplification Connection Migration, RFC 9001 `0-RTT` + `AntiReplayStrikeRegister`, RFC 9221 `DATAGRAM` + RFC 9297 WebTransport datagrams) | — | [`mvc/unified_mvc.go`](../mvc/unified_mvc.go), [`mvc/quic_mvc.go`](../mvc/quic_mvc.go), [`mvc/packs/protocol/protocol.go`](../mvc/packs/protocol/protocol.go) |
| **15. Production Deployment Bundles, Multi-Region Failure-Domain Anti-Affinity Placement, Monotonic Ed25519 Epoch Fencing-Token Leases, Multi-Shard Quorum Rollouts, Hitless Rolling Canary SLO Supervisor, Zero-Downtime TLS/mTLS Rotation & Scheduled Backups** | [`primitives/deploy`](../primitives/deploy) (`v0.6.0`: `PlanFailureDomainPlacement` & minimal-move `RebalanceFailureDomainPlacement` enforcing `Region > Zone > Rack > Node` quorum blast-radius safety, monotonic Ed25519 `FencingLeaseCoordinator` & `FencedResourceGuard` rejecting zombie coordinators with `ErrStaleFencingToken`, `QuorumRolloutCoordinator.WithFencingLease`, `RollingCanarySupervisor`, `DynamicCertRotator`, `PruneSnapshotFiles`) | — | [`mvc/deploy_mvc.go`](../mvc/deploy_mvc.go) (`/api/deploy/placement/{plan,rebalance}`, `/api/deploy/fencing/{acquire,renew,verify}`, `/_rawgo/deploy/fencing-status`, `NewQuorumRolloutCoordinator`, `NewRollingCanarySupervisor`), [`mvc/packs/ops/ops.go`](../mvc/packs/ops/ops.go), [`mvc/cmd/rawgo/deploy_bundle.go`](../mvc/cmd/rawgo/deploy_bundle.go) (`rawgo deploy-bundle`) |
| **16. Formal Philosophy, Epistemology, Nelson–Oppen `EUF ⇄ LRA` + McCarthy Array SMT, Causal Rung-3 SCM & CEGAR Proof-Guarded AI/MCP** | [`primitives/smt`](../primitives/smt) (`v0.3.0`: bidirectional Nelson–Oppen convex `SolveUFLRA` with Oppen purification, dual Farkas implied-equality discovery, `EUF ⇄ LRA` propagation & independent `VerifyUFLRAModel`/`VerifyUFLRAUnsatCertificate`, McCarthy extensional Theory of Arrays `SolveArrayUFLRA` over `Select`/`Store`, exact `math/big.Rat` `QF_LRA` Farkas duals & `QF_LIA` Gomory cuts), [`primitives/kripke`](../primitives/kripke) (`v0.5.0`), [`primitives/belief`](../primitives/belief) (`v0.2.0`: Grove-sphere AGM 8-postulate revision), [`primitives/causal`](../primitives/causal) (`v0.2.0`: Pearl Rung-3 twin-network counterfactuals & PC CPDAG discovery) | — | [`mvc/smt_mvc.go`](../mvc/smt_mvc.go), [`mvc/packs/ai/proof_guard_and_agm_rag.go`](../mvc/packs/ai/proof_guard_and_agm_rag.go), [`mvc/epistemic_ai_mvc.go`](../mvc/epistemic_ai_mvc.go), [`mvc/cmd/rawgo/part6_inspect.go`](../mvc/cmd/rawgo/part6_inspect.go) (`rawgo logic-inspect`) |
| **17. Continuous-Time Quant Finance, Wasserstein DRO-CVaR & Exact `int64` Ledger Bridge** | [`primitives/sde`](../primitives/sde) (`v0.2.0`: Fang–Oosterlee Heston COS, Andersen QE, Merton jump-diffusion, CIR/Vasicek, Halton QMC, Longstaff–Schwartz American LSM), [`primitives/mehrotra`](../primitives/mehrotra) (`v0.2.0`: Esfahani–Kuhn Wasserstein DRO-CVaR, dense Markowitz QP, Almgren–Chriss execution), [`primitives/evt`](../primitives/evt) (`v0.2.0`: GPD POT, Kupiec POF + Christoffersen + Basel zones), [`primitives/copula`](../primitives/copula) (`v0.2.0`: Student-$t$ tail dependence $\lambda_L$) | Vanilla ESM `BigInt` minor-unit verifier ([`examples/epistemic-quant-lab`](../examples/epistemic-quant-lab)) | [`mvc/packs/commerce/quant_risk_bridge.go`](../mvc/packs/commerce/quant_risk_bridge.go) (directional ceiling `math/big.Rat` -> `int64` holds & 0-ulp slice conservation), [`mvc/quant_risk_mvc.go`](../mvc/quant_risk_mvc.go), `rawgo quant-inspect` |
| **18. Girard Linear-Logic & Multiparty Session-Typed Durable Sagas** | [`primitives/sessiontype`](../primitives/sessiontype) (`v0.2.0`: Girard `ILL` sequent prover rejecting Weakening/Contraction, Honda–Yoshida–Carbone multiparty projection & deadlock-freedom), [`primitives/workflow`](../primitives/workflow) (`v0.2.0`: `LinearToken` tracking & fail-closed `StatusQuarantined` reconciliation), [`primitives/mtl`](../primitives/mtl) (`v0.2.0`: quantitative Metric Temporal Logic SLA robustness $\rho$) | — | [`mvc/packs/ops/linear_saga.go`](../mvc/packs/ops/linear_saga.go), [`mvc/workflow_mvc.go`](../mvc/workflow_mvc.go), `rawgo saga-inspect` |
| **19. Differentiable SciComp, Pontryagin Continuous-Time Adjoints & Pure-Go NUTS** | [`primitives/tensor`](../primitives/tensor) (`v0.3.0`: `Dual` forward-mode, Fike–Alonso `HyperDual` exact Hessians, implicit `LinearSolve` + `CholeskyLogDet` reverse-mode), [`primitives/sim`](../primitives/sim) (`v0.3.0`: $O(\sqrt{N})$-checkpointed Hager–Pontryagin ODE adjoints, multi-chain Hoffman–Gelman NUTS/HMC + $\hat{R}$/ESS), [`primitives/symplectic`](../primitives/symplectic) (`v0.2.0`: variational tangent $\Phi(T)$ & Benettin–QR Lyapunov spectrum) | — | [`mvc/packs/scicomp/scicomp.go`](../mvc/packs/scicomp/scicomp.go) (7th opt-in domain pack), [`mvc/scicomp_mvc.go`](../mvc/scicomp_mvc.go), `rawgo scicomp-inspect` |
| **20. Constructive Philosophy, Martin-Löf Dependent Type Theory (`MLTT`) & Heyting/Galois Lattices (`mvc/v1.0.0`)** | [`primitives/gentzen`](../primitives/gentzen) (`v0.2.0`: bidirectional `Infer`/`Check` + `NbE` $\beta\eta$-equality, $\Pi$, $\Sigma$, intensional $\text{Id}_A(x,y)$ `refl` + `J`, $A+B$, $\bot/\top/\mathbb{N}$ `natRec`, cumulative $\mathcal{U}_0:\mathcal{U}_1:\mathcal{U}_2$), [`primitives/lattice`](../primitives/lattice) (`v0.2.0`: Complete Heyting Algebras with Kripke open-set non-LEM & Glivenko validity, Knaster–Tarski `LFP`/`GFP`, Cousot–Cousot Galois $(\alpha,\gamma)$ verifiers) | — | [`mvc/packs/ai/constructive_mltt_heyting.go`](../mvc/packs/ai/constructive_mltt_heyting.go) (`VerifyConstructivePolicyWitness`), [`mvc/epistemic_ai_mvc.go`](../mvc/epistemic_ai_mvc.go), `rawgo proof-inspect` |
| **21. Exact & Unbalanced/Debiased Optimal Transport, Wasserstein Barycenters & Information Geometry (`mvc/v1.0.0`)** | [`primitives/ot`](../primitives/ot) (`v0.2.0`: exact 1D $W_p$ + McCann geodesics, exact Bipartite Network-Simplex Kantorovich OT with zero duality gap, Sliced Wasserstein `SWD`), [`primitives/sinkhorn`](../primitives/sinkhorn) (`v0.2.0`: Chizat–Peyré KL-Unbalanced OT, Feydy Debiased Sinkhorn Divergence $S_\varepsilon(a,a)=0$, pure log-domain $W_2$ barycenters), [`primitives/infogeo`](../primitives/infogeo) (`v0.2.0`: SPD Fisher–Rao geodesic $\Sigma_1 \#_t \Sigma_2$, Amari Legendre Pythagorean theorem & Natural Gradient) | — | [`mvc/packs/commerce/barycenter_regime_bridge.go`](../mvc/packs/commerce/barycenter_regime_bridge.go) (`EvaluateRegimeWassersteinBarycenterMarginHold`), [`mvc/packs/scicomp/scicomp.go`](../mvc/packs/scicomp/scicomp.go) (`RunInformationGeometryDiagnostics`), [`mvc/quant_risk_mvc.go`](../mvc/quant_risk_mvc.go), [`mvc/scicomp_mvc.go`](../mvc/scicomp_mvc.go) |
| **22. Distributed Formal Consensus Invariants, TLA+-Style Symbolic IC3/PDR & Accountable BFT (`mvc/v1.0.0`)** | [`primitives/pdr`](../primitives/pdr) (`v0.2.0`: guarded-action `ProveProtocolPDR`, minimal irreducible inductive invariant core `MinimizeInductiveInvariant`, Sheeran–Singh–Stålmarck SAT temporal `ProveKInduction`), [`primitives/bft`](../primitives/bft) (`v0.2.0`: `ProveQuorumIntersectionTheorem`, exhaustive multi-view HotStuff `VerifyHotStuffLockedQCSafety`, `ExtractAccountableForkEvidence` $\ge f+1$ culprits) | — | [`mvc/packs/ops/consensus_invariants.go`](../mvc/packs/ops/consensus_invariants.go) (`VerifyDistributedConsensusInvariants`), [`mvc/cmd/rawgo/part6_inspect.go`](../mvc/cmd/rawgo/part6_inspect.go) (`rawgo proof-inspect`), [`examples/epistemic-quant-lab`](../examples/epistemic-quant-lab) (`/api/lab/frontier-v100`) |
| **23. CCHM De Morgan Cubical Type Theory & Homotopy Path Algebra (`mvc/v1.1.0`)** | [`primitives/gentzen`](../primitives/gentzen) (`v0.3.0`: free De Morgan interval algebra $\mathbb{I}$ canonical antichain DNF with $i \wedge (1-i) \neq 0$, dependent path types `PathP`/`Path`, computational `CubicalFunExt`, strict judgmental $\text{sym}(\text{sym}(p)) \equiv p$, 1-line singleton contractibility $p @ (i \wedge j)$, `Transp`, and Kan open-box `CompPath`) | — | [`mvc/packs/ai/cubical_categorical.go`](../mvc/packs/ai/cubical_categorical.go) (`VerifyCubicalAndCategoricalPipeline`), [`mvc/epistemic_ai_mvc.go`](../mvc/epistemic_ai_mvc.go) (`/api/epistemic-ai/cubical-categorical`), `rawgo homotopy-inspect` |
| **24. Typed Categorical String Diagrams: SMC, Compact-Closed & Frobenius E-Graphs (`mvc/v1.1.0`)** | [`primitives/egraph`](../primitives/egraph) (`v0.2.0`: Typed Symmetric Monoidal Category `seq`/`tensor`/`braid`, Compact-Closed `cup`/`cap` Zorro Yank/Snake wire straightening, Special Commutative Frobenius Algebra spider fusion, boundary-signature-preserving E-classes, and verified `EquationalProofCertificate`) | — | [`mvc/packs/ai/cubical_categorical.go`](../mvc/packs/ai/cubical_categorical.go), [`mvc/packs/ai/ai.go`](../mvc/packs/ai/ai.go) (`/_packs/ai/cubical-categorical`), `rawgo homotopy-inspect` |
| **25. Higher-Dimensional Simplicial Homology ($H_0..H_2$), Exact Bottleneck/Wasserstein Diagram Metrics & Persistence Landscapes (`mvc/v1.1.0`)** | [`primitives/tda`](../primitives/tda) (`v0.2.0`: Vietoris–Rips 3-simplex tetrahedra $H_2$ enclosed-void detection + Euler–Poincaré $\chi$ verification, exact Hopcroft–Karp + binary-search `BottleneckDistance`, exact $O(N^3)$ Hungarian `DiagramWassersteinDistance`, Cohen-Steiner stability check, and Bubenik `ComputePersistenceLandscape`) | — | [`mvc/packs/commerce/topological_regime.go`](../mvc/packs/commerce/topological_regime.go) (`EvaluateTopologicalRegimeMarginHold` $\to$ exact `math/big.Rat` ceiling `int64` holds), [`mvc/quant_risk_mvc.go`](../mvc/quant_risk_mvc.go) (`/api/quant-risk/topological-regime-hold`) |
| **26. Viscosity Hamilton–Jacobi–Bellman / Isaacs Reach-Avoid PDEs & Continuous-Time $H_\infty$ Differential Games (`mvc/v1.1.0`)** | [`primitives/eikonal`](../primitives/eikonal) (`v0.2.0`: Crandall–Lions monotone 4-order Zhao fast-sweeping 2D `SolveViscosityHJB2D` + zero-sum `SolveIsaacsReachAvoid2D` minimax saddle), [`primitives/control`](../primitives/control) (`v0.2.0`: continuous-time $H_\infty$ Generalized Algebraic Riccati Equation `SolveContinuousHInfinityGameGARE`, Bounded Real Lemma $\gamma^\star$ bisection `ComputeOptimalHInfinityGamma`, and RK4 minimax saddle `VerifyDifferentialGameSaddleTrajectory`) | — | [`mvc/packs/scicomp/hjb_isaacs.go`](../mvc/packs/scicomp/hjb_isaacs.go), [`mvc/packs/ops/hinf_game.go`](../mvc/packs/ops/hinf_game.go), [`mvc/scicomp_mvc.go`](../mvc/scicomp_mvc.go), [`examples/epistemic-quant-lab`](../examples/epistemic-quant-lab) (`/api/lab/frontier-v110`) |
| **27. Computational Univalence (`Glue` / `ua` / SIP), Higher Inductive Circle $S^1$ & Artemov Justification Logic (`LP` / Gettier Separation) (`Frontier Wave III`)** | [`primitives/gentzen`](../primitives/gentzen) (`v0.4.0`: Voevodsky–CCHM `Glue`/`glue`/`unglue`, computational `ua(e)` with $\text{transp}^{i.\text{ua}(e)_i}\,a \twoheadrightarrow e.f(a)$ reducing $\text{transp}(\text{ua}(\text{not}), \text{true}) \equiv \text{false}$, Structure Identity Principle `SIP`, and HIT Circle $S^1$ `base`/`loop(i)`/`S1Rec` computing $\pi_1(S^1) \cong \mathbb{Z}$ winding numbers), [`primitives/kripke`](../primitives/kripke) (`v0.3.0`: Artemov Logic of Proofs `LP` proof polynomials `t : φ` with `+`, `·`, `!`, Fitting semantics blocking premature logical omniscience, Internalization Lemma `⊢ φ ⇒ p(x̄):φ`, and Russell/Gettier stopped-clock separation) | Interactive SVG Rewrite & $S^1$ Helix Stepper ([`examples/epistemic-quant-lab/standalone/frontier_v130_observatory.go`](../examples/epistemic-quant-lab/standalone/frontier_v130_observatory.go)) | [`mvc/packs/ai/univalence_justification.go`](../mvc/packs/ai/univalence_justification.go) (`VerifyUnivalenceAndJustificationPipeline`), [`mvc/epistemic_ai_mvc.go`](../mvc/epistemic_ai_mvc.go) (`/api/epistemic-ai/univalence-justification`), `rawgo univalence-inspect` |
| **28. Simplicial Discrete Exterior Calculus (`DEC`), Discrete Hodge Decomposition & FX Topological Arbitrage Cohomology (`Frontier Wave III`)** | [`primitives/fem`](../primitives/fem) (`v0.2.0`: oriented 2D `SimplicialComplex2D`, exact cochain complex $d_1 \circ d_0 = 0$, circumcentric/mixed Voronoi Hodge stars $\star_0, \star_1, \star_2 \succ 0$, codifferentials $\delta_k$, Hodge 1-Laplacian $\Delta_1$, orthogonal `DecomposeHodge1Form` $\omega = d_0\alpha + \delta_2\beta + \gamma$ with $\gamma \in \ker\Delta_1$ & $\dim\ker\Delta_1 = \beta_1$, and `AnalyzeFXTopologicalArbitrage`) | Server-Driven `live.RenderSankeySVG` & Client SVG Simplicial Cohomology Graph (`/lab/observatory`) | [`mvc/packs/scicomp/dec_hodge_mfg.go`](../mvc/packs/scicomp/dec_hodge_mfg.go), [`mvc/packs/commerce/hodge_sos_arbitrage_bridge.go`](../mvc/packs/commerce/hodge_sos_arbitrage_bridge.go), [`mvc/scicomp_mvc.go`](../mvc/scicomp_mvc.go), [`mvc/quant_risk_mvc.go`](../mvc/quant_risk_mvc.go) |
| **29. Lasry–Lions Coupled HJB–FPK Mean-Field Games (`MFG`) & Lyons–Chen Rough-Path Signatures (`Frontier Wave III`)** | [`primitives/sde`](../primitives/sde) (`v0.3.0`: Achdou–Capuzzo-Dolcetta 1D coupled backward HJB + forward conservative Fokker–Planck `SolveMeanFieldGame1D` with exact discrete adjoint duality, $\int m(t,x)\,dx = 1$, and Nash single-agent deviation suboptimality, plus truncated `ComputePathSignature` up to $M \le 4$ verifying Chen's identity $S(X \sqcup Y) = S(X) \otimes S(Y)$, tree-like reversal cancellation, Lévy area, and shuffle linear regression) | Vanilla Canvas 2D MFG Density Evolution Plotter (`/lab/observatory`) | [`mvc/packs/scicomp/dec_hodge_mfg.go`](../mvc/packs/scicomp/dec_hodge_mfg.go) (`/api/scicomp/dec-hodge-mfg`), [`mvc/scicomp_mvc.go`](../mvc/scicomp_mvc.go) |
| **30. Primal-Dual Semidefinite Programming (`SDP`), Sum-of-Squares (`SOS`) Positivstellensatz Certificates & Visual Observatory (`Frontier Wave III`)** | [`primitives/mehrotra`](../primitives/mehrotra) (`v0.3.0`: primal-dual interior-point `SolveStandardSDP` with $X, Z \succ 0$ Cholesky + zero duality gap, Goemans–Williamson `SolveGoemansWilliamsonMaxCutSDP`, univariate/bivariate Gram-matrix `MinimizeUnivariatePolynomialSOS` & `VerifyBivariateSOS` refuting Motzkin's non-SOS sextic while certifying Schmüdgen/Putinar multipliers, and `VerifySOSLyapunovStability2D`), [`primitives/live`](../primitives/live) (`ObservatoryLiveComponent` `100/100` WCAG 2.2 AA) | Vanilla Canvas 2D SOS Quartic Plotter + `BigInt` Conservation Verifier (`/lab/observatory`) | [`mvc/packs/commerce/hodge_sos_arbitrage_bridge.go`](../mvc/packs/commerce/hodge_sos_arbitrage_bridge.go) (`EvaluateHodgeSOSArbitrageMarginHold` $\to$ exact `int64` holds), [`mvc/packs/ops/sos_lyapunov_guard.go`](../mvc/packs/ops/sos_lyapunov_guard.go), [`examples/epistemic-quant-lab`](../examples/epistemic-quant-lab) (`/lab/observatory`, `/api/lab/frontier-v130`) |
| **31. Crisp-Cohesive Modal HoTT (`Box`/`Dia` & Modal Univalence) & Dynamic Epistemic Logic (`DEL`: `PAL`, BMS Product Update & Paige–Tarjan Bisimulation) (`Frontier Wave IV`, `mvc/v1.4.0`)** | [`primitives/gentzen`](../primitives/gentzen) (`v0.5.0`: dual-context $\Delta \mid \Gamma$, $\Box A$, $\Diamond A$, non-collapse refutation, crisp modal univalence & `BoxPathEquiv`), [`primitives/kripke`](../primitives/kripke) (`v0.4.0`: Plaza `PAL`, Moore's paradox, BMS Action Models $M \otimes \mathcal{A}$, Paige–Tarjan `MinimizeBisimulation` & dynamic justification) | Panel V `svg-sheaf-del` (`/lab/observatory`) | [`mvc/packs/ai/cohesive_del_pipeline.go`](../mvc/packs/ai/cohesive_del_pipeline.go), [`mvc/epistemic_ai_mvc.go`](../mvc/epistemic_ai_mvc.go), `rawgo cohesive-inspect` |
| **32. Hansen–Ghrist Cellular Sheaf Cohomology, JKO Variational Wasserstein-2 Flows, Spectral Koopman `EDMD`/LQR & Lasserre Moment–SOS Global Hierarchies (`Frontier Wave IV`, `mvc/v1.4.0`)** | [`primitives/tda`](../primitives/tda) (`v0.3.0`: `CellularSheaf`, $L_{\mathcal{F}}^0/L_{\mathcal{F}}^1$, $H^0/H^1$ Möbius/$SO(2)$ holonomy & `AnalyzeMultiOracleConsensusSheaf`), [`primitives/sinkhorn`](../primitives/sinkhorn) (`v0.3.0`: `SolveJKOWassersteinFlow`), [`primitives/control`](../primitives/control) (`v0.3.0`: `FitKoopmanEDMD`, `FitKoopmanWithControl`, `SynthesizeKoopmanLQR`), [`primitives/mehrotra`](../primitives/mehrotra) (`v0.4.0`: `SolveLasserreMomentHierarchy`, Curto–Fialkow flat extension & Henrion–Lasserre GNS extraction) | Panel V `canvas-jko-koopman-lasserre` + `BigInt` Verifier (`/lab/observatory`) | [`mvc/packs/scicomp/sheaf_jko_koopman.go`](../mvc/packs/scicomp/sheaf_jko_koopman.go), [`mvc/packs/commerce/sheaf_lasserre_jko_bridge.go`](../mvc/packs/commerce/sheaf_lasserre_jko_bridge.go), [`mvc/packs/ops/koopman_lasserre_guard.go`](../mvc/packs/ops/koopman_lasserre_guard.go), [`examples/epistemic-quant-lab`](../examples/epistemic-quant-lab) (`/api/lab/frontier-v140`) |
| **33. Ongaro §6 Joint-Consensus Dynamic Raft Membership & §6.4 Lease-Free Coalesced `ReadIndex` (`mvc/v1.5.0`)** | [`primitives/raft`](../primitives/raft) (`v0.3.0`: two-phase Joint Consensus `ProposeMembershipChange` $C_{\text{old}} \to C_{\text{old,new}} \to C_{\text{new}}$ enforcing dual quorums across elections and commits, `AddVoter`, `RemoveServer`, non-voting `AddLearner` catch-up staging, `PromoteLearner`, and clock-drift-immune lease-free `ReadIndexLeaseFree` / `LinearizableGetReadIndex` with quorum heartbeat barrier & concurrent batch coalescing at `0` WAL writes per read) | — | [`mvc/raft_mvc.go`](../mvc/raft_mvc.go), [`mvc/packs/ops/ops.go`](../mvc/packs/ops/ops.go), `rawgo raft-inspect` |
| **34. Zero-Trusted-Setup Multilinear `LFKN`/`GKR` Proofs & Confidential Pedersen Proof-of-Solvency (`mvc/v1.5.0`)** | [`primitives/zkp`](../primitives/zkp) (`v0.2.0`: multilinear `LFKN` Sumcheck & Goldwasser–Kalai–Rothblum `ProveGKR`/`VerifyGKR` over Mersenne prime $\mathbb{F}_{2^{127}-1}$, NIST P-256 Pedersen homomorphic commitments with SHA-256 nothing-up-my-sleeve generator $H$, $\Sigma$-OR bit-range proofs, and `ProveConfidentialSolvency`/`VerifyConfidentialSolvency`/`VerifyCustomerLiabilityInclusion` over exact `int64` minor units) | — | [`mvc/zkp_mvc.go`](../mvc/zkp_mvc.go), [`mvc/packs/commerce/commerce.go`](../mvc/packs/commerce/commerce.go), `rawgo zkp-inspect` |
| **35. Validated W3C WebAssembly 1.0 Sandboxes, Instant Snapshots & Quota-Bounded `wasi_snapshot_preview1` VFS (`mvc/v1.5.0`)** | [`primitives/wasm`](../primitives/wasm) (`v0.2.0`: static single-pass operand-stack & control-flow `ValidateModule`/`ParseAndValidateModule`, `Table`/`Element` + signature-checked `call_indirect`, `select`, `memory.copy`/`memory.fill`, SHA-256 `CaptureSnapshot`/`RestoreSnapshot`), [`primitives/wasi`](../primitives/wasi) (`v0.2.0`: `PathCreateDirectory`, `PathUnlinkFile`, `PathRename`, `FDReaddir`, `FDFilestatGet`, `PathFilestatGet`, stateless `FDPread`/`FDPwrite`, hard per-tenant VFS/FD/stdout quotas & Merkle SHA-256 `StateDigest()`) | — | [`mvc/wasm_mvc.go`](../mvc/wasm_mvc.go), [`mvc/wasi_mvc.go`](../mvc/wasi_mvc.go), [`mvc/packs/ops/ops.go`](../mvc/packs/ops/ops.go), `rawgo wasm-inspect` |
| **36. Shulman's 3-Modality Real-Cohesive HoTT ($\Pi_{\text{shape}} \dashv \flat \dashv \sharp$) & Kooi–van Benthem Probabilistic DEL (`PDEL`) (`Frontier Wave V`, `mvc/v1.5.0`)** | [`primitives/gentzen`](../primitives/gentzen) (`v0.6.0`: `ShapeType`, `FlatType`, `SharpType`, `ShapeFlatAdjunctionEquiv`, `FlatSharpCrispHomEquiv`, `ShapeBoolEquiv` $\Pi(\text{Bool}) \simeq \text{Bool}$, `ShapeIntervalContractibleEquiv` $\Pi(\mathbb{I}) \simeq \mathbf{1}$, no-retraction separation & `VerifyRealCohesiveSuite`), [`primitives/kripke`](../primitives/kripke) (`v0.5.0`: `PDEL` linear probability inequalities, conditional probability operators, `ProbabilisticProductUpdate`, `VerifyMontyHallPDEL` $2/3$ vs $1/2$ & `VerifyGlostenMilgromPDEL` adverse selection) | Panel VI `"wave5-real-cohesive-dec3d"` SVG/Canvas (`/lab/observatory`) | [`mvc/epistemic_ai_mvc.go`](../mvc/epistemic_ai_mvc.go), [`mvc/packs/ai/ai.go`](../mvc/packs/ai/ai.go), `rawgo real-cohesive-inspect` |
| **37. 3D Tetrahedral Discrete Exterior Calculus (`DEC` Maxwell Hodge) & Lyons–Davie / Lie Log-ODE Rough Differential Equations (`RDE`s + Rough Bergomi) (`Frontier Wave V`, `mvc/v1.5.0`)** | [`primitives/fem`](../primitives/fem) (`v0.3.0`: `SimplicialComplex3D`, $d_1 \circ d_0 = 0$, $d_2 \circ d_1 = 0$, $\star_0..\star_3 \succ 0$, `Decompose3D1Form` solid torus $\beta_1=1$, `Decompose3D2Form` hollow cavity shell $\beta_2=1$, and `Analyze3DCrossTenorArbitrageCube`), [`primitives/sde`](../primitives/sde) (`v0.4.0`: `SolveRDEDavie`, `SolveRDELogODE`, `VerifyPureLevyAreaRDEConvergence`, `SimulateFractionalBrownianMotion` & `PriceRoughBergomiCall`) | Panel VI `"wave5-real-cohesive-dec3d"` + `BigInt` Verifier (`/lab/observatory`) | [`mvc/scicomp_mvc.go`](../mvc/scicomp_mvc.go), [`mvc/quant_risk_mvc.go`](../mvc/quant_risk_mvc.go), [`mvc/packs/scicomp/scicomp.go`](../mvc/packs/scicomp/scicomp.go), [`mvc/packs/commerce/commerce.go`](../mvc/packs/commerce/commerce.go), [`examples/epistemic-quant-lab`](../examples/epistemic-quant-lab) (`/api/lab/frontier-v150`) |
| **38. Systems, Analytical Storage & Capital Markets Increment 11 (`sqlite v0.13.0`, `quic v0.3.0`, `cdc v0.2.0`, `ledger v0.10.0`, `auth v0.12.0`, `@rawgo/frontend@1.11.0`, `mvc/v1.6.0`)** | [`primitives/sqlite`](../primitives/sqlite) (`v0.13.0`: `VectorizedBatch` `GroupBy`/`HashJoin`, SQL:2011 window `EXCLUDE`, row-value `(a,b)>(x,y)` B-Tree seeks), [`primitives/quic`](../primitives/quic) (`v0.3.0`: RFC 9000 §9 Migration + `3x` anti-amplification, `0-RTT` + `AntiReplayStrikeRegister`, RFC 9221/9297 WebTransport datagrams), [`primitives/cdc`](../primitives/cdc) (`v0.2.0`: DBLog `WatermarkChunkedCatchup`, `SchemaEvolutionRegistry`, `TransactionalOutboxRouter`), [`primitives/ledger`](../primitives/ledger) (`v0.10.0`: MAR22 `DRC` + MAR23 `RRAO` + Unified Pillar-1, `camt.054.001.08`, BCBS 248 Intraday Ladder), [`primitives/auth`](../primitives/auth) (`v0.12.0`: `SCIM 2.0` + `SSF`/`RISC`) | [`frontend/auth/scim_ssf.js`](../frontend/auth/scim_ssf.js) (`SCIMDirectoryClient`, `SCIMFilterBuilder`, `SCIMPatchBuilder`, `SSFReceiverClient`) | [`mvc/sqlite_mvc.go`](../mvc/sqlite_mvc.go), [`mvc/quic_mvc.go`](../mvc/quic_mvc.go), [`mvc/cdc_mvc.go`](../mvc/cdc_mvc.go), [`mvc/ledger_mvc.go`](../mvc/ledger_mvc.go), [`mvc/auth_mvc.go`](../mvc/auth_mvc.go), [`examples/global-fx-treasury`](../examples/global-fx-treasury) |
| **39. Threshold Custody (`FROST`), Maliciously-Secure `SPDZ` & `ECDH-PSI`, Ring-LWE `BFV` Homomorphic Risk & Halo `IPA` Accumulation (`mvc/v1.6.0`)** | [`primitives/dkg`](../primitives/dkg) (`v0.2.0`: RFC 9591 2-round `(t, n)` `FROST` Schnorr over P-256, Pedersen+Feldman + rogue-key PoK, identifiable cheater abort, zero-sum `FROSTRefreshShares`), [`primitives/mpc`](../primitives/mpc) (`v0.2.0`: maliciously-secure `SPDZ` over $\mathbb{F}_{2^{127}-1}$ `SPDZMultiply`/`SPDZMACCheck`/`ComputeConfidentialNetExposureSPDZ` + P-256 `RunECDHPrivateSetIntersection`), [`primitives/fhe`](../primitives/fhe) (`v0.2.0`: Ring-LWE `BFV` $O(N\log N)$ NTT, CRT SIMD, 192-bit Garner CRT `BFVMulRelin`, Galois `BFVRotateSlots`/`BFVEncryptedInnerProduct`), [`primitives/ipa`](../primitives/ipa) (`v0.2.0`: Halo `FoldIPA` & `VerifyAccumulatedIPA` with $O(\log d)$ `SuccinctChallengePoly`) | — | [`mvc/packs/commerce`](../mvc/packs/commerce), [`mvc/packs/ops`](../mvc/packs/ops), `rawgo frost-mpc-inspect` |
| **40. Sovereign Agentic `MCP` (`2025-06-18`), Quantized `IVF-PQ` / `RaBitQ` Vector Retrieval & `Peritext` / `MoveTree` Rich-Text CRDTs (`mvc/v1.6.0` & `@rawgo/frontend@1.11.0`)** | [`primitives/mcp`](../primitives/mcp) (`v0.2.0`: `OutputSchema`/`StructuredContent`, `elicitation/create`, `sampling/createMessage`, `roots/list`, `resources/subscribe`, HMAC `CapabilityToken`), [`primitives/vector`](../primitives/vector) (`v0.2.0`: `IVFPQIndex` `32x` `SearchADC`, `RaBitQIndex` POPCNT + rescore `0.9567` Recall@10, `SearchFiltered`, `FuseReciprocalRank`), [`primitives/crdt`](../primitives/crdt) (`v0.3.0`: `PeritextRichText` + Kleppmann cycle-free `MoveTree` over $7! = 5,040$ permutations) | [`frontend/crdt/peritext_movetree.js`](../frontend/crdt/peritext_movetree.js) (`PeritextDoc`, `MoveTree`: `29,484 B` raw / `7,829 B` gzip) | [`mvc/mcp_mvc.go`](../mvc/mcp_mvc.go), [`mvc/vector_mvc.go`](../mvc/vector_mvc.go), [`mvc/packs/ai`](../mvc/packs/ai), [`mvc/packs/data`](../mvc/packs/data), `rawgo mcp-vector-inspect` |
| **41. Frontier Wave VI (`mvc/v1.6.0`): Riehl–Shulman Directed Simplicial HoTT, Miné Relational Octagons, LTL Büchi Lasso Checking, Shock-Capturing Nodal LGL `DG` & Multi-Level `FAS` `MGRIT`** | [`primitives/gentzen`](../primitives/gentzen) (`v0.7.0`: monotone $\mathbb{2}$, $\Delta^2/\Delta^3$, Segal $\Lambda^2_1 \to \Delta^2$ `ComposeDirected`, core $A^\simeq$, `CovariantFibration` & `VerifyDirectedYoneda`), [`primitives/absinterp`](../primitives/absinterp) (`v0.2.0`: Miné Octagons $\pm x_i \pm x_j \le c$, $\mathbb{Z}$-tight `StrongClosure`, $\nabla/\Delta$, `VerifyConservationLoopOctagon`), [`primitives/buchi`](../primitives/buchi) (`v0.2.0`: GPVW `LTLToBuchi` + Blue/Red Nested DFS `ModelCheckLTL` prefix+lasso), [`primitives/dg`](../primitives/dg) (`v0.2.0`: Nodal LGL + `HLLC`/`TVB` + Zhang–Shu positivity `SSPRK3`, `0 allocs/op`, `SimulateLiquidityShockWaveDG`), [`primitives/parareal`](../primitives/parareal) (`v0.2.0`: concurrent `Parareal` + multi-level `FAS` `MGRIT`) | Panel VII SVG/Canvas + `BigInt` Verifier (`/lab/observatory`) | [`mvc/packs/ai`](../mvc/packs/ai), [`mvc/packs/ops`](../mvc/packs/ops), [`mvc/packs/scicomp`](../mvc/packs/scicomp), [`examples/epistemic-quant-lab`](../examples/epistemic-quant-lab) (`/api/lab/frontier-v160`), `rawgo directed-dg-inspect` |
| **42. Lakehouse Columnar Analytics, Market Microstructure & Basel III `IRRBB / LCR / NSFR` (`Increment 12`, `mvc/v1.7.0`)** | [`primitives/sqlite`](../primitives/sqlite) (`v0.14.0`: Selinger/`DPccp` bitmask `PlanJoinOrderDP`/`OptimizeJoinOrderDP`, runtime Split-Block Bloom `ExecuteVectorizedBloomHashJoin`, temporal `ASOF JOIN`/`LEFT ASOF JOIN` + `ExecuteVectorizedAsofJoin`), [`primitives/parquet`](../primitives/parquet) (`v0.2.0`: `EncodeRLEBitPackedHybrid`, `EncodeDeltaBinaryPackedInt64`, `EncodeByteStreamSplitFloat64`, `SplitBlockBloomFilter`, `ColumnarTableScanner` projection pushdown), [`primitives/roaring`](../primitives/roaring) (`v0.2.0`: `Roaring64Bitmap`, `0`-alloc `AndCardinality64`/`OrCardinality64`/`JaccardIndex64`, portable binary codec), [`primitives/orderbook`](../primitives/orderbook) (`v0.2.0`: L3 CLOB `1.05 µs/op`, FIFO Icebergs, `ModifyOrder`, 4 `STPMode`s, `ComputeL3Microstructure`, `VWAPExecutionSweep`), [`primitives/auction`](../primitives/auction) (`v0.2.0`: `ClearFrequentBatchAuction`, `ClearMultiUnitTreasuryAuction` w/ 35% dealer cap, `VerifyVCGProperties`), [`primitives/ledger`](../primitives/ledger) (`v0.11.0`: `SRP31` `ComputeIRRBBStandardized`, `BCP40` `ComputeBaselLCR`, `NSF30` `ComputeBaselNSFR`, ISO 20022 `pacs.009.001.10` `SettlePacs009V10FITransfer`) | — | [`mvc/sqlite_mvc.go`](../mvc/sqlite_mvc.go), [`mvc/ledger_mvc.go`](../mvc/ledger_mvc.go), [`mvc/packs/data`](../mvc/packs/data), [`mvc/packs/commerce`](../mvc/packs/commerce), [`examples/global-fx-treasury`](../examples/global-fx-treasury), `rawgo sqlite-inspect`, `rawgo orderbook-irrbb-inspect` |
| **43. Post-Quantum Signatures (`FIPS 204/205`), Composite PQ JWT/HPKE, Recursive `Path-ORAM` & Rényi Differential Privacy (`mvc/v1.7.0` & `@rawgo/frontend@1.12.0`)** | [`primitives/pqc`](../primitives/pqc) (`v0.2.0`: NIST FIPS 204 `ML-DSA-44/65/87` + explicit $\mathbb{Z}_{8380417}$ `MLDSANTT256`/`MLDSAPower2Round`/`MLDSADecompose`/`MLDSAMakeHint` & pure-Go FIPS 205 `SLH-DSA-SHA2-128s/128f`), [`primitives/auth`](../primitives/auth) (`v0.13.0`: Composite `MLDSA65-Ed25519` `SignCompositePQJWT`/`VerifyCompositePQJWT`, RFC 7638 `ComputeCompositePQJWKThumbprint`, PQ-bound `CreatePQDPoPProof`/`VerifyPQDPoPProof`, RFC 9180 `crypto/hpke` `SealHPKETokenEnvelope`/`OpenHPKETokenEnvelope`), [`primitives/oram`](../primitives/oram) (`v0.2.0`: Stefanov et al. `RecursivePathORAM` & `AuditORAMIndistinguishability`), [`primitives/privacy`](../primitives/privacy) (`v0.2.0`: Mironov `RDPAccountant` `ConvertToApproxDP` + exact `crypto/rand` `SampleDiscreteLaplace`/`SampleDiscreteGaussian`, `ReleaseDPInt64Sum`, `ReleaseDPQuantileExponential`) | [`frontend/auth/pqc_hybrid.js`](../frontend/auth/pqc_hybrid.js) (pure-ESM FIPS 204 `ML-DSA-65` NTT + WebCrypto Ed25519 `CompositePQJWTInspector` & `PQDPoPClientHelper`: `44,868 B` raw / `12,318 B` gzip) | [`mvc/auth_mvc.go`](../mvc/auth_mvc.go), [`mvc/packs/ops`](../mvc/packs/ops), [`mvc/packs/commerce`](../mvc/packs/commerce), `rawgo pqc-oram-inspect` |
| **44. Equality Saturation, Stratified Provenance Datalog & Erasure-Coded Resumable SSR (`mvc/v1.7.0` & `@rawgo/frontend@1.12.0`)** | [`primitives/egraph`](../primitives/egraph) (`v0.3.0`: Lattice `EClassAnalysis[D]`, `ConstantAndIntervalAnalysis`, `MultiPattern`, `ConditionalRewriteRule[D]`, `ExtractOptimalAST`, `ExtractDAGSharedSchedule`), [`primitives/datalog`](../primitives/datalog) (`v0.2.0`: Tarjan SCC `StratifiedProgram`, `EvaluateSemiNaive` + stratified `MIN`/`MAX`/`COUNT`/`SUM`, $\mathbb{N}[X]$ `ExplainWhyProvenance`, `RewriteMagicSets` `4.3x`), [`primitives/nexosjs`](../primitives/nexosjs) (`v0.2.0`: `ResumableSnapshotCodec` `nxrs1` HMAC-SHA256 closure sealing, `PlanSelectiveHydration`, `BuildViewTransitionManifest`), [`primitives/erasure`](../primitives/erasure) (`v0.2.0`: systematic `CauchyRSCodec` `935 MB/s` `0 allocs/op`, Azure `LRCCodec(k,l,g)`, `ScrubAndLocateCorruptedShard`) | [`frontend/nexos/resumable_transitions.js`](../frontend/nexos/resumable_transitions.js) (`verifyResumableSnapshotSeal`, `ResumableIslandController`, `ViewTransitionNavigator`: `39,339 B` raw / `10,245 B` gzip) | [`mvc/packs/ai`](../mvc/packs/ai), [`mvc/packs/data`](../mvc/packs/data), `rawgo egraph-datalog-inspect` |
| **45. Frontier Wave VII (`mvc/v1.7.0`): Synthetic Pushout Cohomology, Timed Automata `ExtraLUPlus`, 3D Octree `FMM`, Adaptive `ETDRK4` Merton PIDE & 6D/10D Tensor-Train `TT-ALS` PDEs** | [`primitives/gentzen`](../primitives/gentzen) (`v0.8.0`: Homotopy Pushouts `PushInl`/`PushInr`/`PushGlue`/`ElimPushout`, Suspension $\Sigma\mathbf{2} \simeq S^1$, Torus $T^2$ `TorusSurf` vs. $S^1\vee S^1$, `ComputeMayerVietorisPushout` SNF torsion), [`primitives/timedauto`](../primitives/timedauto) (`v0.2.0`: `ClockZoneDBM` `NormalizeExtraLUPlus`, `VerifyTimedSafetyWithWitness` + `ReplayConcreteTimedTrace`, `ComposeTimedAutomataProduct`, `VerifySettlementSLATimedSuite`), [`primitives/fmm`](../primitives/fmm) (`v0.2.0`: 3D Adaptive Octree `Solve3DLaplaceFMM`, `Solve3DScreenedYukawaFMM`, `Solve3DChebyshevFMM`, $<10^{-7}$ error, $O(N)$ scaling), [`primitives/etdrk4`](../primitives/etdrk4) (`v0.2.0`: `IntegrateAdaptiveETDRK43`, `Solve2DAllenCahnETDRK4`, `Solve2DGrayScottETDRK4`, `SolveMertonJumpPIDEETDRK4`), [`primitives/tucker`](../primitives/tucker) (`v0.2.0`: Oseledets `TTTensor`, `TTSVD`, `TTRound`, `TTDot`, `TTOperator`, 6D/10D `SolveTTALS` `>14,500x` compression) | **Panel VIII** SVG/Canvas + `BigInt` Verifier (`/lab/observatory`) | [`mvc/packs/ai`](../mvc/packs/ai), [`mvc/packs/ops`](../mvc/packs/ops), [`mvc/packs/scicomp`](../mvc/packs/scicomp), [`examples/epistemic-quant-lab`](../examples/epistemic-quant-lab) (`/api/lab/frontier-v170`), `rawgo pushout-tt-inspect` |
| **46. Unified Multilingual Back-Office, Privacy Analytics, AI Co-Pilot, Form Builder, Headless/Feeds/Static CMS & Collaborative Studio (`primitives/admin v0.4.0`, `@rawgo/frontend/admin`, `mvc/packs/admin`, `mvc/v1.11.0`)** | [`primitives/admin`](../primitives/admin) (`v0.4.0`: multilingual `LocaleSpec` / `ContentTranslation` + `hreflang` SEO, zero-cookie SHA-256 Privacy Analytics `/admin/analytics` + `/admin/beacon`, `EditorialAssistant` co-pilot `/admin/api/ai/assist`, relational `BelongsToSpec` / `HasManySpec` + `SavedViewSpec` + `ResourceWorkflowSpec`, `FormSpec` / `FormSubmission` Form Builder, ETag-cached Headless Delivery API + `IssueDeliveryToken`, RSS 2.0 / Atom 1.0 / JSON Feed 1.1 / XML Sitemap + OpenGraph/JSON-LD SEO, SSRF-guarded HMAC-SHA256 `WebhookEndpoint`s, `ExportStaticSite` / `.tar.gz` Static Site Exporter, `SQLCMSBackend` + `ClusterReplicator`, Rich Multi-Attribute Block Studio + `CustomBlockSpec`, Visual Menu Builder, `ThemeSpec` Switcher & Signed Preview, HTML Revision Diffs, MIME + SHA-256 Media Library, WCAG 2.2 AA UI, and CRC32 `FileAuditSink`) | [`frontend/admin/index.js`](../frontend/admin/index.js) (`AdminBlockComposerState`, `AdminPrivacyBeaconClient`, `AdminDeliveryClient` ETag/`304` cache, `computeBlockReadingStats`, `AdminCollaborativeStudioSession` `PeritextDoc` + `MoveTree`, `AdminBulkSelectionModel`, `AdminCommandPaletteController`, `#admin`) | [`mvc/packs/admin/admin.go`](../mvc/packs/admin/admin.go), [`v2_bridges.go`](../mvc/packs/admin/v2_bridges.go) & [`v4_bridges.go`](../mvc/packs/admin/v4_bridges.go) (`AIVectorEditorialAssistant`, `NewAdminMCPServer`, `NegotiateRequestLocale`, `SQLCMSBackend`, `RaftAdminReplicator`, `CRDTCollabEngine`, `NewWASISandboxedBlockRenderer`, `admin.cms.export_static`, BM25 Search, `image.Fit` thumbnails, Access RBAC), [`mvc/admin_panel_mvc.go`](../mvc/admin_panel_mvc.go), [`examples/sovereign-press`](../examples/sovereign-press), [`examples/admin-showcase`](../examples/admin-showcase), `rawgo scaffold --profile core --packs admin`, `rawgo admin-inspect` |
| **47. SQLite `v0.15.0` (`MERGE INTO`, Morsel Parallelism & SQL/PGQ), Columnar `OLAP`, Succinct Indexing & Cost-Scaling Treasury (`Increment 13`, `mvc/v1.9.0`)** | [`primitives/sqlite`](../primitives/sqlite) (`v0.15.0`: SQL:2016 `MERGE INTO` + `RETURNING`, `ExecuteMorselParallelScanAgg` `4.29x` 8-worker speedup, SQL/PGQ `ExecuteGraphPathMatch`), [`primitives/olap`](../primitives/olap) (`v0.2.0`: `DataCube` Iceberg top-$k$, `0`-alloc `HLLSketch` `6.55 ns/op` & `DDSketch` `30.9 ns/op`, `SelectionVector` `5.09x`), [`primitives/fmindex`](../primitives/fmindex) (`v0.2.0`: `WaveletFMIndex`, `BidirectionalFMIndex`), [`primitives/succinct`](../primitives/succinct) (`v0.2.0`: $O(1)$ `CompactRankSelect` `35 ns/op` `0` allocs, `SuccinctRMQ`, `LOUDSNavigator`), [`primitives/mincostflow`](../primitives/mincostflow) (`v0.2.0`: Goldberg–Tarjan `SolveCostScalingCirculation` & `OptimizeMultilateralNettingFlow`), [`primitives/ledger`](../primitives/ledger) (`v0.12.0`: `MAR50` `ComputeBaselSACVA`, `OPE25` `ComputeBaselSMAOpRisk`, `camt.053.001.10` `ReconcileCamt053V10Statement`) | — | [`mvc/sqlite_mvc.go`](../mvc/sqlite_mvc.go), [`mvc/ledger_mvc.go`](../mvc/ledger_mvc.go), [`mvc/packs/data`](../mvc/packs/data), [`mvc/packs/commerce`](../mvc/packs/commerce), [`examples/global-fx-treasury`](../examples/global-fx-treasury) (`v1.9.0`: `/api/treasury/v180-unification`, WS `treasury.v180_unification`, TCP `FXTK V180`), `rawgo sqlite-inspect`, `rawgo olap-succinct-inspect` |
| **48. Enclave `Vault` KMS, Cedar `Policy` + Symbolic ROBDD Diff, `ZDD`/`CTL` `BDD`, RFC 9162 `SBOM` OpenVEX & WebAuthn `PRF` / `RAR` PQ-`DPoP` (`mvc/v1.9.0` & `@rawgo/frontend@1.13.0`)** | [`primitives/vault`](../primitives/vault) (`v0.2.0`: Enclave `TransitEngine` convergent AES-256-GCM, zero-plaintext `RewrapCiphertext`, dual `ML-DSA-65 + Ed25519` signing, Shamir `RekeyCeremony`, `LeaseTreeManager`), [`primitives/policy`](../primitives/policy) (`v0.2.0`: `EvaluateCedar` & ROBDD `DiffCedarPoliciesSymbolic`), [`primitives/bdd`](../primitives/bdd) (`v0.2.0`: `ZDDManager`, `VerifySymbolicCTL`, Rudell `SiftVariableOrder` `-96.6%`), [`primitives/sbom`](../primitives/sbom) (`v0.2.0`: RFC 9162 Merkle Transparency Log `ProveInclusion`/`ProveConsistency`, hybrid PQ DSSE, `EvaluateVEXReleaseGate`), [`primitives/auth`](../primitives/auth) (`v0.14.0`: WebAuthn L3 `prf` DEK envelopes, RFC 9396 `RAR` + `MLDSA65-Ed25519` PQ-`DPoP` & Step-Up, `CAEP`, `SelectiveMerkleCredential`) | [`frontend/auth/prf_stepup_rar.js`](../frontend/auth/prf_stepup_rar.js) (`31,719 B` raw / `8,361 B` gzip), [`frontend/storage/opfs_wal_sync.js`](../frontend/storage/opfs_wal_sync.js) (`24,395 B` raw / `6,439 B` gzip; `49` entrypoints, `36` `#imports`) | [`mvc/auth_mvc.go`](../mvc/auth_mvc.go), [`mvc/packs/ops`](../mvc/packs/ops), `rawgo vault-policy-sbom-inspect` |
| **49. Lock-Free `Disruptor`, `TL2` `STM`, `GF(256)` Systematic Raptor `Fountain`, `2WL`/`DRAT` `CDCL` & Incremental Rope `LSP` (`mvc/v1.9.0`)** | [`primitives/disruptor`](../primitives/disruptor) (`v0.2.0`: `0`-alloc `PublishBatch` `72 ns/op`, LMAX `DiamondPipeline` `177 ns/op`, `WorkPool[T]`), [`primitives/stm`](../primitives/stm) (`v0.2.0`: `TL2` opacity, blocking `Retry()`, `AlwaysInvariant`, `TChan[T]`, 64-way `TMap[K,V]`), [`primitives/fountain`](../primitives/fountain) (`v0.2.0`: `SystematicRaptorCodec` $\text{GF}(256)$ $K+2$ recovery), [`primitives/cdcl`](../primitives/cdcl) (`v0.2.0`: `SolveCDCL2WL` `2WL`+`1-UIP`+`VSIDS`+Luby & `VerifyDRATProof`), [`primitives/lsp`](../primitives/lsp) (`v0.2.0`: AVL UTF-16 `TextRope`, LSP 3.17 delta semantic tokens, cross-layer `.go` + `.rawgo.html` `WorkspaceEdit` rename & quick-fixes) | — | [`mvc/lsp_mvc.go`](../mvc/lsp_mvc.go), [`mvc/packs/protocol`](../mvc/packs/protocol), [`mvc/packs/ai`](../mvc/packs/ai), `rawgo disruptor-fountain-cdcl-inspect`, `rawgo lsp` |
| **50. Frontier Wave VIII (`mvc/v1.9.0`): Synthetic Hopf Fibration & Serre Spectral Sequence, Karp–Miller / Siphon-Trap Petri Nets, Ruge–Stüben `AMG`, Borges `WENO-Z` Euler & Faugère $F_4$ `Gröbner`** | [`primitives/gentzen`](../primitives/gentzen) (`v0.9.0`: Synthetic Hopf fibration $S^1 \hookrightarrow S^3 \xrightarrow{\eta} S^2$ $H(\eta)=1$, James $J(A)$, exact `*big.Rat` Serre `ComputeSpectralSequence` separating $S^3$ `[1,0,0,1]` vs. $S^2\times S^1$ `[1,1,1,1]` & $S^7$), [`primitives/petri`](../primitives/petri) (`v0.2.0`: `BuildKarpMillerTree`, `ComputeMinimalPInvariants`, Siphon-Trap `CertifyAtomicSettlementPetriNet`), [`primitives/multigrid`](../primitives/multigrid) (`v0.2.0`: Ruge–Stüben `BuildAMGHierarchy`/`SolveAMGCG` 4–7 iter `<1e-10` on $10^4\times$ jumping-conductivity & `SolveFMG2D`), [`primitives/weno`](../primitives/weno) (`v0.2.0`: 5th-order Borges `WENO-Z` `order 5.09` + Euler `HLLC` & `SSP-RK3` `SolveEuler1DWENOZ`, Sod $L^1$ $\rho$ `0.22%`, conservation `3.8e-14`), [`primitives/grobner`](../primitives/grobner) (`v0.2.0`: Faugère $F_4$ `ComputeGrobnerF4`, Rabinowitsch `ProveRadicalIdealMembership`, `AnalyzeQuotientAlgebra`) | **Panel IX** `svg-hopf-spectral-petri` + `canvas-amg-wenoz-sod` (`/lab/observatory`) | [`mvc/packs/ai`](../mvc/packs/ai), [`mvc/packs/ops`](../mvc/packs/ops), [`mvc/packs/scicomp`](../mvc/packs/scicomp), [`examples/epistemic-quant-lab`](../examples/epistemic-quant-lab) (`/api/lab/frontier-v180`), `rawgo hopf-amg-weno-inspect` |
| **51. Systems, Wire Persistence, Enterprise Federation & SRE Rollout Increment 14 (`sql v0.4.0`, `iam v0.2.0`, `access v0.3.0`, `deploy v0.7.0`, `unified v0.12.0`, `queue v0.3.0` — `mvc/v1.12.0`)** | [`primitives/sql`](../primitives/sql) (`v0.4.0`: PostgreSQL v3 Extended-Query `Pipeline` Mode, `pgoutput` v1/v2 logical replication binary codec & `PGOutputStreamDecoder`, Causal Read-Your-Writes `ReplicaRouter`), [`primitives/iam`](../primitives/iam) (`v0.2.0`: OpenID Federation 1.0 `entity-statement+jwt`, `VerifyTrustChain`, 7-operator `CombineMetadataPolicies`/`ApplyMetadataPolicy`, `trust-mark+jwt` & `FederationAuthorityServer`, plus OAuth 2.0 `OAuth-Client-Attestation` + `OAuth-Client-Attestation-PoP`), [`primitives/access`](../primitives/access) (`v0.3.0`: parameterized contextual `CaveatDefinition` 3-valued AST, `LeopardGroupIndex` `7.63x` bitset reachability, reverse `LookupResources`/`LookupSubjects`), [`primitives/deploy`](../primitives/deploy) (`v0.7.0`: Google SRE multi-window burn-rate `TrafficSplitCanaryController` & `0`-alloc `CanaryTrafficRouter`), [`primitives/unified`](../primitives/unified) (`v0.12.0`: Nichols–Jacobson `CoDelLifoAdmissionController` & `CostWeightedTokenLimiter`), [`primitives/queue`](../primitives/queue) (`v0.3.0`: durable topological `EnqueueDAG` & per-queue `SetQueueRateLimit`) | — | [`mvc/sql_mvc.go`](../mvc/sql_mvc.go), [`mvc/iam_mvc.go`](../mvc/iam_mvc.go), [`mvc/access_mvc.go`](../mvc/access_mvc.go), [`mvc/deploy_mvc.go`](../mvc/deploy_mvc.go), [`mvc/unified_mvc.go`](../mvc/unified_mvc.go), [`mvc/packs/data`](../mvc/packs/data), [`mvc/packs/ops`](../mvc/packs/ops), [`mvc/packs/protocol`](../mvc/packs/protocol), `rawgo federation-canary-inspect` |

---

## 2. Public Usage Patterns (Standalone Go vs. Composed MVC)

### 2.1 Shared Isomorphic Blade Views, Lossless `int64` / `PortableMoney` & 5-Tier State Authority

Authoritative templates live once under `resources/views/` (e.g., `resources/views/account/overview.blade.html`). Private templates (`*.server.blade.html`, `admin/*`, `emails/*`, `_private/*`, or `views.MarkServerOnly(name, true)`) render on the Go server and are automatically excluded from `/_view/manifest` and rejected with `403 Forbidden` on `/_view/artifacts`.

```go
// Standalone Go usage (zero mvc import)
views := view.NewEngine(nil, nil)
_ = views.SetRoot("resources/views")
views.SetDevReload(false) // true in development for live SHA-256 revision reload

state := map[string]any{
    "user":      map[string]any{"name": "Ada", "profile": map[string]any{"bio": "Systems Engineer"}},
    "ledgerSeq": int64(9007199254740993), // > Number.MAX_SAFE_INTEGER; preserved as BigInt in JS
    "balance":   view.NewPortableMoney(125099, "USD", 2),
}
htmlOut, err := views.RenderBladeFragment("account/overview", state)
wireJSON, err := view.EncodePortableState(state) // emits {"$rawgo_type":"int64",...} & {"$rawgo_type":"money",...}
```

```js
// Vanilla Browser ESM hydration (zero eval / new Function)
import {
  hydrateIsomorphicView,
  revivePortableState,
  StatePrecedenceCoordinator,
} from '/reactive/isomorphic/hydrateBladeView.js';

const revived = revivePortableState(rawWireJson); // ledgerSeq -> 9007199254740993n, balance -> PortableMoney
const handle = hydrateIsomorphicView({
  root: document.getElementById('account-root'),
  artifact,
  initialState: revived,
  expectedRevision: manifest.views['account/overview'].revision,
});
```

**5-Tier State Precedence Contract** ([`StatePrecedence.js`](../frontend/reactive/isomorphic/StatePrecedence.js) & [`LiveReactiveAdapter.js`](../frontend/live/reactive/LiveReactiveAdapter.js)):
1. **Tier A (Authoritative Server State)**: Monotonic `serverRevision`; stale out-of-order pushes (`rev <= serverRevision`) are rejected without clobbering active drafts.
2. **Tier B (Ephemeral Browser UI State)**: Local tabs/drawers/focus (`ui.*`) stay isolated on the tab and never shadow Tier A business fields.
3. **Tier C (Uncommitted User Drafts)**: Active form edits (`draft.*`) survive stale server pushes and `409 VERSION_CONFLICT` responses so users can reconcile without losing keystrokes; `BroadcastChannel` (`CrossTabBus` / `LiveTabCoordinator`) syncs within the same browser profile only.
4. **Tier D (Persisted Browser Cache / SDSPA NavCache)**: Keyed by `${sessionEpoch}|${layout}|${url}` and `source_revision`; invalidated automatically on template revision drift or logout/revocation.
5. **Tier E (Derived / Optimistic Overlay)**: Rolled back cleanly on `409 Conflict` or transport rejection while promoting authoritative conflict metadata into Tier A.

### 2.2 Expressive Routing & Overridable Starter Routes

```go
// Standalone router: register framework/pack defaults with .Default() so consumer routes win cleanly
rt := router.New(router.Options{})
rt.Post("/auth/login", defaultLoginHandler).Name("auth.login").Default()
rt.Post("/auth/login", customAppLoginHandler).Name("auth.login") // replaces default cleanly without conflict

// Composed MVC fluent routing + signed URLs + model binding
api := app.Routes().Prefix("/api/v1").Middleware("auth")
api.Get("/loans/:id", showLoanHandler).Where("id", `^[a-zA-Z0-9_-]+$`).Name("loans.show")
signedURL, _ := app.TemporarySignedRouteURL("loans.show", 15*time.Minute, map[string]string{"id": "ln_1"}, nil)
```

Inspect all registered routes, names, parameter constraints, middleware chains, and `.Default()` flags via CLI:
```sh
cd mvc && go run ./cmd/rawgo route:list --json
```

### 2.3 Typed Changesets, `AfterCommit`, `EXPLAIN QUERY PLAN` & Hybrid Outbox

```go
// Typed Changeset validation + transactional AfterCommit hook (never fires on Rollback)
cs := store.CastChangeset(inputMap, []string{"title", "amount_minor", "status"}).
    ValidateRequired("title", "status").
    ValidateNumberMin("amount_minor", 1)
if !cs.Valid() {
    return cs.Errors()
}

err := db.WithTx(ctx, func(tx *store.Tx) error {
    rec, err := tx.Insert("deals", cs.Changes())
    if err != nil {
        return err
    }
    tx.AfterCommit(func() {
        _ = app.PublishCommittedDomainEvent(ctx, "deal.created", rec)
    })
    return nil
})

// Pure-Go SQLite query plan inspection
planRows, err := sqliteEngine.ExplainQueryPlan("SELECT id, title FROM deals WHERE tenant_id = ? AND status = ?", "t1", "open")
// -> SEARCH deals USING INDEX idx_deals_tenant_status (tenant_id=? AND status=?)
```

### 2.4 Single-Port `rawgo-unified` with `CPUExecutionBudget` Fairness

```go
budget := unified.NewCPUExecutionBudget(unified.CPUBudgetOptions{
    MaxWorkers:  4,
    MaxQueue:    16,
    TaskTimeout: 2 * time.Second,
})
defer budget.Close()

// Heavy numerical / Monte-Carlo endpoint sheds overload with 429 Too Many Requests
// while /healthz, auth, and WebSocket heartbeats remain sub-millisecond on the same port.
mux.Handle("/api/calibrate", budget.Middleware(http.HandlerFunc(runHeavyCalibration)))
```

### 2.5 FAPI 2.0 Sender-Constrained `DPoP` (RFC 9449), `PAR` (RFC 9126), Device Flow (RFC 8628) & Vanilla WebCrypto

```go
// Protect an API route with sender-constrained RFC 9449 DPoP proof + cnf.jkt + DPoP-Nonce enforcement.
// Tokens with cnf.jkt presented via Authorization: Bearer are rejected with 401 invalid_token.
app.Router.Get("/api/portfolio", app.RequireDPoP(auth.DPoPResourceOptions{
    RequiredScopes: []string{"portfolio:read"},
    RequireNonce:   true,
})(portfolioHandler))
```

```js
// Browser ESM (@rawgo/frontend/auth/dpop): WebCrypto ECDSA P-256 keypair + automatic DPoP-Nonce retry
import { DPoPClient } from '/_frontend/auth/dpop.js';

const dpop = new DPoPClient({ accessToken });
const res = await dpop.fetch('/api/portfolio');
```

### 2.6 Regulated Settlement Rails (`NACHA ACH` + `ISO 20022`) & `SCRA` `6.00%` / Usury Guardrails

```go
// Encode 94-byte fixed-width NACHA ACH & ISO 20022 pain.001.001.09, then reconcile camt.053.001.08 + R01 returns
rawACH, err := ledger.EncodeNACHA(achFile)
painXML, err := ledger.EncodeISO20022Pain001(creditInit)
stmt, err := ledger.ParseISO20022Camt053(camtXMLBytes)
reconReport, err := ledger.ReconcileSettlementRun(gl, ledger.SettlementReconciliationRequest{
    RunID:                "run-2026-11-14",
    OperatingCashAccount: "asset:operating_cash",
    CashInTransitAccount: "asset:cash_in_transit",
    Servicer:             servicer,
    PendingItems:         pending,
    Statement:            stmt,
    ACHReturns:           returns,
})

// Apply SCRA (50 U.S.C. § 3937) 6.00% active-duty cap with retroactive excess interest forgiveness (never deferred)
scraRes, err := servicer.ApplySCRAProtection(gl, "LN-1001", ledger.SCRAApplicationRequest{
    ActiveDutyStartDate: ordersStart,
    ActiveDutyEndDate:   ordersEnd,
    OrdersReceivedDate:  noticeDate,
    IsMortgage:          false,
})
```

### 2.7 Pure-Go SQLite `v0.5.0`: `ANALYZE` (`sqlite_stat1`), `GENERATED ALWAYS AS` & Online `BackupTo` / `VACUUM INTO`

```sql
CREATE TABLE settlements (
    id INTEGER PRIMARY KEY,
    status TEXT NOT NULL,
    customer_code TEXT NOT NULL,
    gross_cents INTEGER NOT NULL,
    fee_cents INTEGER GENERATED ALWAYS AS ((gross_cents * 1) / 100) STORED,
    net_cents INTEGER GENERATED ALWAYS AS (gross_cents - fee_cents) VIRTUAL
);
CREATE INDEX idx_status_low ON settlements(status);
CREATE INDEX idx_customer_high ON settlements(customer_code);
CREATE INDEX idx_net_virtual ON settlements(net_cents);

ANALYZE; -- populates sqlite_stat1 so planner selects idx_customer_high over idx_status_low
VACUUM INTO 'backups/settlements_snapshot.sqlite'; -- consistent single-file snapshot with zero freelist pages
```

### 2.8 Preemptive Out-of-Process Worker Supervision (`SubprocessExecutionPool`)

```go
// Explicit lifecycle: NewSubprocessExecutionPool spawns 0 OS processes until Start(ctx).
// Non-cooperative infinite CPU loops are preemptively terminated (SIGINT -> SIGKILL -> 504) and respawned.
cfg := unified.DefaultSubprocessPoolConfig(workerBin, "--worker")
cfg.MaxWorkers = 4
cfg.TaskTimeout = 500 * time.Millisecond
pool, err := app.NewSubprocessPool(cfg)
_ = pool.Start(ctx)
app.Router.Post("/api/sandbox/eval", pool.Handler("eval"))
```

### 2.9 RFC 9635 `GNAP`, NIST FIPS 203 `X25519MLKEM768` PQ-Hybrid Envelopes & `@rawgo/frontend@1.10.0`

```go
// Server-side RFC 9635 GNAP + FIPS 203 X25519MLKEM768 confidential token issuance (primitives/auth v0.11.0)
gnapSrv, err := auth.NewGNAPServer(auth.GNAPServerConfig{IssuerURL: "https://auth.example.org"})
pqKeyPair, err := auth.GenerateX25519MLKEM768KeyPair()

tok, err := auth.IssuePQHybridConfidentialToken(
    pqKeyPair.PublicKey(),
    edSigner,
    "issuer-ed25519-1",
    auth.PQHybridTokenClaims{
        Issuer:    "https://auth.example.org",
        Subject:   "acct_treasury_dealer_1",
        Audience:  "https://fx.example.org",
        ExpiresAt: time.Now().Add(10 * time.Minute).Unix(),
        Access:    []auth.AccessRight{{Type: "fx.pvp.execute", Actions: []string{"settle"}, Locations: []string{"https://fx.example.org/api/pvp"}}},
    },
)
verifiedClaims, err := auth.VerifyPQHybridConfidentialToken(tok, pqKeyPair, edSigner.Public().(ed25519.PublicKey), time.Now())
```

```js
// Browser ESM (@rawgo/frontend/auth/gnap_pqhybrid v1.10.0, 21,813 B raw / 5,047 B gzip, 0 npm deps)
import { GNAPClient, generateGNAPClientKeyPair } from '@rawgo/frontend/auth/gnap_pqhybrid';

const clientKey = await generateGNAPClientKeyPair('jwsd');
const gnap = new GNAPClient({ asEndpoint: '/gnap/tx', keyPair: clientKey });
const grant = await gnap.requestGrant({
  access: [{ type: 'fx.pvp.execute', actions: ['settle'] }],
  interact: { start: ['redirect'], finish: { method: 'redirect', uri: window.location.origin + '/cb' } },
});
```

### 2.10 Pure-Go SQLite `v0.12.0`: `STRICT` Tables, Zero-Lookup Expression Indexes & `PERCENTILE_CONT`

```sql
CREATE TABLE fx_executions (
    exec_id     INTEGER PRIMARY KEY,
    pair_code   TEXT NOT NULL,
    venue_tag   TEXT NOT NULL,
    spread_bps  REAL NOT NULL,
    payload     BLOB
) STRICT;

-- Expression index pushes down predicates & ORDER BY with 0 Table B-Tree lookups (104.6x speedup):
CREATE INDEX idx_fx_norm_pair ON fx_executions((LOWER(pair_code)), spread_bps);

SELECT
    PERCENTILE_CONT(0.50) WITHIN GROUP (ORDER BY spread_bps) AS p50_bps,
    PERCENTILE_CONT(0.95) WITHIN GROUP (ORDER BY spread_bps) AS p95_bps,
    MEDIAN(spread_bps) AS median_bps,
    MODE(venue_tag)    AS modal_venue
FROM fx_executions
WHERE LOWER(pair_code) = 'eur/usd';
```

### 2.11 Ongaro §6 Joint-Consensus Raft, Coalesced `ReadIndex` & Tail-Tolerant Outbound Hedging

```go
// Lease-free clock-drift-immune linearizable ReadIndex (2,232 ns/op coalesced, 0 WAL writes per read):
val, ok, err := leaderNode.LinearizableGetReadIndex(ctx, "fx:nostro:usd")

// Two-phase Ongaro §6 Joint Consensus C_old -> C_old,new -> C_new dynamic membership:
_ = leaderNode.AddLearner(ctx, "node-4", "10.0.4.10:9400")
_ = leaderNode.PromoteLearner(ctx, "node-4")

// Tail-tolerant outbound HTTP hedging with rolling P95 delay, 10% HedgeBudgetBucket & AdaptiveCircuitBreaker:
rt := unified.NewResilientOutboundTransport(http.DefaultTransport,
    unified.HedgedExecutorConfig{MaxHedges: 1, InitialDelay: 5 * time.Millisecond},
    unified.AdaptiveCircuitBreakerConfig{MinSamples: 20, FailureRatioTrip: 0.5, OpenCooldown: 2 * time.Second},
)
```

---

## 3. Migration Guide (Material Contract Updates)

1. **Starter Auth Routes Use `.Default()` Overridable Registration**:
   - `mvc.New` mounts starter auth endpoints (`/auth/register`, `/auth/login`, `/auth/logout`, `/auth/mfa`, `/auth/email/verify`, `/auth/forgot-password`, `/auth/reset-password`) with `.Default()`. Applications that register their own `app.Router.Post("/auth/login", ...)` replace the starter handler cleanly instead of panicking or requiring opt-out flags.
2. **Immutable Copy-On-Write `ModelQuery` Chaining (`mvc/eloquent_mvc.go`, `primitives/rawmongo`)**:
   - Chaining `base := app.Query("orders").Where("tenant_id", "=", tID)` into `open := base.Where("status", "=", "open")` and `closed := base.Where("status", "=", "closed")` now clones filter/sort/preload slices on write so derived queries never mutate shared base builders.
3. **Lossless Portable Values (`$rawgo_type`) Across Server↔Browser JSON**:
   - `view.EncodePortableState` encodes `int64`/`uint64` outside `±(2^53 - 1)` as `{"$rawgo_type":"int64","value":"..."}` and `view.PortableMoney` as `{"$rawgo_type":"money","amount_minor":"...","currency":"...","scale":2}`. Browser consumers should pass hydration payloads through `revivePortableState(raw)` (automatic inside `hydrateIsomorphicView`) to receive native `BigInt` and `PortableMoney` instances.
4. **OAuth2 Authorization Code Requires PKCE `S256` (RFC 9700)**:
   - `auth.OAuth2Server` rejects `plain` or missing `code_challenge` on Authorization Code requests by default and revokes the entire token family if a rotated refresh token is replayed. Update OAuth2 clients to send `code_challenge_method=S256`.
5. **Canonical View Namespace Separation in `BuildViewManifest()`**:
   - File-backed components (`resources/views/components/stat-card.blade.html`), layouts (`layouts/*`), and partials (`partials/*`) are published in `manifest.views` under their canonical prefixed paths (`"components/stat-card"`, `"layouts/app"`), while `ViewManifestEntry.Components` and `BrowserViewArtifact.Components` list short `<x-...>` names (`["stat-card"]`).
6. **`sdspa.Engine.Wrap` Tunnel & Stream Passthrough**:
   - `sdspa.Engine.Wrap` automatically bypasses response buffering for `CONNECT` (RFC 9297 WebTransport), `Upgrade` handshakes (WebSocket), `text/event-stream` SSE, and explicit `http.Flusher.Flush()` calls, while injecting `<meta name="sdspa-epoch">` into buffered `text/html` documents.

---

## 4. Runnable Showcase Applications & Live Conformance Suite

### 4.1 `examples/isomorphic-studio` (Workflows 1 & 2 — Full-Stack Authenticated Studio + Hybrid Data Outbox)
Exercises shared Blade views (`$user->name`, `$user?->profile?->bio`, `@markdown`, `/_view/manifest`), lossless `int64`/`PortableMoney`, `rawgo-live`, `rawgo-sdspa`, starter/Sanctum/PKCE OAuth2/OIDC auth, permission-scoped `AdminResourceRegistry`, Markdown mail + notification inbox, and SQLite→`rawmongo` transactional outbox + drift `Reconcile` + durable queue recovery.
```sh
cd examples/isomorphic-studio
CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```

### 4.2 `examples/enterprise-credit-desk` (Workflows 3 & 4 — Standalone Go + Composed MVC Parity)
Exercises both [`standalone/desk.go`](../examples/enterprise-credit-desk/standalone/desk.go) (zero `mvc` import) and [`main.go`](../examples/enterprise-credit-desk/main.go) (`mvc.App`) over a single `rawgo-unified` port (HTTP + WebSocket + framed TCP + UDP) with Fixed Mortgage + Reg Z APR, CFPB Average Daily Balance & CARD Act 12 CFR 1026.53 revolving credit, ARM + IO + Balloon schedules, NACHA ACH + ISO 20022 `pain.001`/`camt.053` 3-way reconciliation + `R01` NSF reversal (`GET /desk/settlement`), SCRA `50 U.S.C. § 3937` `6.00%` active-duty cap + usury guardrails, GAAP Trial Balance / Balance Sheet / Income Statement, `gaussquad` spline + Brent Z-spread, `tensor` SVD, and `sim` calibration + LHS sweeps under `CPUExecutionBudget`.
```sh
cd examples/enterprise-credit-desk
CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run . --demo
```

### 4.3 Live Server↔Browser Conformance & Failure Evidence
[`mvc/isomorphic_live_conformance_test.go`](../mvc/isomorphic_live_conformance_test.go) + [`frontend/tools/test-live-server-conformance.mjs`](../frontend/tools/test-live-server-conformance.mjs) start a real `mvc.App` HTTP + WebSocket server backed by pure-Go SQLite and `MVCLiveStore` and prove:
1. Initial SSR ↔ browser `IsomorphicBladeEngine` normalized DOM equivalence + lossless `9007199254740993` (`int64` / `BigInt`) + `PortableMoney` (`USD 1250.99`) + `@markdown` XSS/URL sanitization + `403` exclusion of `*.server.blade.html` and `admin/*`.
2. Editing `account/overview.blade.html` once on disk advances SHA-256 `source_revision` simultaneously in Go SSR, `/_view/manifest`, and browser `hydrateIsomorphicView` (`409 RAWGO_VIEW_REVISION_MISMATCH` on stale `?rev=`).
3. Corrupted SSR markup recovery, preserved DOM node identity on keyed morph, preserved `<input>` focus + `selectionStart`/`selectionEnd` cursor + pre-hydration user typing, and one-time listener attachment + unmount cleanup.
4. Tiers A–E state precedence (`409 VERSION_CONFLICT` preserves Tier C user draft while updating Tier A to rev 2), same-profile cross-tab sync vs. separate browser profile (`Bob` vs. `Ericson`) isolation, `all_devices` logout session-epoch revocation, and **full server shutdown + restart** proving durable SQLite + `MVCLiveStore` pre-ACK disconnect action retry deduplication (`duplicate_ignored`, `replayed: true`, zero double-apply).

```sh
node frontend/tools/test-live-server-conformance.mjs --selftest
cd mvc && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v -run "^TestIsomorphicLiveServerBrowserConformance$" .
cd mvc && RAWGO_SKIP_NODE=1 CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v -run "^TestIsomorphicLiveServerBrowserConformance$" .
```

### 4.4 `examples/global-fx-treasury` (Flagship Dual-Mode Multi-Currency FX Treasury, CLS Atomic PvP, Basel III `FRTB-SBM` / `SA-CCR` / `BA-CVA` & RFC 9635 `GNAP` + FAPI 2.0)
Exercises both [`standalone/treasury.go`](../examples/global-fx-treasury/standalone/treasury.go) (`0` `mvc` imports) and [`main.go`](../examples/global-fx-treasury/main.go) (`mvc.App`) over a single `rawgo-unified` port (`HTTP` + `WebSocket` + `"FXTK "` framed `TCP` + `"FXUDP:"` `UDP`) with 4-currency G10 Nostro books (`USD`, `EUR`, `GBP`, `0`-decimal `JPY`), atomic CLS-style Payment-versus-Payment (`ExecutePvPSettlement`) with zero Herstatt settlement exposure, Basel III MAR21 `FRTB-SBM` (`EvaluateDeskFRTBCapital`), CRE52 `SA-CCR` & MAR50 `BA-CVA`, ISO 20022 `pacs.009.001.08`, `pacs.004.001.09` (`ExecutePaymentReturnPacs004`), `camt.052`/`053`/`054`/`056`/`029` & `colr.003`/`004`, SQLite `v0.12.0` `STRICT` tables + Expression Indexes + `PERCENTILE_CONT` + `RGW1` WAL streaming, isomorphic Go↔JS Blade rendering (`<x-fx-ticket>`, `@markdown`, `$desk->chiefDealer?->name`, lossless `PortableMoney` + `int64`), RFC 9635 `GNAP` + FIPS 203 `X25519MLKEM768` + FAPI 2.0 OpenID4VCI / RFC 8693 / CAEP / JAR / PAR / RAR / DPoP trade authorization, `NewResilientOutboundTransport` tail-tolerant hedging, and `--export-ops-bundle`.
```sh
cd examples/global-fx-treasury
CGO_ENABLED=0 go test -v ./...
CGO_ENABLED=0 go run . --demo
CGO_ENABLED=0 go run . --export-ops-bundle /tmp/fx-treasury-ops
```

### 4.5 Signed Multi-OS Production Ops Bundles (`rawgo deploy-bundle` & `--export-ops-bundle`)
Synthesizes and Ed25519-verifies hardened Linux `systemd` units (`.service` + scheduled hot-backup `.timer`/`.service` with `NoNewPrivileges=yes`, `ProtectSystem=strict`, `MemoryMax`, `CPUQuota`, `LimitNOFILE`), macOS `launchd` `.plist` plists, `0600` `.env.example` templates (`DynamicCertRotator` TLS/mTLS + OTLP telemetry wiring), and `BUNDLE_MANIFEST.json` + `BUNDLE_MANIFEST.json.sig`:
```sh
cd mvc
CGO_ENABLED=0 go run ./cmd/rawgo deploy-bundle --self-test
```

### 4.6 `examples/epistemic-quant-lab` (Dual-Mode Part VI + Frontier Waves I–V & 6-Panel `/lab/observatory` Visual Observatory)
Exercises standalone `0`-`mvc` Go (`standalone/lab.go`) and composed `mvc.App` / `mvc/core` + 7 domain packs over a single `rawgo-unified` port (`HTTP` + `WS` + `TCP` + `UDP`) alongside the **6-panel Zero-Dependency Visual Observatory** (`GET /lab/observatory`, `100/100` WCAG 2.2 AA `live.AuditComponentHTML`), including `POST /api/lab/frontier-v150` and Panel VI (`"wave5-real-cohesive-dec3d"`: Shulman's Real-Cohesive $\Pi_{\text{shape}} \dashv \flat \dashv \sharp$, Kooi–van Benthem `PDEL` Monty Hall & Glosten–Milgrom adverse selection, 3D Tetrahedral `DEC` Maxwell Hodge & Cross-Tenor Arbitrage Cube, Lyons–Davie / Lie Log-ODE `RDE`s + Rough Bergomi, and Vanilla ESM `BigInt` slice conservation).
```sh
cd examples/epistemic-quant-lab
CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run . --demo
```

---

## 5. Quiescent `-count=3` Matched Benchmarks & Accuracy Bounds

**Environment**: `Darwin 25.6.0 x86_64`, `Intel(R) Core(TM) i9-9980HK CPU @ 2.40GHz` (8 cores / 16 threads), `go1.27.4 darwin/amd64`, canonical `CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local`, supplemental `node v26.13.0`. All suites executed sequentially one at a time on quiescent hardware (`-benchtime=100ms -count=3`); values below report the **3-run median**.

### 5.1 Frontend Browser ESM Bundle Sizes (`gzipSync` level 9) & JS Runtime Medians ([`bench-isomorphic-hydration.mjs`](../frontend/tools/bench-isomorphic-hydration.mjs))

| Browser ESM Module | Raw Size | Gzipped (`level=9`) |
| :--- | ---: | ---: |
| `IsomorphicBladeEngine.js` | `138,586 B` (`135.34 KiB`) | `26,605 B` (`25.98 KiB`) |
| `frontend/sdspa/index.js` | `56,479 B` (`55.16 KiB`) | `13,044 B` (`12.74 KiB`) |
| `MarkdownRenderer.js` | `25,131 B` (`24.54 KiB`) | `6,027 B` (`5.89 KiB`) |
| `hydrateBladeView.js` | `18,358 B` (`17.93 KiB`) | `4,927 B` (`4.81 KiB`) |
| `StatePrecedence.js` | `5,586 B` (`5.46 KiB`) | `1,978 B` (`1.93 KiB`) |
| `PortableValues.js` | `6,853 B` (`6.69 KiB`) | `1,877 B` (`1.83 KiB`) |
| **Total (All 6 Modules)** | **`250,993 B` (`245.11 KiB`)** | **`54,458 B` (`53.18 KiB`)** |

| JS Isomorphic Benchmark (`n=400..2000` / run, 3-run median) | Throughput (`ops/sec`) | `p50` | `p95` | `p99` |
| :--- | ---: | ---: | ---: | ---: |
| `cold_blade_compile_and_render` | `3,240 ops/s` | `284.60 µs` | `499.46 µs` | `630.97 µs` |
| `warm_blade_cached_render` | `5,843 ops/s` | `163.87 µs` | `262.25 µs` | `368.04 µs` |
| `markdown_commonmark_sanitized_render` | `11,314 ops/s` | `77.95 µs` | `122.34 µs` | `222.61 µs` |
| `portable_values_and_state_precedence` | `171,881 ops/s` | `4.23 µs` | `7.52 µs` | `23.61 µs` |
| `isomorphic_dom_hydration` | `2,034 ops/s` | `439.67 µs` | `735.54 µs` | `893.32 µs` |
| `reactive_signal_morph_rerender` | `3,458 ops/s` | `262.17 µs` | `439.70 µs` | `553.83 µs` |

### 5.2 Go Server View Compilation, Markdown & Cache Footprint ([`primitives/view/upgrade4_bench_test.go`](../primitives/view/upgrade4_bench_test.go))

| Benchmark (`-count=3` median) | Latency (`ns/op`) | Throughput / Custom Metric | Memory (`B/op`) | Allocs (`allocs/op`) |
| :--- | ---: | ---: | ---: | ---: |
| `BenchmarkBladeColdCompileAndRender-16` | `99,431 ns/op` | `10.23 MB/s` | `53,990 B/op` | `402` |
| `BenchmarkBladeWarmCachedRender-16` | `55,738 ns/op` | `18.25 MB/s` | `39,675 B/op` | `259` |
| `BenchmarkBladeWarmPreparsedASTRender-16` | `43,000 ns/op` | `23.65 MB/s` (**2.31x** vs. cold) | `26,912 B/op` | `218` |
| `BenchmarkMarkdownRenderSanitizedUntrusted-16` | `23,822 ns/op` | `36.31 MB/s` | `20,148 B/op` | `211` |
| `BenchmarkMarkdownRenderSanitizedTrusted-16` | `24,409 ns/op` | `35.44 MB/s` | `17,874 B/op` | `211` |
| `BenchmarkPortableStateEncodeLossless-16` | `34,876 ns/op` | `22.34 MB/s` | `25,898 B/op` | `445` |
| `BenchmarkPortableStateRoundTripLossless-16` | `22,645 ns/op` | `12.23 MB/s` | `13,470 B/op` | `226` |
| `BenchmarkTemplateCacheFootprint100-16` | `74,318 ns/op` | **`14,038 B/tpl` (`1,371 KiB` / 100 tpls)** | `44,708 B/op` | `270` |

### 5.3 ORM vs. Lower-Level SQL/Driver Baselines on Matched 500-Row Dataset (`20`-Row Page)

| Suite & Benchmark (`-count=3` median) | Latency (`ns/op`) | Memory (`B/op`) | Allocs (`allocs/op`) | Engineering Comparison |
| :--- | ---: | ---: | ---: | :--- |
| `sqlite`: `IndexedSearchPage20` (`database/sql`) | `201,186 ns/op` | `361,192 B/op` | `3,617` | **2.88x faster**, **2.67x less RAM** than unindexed scan |
| `sqlite`: `PreparedIndexedSearchPage20` | `213,822 ns/op` | `361,232 B/op` | `3,619` | Prepared B-Tree index range search |
| `sqlite`: `EngineDirectIndexedPage20` | `205,178 ns/op` | `365,424 B/op` | `3,769` | Direct `sqlite.Engine` parity with `database/sql` |
| `sqlite`: `UnindexedScanPage20` | `578,657 ns/op` | `964,274 B/op` | `7,413` | Full table `SCAN` baseline |
| `store`: `LowLevelReadTxPage20` | `35,081 ns/op` | `26,272 B/op` | `170` | Raw `WithReadTx` baseline |
| `store`: `ORMModelQueryPage20` | `115,203 ns/op` | `73,343 B/op` | `747` | Typed `ModelQuery` hydration (`+80.1 µs` vs. raw map scan) |
| `store`: `ORMModelQueryWithPreloadPage20` | `222,962 ns/op` | `128,521 B/op` | `1,770` | Batch `IN` eager preload (`2` queries total, zero N+1) |
| `store`: `ChangesetValidationOnly` | `1,069 ns/op` | `760 B/op` | `8` | Sub-2µs typed casting + constraint validation |
| `store`: `StagedTxLowLevelUpdate` | `3,220 ns/op` | `1,767 B/op` | `20` | In-tx staged update |
| `store`: `StagedTxORMChangesetPatch` | `41,111 ns/op` | `25,457 B/op` | `322` | Full `Changeset` + lifecycle hooks + staged write |
| `store`: `DurableCommitWithAfterCommit` | `78,245,176 ns/op` | `4,353,080 B/op` | `78,187` | Dominated by real macOS APFS `F_FULLFSYNC` WAL flush |
| `rawmongo`: `DriverFindRawBSONPage20` | `183,760 ns/op` | `70,696 B/op` | `1,007` | Loopback wire TCP `OP_MSG` raw `bson.D` baseline |
| `rawmongo`: `DriverFindStructDecodePage20` | `220,727 ns/op` | `78,931 B/op` | `1,114` | Loopback wire TCP typed struct decode |
| `rawmongo`: `ORMModelQueryPage20` | `252,468 ns/op` | `91,241 B/op` | `1,255` | Only **`+14.4%`** over raw struct decode |
| `rawmongo`: `ORMModelQueryWithEagerRelationsPage20` | `2,666,323 ns/op` | `153,543 B/op` | `2,191` | Batch `$in` relation preload over loopback TCP |

### 5.4 Scientific Computing Factorizations, Accuracy (`err_mach_eps`) & Parallel Scaling ([`primitives/tensor/upgrade10_scicomp_bench_test.go`](../primitives/tensor/upgrade10_scicomp_bench_test.go))

| Benchmark (`-count=3` median) | Latency (`ns/op`) | Relative Residual (`err_mach_eps`) | Memory (`B/op`) | Allocs (`allocs/op`) |
| :--- | ---: | ---: | ---: | ---: |
| `PivotedLU_64x64` | `151,378 ns/op` | `24.00 ε` (`~5.3e-15`) | `76,912 B/op` | `146` |
| `PivotedLU_128x128` | `1,072,793 ns/op` | `56.00 ε` (`~1.2e-14`) | `284,016 B/op` | `274` |
| `Cholesky_64x64` | `127,640 ns/op` | `16.27 ε` (`~3.6e-15`) | `73,296 B/op` | `139` |
| `Cholesky_128x128` | `683,224 ns/op` | `28.98 ε` (`~6.4e-15`) | `276,817 B/op` | `267` |
| `HouseholderQR_64x64` | `770,372 ns/op` | `48.55 ε` (`~1.1e-14`) | `123,424 B/op` | `261` |
| `HouseholderQR_128x128` | `6,120,432 ns/op` | `86.30 ε` (`~1.9e-14`) | `477,344 B/op` | `517` |
| `GolubKahanSVD_64x64` | `2,228,345 ns/op` | `803.1 ε` (`~1.8e-13`) | `242,112 B/op` | `512` |
| `GolubKahanSVD_128x128` | `19,954,364 ns/op` | `2,819 ε` (`~6.3e-13`) | `945,344 B/op` | `1,024` |
| `BatchLinearSolve_64x64_Sequential` | `161,326 ns/op` | `0.0 max_abs_err` (`< 1e-12`) | `77,103 B/op` | `146` |
| `BatchLinearSolve_64x64_Parallel` | `47,945 ns/op` | **3.36x speedup** | `77,114 B/op` | `146` |
| `PrefactoredBatchSolve_128x128_Sequential` | `79,939 ns/op` | `0.0 max_abs_err` (`< 1e-12`) | `6,144 B/op` | `6` |
| `PrefactoredBatchSolve_128x128_Parallel` | `9,008 ns/op` | **8.87x speedup** | `6,144 B/op` | `6` |

### 5.5 `rawgo-unified` Shared-Port Multiplexing & Saturated `CPUExecutionBudget` Fairness ([`primitives/unified/upgrade13_load_bench_test.go`](../primitives/unified/upgrade13_load_bench_test.go))

| Benchmark (`-count=3` median) | Latency (`ns/op`) | Control-Plane / Tail Metrics | Memory (`B/op`) | Allocs (`allocs/op`) |
| :--- | ---: | ---: | ---: | ---: |
| `DirectHTTPServer` (`net/http.Server` baseline) | `80,945 ns/op` | `1.57 MB/s` | `6,935 B/op` | `78` |
| `UnifiedSharedPortHTTP` (sniffed + routed) | `85,948 ns/op` | `+6.2%` (`+5.0 µs`) vs. direct `net/http` | `8,045 B/op` | `88` |
| `UnifiedSharedPortWebSocket` | `83,173 ns/op` | `3.05 MB/s` | `5,048 B/op` | `47` |
| `UnifiedSharedPortCustomFramedTCP` | `19,816 ns/op` | `12.92 MB/s` (**zero-alloc hot path**) | **`0 B/op`** | **`0`** |
| `UnifiedSharedPortUDP` | `616,984 ns/op` | `0.41 MB/s` | `2,610 B/op` | `42` |
| `UnifiedCPUBudgetFairness` (`/healthz` while CPU pool saturated) | `106,004 ns/op` | **`p50=88.72 µs`, `p95=225.8 µs`, `p99=360.7 µs`**, `2,658` `429` sheds | `25,186 B/op` | `266` |

### 5.6 Increment 3 Capability Benchmarks: FAPI 2.0 `DPoP`, NACHA / ISO 20022 Rails, `sqlite v0.5.0` `ANALYZE` & `SubprocessExecutionPool`

| Suite & Benchmark (`-count=3` median) | Latency (`ns/op`) | Throughput / Engineering Comparison | Memory (`B/op`) | Allocs (`allocs/op`) |
| :--- | ---: | :--- | ---: | ---: |
| `auth`: `ComputeJWKThumbprintSHA256-16` | `1,665 ns/op` | RFC 7638 canonical JWK SHA-256 thumbprint (`cnf.jkt`); `frontend/auth/dpop.js`: `12.36 KiB` raw / **`3.70 KiB` gzipped** | `416 B/op` | `7` |
| `auth`: `VerifyDPoPProofES256-16` | `83,982 ns/op` | Full RFC 9449 P-256 ECDSA + JWK `jkt` + `htm`/`htu`/`iat`/`ath` + HMAC `DPoP-Nonce` | `5,683 B/op` | `81` |
| `ledger`: `EncodeParseNACHA100Entries-16` | `66,075 ns/op` | 100-entry 94-byte fixed-width NACHA ACH encode + ABA mod-10 + EntryHash parse | `61,469 B/op` | `329` |
| `ledger`: `ReconcileCamt053Statement100-16` | `7,474,486 ns/op` | 100-entry ledger seed + ISO 20022 `camt.053.001.08` XML parse + 3-way reconciliation | `2,678,374 B/op` | `45,742` |
| `sqlite v0.5.0`: `V050QueryBeforeAnalyze-16` | `5,192,245 ns/op` | Uninformed planner chooses first low-selectivity `idx_status_low` (`500` rows/val) | `9,430,249 B/op` | `58,383` |
| `sqlite v0.5.0`: `V050QueryAfterAnalyze-16` | `93,403 ns/op` | `sqlite_stat1` chooses `idx_customer_high`: **`55.59x` faster, `122.0x` less RAM, `57.86x` fewer allocs** | `77,312 B/op` | `1,009` |
| `unified`: `SubprocessWarmWorkerRoundTrip-16` | `18,284 ns/op` | `14.00 MB/s` warm `"RWKP"` `stdio` OS process round-trip (**`1` alloc = `128 B` response slice**) | `128 B/op` | `1` |

### 5.7 Increment 4 (`mvc/v0.6.0`) Capability Benchmarks: RFC 8705 `mTLS` & OpenID `CIBA`, ISO 20022 `pacs.008`/`pacs.002`/`pacs.004` Instant Clearing, `sqlite v0.6.0` Partial/Covering Indexes & `SubprocessResourceProfile`

| Suite & Benchmark (`-count=3` median) | Latency (`ns/op`) | Throughput / Engineering Comparison | Memory (`B/op`) | Allocs (`allocs/op`) |
| :--- | ---: | :--- | ---: | ---: |
| `auth v0.5.0`: `ComputeCertThumbprintSHA256-16` | `1,243 ns/op` | RFC 8705 DER X.509 SHA-256 `cnf["x5t#S256"]`; `frontend/auth/ciba.js`: `11.38 KiB` raw / **`3.59 KiB` gzipped** | `96 B/op` | `2` |
| `auth v0.5.0`: `VerifyMTLSCertBoundToken-16` | `8,695 ns/op` | RFC 8705 X.509 thumbprint + RFC 9068 `at+jwt` + constant-time `x5t#S256` PoP check | `2,644 B/op` | `27` |
| `auth v0.5.0`: `CIBABackchannelPollLifecycle-16` | `35,947 ns/op` | OpenID CIBA Core 1.0 `bc-authorize` + consumption approval + `/oauth/token` exchange | `18,022 B/op` | `135` |
| `ledger v0.3.0`: `EncodeParsePacs008-16` | `101,179 ns/op` | ISO 20022 `pacs.008.001.08` FedNow/RTP XML encode + ABA mod-10 / UETR / minor-unit parse | `29,750 B/op` | `638` |
| `ledger v0.3.0`: `InstantPaymentRailFinalityLifecycle-16` | `88,895 ns/op` | Prefunded reserve hold -> `pacs.008` -> `pacs.002` `ACSC` finality -> double-entry GL clearing | `35,052 B/op` | `406` |
| `sqlite v0.6.0`: `V060NonCoveringIndexScan-16` | `5,161,238 ns/op` | Non-covering secondary index scan requiring per-row Table B-Tree lookups | `8,600,345 B/op` | `106,604` |
| `sqlite v0.6.0`: `V060CoveringIndexOnlyScan-16` | `437,675 ns/op` | `USING COVERING INDEX` (`0` Table B-Tree lookups): **`11.79x` faster, `14.22x` less RAM, `26.89x` fewer allocs** | `604,964 B/op` | `3,965` |
| `sqlite v0.6.0`: `V060FullIndexInsert-16` | `17,276,079 ns/op` | Full secondary index maintenance across all inserted rows | `37,734,400 B/op` | `284,591` |
| `sqlite v0.6.0`: `V060PartialIndexSparseInsert-16` | `5,109,337 ns/op` | `WHERE` partial index (`5%` sparse match): **`3.38x` faster, `2.79x` less RAM, `3.91x` fewer allocs** | `13,522,161 B/op` | `72,733` |
| `unified v0.5.0`: `SubprocessIsolatedProfileRoundTrip-16` | `17,482 ns/op` | `18.31 MB/s` warm worker with `-pgid` group + `0700` isolated `TMPDIR` + child OS `RLimit`s | `160 B/op` | `1` |

### 5.8 Increment 5 (`mvc/v0.7.0`), Production Ops Bundle (`deploy v0.3.0`) & Flagship Global FX Treasury Benchmarks

| Suite & Benchmark (`-count=3` median) | Latency (`ns/op`) | Throughput / Engineering Comparison | Memory (`B/op`) | Allocs (`allocs/op`) |
| :--- | ---: | :--- | ---: | ---: |
| `auth v0.6.0`: `VerifyJARRequestObject-16` | `115,803 ns/op` | RFC 9101 `oauth-authz-req+jwt` ECDSA P-256 JWKS verification + `iss`/`aud`/`exp`/`jti` checks; `frontend/auth/rar_jar.js`: `24.31 KiB` raw / **`6.44 KiB` gzipped** | `12,993 B/op` | `222` |
| `auth v0.6.0`: `ParseAndNarrowRAR-16` | `7,046 ns/op` | RFC 9396 `authorization_details` strict JSON parse + depth/size bounds + subset narrowing | `3,904 B/op` | `79` |
| `auth v0.6.0`: `JARPARRARDPoPLifecycle-16` | `784,452 ns/op` | Full FAPI 2.0 `ES256` JAR + `/oauth/par` + consent RAR narrowing + DPoP `/oauth/token` + RAR resource guard | `160,092 B/op` | `1,640` |
| `ledger v0.4.0`: `EncodeParsePacs009-16` | `73,852 ns/op` | ISO 20022 `pacs.009.001.08` Financial Institution Credit Transfer XML encode + BIC/UETR/minor-unit parse | `25,211 B/op` | `518` |
| `ledger v0.4.0`: `AtomicPvPFXSettlement-16` | `193,659 ns/op` | Quote issue + `math/big` IEEE-754 banker's rounding + Nostro hold + atomic CLS PvP + outbound `pacs.009` | `73,461 B/op` | `975` |
| `sqlite v0.7.0`: `V070PinnedCrossJoinBaseline-16` | `78,723,970 ns/op` | Lexical `CROSS JOIN` (`2,000 × 500 × 250` schema, identical 8-row output) | `100,158,616 B/op` | `1,151,839` |
| `sqlite v0.7.0`: `V070CostBasedJoinReordering-16` | `409,462 ns/op` | `sqlite_stat1` DP join reordering: **`192.26x` faster, `170.27x` less RAM, `149.49x` fewer allocs** | `588,243 B/op` | `7,705` |
| `sqlite v0.7.0`: `V070GroupsWindowFrame-16` | `1,028,820 ns/op` | SQL:2011 `GROUPS BETWEEN 1 PRECEDING AND 1 FOLLOWING EXCLUDE TIES` across 240 peer-grouped rows | `1,347,113 B/op` | `6,138` |
| `unified v0.6.0`: `AdaptiveConcurrencyVegasAcquireRelease-16` | `258.7 ns/op` | RTT-driven TCP Vegas concurrency control fast-path acquire + EWMA sample release | `32 B/op` | `2` |
| `unified v0.6.0`: `AdaptiveConcurrencyGradient2AcquireRelease-16` | `264.1 ns/op` | Short/long EWMA RTT `Gradient2` concurrency control acquire + release | `32 B/op` | `2` |
| `deploy v0.3.0`: `DynamicCertRotatorGetCertificate-16` | `0.7189 ns/op` | Lock-free `atomic.Pointer` zero-downtime TLS 1.3 / mTLS certificate lookup (**zero allocations**) | **`0 B/op`** | **`0`** |
| `global-fx-treasury`: `PvPAndBlotterRender-16` | `817,487 ns/op` | 4-currency `PortableMoney` + `int64` wire state + `<x-fx-ticket>` Blade component + `@markdown` render | `201,662 B/op` | `1,703` |

### 5.9 Increment 6 (`mvc/v0.8.0`): `sqlite v0.8.0` (`sqlite_stat4`, `AUTOMATIC COVERING INDEX`, `FTS5`), `auth v0.7.0` (`JWS-in-JWE`, `SD-JWT` / OpenID4VCI, WebAuthn `prf`), `ledger v0.5.0` (`camt.053`/`camt.054` & BCBS 248 Intraday Stress) & `unified v0.7.0` (`cgroup v2` Telemetry)

| Suite & Benchmark (`-count=3` median) | Latency (`ns/op`) | Throughput / Engineering Comparison | Memory (`B/op`) | Allocs (`allocs/op`) |
| :--- | ---: | :--- | ---: | ---: |
| `sqlite v0.8.0`: `V080Stat1BlindSkewBaseline-16` | `288,243,088 ns/op` | `sqlite_stat1`-only average cardinality (`avgEq=167 < 250`) scans `9,941` skewed `'ARCHIVED'` rows | `344,486,312 B/op` | `3,549,927` |
| `sqlite v0.8.0`: `V080Stat4SkewAwareSelectivity-16` | `7,088,921 ns/op` | `sqlite_stat4` histogram switches to `idx_skew_region` (`250` lookups): **`40.66x` faster, `38.00x` less RAM, `38.51x` fewer allocs** | `9,064,565 B/op` | `92,186` |
| `sqlite v0.8.0`: `V080UnindexedNestedLoopBaseline-16` | `185,045,841 ns/op` | `400 × 800` unindexed join (`NOT INDEXED` suppressing automatic index: `320,000` evaluations) | `40,092,208 B/op` | `651,403` |
| `sqlite v0.8.0`: `V080AutomaticCoveringIndexJoin-16` | `2,100,951 ns/op` | Transient `AUTOMATIC COVERING INDEX` hash lookup: **`88.08x` faster, `21.73x` less RAM, `46.89x` fewer allocs** | `1,844,814 B/op` | `13,892` |
| `sqlite v0.8.0`: `V080FTS5NearProximitySearch-16` | `3,912,340 ns/op` | `FTS5` `NEAR(distributed consensus, 3)` + `bm25()` + `UNINDEXED` payload across `600` docs | `5,004,965 B/op` | `57,001` |
| `auth v0.7.0`: `EncryptDecryptJAREcdhESA256GCM-16` | `153,639 ns/op` | RFC 9101 `JWS-in-JWE` (`ECDH-ES` P-256 + `A256GCM`) encrypt + decrypt; `frontend/auth/jwe_sdjwt_passkey.js`: `35,815 B` raw / **`8,749 B` gzipped** | `16,826 B/op` | `148` |
| `auth v0.7.0`: `IssueAndVerifySDJWTWithKeyBinding-16` | `329,908 ns/op` | RFC 9901 `dc+sd-jwt` issuance + decoy + selective disclosure + `kb+jwt` `sd_hash` verification | `63,276 B/op` | `788` |
| `auth v0.7.0`: `WebAuthnPRFSaltAndHKDF-16` | `2,603 ns/op` | WebAuthn Level 3 `ComputeWebAuthnPRFSalt` + RFC 5869 `DeriveWebAuthnPRFKey` (`HKDF-SHA-256`) | `1,401 B/op` | `19` |
| `ledger v0.5.0`: `EncodeParseCamt054-16` | `1,035,939 ns/op` | 25-entry ISO 20022 `camt.054.001.08` intraday debit/credit XML encode + UETR/minor-unit parse | `156,997 B/op` | `3,101` |
| `ledger v0.5.0`: `ReconcileNostroCamt053-16` | `423,341 ns/op` | 100-entry booked Nostro `camt.053.001.08` UETR + reference reconciliation | `224,416 B/op` | `1,263` |
| `ledger v0.5.0`: `SimulateIntradayLiquidityBCBS248-16` | `75,089 ns/op` | Basel III BCBS 248 intraday liquidity stress simulation (`240` events, `600` 1-min buckets) | `44,712 B/op` | `753` |
| `unified v0.7.0`: `ProbeAndParseCgroupV2Telemetry-16` | `125,825 ns/op` | `memory.peak` + `memory.events` + `cpu.stat` + `pids.events` leaf cgroup v2 telemetry parse | `4,888 B/op` | `39` |
| `global-fx-treasury`: `PvPAndBlotterRender-16` (`v0.8.0`) | `1,633,795 ns/op` | 4-currency Nostro + `camt.053`/`camt.054` + BCBS 248 + `sqlite v0.8.0` + Blade `<x-fx-ticket>` render | `201,857 B/op` | `1,703` |

### 5.10 Part VI Frontier (`mvc/v0.9.0`): Formal Philosophy/Logic, Continuous-Time Quant Finance & Wasserstein DRO, Girard Linear MPST Sagas & Differentiable SciComp / NUTS

| Suite & Benchmark (`-count=3` median) | Latency (`ns/op`) | Mathematical / Systems Guarantee | Memory (`B/op`) | Allocs (`allocs/op`) |
| :--- | ---: | :--- | ---: | ---: |
| `smt v0.2.0`: `SolveLRAFarkas-16` | `21,576 ns/op` | Exact `math/big.Rat` Phase-I/II simplex + verified Farkas dual infeasibility proof ($y^\top A = 0, y^\top b < 0$) | `15,981 B/op` | `535` |
| `smt v0.2.0`: `SolveLIAGomory-16` | `98,168 ns/op` | Exact `QF_LIA` extended-GCD Diophantine precheck + Gomory fractional cuts + branch-and-bound | `76,368 B/op` | `2,551` |
| `kripke v0.2.0`: `CheckEpistemicS5MuddyChildren-16` | `44,073 ns/op` | $2^4=16$-world S5 equivalence verify + iterated Public Announcement Logic (`[!phi]K_a psi`) | `11,066 B/op` | `283` |
| `belief v0.2.0`: `ReviseAGM-16` | `8,020 ns/op` | Grove epistemic entrenchment spheres + runtime verification of all 8 AGM revision postulates | `2,696 B/op` | `147` |
| `causal v0.2.0`: `DiscoverPCCPDAG-16` | `23,292 ns/op` | Spirtes–Glymour–Scheines PC conditional-independence skeleton + v-structure + Meek R1–R3 CPDAG | `10,802 B/op` | `294` |
| `sde v0.2.0`: `PriceHestonCOS-16` | `68,719 ns/op` | Fang–Oosterlee 256-term Fourier-Cosine Heston stochastic volatility pricing (**zero heap allocations**) | **`0 B/op`** | **`0`** |
| `mehrotra v0.2.0`: `WassersteinDROCVaR50Scenarios-16` | `2,236,655 ns/op` | 50-scenario Esfahani–Kuhn Type-1 Wasserstein DRO-$\text{CVaR}_\alpha$ predictor-corrector LP solve | `545,330 B/op` | `1,052` |
| `sessiontype v0.2.0`: `ProveLinearSequentAndMultiparty-16` | `24,298 ns/op` | Girard `ILL` sequent proof (no Weakening/Contraction) + 3-party MPST projection & deadlock-freedom | `14,219 B/op` | `291` |
| `tensor v0.3.0`: `HyperDualHessian4D-16` | `1,727 ns/op` | Exact step-size-free $4 \times 4$ Fike–Alonso `HyperDual` Hessian ($\|\nabla^2 f - H_{\text{analytic}}\|_\infty < 10^{-15}$) | `384 B/op` | `7` |
| `tensor v0.3.0`: `ImplicitLinearSolveAndLogDetGrad-16` | `12,069 ns/op` | Implicit differentiation through $8 \times 8$ SPD `LinearSolve` ($\bar{A}=-\bar{x}x^\top$) + `CholeskyLogDet` ($A^{-\top}$) | `13,568 B/op` | `166` |
| `sim v0.3.0`: `PontryaginODEAdjointLotkaVolterra-16` | `98,064 ns/op` | $O(\sqrt{N})$-checkpointed Hager–Pontryagin RK4 ODE sensitivity (16 checkpoints for $N=256$ steps) | `120,432 B/op` | `4,236` |
| `sim v0.3.0`: `SampleNUTS2DPosterior-16` | `203,230 ns/op` | Pure-Go Hoffman–Gelman NUTS trajectory + Nesterov dual averaging + Welford diagonal mass matrix | `122,082 B/op` | `6,834` |
| `symplectic v0.2.0`: `BenettinLyapunovHenonHeiles-16` | `1,203,455 ns/op` | Chaotic Hénon–Heiles Yoshida-4 variational tangent map + two-pass DGKS QR Lyapunov spectrum | `963,742 B/op` | `42,114` |

### 5.11 Increment 7 (`mvc/v0.9.0` + `@rawgo/frontend@1.7.0`): Sort-Merge & Bloom Semi/Anti-Joins, Binary `JSONB`, OpenID4VP/DCQL, RFC 9421 HTTP Signatures, WebAuthn Attestation, Multilateral Netting, ISDA/CSA Margin & Hitless `SCM_RIGHTS` Rolling Canary

| Suite & Benchmark (`-count=3` median) | Latency (`ns/op`) | Engineering Comparison / Systems Guarantee | Memory (`B/op`) | Allocs (`allocs/op`) |
| :--- | ---: | :--- | ---: | ---: |
| `sqlite v0.9.0`: `V090CorrelatedSubqueryBaseline-16` | `339,489,403 ns/op` | Unflattened correlated `EXISTS` subquery baseline (`1,000 × 2,000` rows) | `304,681,248 B/op` | `4,043,115` |
| `sqlite v0.9.0`: `V090BloomHashSemiJoin-16` | `1,231,638 ns/op` | **275.6x faster**, **160.5x less RAM**, **257.4x fewer allocs** (`USING BLOOM-HASH SEMI-JOIN`) | `1,898,677 B/op` | `15,709` |
| `sqlite v0.9.0`: `V090JSONTextExtractDeep-16` | `26,470,891 ns/op` | Text `json_extract` baseline over 500 nested documents (`$.audit.legs[3].bic`) | `20,872,326 B/op` | `381,359` |
| `sqlite v0.9.0`: `V090JSONBBinaryExtractDeep-16` | `1,592,036 ns/op` | **16.6x faster**, **4.7x less RAM**, **88.1x fewer allocs** via SQLite 3.45+ binary `JSONB` O(depth) skip | `4,423,510 B/op` | `4,330` |
| `sqlite v0.9.0`: `V090SortMergeJoin-16` | `5,762,833 ns/op` | Streaming two-pointer `MERGE JOIN` (`0` Table B-Tree lookups on covering index, `1,000 × 1,000` M:N peers) | `3,728,310 B/op` | `22,226` |
| `auth v0.8.0`: `OpenID4VPVerifyDirectPostJWT-16` | `446,870 ns/op` | `ECDH-ES+A256KW` JWE decrypt + ES256 `SD-JWT` + `kb+jwt` + `DCQLQuery`; `openid4vp_httpsig_attestation.js`: `54,067 B` raw / **`13,246 B` gzipped** | `83,425 B/op` | `801` |
| `auth v0.8.0`: `RFC9421SignVerifyECDSAP256-16` | `126,689 ns/op` | RFC 9530 `Content-Digest` (`sha-256`) + RFC 9421 `ecdsa-p256-sha256` canonical sign + verify | `15,744 B/op` | `196` |
| `auth v0.8.0`: `VerifyWebAuthnPackedAttestation-16` | `245,947 ns/op` | CBOR decode + 3-cert X.509 PKI chain + OID `1.3.6.1.4.1.45724.1.1.4` AAGUID match + ES256 verify | `15,624 B/op` | `241` |
| `ledger v0.6.0`: `MultilateralNetting6Banks4Currencies-16` | `65,414 ns/op` | Conservation-exact multilateral FX netting compressing `60` gross obligations across `6` banks × `4` CCYs | `31,921 B/op` | `597` |
| `ledger v0.6.0`: `EvaluateCSAVariationMarginAndColr003-16` | `64,932 ns/op` | ISDA/CSA Variation Margin + bps haircuts + ISO 20022 `colr.003.001.04` XML encode & parse | `23,914 B/op` | `503` |
| `unified v0.8.0`: `HitlessHandoffChallengeAndFDTransfer-16` | `169,003 ns/op` | Kernel `0600` Unix-domain HMAC-SHA256 challenge-response + `SCM_RIGHTS` live listener FD transfer + `READY` ack | `5,967 B/op` | `96` |
| `deploy v0.4.0`: `EvaluateCanaryWindowSLO-16` | `3,033 ns/op` | Error-rate bps + `p95`/`p99` latency SLO window gate over `256` canary samples | `2,048 B/op` | `1` |
| `global-fx-treasury`: `PvPAndBlotterRender-16` (`v0.9.0`) | `772,926 ns/op` | Atomic CLS PvP + multilateral netting / CSA margin + `sqlite v0.9.0` + Blade `<x-fx-ticket>` SSR render | `201,762 B/op` | `1,703` |

### 5.12 Frontier `mvc/v1.0.0`: Martin-Löf Dependent Type Theory (`MLTT`), Heyting/Galois Lattices, Exact & Unbalanced/Debiased Optimal Transport, Riemannian Information Geometry, and Symbolic IC3/PDR + Accountable HotStuff Safety

| Suite & Benchmark (`-count=3` median) | Latency (`ns/op`) | Mathematical / Systems Guarantee | Memory (`B/op`) | Allocs (`allocs/op`) |
| :--- | ---: | :--- | ---: | ---: |
| `gentzen v0.2.0`: `MLTTConstructiveKernel-16` | `169,784 ns/op` | Bidirectional `Infer`/`Check` + `NbE` $\beta\eta$ normalization ($\Pi, \Sigma, \text{Id}_A$ `J`, $\mathbb{N}$ `natRec`, cumulative $\mathcal{U}_0:\mathcal{U}_1:\mathcal{U}_2$) | `257,414 B/op` | `3,002` |
| `lattice v0.2.0`: `HeytingAndGaloisVerification-16` | `22,192 ns/op` | Complete Heyting Kripke open-set non-LEM ($U \vee \neg U \neq \top$) + Glivenko + Knaster–Tarski `LFP`/`GFP` + Galois $(\alpha,\gamma)$ | `11,921 B/op` | `350` |
| `ot v0.2.0`: `SolveExactKantorovichOT-16` | `1,622 ns/op` | Exact $\varepsilon=0$ Bipartite Network-Simplex Kantorovich primal-dual solve with certified zero duality gap | `1,448 B/op` | `35` |
| `sinkhorn v0.2.0`: `LogStabilizedBarycenter-16` | `1,419,884 ns/op` | Underflow-free pure log-domain (`logsumexp`) Wasserstein Frechet barycenter across small-$\varepsilon$ regimes | `2,000 B/op` | `19` |
| `infogeo v0.2.0`: `MultivariateGaussianInformationGeometry-16` | `4,939 ns/op` | Affine-invariant SPD Fisher–Rao geodesic $\Sigma_1 \#_{1/2} \Sigma_2$ + KL/Jeffreys + Amari Legendre Pythagorean check | `3,032 B/op` | `82` |
| `pdr v0.2.0`: `ProveBFTQuorumLockProtocolPDR-16` | `22,051,081 ns/op` | Guarded-action BFT quorum-lock hash-consed Tseitin compilation + IC3/PDR inductive invariant + minimal core | `7,174,286 B/op` | `17,597` |
| `bft v0.2.0`: `VerifyHotStuffLockedQCSafety-16` | `1,851,430 ns/op` | Exhaustive multi-view asynchronous HotStuff `SafeNode`/`LockedQC` reachable-state safety (`2,623` states) + quorum intersection | `1,390,621 B/op` | `10,333` |

### 5.13 Frontier Wave II (`mvc/v1.1.0`): CCHM De Morgan Cubical Type Theory, Categorical String-Diagram E-Graphs, Higher-Dimensional TDA ($H_2$, Exact Bottleneck / $W_p$ & Landscapes), Viscosity HJB/Isaacs PDEs & $H_\infty$ Differential Games

| Suite & Benchmark (`-count=3` median) | Latency (`ns/op`) | Mathematical / Systems Guarantee | Memory (`B/op`) | Allocs (`allocs/op`) |
| :--- | ---: | :--- | ---: | ---: |
| `gentzen v0.3.0`: `CubicalPathAndKanKernel-16` | `800,423 ns/op` | CCHM De Morgan $\mathbb{I}$ DNF ($i \wedge (1-i) \neq 0$) + computational `funext` + strict $\text{sym}^2 \equiv \text{id}$ + singleton $p @ (i \wedge j)$ + Kan `compPath` | `823,372 B/op` | `6,748` |
| `egraph v0.2.0`: `CategoricalSMCStringDiagramSaturation-16` | `3,024,875 ns/op` | Typed SMC + Compact-Closed Zorro Yank/Snake + Frobenius spider fusion + verified boundary-preserving `EquationalProofCertificate` | `1,706,566 B/op` | `43,333` |
| `tda v0.2.0`: `ExactBottleneckAndH2Homology-16` | `41,056 ns/op` | 3-simplex Vietoris–Rips $H_0..H_2$ ($\mathbb{S}^2$ void + Euler–Poincaré $\chi$) + exact Hopcroft–Karp $d_B$ + Hungarian $W_p$ + landscapes | `39,016 B/op` | `465` |
| `eikonal v0.2.0`: `ViscosityHJBAndIsaacs2D-16` | `15,352,808 ns/op` | Crandall–Lions monotone 4-order Zhao fast-sweeping 2D HJB optimal control + zero-sum Isaacs Reach-Avoid minimax saddle | `83,176 B/op` | `507` |
| `control v0.2.0`: `HInfinityDifferentialGameGARE-16` | `1,286,454 ns/op` | Continuous-time $H_\infty$ GARE ($R_{\text{eff}} \succ 0$, Hurwitz $A_{\text{cl}}$) + Bounded Real Lemma $\gamma^\star$ bisection + RK4 saddle check | `365,049 B/op` | `14,733` |

### 5.14 Increment 8 (`mvc/v1.2.0` & `mvc/v0.10.0` + `@rawgo/frontend@1.8.0`): SQLite `v0.10.0` Session Changesets, `AES-256-GCM` Page Encryption & `UPDATE ... FROM`, ISO 18013-5 `mso_mdoc`, IETF `statuslist+jwt` & RFC 9470 Step-Up Auth, BCBS-IOSCO UMR Segregated Initial Margin (SIMM), ISO 20022 `camt.056`/`camt.029` Recalls, Drain Load Shedding & Multi-Shard Quorum Rollouts

| Suite & Benchmark (`-count=3` median) | Latency (`ns/op`) | Engineering Comparison / Systems Guarantee | Memory (`B/op`) | Allocs (`allocs/op`) |
| :--- | ---: | :--- | ---: | ---: |
| `sqlite v0.10.0`: `CorrelatedSubquery_1000Rows-16` | `1,551,858,467 ns/op` | Correlated `UPDATE ... SET balance = balance + (SELECT ...) WHERE EXISTS (...)` baseline (`1,000` rows) | `993,961,104 B/op` | `16,670,002` |
| `sqlite v0.10.0`: `UpdateFrom_Join_1000Rows-16` | `42,884,107 ns/op` | **`36.19x` faster**, **`14.49x` less RAM**, **`15.04x` fewer allocs** via single-pass `UPDATE ... FROM` join | `68,581,458 B/op` | `1,108,534` |
| `sqlite v0.10.0`: `SQLReplay_500Stmts-16` | `14,153,441 ns/op` | Re-parsing and executing `500` SQL `UPDATE` statements (`30.80 MB/op`) | `30,796,522 B/op` | `127,061` |
| `sqlite v0.10.0`: `ApplyPatchset_500Rows-16` | `7,345,532 ns/op` | **`1.93x` faster**, **`2.18x` less RAM** via compact binary `RGP1` `Session.Patchset()` apply | `14,122,609 B/op` | `110,456` |
| `sqlite v0.10.0`: `ApplyChangeset_500Rows-16` | `8,781,860 ns/op` | Binary `RGC1` `Session.Changeset()` apply with before-image conflict verification (`ConflictOmit`/`Replace`/`Abort`) | `14,122,606 B/op` | `110,456` |
| `sqlite v0.10.0`: `Plaintext_WALReadWrite-16` | `19,545,022 ns/op` | Unencrypted `4,096`-byte WAL `UPDATE` + `SELECT` baseline | `93,202 B/op` | `217` |
| `sqlite v0.10.0`: `AES256GCM_WALReadWrite-16` | `19,670,858 ns/op` | **`+0.64%` latency overhead** for full `AES-256-GCM` + `HKDF-SHA-256` `(salt \|\| pageNo \|\| role)` page & WAL AEAD | `155,234 B/op` | `241` |
| `auth v0.9.0`: `MDOCIssueAndVerify-16` | `335,538 ns/op` | ISO 18013-5 `mso_mdoc` CBOR Tag 24 MSO + ES256 `COSE_Sign1` + holder `SessionTranscript` verify; `mdoc_statuslist_stepup.js`: `51,470 B` raw / **`12,722 B` gzipped** | `81,874 B/op` | `1,067` |
| `auth v0.9.0`: `StatusList100kLookup-16` | `27.40 ns/op` | IETF `statuslist+jwt` 2-bit status lookup across `100,000` credentials (**zero heap allocations**) | **`0 B/op`** | **`0`** |
| `auth v0.9.0`: `StepUpMiddlewareVerify-16` | `8,852 ns/op` | RFC 9470 `StepUpAuthMiddleware` `acr` + `auth_time` (`max_age`) verification | `2,836 B/op` | `25` |
| `ledger v0.7.0`: `ComputeSIMMInitialMargin-16` | `166,637 ns/op` | Exact `math/big` ISDA SIMM delta/vega/curvature aggregation across `50` multi-class sensitivities | `74,972 B/op` | `1,735` |
| `ledger v0.7.0`: `Camt056And029Lifecycle-16` | `325,951 ns/op` | Correspondent `pacs.009` + ISO 20022 `camt.056.001.08` recall + `camt.029.001.09` `PDCR` partial return & fee journal | `105,298 B/op` | `1,375` |
| `unified v0.9.0`: `DrainControllerMiddlewareNormal-16` | `46.61 ns/op` | Lock-free `DrainController` active HTTP fast-path admission (**zero heap allocations**) | **`0 B/op`** | **`0`** |
| `unified v0.9.0`: `DrainControllerMiddlewareDraining-16` | `351.8 ns/op` | `503 Service Unavailable` + `Connection: close` + `X-RawGo-Drain-State: draining` + `Retry-After` shedding | `88 B/op` | `5` |
| `deploy v0.5.0`: `QuorumRolloutCoordinator5Shards-16` | `163,498 ns/op` | Ed25519 `SignedReleaseBundle` verify + 3-wave 5-shard quorum rollout (`MinAvailableQuorum=3`, `MaxUnavailable=2`) | `131,529 B/op` | `159` |
| `global-fx-treasury`: `PvPAndBlotterRender-16` (`v1.2.0`) | `871,562 ns/op` | CLS PvP + UMR SIMM + `camt.056`/`029` + `sqlite v0.10.0` `UPDATE ... FROM` & `Patchset` + Blade `<x-fx-ticket>` SSR | `201,265 B/op` | `1,703` |

### 5.15 Increment 9 (`mvc/v1.3.0` & `mvc/v0.11.0` + `@rawgo/frontend@1.9.0`): SQLite `v0.11.0` Physical WAL-Frame Streaming, `R*-Tree` `+aux` / $k$-NN & `GROUPING SETS`/`ROLLUP`/`CUBE`, OpenID4VCI 1.0, RFC 8693 Token Exchange & OpenID SSF/CAEP 1.0, Basel III `SA-CCR` & `BA-CVA` Counterparty Credit Capital, `camt.052` Intraday Liquidity Sweeps, Multi-Tenant Weighted Fair-Queue + Deadline-Budget Admission & Multi-Region Failure-Domain Fencing

| Suite & Benchmark (`-count=3` median) | Latency (`ns/op`) | Engineering Comparison / Systems Guarantee | Memory (`B/op`) | Allocs (`allocs/op`) |
| :--- | ---: | :--- | ---: | ---: |
| `sqlite v0.11.0`: `FullBackupTo_2000RowDB-16` | `111,093,309 ns/op` | Full `BackupTo` baseline (`2,000` rows + `20`-row delta) | `61,139,200 B/op` | `329,116` |
| `sqlite v0.11.0`: `IncrementalWALStream_20RowDelta_2000RowDB-16` | `38,652,734 ns/op` | **`2.87x` faster**, **`276.9x` less RAM**, **`2,676x` fewer allocs** via `RGW1` CRC32C physical WAL-frame delta stream | `220,810 B/op` | `123` |
| `sqlite v0.11.0`: `BruteForceSQLScanSort_k10_5000Boxes-16` | `14,769,935 ns/op` | Full `5,000`-row Euclidean distance SQL scan + `ORDER BY ... LIMIT 10` baseline | `20,517,017 B/op` | `102,518` |
| `sqlite v0.11.0`: `QueryRTreeKNN_k10_5000Boxes-16` | `415,477 ns/op` | **`35.5x` faster**, **`19.2x` less RAM**, **`18.4x` fewer allocs** via best-first priority-queue `R*-Tree` $k$-NN + `+aux` payload | `1,068,043 B/op` | `5,557` |
| `sqlite v0.11.0`: `SQLTVF_rtree_knn_k10_5000Boxes-16` | `440,449 ns/op` | SQL table-valued `rtree_knn('tbl', qx, qy, 10)` (**`33.5x` faster** than brute-force scan+sort) | `1,068,948 B/op` | `5,580` |
| `sqlite v0.11.0`: `EightScan_UnionAll_8Sets_4000Rows-16` | `39,572,832 ns/op` | `8`-way `UNION ALL` `GROUP BY` baseline (`4,000` rows, `2^3 = 8` grouping sets) | `52,128,096 B/op` | `440,361` |
| `sqlite v0.11.0`: `SingleScan_CUBE_8Sets_4000Rows-16` | `13,458,144 ns/op` | **`2.94x` faster**, **`3.78x` less RAM**, **`4.25x` fewer allocs** via single-scan `GROUP BY CUBE` + `GROUPING(...)` | `13,796,336 B/op` | `103,683` |
| `auth v0.10.0`: `OpenID4VCIIssueSDJWT-16` | `224,443 ns/op` | OpenID4VCI 1.0 `c_nonce` + ES256 `openid4vci-proof+jwt` verify + holder-bound `dc+sd-jwt`; `openid4vci_tokenexchange_caep.js`: `41,692 B` raw / **`9,642 B` gzipped** | `39,954 B/op` | `469` |
| `auth v0.10.0`: `TokenExchangeRFC8693-16` | `47,175 ns/op` | RFC 8693 `token-exchange` (`may_act` check + nested `act` delegation chain + scope/audience downscope) | `18,911 B/op` | `289` |
| `auth v0.10.0`: `CAEPVerifySETAndEnforce-16` | `80,736 ns/op` | RFC 8417 `secevent+jwt` signature verify + `CAEPStateCache` ingest + `CAEPMiddleware` live check | `5,927 B/op` | `94` |
| `ledger v0.8.0`: `ComputeSACCRAndBACVA-16` | `156,593 ns/op` | Exact `math/big` Basel III CRE52 `SA-CCR` (`IR` + `FX` + `CREDIT` + `NICA`) + MAR50 hedged `BA-CVA` | `68,530 B/op` | `1,930` |
| `ledger v0.8.0`: `ExecuteIntradayLiquiditySweepCamt052-16` | `350,907 ns/op` | Nostro target-band sweep + double-entry journal + ISO 20022 `pacs.009.001.08` & `camt.052.001.08` XML | `89,778 B/op` | `1,493` |
| `unified v0.10.0`: `TenantFairQueueUncontended-16` | `120.1 ns/op` | Virtual-Finish-Time `TenantFairQueueScheduler` uncontended acquire + release (`0` background goroutines) | `36 B/op` | `2` |
| `unified v0.10.0`: `DeadlineBudgetMiddleware-16` | `783.3 ns/op` | Inbound `X-RawGo-Timeout-Ms` / `Grpc-Timeout` parse + reserve clamp + `context.WithTimeout` | `592 B/op` | `5` |
| `deploy v0.6.0`: `PlanFailureDomainPlacement-16` | `12,448 ns/op` | 5-replica 3-region 6-zone failure-domain anti-affinity placement + quorum blast-radius verification | `12,096 B/op` | `52` |
| `deploy v0.6.0`: `FencingLeaseAcquireAndVerify-16` | `78,159 ns/op` | Ed25519 monotonic epoch `FencingLeaseCoordinator` sign + `FencedResourceGuard` high-water-mark verify | `480 B/op` | `4` |
| `global-fx-treasury`: `PvPAndBlotterRender-16` (`v1.3.0`) | `1,272,492 ns/op` | CLS PvP + `SA-CCR`/`BA-CVA` + `camt.052` sweep + UMR SIMM + `sqlite v0.11.0` WAL stream/`CUBE` + Blade `<x-fx-ticket>` SSR | `202,174 B/op` | `1,703` |

### 5.16 Frontier Wave III (`mvc/v1.3.0`): Computational Univalence (`Glue` / `ua` / $S^1$), Artemov Justification Logic (`LP` / Gettier), Simplicial Discrete Exterior Calculus (`DEC` Hodge), Lasry–Lions Mean-Field Games & Rough-Path Signatures, and Primal-Dual SDP / Sum-of-Squares (`SOS`) Positivstellensatz

| Suite & Benchmark (`-count=3` median) | Latency (`ns/op`) | Mathematical / Systems Guarantee | Memory (`B/op`) | Allocs (`allocs/op`) |
| :--- | ---: | :--- | ---: | ---: |
| `gentzen v0.4.0`: `UnivalenceGlueAndS1Winding-16` | `33,252,033 ns/op` | Voevodsky–CCHM `Glue`/`ua` ($\text{transp}(\text{ua}(\text{not}),\text{true}) \equiv \text{false}$ + `SIP`) + HIT Circle $S^1$ winding $\pi_1(S^1) \cong \mathbb{Z}$ (`0, 1, -1, 2, 3, 0`) | `27,582,015 B/op` | `263,856` |
| `kripke v0.3.0`: `JustificationLogicLPAndGettier-16` | `174,397 ns/op` | Artemov `LP` proof polynomials (`+`, `·`, `!`) + logical-omniscience refutation + Internalization Lemma + Russell/Gettier stopped-clock separation | `169,722 B/op` | `1,490` |
| `fem v0.2.0`: `DiscreteExteriorCalculusHodge1Form-16` | `3,166,418 ns/op` | Simplicial DEC ($d_1 \circ d_0 = 0$) + orthogonal Hodge split $\omega = d_0\alpha + \delta_2\beta + \gamma$ ($\ker\Delta_1, \beta_1=1$) + FX topological arbitrage | `1,332,544 B/op` | `1,472` |
| `sde v0.3.0`: `MeanFieldGameAndPathSignature-16` | `4,165,639 ns/op` | Achdou–Capuzzo-Dolcetta 1D coupled HJB–FPK Mean-Field Game ($\int m\,dx = 1$ + Nash check) + Lyons–Chen depth-3 rough-path signature & shuffle algebra | `425,648 B/op` | `1,091` |
| `mehrotra v0.3.0`: `PrimalDualSDPAndSOSCertificate-16` | `264,585 ns/op` | Primal-dual interior-point SDP ($C_4$ Max-Cut $= 4.0$) + exact Gram-Cholesky SOS quartic global bound ($\gamma^\star \approx 0.1519$) + nonlinear SOS Lyapunov | `317,105 B/op` | `4,924` |

### 5.17 Frontier Wave IV (`mvc/v1.4.0`): Crisp-Cohesive Modal HoTT (`Box`/`Dia` + Modal Univalence), Dynamic Epistemic Logic (`DEL`: `PAL`, BMS Product Update & Bisimulation), Cellular Sheaf Cohomology, JKO Wasserstein-2 Gradient Flows, Spectral Koopman `EDMD`/LQR & Lasserre Moment–SOS Global Hierarchies

| Suite & Benchmark (`-count=3` median) | Latency (`ns/op`) | Mathematical / Systems Guarantee | Memory (`B/op`) | Allocs (`allocs/op`) |
| :--- | ---: | :--- | ---: | ---: |
| `gentzen v0.5.0`: `CohesiveModalAndUnivalence-16` | `5,991,218 ns/op` | Pfenning–Davies / Shulman $\Delta \mid \Gamma$ crisp-cohesive $\Box/\Diamond$ + non-collapse refutation + crisp modal univalence $\text{transp}(\text{box}(\text{ua}(\text{not})),\text{true}) \equiv \text{false}$ + `BoxPathEquiv` | `9,306,874 B/op` | `55,678` |
| `kripke v0.4.0`: `DELMuddyChildrenAndBMSUpdate-16` | `1,051,863 ns/op` | Plaza `PAL` + Moore's paradox + 4-agent 3-muddy (`16->15->11->5->4`) + Baltag–Moss–Solecki $M \otimes \mathcal{A}$ private/wiretap + Paige–Tarjan bisimulation quotient (`6->2`) + dynamic justification | `646,449 B/op` | `9,673` |
| `tda v0.3.0`: `CellularSheafCohomologyAndDiffusion-16` | `226,521 ns/op` | Hansen–Ghrist cellular sheaf $\delta^1 \circ \delta^0 = 0$ + $L_{\mathcal{F}}^0, L_{\mathcal{F}}^1$ + twisted Möbius & $SO(2)$ holonomy ($\dim H^0 = 0, \dim H^1 = 1$) + sheaf diffusion + multi-venue oracle obstruction | `40,472 B/op` | `57` |
| `sinkhorn v0.3.0`: `JKOWassersteinGradientFlow-16` | `184,607,703 ns/op` | Debiased log-domain proximal $W_2$ Jordan–Kinderlehrer–Otto Fokker–Planck & McKean–Vlasov gradient flow ($\mathcal{F}(\rho^{k+1}) \le \mathcal{F}(\rho^k)$ + Gibbs stationary convergence) | `47,680 B/op` | `96` |
| `control v0.3.0`: `KoopmanEDMDAndLiftedLQR-16` | `388,903 ns/op` | Spectral Koopman `EDMD` (`2.00e-15` slow-manifold 24-step accuracy) + `FitKoopmanWithControl` (`EDMDc`) + Krylov-projected `SynthesizeKoopmanLQR` stabilizing unstable nonlinear plants | `423,562 B/op` | `11,486` |
| `mehrotra v0.4.0`: `LasserreMomentHierarchyAndExtraction-16` | `1,134,756 ns/op` | Dual order-$d$ Lasserre Moment–Putinar SOS SDP hierarchy + Curto–Fialkow flat extension ($\operatorname{rank} M_d = \operatorname{rank} M_{d-v} = r$) + Henrion–Lasserre GNS global minimizer extraction | `1,734,253 B/op` | `6,596` |

### 5.18 Increment 10 (`mvc/v1.5.0` + `@rawgo/frontend@1.10.0`): `sqlite v0.12.0` (`STRICT` Tables, Expression Indexes & `PERCENTILE_CONT`), `raft v0.3.0` (Ongaro §6 Joint Consensus & Coalesced `ReadIndex`), `auth v0.11.0` (RFC 9635 `GNAP` & NIST FIPS 203 `X25519MLKEM768`), `ledger v0.9.0` (Basel III `FRTB-SBM` & `pacs.004.001.09`), `unified v0.11.0` (Tail-Tolerant Hedging & `AdaptiveCircuitBreaker`), `zkp v0.2.0` (`GKR` & Confidential Solvency), `wasm`/`wasi v0.2.0` & `smt v0.3.0` (Nelson–Oppen `EUF ⇄ LRA` & Arrays)

| Suite & Benchmark (`-count=3` median) | Latency (`ns/op`) | Engineering Comparison / Systems Guarantee | Memory (`B/op`) | Allocs (`allocs/op`) |
| :--- | ---: | :--- | ---: | ---: |
| `sqlite v0.12.0`: `BenchmarkFullScanExprFilter_5000Rows-16` | `4,889,701 ns/op` | Unindexed `WHERE LOWER(email) = ?` 5,000-row full scan baseline | `5,763,204 B/op` | `55,663` |
| `sqlite v0.12.0`: `BenchmarkExpressionIndexSeek_5000Rows-16` | `46,747 ns/op` | **`104.6x` faster**, **`93.7x` less RAM**, **`69.8x` fewer allocs** (`0` Table B-Tree lookups via Expression Index pushdown) | `61,530 B/op` | `798` |
| `sqlite v0.12.0`: `BenchmarkStrictTableInsertAndPercentile-16` | `7,977,172 ns/op` | SQLite 3.37+ `STRICT` runtime type enforcement + `PERCENTILE_CONT` / `PERCENTILE_DISC` / `MEDIAN` / `MODE` `WITHIN GROUP` | `17,019,710 B/op` | `110,131` |
| `raft v0.3.0`: `BenchmarkReadIndexLogProposeComparison-16` | `99,576,670 ns/op` | Durable WAL log-propose linearizable read baseline (`fsync` per read) | `7,154 B/op` | `93` |
| `raft v0.3.0`: `BenchmarkReadIndexCoalesced-16` | `2,232 ns/op` | **`44,613x` faster**, **`73.0x` less RAM**, **`0` WAL writes/read** via Ongaro §6.4 lease-free quorum heartbeat batch coalescing | `98 B/op` | `2` |
| `raft v0.3.0`: `BenchmarkJointConsensusReconfig-16` | `245,702 ns/op` | Ongaro §6 two-phase Joint Consensus $C_{\text{old}} \to C_{\text{old,new}} \to C_{\text{new}}$ dual-quorum dynamic membership transition | `45,431 B/op` | `495` |
| `auth v0.11.0`: `BenchmarkGNAPInteractiveGrantAndRotate-16` | `269,600 ns/op` | RFC 9635 `/gnap/tx` + SHA-256 `interact_ref` `/gnap/continue` + key-bound `/gnap/token/rotate`; `gnap_pqhybrid.js`: `21,813 B` raw / **`5,047 B` gzipped** | `36,757 B/op` | `329` |
| `auth v0.11.0`: `BenchmarkX25519MLKEM768SealOpen-16` | `310,342 ns/op` | NIST FIPS 203 `ML-KEM-768` + `X25519` + `HKDF-SHA-256` + `AES-256-GCM` hybrid post-quantum seal + open | `17,016 B/op` | `66` |
| `auth v0.11.0`: `BenchmarkPQHybridConfidentialToken-16` | `444,853 ns/op` | Ed25519-signed + `X25519MLKEM768`-encrypted confidential bearer/GNAP token issue + verify | `33,465 B/op` | `192` |
| `ledger v0.9.0`: `BenchmarkComputeFRTBSBMCapital-16` | `319,415 ns/op` | Basel III MAR21 `FRTB-SBM` `FX`/`GIRR`/`CSR` Delta + Vega + Curvature $CVR_k^{\pm}$ across `LOW`/`MEDIUM`/`HIGH` correlations (30-digit `math/big` $\to$ ceiling `int64`) | `170,987 B/op` | `4,140` |
| `ledger v0.9.0`: `BenchmarkExecutePaymentReturnPacs004-16` | `216,906 ns/op` | ISO 20022 `pacs.004.001.09` stateful payment return + fee compensation + reversing double-entry GL journal | `77,815 B/op` | `1,090` |
| `unified v0.11.0`: `BenchmarkHedgedExecutorFastPrimary-16` | `2,246 ns/op` | Generic `HedgedExecutor[T]` fast-primary path with rolling P95 tracker + `10%` `HedgeBudgetBucket` | `616 B/op` | `9` |
| `unified v0.11.0`: `BenchmarkHedgedRoundTripperFastPrimary-16` | `3,534 ns/op` | Outbound HTTP `HedgedRoundTripper` fast-primary path with idempotency gating + loser cancellation | `1,568 B/op` | `17` |
| `unified v0.11.0`: `BenchmarkAdaptiveCircuitBreakerAllow-16` | `380.7 ns/op` | Concurrency-aware `AdaptiveCircuitBreaker` (`Closed` fast-path admission + outcome recording) | `48 B/op` | `2` |
| `zkp v0.2.0`: `BenchmarkGKRLayeredAndConfidentialSolvency-16` | `165,736,304 ns/op` | Zero-trusted-setup `LFKN`/`GKR` over $\mathbb{F}_{2^{127}-1}$ + NIST P-256 Pedersen $\Sigma$-OR range & confidential Proof-of-Solvency | `17,744,011 B/op` | `265,527` |
| `wasm v0.2.0`: `BenchmarkWasmValidateCallIndirectAndSnapshot-16` | `2,802 ns/op` | Single-pass W3C Wasm 1.0 `ValidateModule` + signature-checked `call_indirect` + SHA-256 `CaptureSnapshot`/`RestoreSnapshot` | `496 B/op` | `17` |
| `wasi v0.2.0`: `BenchmarkWASIVFSQuotasAndStateDigest-16` | `7,444 ns/op` | Capability `wasi_snapshot_preview1` VFS (`mkdir`/`pwrite`/`pread`/`readdir`) + tenant byte/FD quotas + Merkle `StateDigest()` | `3,392 B/op` | `54` |
| `smt v0.3.0`: `BenchmarkNelsonOppenUFLRAAndArrays-16` | `23,195,643 ns/op` | Bidirectional Nelson–Oppen convex `EUF ⇄ LRA` (`SolveUFLRA` + Farkas implied equalities) + McCarthy Arrays (`SolveArrayUFLRA`) | `23,543,088 B/op` | `525,421` |

### 5.19 Frontier Wave V (`mvc/v1.5.0`): Shulman's 3-Modality Real-Cohesive HoTT ($\Pi_{\text{shape}} \dashv \flat \dashv \sharp$), Kooi–van Benthem Probabilistic DEL (`PDEL`), 3D Tetrahedral Discrete Exterior Calculus (`DEC` Maxwell Hodge) & Lyons–Davie / Lie Log-ODE Rough Differential Equations (`RDE`s + Rough Bergomi)

| Suite & Benchmark (`-count=3` median) | Latency (`ns/op`) | Mathematical / Systems Guarantee | Memory (`B/op`) | Allocs (`allocs/op`) |
| :--- | ---: | :--- | ---: | ---: |
| `gentzen v0.6.0`: `BenchmarkRealCohesiveAdjointTriple-16` | `10,716,243 ns/op` | Shulman $\Pi_{\text{shape}} \dashv \flat \dashv \sharp$ (`ShapeFlatAdjunctionEquiv`, `FlatSharpCrispHomEquiv`, $\Pi(\text{Bool}) \simeq \text{Bool}$, $\Pi(\mathbb{I}) \simeq \mathbf{1}$ & no-retraction separation) | `17,604,050 B/op` | `92,336` |
| `kripke v0.5.0`: `BenchmarkProbabilisticDELMontyHallAndMarket-16` | `90,469 ns/op` | Kooi–van Benthem `PDEL` Bayesian `ProbabilisticProductUpdate` (`VerifyMontyHallPDEL` $2/3$ vs. $1/2$ + `VerifyGlostenMilgromPDEL` adverse selection) | `62,096 B/op` | `822` |
| `fem v0.3.0`: `BenchmarkDEC3DTetrahedralHodge-16` | `501,937 ns/op` | 3D Tetrahedral `SimplicialComplex3D` ($d_1 \circ d_0 = 0, d_2 \circ d_1 = 0$, $\star_0..\star_3 \succ 0$, solid torus $\beta_1=1$, cavity shell $\beta_2=1$ & 3D arbitrage cube) | `99,840 B/op` | `52` |
| `sde v0.4.0`: `BenchmarkRDELogODEAndRoughBergomi-16` | `4,934,749 ns/op` | Lyons–Davie & Depth-3 Lie Log-ODE `RDE` solvers (`VerifyPureLevyAreaRDEConvergence` + exact Hosking fBM + `PriceRoughBergomiCall`) | `1,666,051 B/op` | `68,493` |

### 5.20 Increment 11 (`mvc/v1.6.0` + `@rawgo/frontend@1.11.0`): `sqlite v0.13.0` (`VectorizedBatch` `GroupBy`/`HashJoin`, Window `EXCLUDE` & Row-Value Composite Seeks), `quic v0.3.0` (Migration, `0-RTT` & WebTransport Datagrams), `cdc v0.2.0` (DBLog Watermark `Snapshot → Log-Tail`), `ledger v0.10.0` (Basel III `FRTB-DRC`, `FRTB-RRAO`, Unified Pillar-1 & `camt.054`/BCBS 248) & `auth v0.12.0` (`SCIM 2.0` & `SSF`/`RISC`)

| Suite & Benchmark (`-count=3` median) | Latency (`ns/op`) | Engineering Comparison / Systems Guarantee | Memory (`B/op`) | Allocs (`allocs/op`) |
| :--- | ---: | :--- | ---: | ---: |
| `sqlite v0.13.0`: `BenchmarkFullScanRowValueKeyset_12000Rows-16` | `51,508,660 ns/op` | Unindexed `WHERE (created_at, id) > (?, ?) ORDER BY ... LIMIT 25` 12,000-row scan baseline | `32,423,880 B/op` | `240,722` |
| `sqlite v0.13.0`: `BenchmarkCompositeIndexRowValueKeyset_12000Rows-16` | `999,689 ns/op` | **`51.5x` faster**, **`46.3x` less RAM**, **`24.2x` fewer allocs** via multi-column row-value B-Tree composite seek | `700,342 B/op` | `9,943` |
| `sqlite v0.13.0`: `BenchmarkVectorizedGroupByAPI_12000Rows-16` | `309,391 ns/op` | Columnar `VectorizedBatch` `ExecuteVectorizedGroupBy` (`COUNT`/`SUM`/`MIN`/`MAX`/`AVG` across 12,000 rows; SQL pushdown `1.51 ms/op`) | `30,528 B/op` | `38` |
| `sqlite v0.13.0`: `BenchmarkVectorizedHashJoinAPI_12000Rows-16` | `621,769 ns/op` | Columnar `ExecuteVectorizedHashJoin` + `GroupBy` across 12,000 fact × 1,000 dim rows (SQL pushdown `1.74 ms/op`) | `606,008 B/op` | `148` |
| `quic v0.3.0`: `BenchmarkAntiReplayStrikeRegister-16` | `19,870 ns/op` | 64-shard `0-RTT` `AntiReplayStrikeRegister` (`0 allocs/op`) + `PATH_CHALLENGE` `3x` anti-amplification migration | `132 B/op` | `0` |
| `quic v0.3.0`: `BenchmarkZeroRTTTicketSealAndAccept-16` | `27,247 ns/op` | `AES-256-GCM` `ZeroRTTTicketStore` seal/open + RFC 8470 safe-method early-data gate | `17,016 B/op` | `175` |
| `quic v0.3.0`: `BenchmarkWebTransportQuarterStreamDatagramCodec-16` | `98.77 ns/op` | RFC 9221 `DATAGRAM` + RFC 9297 HTTP/3 WebTransport Quarter-Stream-ID datagram framing | `104 B/op` | `3` |
| `cdc v0.2.0`: `BenchmarkWatermarkChunkedCatchup-16` | `21,687,627 ns/op` | DBLog watermark-consistent `Snapshot → Log-Tail` catch-up across 1,000 rows + concurrent writes | `1,576,410 B/op` | `6,137` |
| `cdc v0.2.0`: `BenchmarkTransactionalOutboxPublishDedup-16` | `567.1 ns/op` | Idempotent `TransactionalOutboxRouter` publish + dedup (`SchemaEvolutionProjectEvent`: `560.4 ns/op`) | `401 B/op` | `1` |
| `ledger v0.10.0`: `BenchmarkComputeFRTBPillar1Capital-16` | `144,487 ns/op` | Unified Basel III Pillar-1 (`MAR21 SBM + MAR22 DRC + MAR23 RRAO`; `DRC+RRAO` standalone `63,754 ns/op`) | `69,945 B/op` | `1,851` |
| `ledger v0.10.0`: `BenchmarkCamt054V08AndBCBS248IntradayLadder-16` | `214,655 ns/op` | ISO 20022 `camt.054.001.08` XML marshal/parse + BCBS 248 `08:00`..`17:00` intraday liquidity ladder | `48,984 B/op` | `1,054` |
| `auth v0.12.0`: `BenchmarkSCIMFilterAndPatchOp-16` | `21,568 ns/op` | RFC 7643/7644 `SCIM 2.0` recursive-descent `valuePath` filter AST + `PatchOp` + weak `ETag`; `scim_ssf.js`: `38,455 B` / **`8,690 B` gzipped** | `7,451 B/op` | `132` |
| `auth v0.12.0`: `BenchmarkSSFSETSignVerifyAndPoll-16` | `259,597 ns/op` | OpenID `SSF`/`RISC` RFC 8417 `secevent+jwt` ES256 sign/verify + RFC 8936 poll + ack | `23,745 B/op` | `302` |

### 5.21 Threshold Custody, Multiparty Compute, Homomorphic Risk, Halo IPA, Sovereign `MCP` `2025-06-18`, Quantized Vectors & Rich-Text CRDTs (`mvc/v1.6.0` & `@rawgo/frontend@1.11.0`)

| Suite & Benchmark (`-count=3` median) | Latency (`ns/op`) | Cryptographic / Retrieval / Convergence Guarantee | Memory (`B/op`) | Allocs (`allocs/op`) |
| :--- | ---: | :--- | ---: | ---: |
| `dkg v0.2.0`: `BenchmarkFROSTSignAndAggregate3of5-16` | `1,570,852 ns/op` | RFC 9591 2-round 3-of-5 `FROST` Schnorr sign + identifiable-abort aggregate over P-256 (`FROSTVerify`: `82,460 ns/op`) | `59,750 B/op` | `972` |
| `dkg v0.2.0`: `BenchmarkFROSTKeyGen3of5-16` | `16,812,944 ns/op` | Pedersen+Feldman KeyGen + rogue-key PoK (`FROSTRefreshShares3of5`: `10,384,903 ns/op`) | `317,984 B/op` | `5,315` |
| `mpc v0.2.0`: `BenchmarkSPDZMultiplyAndMACCheck4Parties-16` | `9,167 ns/op` | 4-party maliciously-secure `SPDZ` Beaver multiplication + two-phase Commit-then-Open `SPDZMACCheck` over $\mathbb{F}_{2^{127}-1}$ | `2,560 B/op` | `35` |
| `mpc v0.2.0`: `BenchmarkConfidentialNetExposureSPDZ-16` | `218,006 ns/op` | Multi-institution quadratic net exposure + HHI concentration (`ECDH-PSI` $32\times 32$: `12,928,344 ns/op`) | `41,816 B/op` | `491` |
| `fhe v0.2.0`: `BenchmarkBFVNTTForward256-16` | `52,454 ns/op` | Negacyclic $O(N\log N)$ `NTTForward` ($N=256$; `BFVEncryptSIMD256`: `344,493 ns/op`, `19 allocs`) | `2,048 B/op` | `1` |
| `fhe v0.2.0`: `BenchmarkBFVMulRelin256-16` | `2,301,488 ns/op` | 192-bit 3-prime Garner CRT tensor product + gadget `RelinKey` (`BFVEncryptedInnerProduct256`: `7,220,916 ns/op`) | `116,784 B/op` | `58` |
| `ipa v0.2.0`: `BenchmarkVerify8OpeningsSeparateDim32-16` | `5,280,846 ns/op` | 8 separate $O(d)$ Inner-Product Argument polynomial commitment verifiers ($d=32$) baseline | `940,420 B/op` | `16,856` |
| `ipa v0.2.0`: `BenchmarkVerify8OpeningsHaloAccumulatedDim32-16` | `3,248,751 ns/op` | **`1.63x` faster**, **`1.58x` less RAM** via Halo $O(\log d)$ `SuccinctChallengePoly` folding + single $O(d)$ MSM | `596,315 B/op` | `10,393` |
| `mcp v0.2.0`: `BenchmarkMCPCapabilityVerifyAndAuthorize-16` | `6,802 ns/op` | HMAC-SHA256 attenuated `CapabilityToken` verify + tool/URI sandbox guard (`Elicitation+StructuredTool`: `109,766 ns/op`) | `1,882 B/op` | `38` |
| `vector v0.2.0`: `BenchmarkBruteForceFloat32Search-16` | `707,475 ns/op` | Exact `float32` scan baseline (`2,000 × 128-D`; `IVFPQSearchADC` `32x` compressed: `280,574 ns/op`, `11 allocs`) | `94,552 B/op` | `12` |
| `vector v0.2.0`: `BenchmarkRaBitQPopcntRescoreSearch-16` | `158,799 ns/op` | **`4.45x` faster** (`7.06x` 1-bit `100,225 ns/op`), **`23.9x` less RAM** (`bits.OnesCount64` POPCNT + rescore, **`0.9567` Recall@10**) | `3,952 B/op` | `15` |
| `crdt v0.3.0`: `BenchmarkPeritextRichTextConvergence-16` | `22,887 ns/op` | Fugue + Peritext rich-text inline mark spans (`MoveTree` cycle-free undo-do-redo: `8,726 ns/op`; `peritext_movetree.js`: **`7,829 B` gzipped**) | `23,920 B/op` | `240` |

### 5.22 Frontier Wave VI (`mvc/v1.6.0`): Riehl–Shulman Directed Simplicial HoTT, Miné Relational Octagons, LTL Büchi Lasso Checking, Shock-Capturing Nodal LGL `DG` & Multi-Level `FAS` `MGRIT`

| Suite & Benchmark (`-count=3` median) | Latency (`ns/op`) | Mathematical / Systems Guarantee | Memory (`B/op`) | Allocs (`allocs/op`) |
| :--- | ---: | :--- | ---: | ---: |
| `gentzen v0.7.0`: `BenchmarkDirectedSimplicialHoTTSuite-16` | `4,931,574 ns/op` | Monotone $\mathbb{2}$ (`ErrNonMonotoneDirectedMap`) + $\Delta^2/\Delta^3$ cosimplicial + Segal $\Lambda^2_1 \to \Delta^2$ + reversible core $A^\simeq$ (`DirectedYoneda`: `46,128 ns/op`) | `756,409 B/op` | `3,635` |
| `absinterp v0.2.0`: `BenchmarkOctagonConservationLoop-16` | `49,641 ns/op` | Miné Relational Octagon $\pm x_i \pm x_j \le c$ proving $a+b=C \wedge a,b \ge 0$ (`OctagonStrongClosure`: `2,274 ns/op`, `17 allocs`) | `29,600 B/op` | `407` |
| `buchi v0.2.0`: `BenchmarkModelCheckLTLSettlementSuite-16` | `238,670 ns/op` | GPVW `LTLToBuchi` (`90,440 ns/op`) + Blue/Red Nested DFS `ModelCheckLTL` + verified prefix+lasso starvation counterexample | `188,266 B/op` | `2,361` |
| `dg v0.2.0`: `BenchmarkNodalDGP3HLLCTVBStep-16` | `70,119 ns/op` | **$P=3$ Nodal LGL + Toro `HLLC` + Cockburn–Shu `TVB` + Zhang–Shu positivity `SSPRK3` (`0 B/op`, `0 allocs/op` per step!)** | `0 B/op` | `0` |
| `parareal v0.2.0`: `BenchmarkPinTConcurrentParareal-16` | `14,299,134 ns/op` | Bounded-worker concurrent `Parareal` (vs. `15.88 ms/op` serial fine; multi-level `FAS` `MGRIT` `FCF`: `28,701,338 ns/op`) | `111,328 B/op` | `93` |

### 5.23 Lakehouse Columnar Analytics, Market Microstructure & Basel III `IRRBB / LCR / NSFR` (`Increment 12`, `mvc/v1.7.0`)

| Suite & Benchmark (`-count=3` median) | Latency (`ns/op`) | Mathematical / Systems Guarantee | Memory (`B/op`) | Allocs (`allocs/op`) |
| :--- | ---: | :--- | ---: | ---: |
| `sqlite v0.14.0`: `BenchmarkV0140PlanJoinOrderDP_10RelationsSnowflake-16` | `435,514 ns/op` | Selinger / Moerkotte–Neumann `DPccp` connected-subgraph bitmask join optimizer ($k=10$ snowflake relations) | `212,954 B/op` | `2,641` |
| `sqlite v0.14.0`: `BenchmarkV0140VectorizedBloomHashJoin_16Kx64K-16` | `3,924,496 ns/op` | 64-byte cache-line Split-Block Bloom-filter pushdown on vectorized hash-join (~`98.7%` probe pruning) | `1,840,839 B/op` | `22` |
| `sqlite v0.14.0`: `BenchmarkV0140VectorizedAsofJoin_4Kx4KTicksQuotes-16` | `656,522 ns/op` | **`35.7x` faster**, **`18.7x` less RAM** vs. row-wise SQL `ASOF JOIN` (`23,455,877 ns/op`, `15,695,019 B/op`) | `840,940 B/op` | `385` |
| `parquet v0.2.0`: `BenchmarkParquetBloomAndProjectionScan-16` | `23,891 ns/op` | `SplitBlockBloomFilter` row-group pruning + projection pushdown (`DeltaBinaryPacked`: `66,825 ns/op`; `ByteStreamSplit`: `36,628 ns/op`) | `27,720 B/op` | `108` |
| `roaring v0.2.0`: `BenchmarkRoaring64ZeroAllocCardinality-16` | `1,655 ns/op` | **64-bit `Roaring64Bitmap` `AndCardinality64`/`OrCardinality64`/`JaccardIndex64` (`0 B/op`, `0 allocs/op`)** | `0 B/op` | `0` |
| `orderbook v0.2.0`: `BenchmarkL3OrderBookMatchingIcebergSTP-16` | `1,050 ns/op` | **Institutional L3 price-time CLOB (`1.05 µs/op`)** w/ FIFO Iceberg replenishment, `ModifyOrder` & 4 `STPMode`s (`VWAPSweep`: `2,602 ns/op`) | `449 B/op` | `6` |
| `auction v0.2.0`: `BenchmarkClearFrequentBatchAuction-16` | `31,047 ns/op` | Budish–Cramton–Shim Frequent Batch Auction (`VerifyVCGProperties` IR + DSIC: `70,119 ns/op`; Treasury 35% dealer cap) | `22,024 B/op` | `113` |
| `ledger v0.11.0`: `BenchmarkComputeIRRBBStandardized-16` | `3,118,880 ns/op` | Basel III `SRP31` `IRRBB` across all 19 maturity buckets & 6 BCBS shocks + 15% Tier-1 outlier (`LCR+NSFR`: `38,479 ns/op`; `pacs.009.001.10`: `205,677 ns/op`) | `663,490 B/op` | `17,208` |

### 5.24 Post-Quantum Signatures (`FIPS 204/205`), Recursive `Path-ORAM`, Rényi Differential Privacy, E-Graphs, Datalog & Erasure-Coded Resumable SSR (`mvc/v1.7.0` & `@rawgo/frontend@1.12.0`)

| Suite & Benchmark (`-count=3` median) | Latency (`ns/op`) | Mathematical / Systems Guarantee | Memory (`B/op`) | Allocs (`allocs/op`) |
| :--- | ---: | :--- | ---: | ---: |
| `pqc v0.2.0`: `BenchmarkMLDSANTT256-16` | `16,598 ns/op` | **256-point Dilithium $\mathbb{Z}_{8380417}[X]/(X^{256}+1)$ NTT (`0 B/op`, `0 allocs/op`)**; `ML-DSA-65` Sign+Verify: `2,084,034 ns/op` (`2 allocs`); FIPS 205 `SLH-DSA-128s` Verify: `3,259,102 ns/op` | `0 B/op` | `0` |
| `oram v0.2.0`: `BenchmarkRecursivePathORAMAccess256-16` | `82,788 ns/op` | Stefanov et al. `RecursivePathORAM` ($O(1)$ client root map + `AES-256-GCM` node-AAD buckets + stash bounds) | `22,771 B/op` | `259` |
| `privacy v0.2.0`: `BenchmarkSampleDiscreteGaussianAndRDP-16` | `12,900 ns/op` | Exact `crypto/rand` `SampleDiscreteGaussian` (`RDPAccountant`: `124,071 ns/op`; `ReleaseDPQuantileExponential`: `96,500 ns/op`) | `1,193 B/op` | `55` |
| `egraph v0.3.0`: `BenchmarkConditionalIntervalSaturationAndDAGExtraction-16` | `1,220,000 ns/op` | Lattice `ConstantAndIntervalAnalysis` + soundness-guarded `ConditionalRewriteRule` + `ExtractDAGSharedSchedule` | `240,983 B/op` | `4,504` |
| `datalog v0.2.0`: `BenchmarkDatalogMagicSetsRewrite-16` | `8,060,000 ns/op` | **`4.3x` faster**, **`4.57x` less RAM** vs. full bottom-up (`34,860,000 ns/op`, `16,250,000 B/op`, `102,805 allocs`) + $\mathbb{N}[X]$ provenance | `3,554,014 B/op` | `24,620` |
| `erasure v0.2.0`: `BenchmarkCauchyRSReconstructDataOnly-16` | `935 MB/s` | **Systematic `CauchyRSCodec` over $\text{GF}(2^8)$ (`0 B/op`, `0 allocs/op`)**; Azure `LRCCodec(k,l,g)` local repair: `32 B/op`, `1 alloc/op` | `0 B/op` | `0` |
| `@rawgo/frontend v1.12.0`: `pqc_hybrid.js` & `resumable_transitions.js` | — | **`12,318 B` gzipped** (`pqc_hybrid.js`) & **`10,245 B` gzipped** (`resumable_transitions.js`) across `46` entrypoints, `33` `#imports`, `0` npm deps | — | — |

### 5.25 Frontier Wave VII (`mvc/v1.7.0`): Synthetic Pushout Cohomology, Timed Automata `ExtraLUPlus`, 3D Octree `FMM`, Adaptive `ETDRK4` Merton PIDE & 6D/10D Tensor-Train `TT-ALS` PDEs

| Suite & Benchmark (`-count=3` median) | Latency (`ns/op`) | Mathematical / Systems Guarantee | Memory (`B/op`) | Allocs (`allocs/op`) |
| :--- | ---: | :--- | ---: | ---: |
| `gentzen v0.8.0`: `BenchmarkComputeMayerVietorisPushout-16` | `319,000 ns/op` | Homotopy Pushouts ($\Sigma\mathbf{2} \simeq S^1$, Torus $T^2$ vs. $S^1\vee S^1$) & Smith Normal Form Mayer–Vietoris torsion (`319 µs/op`) | — | — |
| `timedauto v0.2.0`: `BenchmarkTimedAutoNormalizeExtraLUPlus-16` | `314,000 ns/op` | Alur–Dill `ClockZoneDBM` `NormalizeExtraLUPlus` (`314 µs/op`) + concrete rational `ReplayConcreteTimedTrace` SLA counterexamples | — | — |
| `fmm v0.2.0`: `BenchmarkSolve3DLaplaceFMM1024Bodies-16` | `15,600,000 ns/op` | 3D Adaptive Octree Fast Multipole (`15.6 ms/op` on 1,024 bodies, $< 10^{-7}$ relative $L^2$ error, empirical $O(N)$ scaling) | — | — |
| `etdrk4 v0.2.0`: `BenchmarkSolveMertonJumpPIDEETDRK4-16` | `8,720,000 ns/op` | 1D Fourier Merton Jump-Diffusion PIDE (`8.72 ms/op`, $< 10^{-5}$ vs. exact Merton series) + `IntegrateAdaptiveETDRK43` & 2D Allen–Cahn/Gray–Scott | — | — |
| `tucker v0.2.0`: `BenchmarkSolveTTALS6DEllipticPDE-16` | `218,000,000 ns/op` | **6D $16^6$ & 10D $16^{10}$ Oseledets `TT-ALS` Elliptic/Basket PDE (`218 ms/op`, `> 14,500x` compression, `< 10^{-11}` relative Frobenius error)** | — | — |

### 5.26 SQLite `v0.15.0` (`MERGE INTO`, Morsel Parallelism & SQL/PGQ), Columnar `OLAP`, Succinct Indexing & Cost-Scaling Treasury (`Increment 13`, `mvc/v1.8.0`)

| Suite & Benchmark (`-count=3` median) | Latency / Speedup | Mathematical / Systems Guarantee | Memory (`B/op`) | Allocs (`allocs/op`) |
| :--- | ---: | :--- | ---: | ---: |
| `sqlite v0.15.0`: `ExecuteMorselParallelScanAgg` (8 workers) | **`4.29x` speedup** | Adaptive morsel-driven parallel scan/aggregates + SQL:2016 `MERGE INTO ... RETURNING` (`PRAGMA integrity_check == "ok"`) & SQL/PGQ `ExecuteGraphPathMatch` | — | — |
| `olap v0.2.0`: `BenchmarkHLLSketchAdd-16` | **`6.55 ns/op`** | **Mergeable HyperLogLog cardinality sketch (`0 B/op`, `0 allocs/op`)** + Iceberg top-$k$ `DataCube` (`GROUPING SETS`/`ROLLUP`/`CUBE`) | `0 B/op` | `0` |
| `olap v0.2.0`: `BenchmarkDDSketchAdd-16` | **`30.9 ns/op`** | **Relative-error `DDSketch` quantiles (`0 B/op`, `0 allocs/op`)**; late-materialized `SelectionVector`: **`5.09x` faster, `10.45x` less memory** | `0 B/op` | `0` |
| `succinct v0.2.0`: `BenchmarkCompactRankSelect-16` | **`35 ns/op`** | **Inventory-accelerated $O(1)$ `CompactRankSelect` (`0 B/op`, `0 allocs/op`)** + $2n$-bit `SuccinctRMQ` + `LOUDSNavigator` + `WaveletFMIndex`/`BidirectionalFMIndex` | `0 B/op` | `0` |
| `mincostflow v0.2.0` & `ledger v0.12.0` | Complementary-slackness exact | Goldberg–Tarjan $\varepsilon$-cost-scaling `OptimizeMultilateralNettingFlow` + Basel III `MAR50` `SA-CVA`, `OPE25` `SMA` OpRisk & `camt.053.001.10` 3-way reconciliation | — | — |

### 5.27 Enclave `Vault`, Cedar `Policy` ROBDD Diff, `ZDD`/`CTL` `BDD`, RFC 9162 `SBOM` OpenVEX, Lock-Free `Disruptor`, `TL2` `STM`, Raptor `Fountain` & `DRAT` `CDCL` (`mvc/v1.8.0` & `@rawgo/frontend@1.13.0`)

| Suite & Benchmark (`-count=3` median) | Latency / Metric | Mathematical / Systems Guarantee | Memory (`B/op`) | Allocs (`allocs/op`) |
| :--- | ---: | :--- | ---: | ---: |
| `disruptor v0.2.0`: `BenchmarkDisruptorPublishBatch-16` | **`72 ns/op`** | **Zero-allocation ring-buffer `PublishBatch` (`0 B/op`, `0 allocs/op`)** | `0 B/op` | `0` |
| `disruptor v0.2.0`: `BenchmarkDiamondPipeline-16` | **`177 ns/op`** | **LMAX-style `DiamondPipeline` (`0 B/op`, `0 allocs/op`)** + lock-free `WorkPool[T]` | `0 B/op` | `0` |
| `bdd v0.2.0`: `SiftVariableOrder` (8-bit comparator) | **`-96.6%` nodes** | Rudell dynamic sifting + Minato `ZDDManager` (`*big.Int` $2^{80}$ family counting) + `VerifySymbolicCTL` + `DiffCedarPoliciesSymbolic` (`policy v0.2.0`) | — | — |
| `fountain v0.2.0`, `stm v0.2.0`, `cdcl v0.2.0` & `lsp v0.2.0` | $K$ from $K+2$ pkts | `SystematicRaptorCodec` $\text{GF}(256)$ + `TL2` `stm` (`Retry()`, `TChan`, 64-way `TMap`) + `SolveCDCL2WL`/`VerifyDRATProof` + AVL UTF-16 `TextRope` `lsp` | — | — |
| `@rawgo/frontend v1.13.0`: `prf_stepup_rar.js` & `opfs_wal_sync.js` | — | **`8,361 B` gzipped** (`prf_stepup_rar.js`) & **`6,439 B` gzipped** (`opfs_wal_sync.js`) across `48` entrypoints, `35` `#imports`, `0` npm deps | — | — |

### 5.28 Frontier Wave VIII (`mvc/v1.8.0`): Synthetic Hopf Fibration & Serre Spectral Sequence, Karp–Miller / Siphon-Trap Petri Nets, Ruge–Stüben `AMG`, Borges `WENO-Z` Euler & Faugère $F_4$ `Gröbner`

| Suite & Benchmark (`-count=3` median) | Accuracy / Convergence | Mathematical / Systems Guarantee | Memory (`B/op`) | Allocs (`allocs/op`) |
| :--- | ---: | :--- | ---: | ---: |
| `gentzen v0.9.0`: Hopf Fibration & Serre Spectral Sequence | $H(\eta) = 1$ | Synthetic $S^1 \hookrightarrow S^3 \xrightarrow{\eta} S^2$, $\Sigma J_m(S^1) \simeq \bigvee S^{k+1}$ & exact `*big.Rat` `ComputeSpectralSequence` ($S^3$ `[1,0,0,1]` via $d_2$ vs. $S^2\times S^1$ `[1,1,1,1]` & $S^7$ via $d_4$) | — | — |
| `petri v0.2.0`: Karp–Miller & Siphon-Trap PvP | Exact invariant | `BuildKarpMillerTree` $\omega$-coverability, Farkas `ComputeMinimalPInvariants` & Commoner Siphon-Trap `CertifyAtomicSettlementPetriNet` | — | — |
| `multigrid v0.2.0`: `SolveAMG` / `SolveAMGCG` ($10^4\times$ contrast) | **4–7 iters (`< 1e-10`)** | Mesh-independent Ruge–Stüben Algebraic Multigrid on $10^4\times$ jumping-conductivity elliptic PDEs + geometric `SolveFMG2D` | — | — |
| `weno v0.2.0`: `SolveEuler1DWENOZ` (Sod shock tube) | **Order `5.09` / `0.22%` $L^1$** | 5th-order Borges `WENO-Z` + Toro `HLLC` & `SSP-RK3` 1D Euler (**`3.8e-14` conservation defect**) | — | — |
| `grobner v0.2.0`: `ComputeGrobnerF4` & `ProveRadicalIdealMembership` | Exact `*big.Rat` | Faugère $F_4$ sparse Macaulay matrix row-echelon Gröbner basis, Gebauer–Möller pruning, Rabinowitsch Nullstellensatz & `AnalyzeQuotientAlgebra` | — | — |

---

## 6. Supported Contracts, Explicit Scope Disclosures & Remaining Boundaries

1. **Pure-Go SQLite (`primitives/sqlite` `v0.15.0`)**:
   - Implements SQLite file format v3 (`readVersion=1/2, writeVersion=1/2`), native SQL:2016 `MERGE INTO` (`WHEN MATCHED` / `WHEN NOT MATCHED` + `RETURNING`), adaptive morsel-driven parallel scan/aggregates (`ExecuteMorselParallelScanAgg` `4.29x` 8-worker speedup), SQL/PGQ bounded graph-path `MATCH` (`ExecuteGraphPathMatch`), Selinger / Moerkotte–Neumann `DPccp` bitmask multi-join optimizer (`PlanJoinOrderDP` / `OptimizeJoinOrderDP`), runtime 64-byte cache-line Split-Block Bloom-filter pushdown (`ExecuteVectorizedBloomHashJoin`), temporal `ASOF JOIN` / `LEFT ASOF JOIN` (`35.7x` speedup), vectorized columnar batch execution (`VectorizedBatch`), SQL:2011 window frame `EXCLUDE`, multi-column row-value `(a, b) > (x, y)` composite B-Tree seeks (`51.5x` speedup), SQLite 3.37+ `STRICT` and `WITHOUT ROWID, STRICT` tables, Expression Indexes (`0` Table B-Tree lookups when covered), ordered-set quantiles (`PERCENTILE_CONT`), online physical WAL-frame streaming (`RGW1`), `R*-Tree` `+aux` + $k$-NN, `CUBE`, `Session` `changeset`/`patchset`, `AES-256-GCM` encryption, `JSONB`, `sqlite_stat4`, `FTS5`, and `<db>-wal` WAL (`100%` `/usr/bin/sqlite3` `PRAGMA integrity_check == "ok"` on plaintext DBs). Note that `RGW1`/`RGC1`/`RGP1` use RawGo's self-describing authenticated replication wire formats, encrypted `.db` files use RawGo's 64-byte `RGENC01\x00` envelope (decrypted online via `PRAGMA rekey = ''`), and cross-process `-shm` `mmap` wal-index shared memory remains out of scope.
2. **Hybrid SQL + Document Consistency (`mvc/hybrid_data_outbox_mvc.go`)**:
   - Uses single-primary transactional durability in SQLite (`HybridOutboxManager`) paired with idempotent `rawmongo` projection workers and deterministic drift `Reconcile()`, rather than cross-engine two-phase commit (2PC) across independent SQL and MongoDB servers.
3. **WebAuthn L3 `PRF` Envelope Vault, RFC 9396 `RAR` PQ-`DPoP`, `SelectiveMerkleCredential`, Composite PQ `MLDSA65-Ed25519` JWT/JWKS, RFC 9180 `HPKE`, `SCIM 2.0`, OpenID `SSF`/`RISC`/`CAEP`, RFC 9635 `GNAP`, FIPS 203 `X25519MLKEM768`, FAPI 2.0, OpenID4VCI/VP, `mso_mdoc`, `statuslist+jwt`, RFC 9470 Step-Up & WebAuthn (`primitives/auth` `v0.14.0`, `@rawgo/frontend@1.13.0`)**:
   - Implements WebAuthn Level 3 `prf` DEK wrap/unwrap/rotation, RFC 9396 `RAR` + RFC 9449 `MLDSA65-Ed25519` PQ-`DPoP` transaction binding & RFC 9470 Step-Up policy, OpenID `CAEP`, and `SelectiveMerkleCredential` paired with `frontend/auth/prf_stepup_rar.js` (`31,719 B` raw / `8,361 B` `gzip -9`) and `frontend/storage/opfs_wal_sync.js` (`24,395 B` raw / `6,439 B` `gzip -9`; `48` entrypoints, `35` `#imports` in `@rawgo/frontend@1.13.0`), plus IETF JOSE Composite Hybrid PQ JWT/JWKS (`MLDSA65-Ed25519`), RFC 9180 `crypto/hpke`, `pqc_hybrid.js` (`12,318 B` `gzip -9`), `SCIM 2.0` + `SSF`/`RISC` (`scim_ssf.js`), RFC 9635 `GNAP`, FIPS 203 `X25519MLKEM768`, OpenID4VCI/VP, `mso_mdoc`, `statuslist+jwt`, RFC 9421, and FAPI 2.0. Proximity BLE/NFC ISO 18013-5 `SessionEstablishment` and external hardware HSM / PKCS#11 modules remain outside in-repo scope.
4. **Financial Accounting, Basel III `MAR50` `SA-CVA`, `OPE25` `SMA` OpRisk, ISO 20022 `camt.053.001.10` Reconciliation, Cost-Scaling Netting, `SRP31` `IRRBB`, `BCP40` `LCR`, `NSF30` `NSFR`, `pacs.009.001.10`, L3 `CLOB` / Auctions, Unified `FRTB` Pillar-1, CLS PvP & UMR SIMM (`primitives/ledger` `v0.12.0`, `mincostflow`, `orderbook`, `auction` `v0.2.0`)**:
   - Implements Basel III `MAR50` Standardized `SA-CVA` (`ComputeBaselSACVA`), `OPE25` `SMA` Operational Risk (`ComputeBaselSMAOpRisk`: `BI`, `BIC`, `LC`, `ILM`, `ORC`), ISO 20022 `camt.053.001.10` end-of-day 3-way `FileJournal` reconciliation (`ReconcileCamt053V10Statement`), Goldberg–Tarjan $\varepsilon$-cost-scaling `SolveCostScalingCirculation` & `OptimizeMultilateralNettingFlow` (`mincostflow v0.2.0`), `SRP31` `ComputeIRRBBStandardized`, `BCP40` `ComputeBaselLCR`, `NSF30` `ComputeBaselNSFR`, `pacs.009.001.10` FI cover settlement, L3 `orderbook` (`1.05 µs/op`), `auction` (Frequent Batch, 35%-cap Treasury & VCG), Unified `FRTB` Pillar-1 (`SBM + DRC + RRAO`), `camt.054` + BCBS 248, `SA-CCR`/`BA-CVA`, UMR SIMM, CLS `pacs.009`, NACHA ACH, and SCRA `6.00%` caps. Supervisory IMM / IMA internal-model regulatory approvals and live SWIFT/CLS/central-bank RTGS wire connectivity remain operational responsibilities of the deploying institution.
5. **Tail-Tolerant Outbound Request Hedging & `AdaptiveCircuitBreaker`, Multi-Tenant Weighted Fair-Queue (`WFQ`), Cross-Transport Deadline-Budget Admission, Drain Load Shedding, Authenticated `SCM_RIGHTS` Hitless Handoff, RTT `AdaptiveConcurrencyLimiter` & OS / `cgroup v2` `SubprocessExecutionPool` (`primitives/unified` `v0.11.0`)**:
   - Provides tail-tolerant outbound request hedging (`HedgedExecutor[T]` & `HedgedRoundTripper` with rolling P95 latency tracker, strict idempotent-method / explicit `Idempotency-Key` gating refusing blind `POST` duplication, lock-free `10%` `HedgeBudgetBucket` retry-storm protection, and instant loser context cancellation + HTTP body drain) and concurrency-aware `AdaptiveCircuitBreaker` (`Closed` / `Open` / `HalfOpen`) composed in `NewResilientOutboundTransport`, alongside Virtual-Finish-Time `TenantFairQueueScheduler`, `DeadlineBudgetController`, `DrainController`, `0600` Unix-domain `SCM_RIGHTS` socket handoff, `CPUExecutionBudget`, `AdaptiveConcurrencyLimiter`, and `SubprocessExecutionPool` (`-pgid`, `0700` `TMPDIR`, `RLimit`s, Linux `cgroup v2`).
6. **Multi-Region Failure-Domain Anti-Affinity Placement, Monotonic Ed25519 Epoch Fencing-Token Leases, Multi-Shard `QuorumRolloutCoordinator`, Hitless `RollingCanarySupervisor` & Zero-Downtime TLS/mTLS Rotation (`primitives/deploy` `v0.6.0`)**:
   - Provides deterministic multi-region failure-domain anti-affinity placement (`PlanFailureDomainPlacement` & minimal-move `RebalanceFailureDomainPlacement` over `Region > Zone > Rack > Node` verifying `QuorumSafeUnderRegionLoss` & `QuorumSafeUnderZoneLoss`) and Kleppmann-style monotonic Ed25519 epoch fencing-token leases (`FencingLeaseCoordinator`, `FencedResourceGuard` advancing `highWaterMark[resourceID]` and permanently rejecting superseded zombie coordinators with `ErrStaleFencingToken` even before wall-clock TTL expiry, integrated into `QuorumRolloutCoordinator.WithFencingLease`), alongside `RollingCanarySupervisor`, `DynamicCertRotator`, `PruneSnapshotFiles`, and `SynthesizeProductionBundle`. Distributed consensus storage across independent coordinator processes pairs cleanly with `primitives/raft` or external state stores.
7. **Part VI Formal Logic, Nelson–Oppen `EUF ⇄ LRA` + McCarthy Arrays, Continuous-Time Quant, Girard Linear Sagas & CPU Differentiable SciComp (`mvc/v0.9.0`..`v1.5.0`)**:
   - **Formal Logic, Nelson–Oppen SMT & Epistemic AI (`smt v0.3.0`, `kripke`, `belief`, `causal`)**: `smt v0.3.0` verifies quantifier-free linear rational/integer arithmetic (`QF_LRA`/`QF_LIA`) over exact `math/big.Rat`/`big.Int` with machine-checked Farkas dual infeasibility certificates, plus bidirectional Nelson–Oppen convex theory combination (`SolveUFLRA`: Oppen purification, dual Farkas implied-equality discovery, `EUF ⇄ LRA` equality propagation, and independent `VerifyUFLRAModel` / `VerifyUFLRAUnsatCertificate` checkers) and McCarthy's extensional Theory of Arrays (`SolveArrayUFLRA` over `Select`/`Store` read-over-write & extensionality axioms) for moderate-scale policy/contract verification systems; undecidable non-linear integer arithmetic (`QF_NIA`), bit-blasted `QF_BV` industrial hardware benchmarks, and higher-order tactic languages (`Coq`/`Lean`) remain outside in-repo scope.
   - **Quant-to-Ledger Monetary Boundary (`sde`, `mehrotra`, `evt`, `copula` → `ledger`)**: Continuous IEEE-754 stochastic/interior-point solvers never mutate accounting balances directly; `mvc/packs/commerce` converts continuous risk metrics into exact `int64` minor units via `math/big.Rat` directional ceiling rounding (conservative collateral holds) and banker's round-half-to-even + final-leg remainder absorption ($\sum_{k=1}^N s_k \equiv S_{\text{parent}}$ for Almgren–Chriss execution slices).
   - **Girard Linear Sagas & Uncertain Network Faults (`sessiontype`, `workflow`, `mtl`)**: Enforces strict Intuitionistic Linear Logic (`ILL`, forbidding both Weakening leaks and Contraction double-spends) and multiparty session-type deadlock-freedom over finite-state protocols; post-send network ambiguity transitions workflows fail-closed into `StatusQuarantined` awaiting explicit out-of-band settlement oracle (`camt.053` / human operator) reconciliation rather than unsafe blind retries.
   - **Pure-Go CPU Differentiable SciComp (`tensor`, `sim`, `symplectic`, `mvc/packs/scicomp`)**: Provides pure-Go (`CGO_ENABLED=0`) CPU `Dual`/`HyperDual` forward autodiff, reverse-mode Wengert tapes with implicit `LinearSolve`/`CholeskyLogDet`, $O(\sqrt{N})$-checkpointed Hager–Pontryagin ODE adjoints, multi-chain Hoffman–Gelman NUTS/HMC, and Benettin–QR symplectic Lyapunov spectra; GPU/CUDA/Metal tensor kernels remain outside the zero-dependency stdlib boundary.
8. **Frontier `mvc/v1.0.0` Dependent Type Theory, Optimal Transport / Information Geometry & Symbolic Consensus Invariants (`gentzen`, `lattice`, `ot`, `sinkhorn`, `infogeo`, `pdr`, `bft`)**:
   - **Constructive MLTT & Heyting/Galois Lattices (`gentzen v0.2.0`, `lattice v0.2.0`)**: `gentzen` provides a small-trusted-core intensional Martin-Löf Dependent Type Theory kernel (`Infer`/`Check`, `NbE` $\beta\eta$ normalization, $\Pi$, $\Sigma$, `Id` with `J`, $A+B$, $\bot/\top/\mathbb{N}$, and cumulative universes $\mathcal{U}_0:\mathcal{U}_1:\mathcal{U}_2$ rejecting $\mathcal{U}:\mathcal{U}$); general user-defined inductive-recursive families and tactic languages remain outside in-repo scope. `lattice` verifies finite Complete Lattices, Complete Heyting Algebras, Knaster–Tarski fixed points, and finite/sampled Galois adjunctions $(\alpha,\gamma)$.
   - **Exact/Unbalanced Optimal Transport & Riemannian Information Geometry (`ot v0.2.0`, `sinkhorn v0.2.0`, `infogeo v0.2.0`)**: `ot` solves exact 1D quantile $W_p$, discrete unregularized Bipartite Network-Simplex Kantorovich OT (up to moderate discrete support sizes), and Monte Carlo Sliced Wasserstein projections; `sinkhorn` provides KL-unbalanced Chizat–Peyré scaling, Feydy–Séjourné debiased Sinkhorn divergences, and log-domain Wasserstein barycenters, bridged into `ledger` minor units via conservative ceiling `math/big.Rat` rounding in `mvc/packs/commerce`; `infogeo` operates on dense SPD covariance manifolds $\mathcal{N}(\mu,\Sigma)$ and finite exponential-family Legendre duals.
   - **Symbolic Protocol Invariants & Accountable BFT (`pdr v0.2.0`, `bft v0.2.0`)**: `pdr` compiles bounded finite-domain guarded-action protocol models to propositional transition systems for IC3/PDR inductive invariant synthesis and temporal $k$-induction (parameterized unbounded-$N$ cutoffs require user-supplied abstraction reductions); `bft` exhaustively checks bounded multi-view HotStuff `SafeNode`/`LockedQC` reachable states and extracts cryptographic quorum-intersection fork culprits ($\ge f+1$ double-signers when $n = 3f+1, q = 2f+1$).
9. **Frontier Wave II `mvc/v1.1.0` CCHM Cubical Path Algebra, Categorical String Diagrams, Higher-Dimensional TDA & Viscosity HJB/Isaacs / $H_\infty$ Differential Games (`gentzen v0.3.0`, `egraph v0.2.0`, `tda v0.2.0`, `eikonal v0.2.0`, `control v0.2.0`)**:
   - **CCHM De Morgan Cubical Type Theory (`gentzen v0.3.0`)**: Extends `gentzen`'s trusted bidirectional kernel with the free De Morgan interval algebra $\mathbb{I}$ (`0`, `1`, $1-r$, $r \wedge s$, $r \vee s$ via canonical antichain DNF preserving non-Boolean $i \wedge (1-i) \neq 0$), dependent path types `PathP(i.A, a0, a1)` / `Path(A, a0, a1)`, computational function extensionality (`CubicalFunExt`), strict judgmental involutive symmetry ($\text{sym}(\text{sym}(p)) \equiv p$), 1-line singleton contractibility via $p @ (i \wedge j)$, generalized `Transp`, and Kan open-box `CompPath`.
   - **Typed Categorical String Diagrams (`egraph v0.2.0`)**: Enforces boundary-signature preservation $(\text{Dom} \to \text{Cod})$ across Symmetric Monoidal (`seq`, `tensor`, `braid`), Compact-Closed (`cup`, `cap` Zorro Yank/Snake), and Special Commutative Frobenius Algebra (`mul`, `unit`, `comul`, `counit`) rewrites, extracting machine-verified `EquationalProofCertificate` chains via bounded-budget best-first priority search.
   - **Higher-Dimensional Simplicial Homology & Exact Diagram Metrics (`tda v0.2.0`)**: Computes Vietoris–Rips persistent homology up to $H_2$ (3-simplices / tetrahedra over $\mathbb{Z}_2$ field reduction), exact Hopcroft–Karp + candidate-edge binary-search `BottleneckDistance` $d_B$, exact $O(N^3)$ Hungarian `DiagramWassersteinDistance` $W_p$, and piecewise-linear Bubenik Persistence Landscapes $\lambda_k(t)$. Arbitrary prime-field $\mathbb{Z}_p$ ($p > 2$) twisted coefficients and $d \ge 4$ simplices are omitted to bound combinatorial memory growth.
   - **Viscosity HJB/Isaacs PDEs & $H_\infty$ Differential Games (`eikonal v0.2.0`, `control v0.2.0`)**: `eikonal` solves 2D regular-grid Crandall–Lions monotone upwind fast-sweeping Hamilton–Jacobi–Bellman optimal control and 2-player zero-sum Hamilton–Jacobi–Isaacs Reach-Avoid PDEs; `control` solves continuous-time linear-quadratic zero-sum differential games / $H_\infty$ disturbance attenuation via Generalized Algebraic Riccati Equations (`GARE`). High-dimensional ($d \ge 4$) grid-free neural/Hopf–Lax HJI solvers and imperfect-information output-feedback two-Riccati $H_\infty$ synthesis remain future extensions.
10. **Frontier Wave III Computational Univalence / $S^1$, Artemov Justification Logic (`LP`), Simplicial `DEC` Hodge, 1D Mean-Field Games / Rough-Path Signatures & Primal-Dual SDP / `SOS` Positivstellensatz (`gentzen v0.4.0`, `kripke v0.3.0`, `fem v0.2.0`, `sde v0.3.0`, `mehrotra v0.3.0`)**:
    - **Computational Univalence & Circle $S^1$ (`gentzen v0.4.0`)**: Implements Voevodsky–CCHM `Glue` types (`Glue(r, T, A, e)`, `glue`, `unglue`), computational univalence `ua(e) : Path(U_k, A, B)` reducing $\text{transp}^{i.\text{ua}(e)_i}\,a \twoheadrightarrow e.f(a)$ (plus `SIP`), and the Higher Inductive Circle $S^1$ (`base`, `loop(i)`, `S1Rec` computing $\pi_1(S^1,\text{base}) \cong \mathbb{Z}$). Arbitrary user-declared higher-dimensional HITs ($S^2$, pushouts, truncations) remain future work.
    - **Artemov Justification Logic `LP` & Gettier Separation (`kripke v0.3.0`)**: Implements explicit proof polynomials ($t ::= c \mid x \mid t_1 \cdot t_2 \mid t_1 + t_2 \mid !t$), finite-world Fitting models $(W, R, \mathcal{E}, V)$, constructive Internalization, and Gettier separation (`VerifyGettierAndOmniscienceSuite`); infinite-model Fitting completeness proofs remain outside in-repo scope.
    - **2D Simplicial Discrete Exterior Calculus (`fem v0.2.0`)**: Provides oriented 2D simplicial complexes $K=(V,E,F)$ with exact $d_1 \circ d_0 = 0$, strictly positive circumcentric/mixed Voronoi Hodge stars, and orthogonal 1-form decomposition (extended to 3D tetrahedra in `fem v0.3.0`).
    - **1D Mean-Field Games & Truncated Path Signatures (`sde v0.3.0`)**: Solves 1D finite-difference Achdou–Capuzzo-Dolcetta coupled backward HJB + forward conservative Fokker–Planck PDEs and evaluates truncated rough-path signatures $S^{\le M}(X)$ up to depth $M \le 4$ (extended to Lyons–Davie & Lie Log-ODE RDEs in `sde v0.4.0`); multi-dimensional ($d \ge 3$) PDE mean-field games remain future work.
    - **Primal-Dual SDP & Sum-of-Squares Certificates (`mehrotra v0.3.0`)**: Solves small-to-medium dense primal-dual positive-semidefinite programs ($n \le 40$) via Cholesky interior-point steps to extract verified SOS Gram certificates and Lyapunov stability proofs. Large-scale chordal-sparse SDP ($n \ge 500$) remains outside stdlib dense-Cholesky scope.
11. **Frontier Wave IV Crisp-Cohesive Modal HoTT, Dynamic Epistemic Logic (`DEL`), Cellular Sheaf Cohomology, JKO Wasserstein-2 Gradient Flows, Spectral Koopman `EDMD`/LQR & Lasserre Moment–SOS Global Hierarchies (`gentzen v0.5.0`, `kripke v0.4.0`, `tda v0.3.0`, `sinkhorn v0.3.0`, `control v0.3.0`, `mehrotra v0.4.0`)**:
    - **Crisp-Cohesive Modal HoTT (`gentzen v0.5.0`)**: Extends `gentzen` with Pfenning–Davies / Shulman dual-context judgments $\Delta \mid \Gamma \vdash t : A$, $\Box A$, $\Diamond A$, non-collapse refutation ($A \not\to \Box A$), crisp modal univalence, and `BoxPathEquiv` (extended to the full 3-modality Real-Cohesive adjoint triple in `gentzen v0.6.0`).
    - **Dynamic Epistemic Logic & Action-Model Product Updates (`kripke v0.4.0`)**: Implements Plaza `PAL`, Baltag–Moss–Solecki (`BMS`) Action Models $M \otimes \mathcal{A}$, Paige–Tarjan $O(m \log n)$ bisimulation quotienting, and dynamic justification announcements (extended to Kooi–van Benthem Probabilistic DEL in `kripke v0.5.0`).
    - **Cellular Sheaf Cohomology & Multi-Oracle Consensus (`tda v0.3.0`)**: Computes finite-dimensional real vector-stalk cellular sheaves over 2-complexes ($\delta^1 \circ \delta^0 = 0$, $L_{\mathcal{F}}^0/L_{\mathcal{F}}^1$, $H^0/H^1$ Möbius & $SO(2)$ holonomy, and multi-venue basis consensus obstructions). Higher-degree ($k \ge 2$) sheaf cohomology remains a future extension.
    - **JKO Variational Wasserstein-2 Flows, Spectral Koopman Control & Lasserre Moment–SOS Hierarchies (`sinkhorn v0.3.0`, `control v0.3.0`, `mehrotra v0.4.0`)**: Solves discrete-grid debiased entropic JKO proximal $W_2$ gradient flows, finite-dictionary Koopman `EDMD`/`EDMDc` + lifted Koopman–LQR controllers, and dense order-$d$ Lasserre Moment–Putinar SOS hierarchies ($n \le 3, 2d \le 6$) with Curto–Fialkow flat-extension certification and Henrion–Lasserre GNS extraction.
12. **Increment 10 Consensus, Zero-Knowledge Proofs & Validated WebAssembly/WASI Sandboxes (`raft v0.3.0`, `zkp v0.2.0`, `wasm v0.2.0`, `wasi v0.2.0` — `mvc/v1.5.0`)**:
    - **Ongaro §6 Joint-Consensus Raft & Lease-Free `ReadIndex` (`raft v0.3.0`)**: Implements two-phase dynamic cluster membership (`ProposeMembershipChange` $C_{\text{old}} \to C_{\text{old,new}} \to C_{\text{new}}$ enforcing separate majorities across both $C_{\text{old}}$ and $C_{\text{new}}$ during transitions, plus non-voting `Learners` catch-up staging) and §6.4 lease-free linearizable `ReadIndex` (`ReadIndexLeaseFree` / `LinearizableGetReadIndex` confirming leadership via live majority heartbeat rounds with `0` WAL writes and zero reliance on bounded clock drift). Geo-replicated multi-Raft range splitting/merging sits above individual Raft consensus groups.
    - **Zero-Trusted-Setup `GKR` & Pedersen Proof-of-Solvency (`zkp v0.2.0`)**: Implements multilinear `LFKN` Sumcheck and `ProveGKR`/`VerifyGKR` over $\mathbb{F}_{2^{127}-1}$ alongside NIST P-256 Pedersen homomorphic commitments, $\Sigma$-OR bit-range proofs, and confidential Proof-of-Solvency (`ProveConfidentialSolvency` / `VerifyConfidentialSolvency` / `VerifyCustomerLiabilityInclusion` over exact `int64` minor units) using Go standard library `crypto/elliptic` (`P-256`) and `math/big` without elliptic-curve pairings; pairing-based Groth16/PLONK/KZG SNARKs over `BN254`/`BLS12-381` remain outside Go standard-library curve scope.
    - **Validated Wasm 1.0 & Quota-Bounded WASI Preview 1 (`wasm v0.2.0`, `wasi v0.2.0`)**: Provides static single-pass W3C Wasm 1.0 operand-stack and structured control-flow validation (`ValidateModule`), `Table`/`Element` + signature-checked `call_indirect`, bulk memory, SHA-256-authenticated `CaptureSnapshot`/`RestoreSnapshot`, and deterministic quota-bounded `wasi_snapshot_preview1` VFS + Merkle `StateDigest()` via a fuel-metered pure-Go interpreter (`CGO_ENABLED=0`) rather than architecture-specific native JIT (`x86_64`/`arm64`) code generation or WASI 0.2 Component Model sockets.
13. **Frontier Wave V Real-Cohesive HoTT, Probabilistic DEL, 3D Tetrahedral `DEC` & Rough Differential Equations (`gentzen v0.6.0`, `kripke v0.5.0`, `fem v0.3.0`, `sde v0.4.0` — `mvc/v1.5.0`)**:
    - **Shulman's 3-Modality Real-Cohesive HoTT (`gentzen v0.6.0`)**: Implements the computational adjoint triple $\Pi_{\text{shape}} \dashv \flat \dashv \sharp$ (`ShapeType`, `FlatType`, `SharpType`, `ShapeFlatAdjunctionEquiv`, `FlatSharpCrispHomEquiv`, $\Pi(\text{Bool}) \simeq \text{Bool}$, $\Pi(\mathbb{I}) \simeq \mathbf{1}$, and constructive no-retraction separation) over `gentzen`'s finite-dimensional cubical/crisp kernel; synthetic differential infrahomogeneous $\Im$-modality jet bundles and arbitrary sheaf-topos formalizations remain future work.
    - **Kooi–van Benthem Probabilistic DEL (`kripke v0.5.0`)**: Implements multi-agent epistemic-probabilistic Kripke models, linear probability inequalities $\sum c_i P_a(\varphi_i) \ge b$, conditional probability operators, and weighted-precondition Bayesian `ProbabilisticProductUpdate` (`VerifyMontyHallPDEL` $2/3$ vs. $1/2$ and `VerifyGlostenMilgromPDEL` adverse-selection bid-ask spreads) over finite state/event spaces; continuous-measure Borel $\sigma$-algebra DEL remains outside finite-model scope.
    - **3D Tetrahedral Discrete Exterior Calculus (`fem v0.3.0`)**: Implements oriented 3D tetrahedral meshes `SimplicialComplex3D` with exact $d_1 \circ d_0 = 0$ & $d_2 \circ d_1 = 0$, strictly positive SPD diagonal Hodge stars $\star_0..\star_3 \succ 0$ (using circumcentric dual volumes on well-centered tetrahedra with automatic barycentric-entropic SPD calibration on obtuse/unstructured tetrahedra so Hodge inner products never turn indefinite), orthogonal 1-form (`Decompose3D1Form`, solid torus $\beta_1=1$) and 2-form (`Decompose3D2Form`, hollow cavity shell $\beta_2=1$) Maxwell Hodge decompositions, and `Analyze3DCrossTenorArbitrageCube`. Whitney higher-order ($p \ge 2$) finite-element exterior calculus (`FEEC`) forms remain future work.
    - **Lyons–Davie & Lie Log-ODE Rough Differential Equations (`sde v0.4.0`)**: Implements Davie's second-order level-2 Taylor + Lévy-area RDE step (`SolveRDEDavie`), Castell–Gaines / Lyons depth-3 free-nilpotent Lie-algebra Baker–Campbell–Hausdorff + RK4 Log-ODE solver (`SolveRDELogODE`, certified on pure-area rough limits where Euler–Maruyama fails), exact Hosking–Davies–Harte fractional Brownian motion (`SimulateFractionalBrownianMotion`), and Bayer–Friz–Gatheral `PriceRoughBergomiCall` for Hurst $H > 1/4$ (with level-3 Log-ODE covering $H \in (1/4, 1/2)$); Hairer regularity structures for singular SPDEs ($H \le 1/4$) remain outside in-repo scope.
14. **Increment 11 Watermark-Consistent `CDC` & `QUIC` `v0.3.0` Migration / `0-RTT` / WebTransport Datagrams (`cdc v0.2.0`, `quic v0.3.0` — `mvc/v1.6.0`)**:
    - **DBLog Watermark-Consistent Change Data Capture (`cdc v0.2.0`)**: Implements lock-free `Snapshot → Log-Tail` chunked catch-up (`WatermarkChunkedCatchup`, `IncrementalCDCPipeline`), `SchemaEvolutionRegistry` (`NONE`/`BACKWARD`/`FORWARD`/`FULL`), and idempotent `TransactionalOutboxRouter` over pluggable `ChunkedTableSource` / `WatermarkInjector` interfaces; vendor-proprietary binary replication protocols (such as external PostgreSQL `pgoutput` logical slots or MySQL binlog row sockets) adapt onto `ChangeEvent` at the application boundary.
    - **QUIC Connection Migration, `0-RTT` & WebTransport Datagrams (`quic v0.3.0`)**: Implements RFC 9000 §9 `PATH_CHALLENGE`/`PATH_RESPONSE` path validation with strict `3x` anti-amplification enforcement, RFC 9001 `0-RTT` `ZeroRTTTicketStore` + 64-shard `AntiReplayStrikeRegister` + RFC 8470 safe-method gating, and RFC 9221/9297 unreliable datagrams; single-process `AntiReplayStrikeRegister` bounds replay within a node's ticket window (multi-node anycast `0-RTT` deployments should pin tickets per POP or back replay checks with shared consensus), and multipath simultaneous active transmission (`draft-ietf-quic-multipath`) remains outside RFC 9000 scope.
15. **Threshold Custody (`FROST`), `SPDZ` / `ECDH-PSI`, Ring-LWE `BFV`, Halo `IPA`, Sovereign `MCP` `2025-06-18`, Quantized Vectors & `Peritext`/`MoveTree` CRDTs (`dkg`, `mpc`, `fhe`, `ipa`, `mcp`, `vector` `v0.2.0`, `crdt v0.3.0` — `mvc/v1.6.0` & `@rawgo/frontend@1.11.0`)**:
    - **Threshold, Multiparty, Homomorphic & Accumulation Cryptography (`dkg`, `mpc`, `fhe`, `ipa` `v0.2.0`)**: `dkg` implements RFC 9591 2-round `(t, n)` `FROST` over stdlib NIST P-256 with identifiable abort and zero-sum proactive refresh; `mpc` implements active-security `SPDZ` over $\mathbb{F}_{2^{127}-1}$ (consuming offline Beaver triples via `BeaverTripleSource`; distributed active-security triple generation requires an external OT/FHE preprocessing phase) and semi-honest commutative P-256 `ECDH-PSI`; `fhe` implements leveled Ring-LWE `BFV` ($N \in \{256, 512\}$) with NTT, CRT SIMD, 192-bit Garner relinearization, and Galois rotations for bounded-depth inner products without unbounded bootstrapping; and `ipa` implements zero-trusted-setup Halo polynomial commitment folding over P-256 without pairings.
    - **Agentic `MCP` `2025-06-18`, `IVF-PQ`/`RaBitQ` Vectors & `Peritext`/`MoveTree` CRDTs (`mcp v0.2.0`, `vector v0.2.0`, `crdt v0.3.0`)**: `mcp` adds typed `OutputSchema`/`StructuredContent`, bidirectional `elicitation/create` + `sampling/createMessage` + `roots/list`, `resources/subscribe`, and HMAC `CapabilityToken` attenuation; `vector` provides pure-Go CPU `IVFPQIndex` (`32x` compression) and `RaBitQIndex` (`bits.OnesCount64` POPCNT + exact rescore) for in-memory million-scale corpora rather than disk-resident `DiskANN`; and `crdt` + `frontend/crdt/peritext_movetree.js` verify deterministic `PeritextRichText` and Kleppmann cycle-free `MoveTree` convergence across Go and Vanilla ESM.
16. **Frontier Wave VI Directed Simplicial HoTT, Relational Octagons, LTL Büchi Lasso Checking, Shock-Capturing Nodal `DG` & Multi-Level `FAS` `MGRIT` (`gentzen v0.7.0`, `absinterp v0.2.0`, `buchi v0.2.0`, `dg v0.2.0`, `parareal v0.2.0` — `mvc/v1.6.0`)**:
    - **Riehl–Shulman Simplicial / Directed Type Theory (`gentzen v0.7.0`)**: Implements the monotone directed interval $\mathbb{2}$, simplices $\Delta^1..\Delta^3$, inner-horn Segal composition $\Lambda^2_1 \to \Delta^2$, maximal reversible core $A^\simeq$, and covariant discrete fibrations / Directed Yoneda over `gentzen`'s trusted kernel; infinite higher-dimensional $(\infty,1)$-categorical Kan horn towers ($n \ge 4$) remain future work.
    - **Miné Relational Octagons & LTL Büchi Nested DFS (`absinterp v0.2.0`, `buchi v0.2.0`)**: `absinterp` computes exact $O(n^3)$ $\mathbb{Z}$-tight strong closure, pre-closure widening $\nabla$, and narrowing $\Delta$ over two-variable octagon constraints $\pm x_i \pm x_j \le c$ (trading exponential general convex polyhedra for cubic scalability); `buchi` compiles arbitrary LTL via GPVW tableau and checks explicit-state Kripke structures via two-color Nested DFS with verified prefix+lasso counterexamples.
    - **1D Shock-Capturing Nodal LGL `DG` & Shared-Memory `Parareal`/`MGRIT` (`dg v0.2.0`, `parareal v0.2.0`)**: `dg` implements $P \in [1,6]$ 1D hyperbolic conservation-law Nodal LGL `DG` (`HLLC` + `TVB` + Zhang–Shu positivity `SSPRK3` at `0 allocs/op` per step), and `parareal` implements deterministic multi-goroutine `Parareal` and nonlinear multi-level `FAS` `MGRIT` (`F`/`FCF`-relaxation) within a single Go process rather than multi-host MPI clusters.
17. **Increment 12 Lakehouse Columnar Storage, Erasure-Coded Durability, Post-Quantum (`FIPS 204/205`), Recursive `Path-ORAM`, Rényi `DP`, E-Graphs, Datalog & Resumable SSR (`parquet`, `roaring`, `erasure`, `pqc`, `oram`, `privacy`, `datalog`, `nexosjs` `v0.2.0`, `egraph v0.3.0` — `mvc/v1.7.0` & `@rawgo/frontend@1.12.0`)**:
    - **Lakehouse Columnar & Erasure Storage (`parquet`, `roaring`, `erasure` `v0.2.0`)**: `parquet` implements Hybrid RLE/Bit-Packing, `DELTA_BINARY_PACKED`, `BYTE_STREAM_SPLIT`, `SplitBlockBloomFilter` row-group pruning, and projection pushdown; `roaring` implements 64-bit `Roaring64Bitmap` (`Array`/`Bitset`/`Run`) with `0`-alloc set cardinalities; `erasure` implements systematic `CauchyRSCodec` (`935 MB/s`, `0 allocs/op`), Azure `LRCCodec(k,l,g)`, and blind syndrome bit-rot localization.
    - **Post-Quantum Signatures, Oblivious RAM & Rényi Differential Privacy (`pqc`, `oram`, `privacy` `v0.2.0`)**: `pqc` combines Go 1.27 stdlib `crypto/mldsa` (`ML-DSA-44/65/87`) + explicit Dilithium NTT/hint algebra with pure-Go FIPS 205 `SLH-DSA-SHA2-128s/128f`; `oram` hides physical block-store address traces via Stefanov et al. `RecursivePathORAM` ($O(1)$ client root map + `AES-256-GCM` node-AAD buckets; external network packet-timing padding remains a transport concern); and `privacy` pairs Mironov `RDPAccountant` (`ConvertToApproxDP`) with floating-point-free `crypto/rand` `SampleDiscreteLaplace` & `SampleDiscreteGaussian`.
    - **Equality Saturation, Stratified Provenance Datalog & Resumable Islands (`egraph v0.3.0`, `datalog v0.2.0`, `nexosjs v0.2.0` + `resumable_transitions.js`)**: `egraph` and `datalog` execute in-memory lattice-guided equality saturation and Tarjan-stratified semi-naive / Magic-Sets (`4.3x` speedup) + $\mathbb{N}[X]$ lineage evaluation rather than multi-node distributed Datalog; `nexosjs` + `resumable_transitions.js` (`10,245 B` gzipped) seal SSR island closures via `nxrs1` HMAC-SHA256 and schedule 5-strategy selective hydration + W3C View Transitions.
18. **Frontier Wave VII Synthetic Pushout Cohomology, Timed Automata `ExtraLUPlus`, 3D Octree `FMM`, Adaptive `ETDRK4` Merton PIDE & 6D/10D Tensor-Train `TT-ALS` PDEs (`gentzen v0.8.0`, `timedauto v0.2.0`, `fmm v0.2.0`, `etdrk4 v0.2.0`, `tucker v0.2.0` — `mvc/v1.7.0`)**:
    - **Homotopy Pushouts, Torus $T^2$ & Mayer–Vietoris Torsion (`gentzen v0.8.0`)**: Extends `gentzen` with general Homotopy Pushouts ($A \leftarrow C \rightarrow B$), Suspension ($\Sigma\mathbf{2} \simeq S^1$), 2-Torus $T^2$ (`TorusSurf` $\pi_1(T^2) \cong \mathbb{Z}\times\mathbb{Z}$ vs. $S^1\vee S^1$), and Smith Normal Form `ComputeMayerVietorisPushout` (`S^2`, `T^2`, and $\mathbb{R}P^2$ $\mathbb{Z}/2\mathbb{Z}$ torsion); arbitrary user-declared higher-dimensional HIT schemas and Coq/Lean-scale tactic automation remain outside in-repo scope.
    - **Timed Automata `ExtraLUPlus` & Concrete Rational Witnesses (`timedauto v0.2.0`)**: Implements dense-time Alur–Dill `ClockZoneDBM` symbolic reachability with Behrmann–Bouyer–Larsen–Pelánek `NormalizeExtraLUPlus` + dead-clock reduction and concrete rational delay trace replay (`VerifyTimedSafetyWithWitness` + `ReplayConcreteTimedTrace`); priced/weighted timed games and nonlinear hybrid ODE automata remain outside DBM scope.
    - **3D Octree `FMM`, Adaptive `ETDRK4` & 6D/10D Tensor-Train `TT-ALS` (`fmm`, `etdrk4`, `tucker` `v0.2.0`)**: `fmm` implements shared-memory 3D Laplace/Screened-Yukawa/Chebyshev octree FMM ($< 10^{-7}$ error, empirical $O(N)$ scaling; non-oscillatory kernels rather than high-frequency directional Helmholtz FMM); `etdrk4` solves stiff periodic Fourier PDEs & 1D Merton Jump-Diffusion PIDEs ($< 10^{-5}$ error); and `tucker` solves low-TT-rank 6D ($16^6$) and 10D ($16^{10}$) elliptic/basket PDEs via `SolveTTALS` (`> 14,500x` compression, `< 10^{-11}` error) cleanly on CPU without CGo or GPU dependencies.
19. **Increment 13 / Grand Unification IV Columnar `OLAP` & Succinct Indexing, Enclave `Vault` / Cedar `Policy` / `ZDD` `BDD` / RFC 9162 `SBOM`, Lock-Free `Disruptor` / `TL2` `STM` / Raptor `Fountain`, `DRAT` `CDCL` & Incremental `LSP` (`olap`, `fmindex`, `succinct`, `vault`, `policy`, `bdd`, `sbom`, `disruptor`, `stm`, `fountain`, `cdcl`, `lsp` `v0.2.0` — `mvc/v1.8.0` & `@rawgo/frontend@1.13.0`)**:
    - **Columnar `OLAP` & Succinct Text/Tree Indexing (`olap`, `fmindex`, `succinct` `v0.2.0`)**: `olap` executes in-memory columnar `DataCube` Iceberg pruning, `0`-alloc `HLLSketch`/`DDSketch` sketching, and late-materialized `SelectionVector` scans; `fmindex` and `succinct` provide Wavelet/Bidirectional BWT indexes and $O(1)$ `CompactRankSelect`/`SuccinctRMQ`/`LOUDSNavigator` structures without external C++ SDSL dependencies.
    - **Enclave Transit KMS, Symbolic Cedar ABAC & Supply-Chain Transparency (`vault`, `policy`, `bdd`, `sbom` `v0.2.0`)**: `vault` provides in-process/file-sealed HKDF-SHA256 `AES-256-GCM` + `ML-DSA-65 + Ed25519` transit custody, Shamir `RekeyCeremony`, and prefix lease cascades (hardware SGX/TDX/Nitro attestation quotes adapt at the deployment boundary); `policy` + `bdd` verify finite-attribute Cedar policies symbolically via canonical ROBDDs, ZDDs, and `CTL` model checking; and `sbom` + `opfs_wal_sync.js` enforce RFC 9162 Merkle inclusion/consistency proofs and OpenVEX release gates.
    - **Lock-Free `Disruptor`, `TL2` `STM`, `GF(256)` Raptor `Fountain`, `DRAT` `CDCL` & Rope `LSP` (`disruptor`, `stm`, `fountain`, `cdcl`, `lsp` `v0.2.0`)**: `disruptor` and `stm` operate over shared-memory Go goroutines (`0`-alloc ring batches & `TL2` opacity); `fountain` implements systematic Raptor ($\text{LDPC}+\text{HDPC}+\text{GF}(256)$ inactivation) for moderate source-block sizes; `cdcl` emits/verifies machine-checked `DRAT` proofs; and `lsp` maintains UTF-16 AVL `TextRope` buffers and cross-layer `.go` + `.rawgo.html` workspace renames.
20. **Frontier Wave VIII Synthetic Hopf Fibration & Serre Spectral Sequence, Karp–Miller / Siphon-Trap Petri Nets, Ruge–Stüben `AMG`, Borges `WENO-Z` Euler & Faugère $F_4$ `Gröbner` (`gentzen v0.9.0`, `petri`, `multigrid`, `weno`, `grobner` `v0.2.0` — `mvc/v1.8.0`)**:
    - **Synthetic Hopf Fibration, James Construction & Serre Spectral Sequence (`gentzen v0.9.0`)**: Implements synthetic $S^1 \hookrightarrow S^3 \xrightarrow{\eta} S^2$ ($H(\eta)=1$), $\Sigma J_m(S^1) \simeq \bigvee S^{k+1}$, and exact `*big.Rat` Serre/filtered cochain spectral sequences (`ComputeSpectralSequence` separating $S^3$ `[1,0,0,1]` via $d_2$ from $S^2\times S^1$ `[1,1,1,1]` and quaternionic $S^7$ via $d_4$); mod-$p$ Steenrod/Adams spectral sequences remain future work.
    - **Karp–Miller Petri Nets, Ruge–Stüben `AMG`, Borges `WENO-Z` Euler & Faugère $F_4$ Gröbner (`petri`, `multigrid`, `weno`, `grobner` `v0.2.0`)**: `petri` decides VASS coverability via $\omega$-trees, Farkas $P$-/$T$-invariants, and Commoner Siphon-Trap atomic PvP deadlock-freedom; `multigrid` solves scalar/jumping-conductivity elliptic PDEs via shared-memory Ruge–Stüben `AMG` (`4–7` iterations to `< 1e-10`) & 2D `FMG`; `weno` solves 1D compressible Euler equations via 5th-order characteristic `WENO-Z` + `HLLC` + `SSP-RK3`; and `grobner` computes exact `*big.Rat` sparse Macaulay $F_4$ Gröbner bases and Rabinowitsch radical membership proofs cleanly on CPU without CGo or external algebra libraries.
21. **Measurement Uncertainty**:
    - Loopback benchmarks exclude WAN RTT and TLS handshake setup; durable `store` and `raft` WAL commits reflect macOS APFS `fsync` latency on the host NVMe controller (`~76–99 ms`), which varies across Linux `ext4`/`xfs` and enterprise battery-backed NVMe drives.
