# Flagship #36 — Sovereign Materials Discovery, Gaussian Process Kriging / BayesOpt, Tucker HOSVD Crystal Tensor Compression & Alur-Dill Timed Automata Synthesis Reactor (`examples/sovereign-materials-discovery`)

A 100% zero-third-party-dependency autonomous solid-state battery electrolyte discovery, multi-spectral crystal tensor decomposition, and real-time chemical vapor deposition (CVD) kiln verification studio:

- **Gaussian Process Regression & Bayesian Optimization (`primitives/gp`, `primitives/opt`)**: Fits exact Cholesky Matérn 5/2 Gaussian Process surrogates (`FitGaussianProcess`, `RecommendNextPointBayesOpt`) over dopant molarity and sintering temperature, evaluating analytical log-marginal-likelihood, Expected Improvement ($\mathrm{EI}$), and Upper Confidence Bound ($\mathrm{GP\text{-}UCB}$) alongside `SuggestHyperparameterBayesOpt1D`.
- **Higher-Order SVD (`HOSVD`), `CP-ALS` & Nuclear-Norm Matrix Completion (`primitives/tucker`, `primitives/tensor`)**: Compresses 3D X-ray diffraction crystal tensors via truncated Tucker HOSVD (`DecomposeTuckerHOSVD`), CANDECOMP/PARAFAC Alternating Least Squares (`DecomposeCPALS`), nuclear-norm Soft-Impute matrix completion (`CompleteMatrixSoftImpute`), and `CompressTensor3DTuckerRank1`.
- **Alur-Dill Timed Automata & DBM Clock-Zone Reachability (`primitives/timedauto`, `primitives/workflow`)**: Formally verifies CVD sintering kiln thermal ramp, hold invariants, and rapid-quench deadlines using Difference-Bound Matrix ($O(C^3)$ Floyd-Warshall canonicalization and $k$-extrapolation) symbolic zone reachability (`VerifyTimedReachability`) and `VerifyWorkflowStageSLAChain`.

## Verification

```bash
GOWORK=off GOPROXY=off CGO_ENABLED=0 go test -race -v ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go run .
```
