# `primitives/vass` — Zero-Dependency Petri-Net & Vector Addition System with States (`VASS`, `v0.2.0`) Infinite-State Verifier

`primitives/vass` provides a self-contained, zero-dependency implementation of:

1. **Karp–Miller $\omega$-Coverability Tree & Farkas Place-Invariant ($P$-Semiflow) Solver (`BuildKarpMillerTree`, `ComputePlaceInvariants`)**:
   - Constructs the finite coverability tree over $(\mathbb{N} \cup \{\omega\})^{|P|}$ (guaranteed to terminate by Dickson's Lemma) and computes minimal semipositive place invariants $y \ge 0, y^T C = 0$ proving token-conservation laws $y^T M = y^T M_0$.
2. **Exact Backward WSTS Set-Saturation Coverability on Unbounded $d$-Dimensional `VASS` (`DecideBackwardCoverabilityVASS`)**:
   - Decides exact coverability $(q_0, \mathbf{m}_0) \xrightarrow{*} (q_f, \mathbf{m} \ge \mathbf{m}_{\text{target}})$ on arbitrary unbounded multi-state Vector Addition Systems with States (`VASS`, `VASSTransition`, `VASSFromPetriNet`) by saturating the finite upward-closed minimal antichain basis (`MinimalElements`) of $\operatorname{Pre}^*(q_f, \uparrow \mathbf{m}_{\text{target}})$ under Dickson's/Higman's Lemma componentwise $\le$ pruning and reconstructing a forward-verified witness firing sequence.
3. **Multi-State Karp–Miller $\omega$-Completion, Rackoff Boundedness Certificate & Farkas State-Equation Pruning (`AnalyzeVASSBoundedness`, `CheckNecessaryReachabilityEquation`)**:
   - Extracts concrete forward-verified $\omega$-pumping witnesses $(q, \mathbf{m}) \xrightarrow{\sigma} (q, \mathbf{m}')$ ($\mathbf{m}' \gneq \mathbf{m}$) vs. closed finite reachable state spaces, plus fast `*big.Int` Smith Normal Form modular GCD & `*big.Rat` Phase-I Simplex Farkas dual certificates proving unreachability $(q_0, \mathbf{m}_0) \not\to^* (q_f, \mathbf{m}_f)$ before state-space exploration.
