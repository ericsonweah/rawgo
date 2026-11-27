# Sovereign Tensor-Network & Bounded-Treewidth Quantum/PGM Inference Engine, Moralized Elimination, Tropical Ground-State & Blossom Syndrome Decoder

`examples/sovereign-tensor-treewidth` is a zero-third-party-dependency flagship application uniting **8 standalone RawGo primitives** (`primitives/treewidth`, `primitives/pgm`, `primitives/matching`, `primitives/tropical`, `primitives/tucker`, `primitives/copula`, `primitives/router`, `primitives/view`).

## Capabilities Demonstrated
1. **Robertson-Seymour Tree Decomposition & Moralized PGM Elimination (`primitives/treewidth` + `primitives/pgm`)**: Builds a minimum-fill-in tree decomposition (`BuildTreeDecomposition`, `Width = 2`, `ValidRunningIntersection = true`), solves exact FPT Maximum-Weight Independent Set (`SolveExactMWISOnTreeDecomposition`) for commuting stabilizer selection, and optimizes moralized parity-check elimination (`OptimizeMoralGraphEliminationOrder`).
2. **Edmonds' Blossom Anyon Syndrome Decoder & Hopcroft-Karp Coupler Routing (`primitives/matching`)**: Pairs surface-code defect excitations across odd-cycle stabilizer plaquettes (`SolveEdmondsBlossomMatching`, `IsPerfect = true`) and verifies Kőnig's vertex cover duality (`SolveHopcroftKarpBipartite`) on ancilla-to-data couplers.
3. **Zero-Temperature Tropical MAP Ground State & Tucker HOSVD (`primitives/tropical` + `primitives/tucker`)**: Computes Karp's minimum mean cycle ground-state energy (`KarpMinMeanCycle = 1.50`), piecewise-linear phase transition bend roots (`EvalTropicalPolynomial`), and Higher-Order SVD (`DecomposeTuckerHOSVD`) PEPS tensor bond compression (`2.0x`, relative error `< 1e-15`).
4. **Correlated Readout Crosstalk Copula (`primitives/copula`)**: Quantifies two-qubit readout tail dependence (`FitArchimedeanAndGaussianCopulas`).

## Verification
```bash
GOWORK=off GOPROXY=off CGO_ENABLED=0 go test -race -v ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go run .
```
