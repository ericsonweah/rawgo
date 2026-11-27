# RawGo Flagship Application: Autonomous Robotics, LQR/MPC Control, Metric Temporal Logic & Bulletproofs Telemetry Platform (`examples/sovereign-robotics-control`)

`examples/sovereign-robotics-control` is a 100% zero-third-party-dependency autonomous robotics control, real-time temporal logic safety monitoring, and zero-knowledge telemetry verification platform uniting 8 RawGo primitives:

1. **`primitives/control`**: Joseph-form covariance Kalman Filter (`NewKalmanFilter`), Discrete Algebraic Riccati Equation LQR optimal feedback (`SolveDiscreteLQR`), and anti-windup `ZieglerNicholsPID`.
2. **`primitives/mtl`**: Allen's 13-relation Interval Algebra path-consistency solver (`PropagatePathConsistency`) and Metric Temporal Logic quantitative robustness monitor (`EvaluateMTLRobustness` for $\square_{[0,3]}(\text{torque} \le 100 \lor \lozenge_{[0,1]}\text{margin} \ge 20)$).
3. **`primitives/ipa`**: Halo/Bulletproofs-style logarithmic Inner-Product Arguments (`ProveInnerProduct`, `VerifyInnerProduct`) and Pedersen bit-decomposition range proofs (`ProveRangeBitDecomposition`).
4. **`primitives/spectral`**: Graph Laplacian Fiedler vector bisection (`ComputeFiedlerBisection`), algebraic connectivity $\lambda_2$, and Cheeger conductance inequality verification.
5. **`primitives/wavelet`**: 4-tap Ingrid Daubechies `DaubechiesD4DWT` / `DaubechiesD4IDWT` orthonormal wavelets and 64-bit 2D DCT perceptual hashing (`ComputePerceptualHash64`).
6. **`primitives/processmine`**: Van der Aalst $\alpha$-algorithm workflow discovery (`DiscoverAlphaNet`) and Token-Replay conformance checking (`CheckTokenReplayConformance`).
7. **`primitives/csa`**: Grossi-Vitter Compressed Suffix Array $\Psi$-navigation (`BuildCSA`) and Kasai LCP Maximal Exact Match alignment (`FindMaximalExactMatches`).
8. **`primitives/nexosjs` (v0.2.0)**: Nested layout hierarchy (`/robots/:robotId/{lqr-mpc-control,mtl-safety,spectral-vision}`) with partial leaf layout diffing.

## Verification

```bash
GOWORK=off GOPROXY=off CGO_ENABLED=0 go test -race -v ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go run .
```
