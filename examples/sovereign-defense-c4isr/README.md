# Autonomous Multi-Domain C4ISR, Bisimulation Verification, Game-Theoretic EW & Threshold Command Mesh (`examples/sovereign-defense-c4isr`)

Flagship #25 uniting **8 standalone RawGo primitives** for multi-domain C4ISR command, electronic warfare regret matching, bisimulation verification, dealerless threshold cryptography, and rateless satcom:

1. **`github.com/ericsonweah/rawgo/primitives/gametheory`**: Hart & Mas-Colell Regret Matching (`SolveZeroSumRegretMatching`, `ZeroSumExploitability`) for frequency-agile anti-jamming radar and support-enumeration Bimatrix Nash Equilibria (`SolveBimatrixNashEquilibria`).
2. **`github.com/ericsonweah/rawgo/primitives/sessiontype`**: Multiparty session-type projection (`ProjectGlobalProtocol`, `AreDual`), Paige-Tarjan/Kanellakis-Smolka partition refinement strong bisimulation (`AreStronglyBisimilar`), and Hoare CSP failures/divergences refinement (`CheckCSPRefinement`).
3. **`github.com/ericsonweah/rawgo/primitives/dkg`**: Dealerless Joint-Feldman Distributed Key Generation (`RunJointFeldmanDKG`) with automatic Byzantine dealer complaint disqualification and $t$-of-$n$ Threshold Schnorr command authorization (`ThresholdSignSchnorr`, `VerifySchnorrSignature`).
4. **`github.com/ericsonweah/rawgo/primitives/mtl`**: Allen's 13 Interval Algebra $O(N^3)$ path-consistency mission synchronization (`AllenNetwork.PropagatePathConsistency`) and Metric Temporal Logic quantitative robustness (`EvaluateMTLRobustness`).
5. **`github.com/ericsonweah/rawgo/primitives/control`**: Discrete-time Joseph-form covariance Kalman Filter target tracking (`NewKalmanFilter`, `Predict`, `Update`) and infinite-horizon Discrete Algebraic Riccati LQR guidance (`SolveDiscreteLQR`).
6. **`github.com/ericsonweah/rawgo/primitives/fountain`**: Rateless Luby Transform (`LTEncoder`, `LTDecoder`) tactical satcom erasure recovery under 20% packet loss and systematic Hamming(7,4) syndrome error correction (`Hamming74Encode`, `Hamming74DecodeWithSyndrome`).
7. **`github.com/ericsonweah/rawgo/primitives/router`** & **`github.com/ericsonweah/rawgo/primitives/view`**: Server-rendered C4ISR Command Console (`GET /`), JSON audit (`GET /api/c4isr/audit`), and live threshold command authorization (`POST /api/c4isr/authorize`).

## Verification

```sh
GOWORK=off GOPROXY=off CGO_ENABLED=0 go test -race -v ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go run .
```
