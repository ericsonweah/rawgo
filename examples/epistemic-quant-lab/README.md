# RawGo Flagship Example: Epistemic & Regulated Quantitative Lab (`examples/epistemic-quant-lab`)

Dual-mode RawGo Part VI (`mvc/v0.9.0`) flagship application demonstrating **Standalone Primitive Composition (`0` `mvc` imports)**, **Modular `mvc/core` + Domain Packs (`ai`, `commerce`, `ops`, `scicomp`)**, and **Full `mvc.App` Composition** over a single `rawgo-unified` TCP/UDP/HTTP/WS port with **zero third-party dependencies**.

## Four Formal & Mathematical Pillars Demonstrated End-to-End

1. **Philosophy, Formal Epistemology & CEGAR Proof-Guarded AI (`smt`, `kripke`, `belief`, `causal`)**:
   - Consolidates conflicting desk risk directives via **Grove-sphere AGM 8-Postulate Belief Revision** (`belief.ReviseAGM`).
   - Evaluates **Pearl Rung-3 Abduction–Action–Prediction Structural Counterfactuals** (`causal.StructuralCausalModel`).
   - Verifies **Chisholm's Contrary-to-Duty Paradox** under Standard Deontic Logic `KD` (`kripke.CheckDeonticKD`).
   - Enforces a fail-closed **CEGAR Proof-Gate** (`QF_LIA`/`QF_LRA` Farkas dual infeasibility certificates + `KD` deontic conflict witnesses) blocking violating autonomous desk allocations before execution.
2. **Continuous-Time Quant Finance, Wasserstein DRO & Exact `int64` Ledger Bridge (`sde`, `mehrotra`, `evt`, `copula`, `ledger`)**:
   - Prices variance-hedged options via **Fang–Oosterlee Heston COS** (`sde.PriceHestonCOS`) and **Longstaff–Schwartz American LSM** (`sde.PriceAmericanOptionLSM`).
   - Optimizes worst-case portfolios over **Type-1 Wasserstein Ambiguity Balls** (`mehrotra.OptimizeWassersteinDROCVaR`), backtested with **Kupiec POF + Christoffersen Independence + Basel Traffic-Light Zones** (`evt`) and **Student-$t$ Tail Dependence** (`copula`).
   - Converts continuous risk into **directional-ceiling `math/big.Rat` → `int64` minor units** on `ledger.Engine`, and slices an odd prime parent order (`1_000_003` minor units) via **Almgren–Chriss** with banker's round-half-to-even + final-leg remainder absorption ($\sum_{k=1}^N s_k \equiv 1{,}000{,}003$, verified client-side in vanilla ESM `BigInt`).
3. **Girard Linear-Logic & Multiparty Session-Typed Sagas (`sessiontype`, `workflow`, `mtl`)**:
   - Proves settlement resource contracts in **Girard Intuitionistic Linear Logic (`ILL`)** (rejecting Weakening leaks and Contraction double-spends) and checks **Honda–Yoshida–Carbone Multiparty Deadlock-Freedom**.
   - Isolates uncertain post-send network faults into **`StatusQuarantined`** (`AwaitQuarantineResolution` → `ResolveQuarantinedToken`) and certifies quantitative **Metric Temporal Logic (`MTL`)** SLA robustness $\rho(\varphi, w, 0) > 0$.
4. **Differentiable Scientific Computing, Pontryagin Adjoints & NUTS (`tensor`, `sim`, `symplectic`)**:
   - Computes exact $O(1)$-step-free **Fike–Alonso `HyperDual` Hessians**, $O(\sqrt{N})$-checkpointed **Pontryagin Continuous-Time ODE Adjoints**, multi-chain **Hoffman–Gelman NUTS** ($\hat{R}$, ESS), and **Benettin–QR Chaotic Hénon–Heiles Lyapunov Spectra** ($\sum_i \lambda_i = 0$).

## Commands

```sh
# Run standalone + MVC parity demo
CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run . --demo

# Run AST isolation + unified single-port HTTP/TCP/UDP parity test suite
CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
