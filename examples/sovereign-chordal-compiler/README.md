# Sovereign Sparse Cholesky & Semidefinite Interior-Point Compiler, Rose-Tarjan-Lueker LexBFS Chordal Clique Trees & Register Allocation

`examples/sovereign-chordal-compiler` is a zero-third-party-dependency flagship application uniting **7 standalone RawGo primitives** (`primitives/chordal`, `primitives/solver`, `primitives/treewidth`, `primitives/pgm`, `primitives/tropical`, `primitives/router`, `primitives/view`).

## Capabilities Demonstrated
1. **Rose-Tarjan-Lueker LexBFS Chordal Recognition & Gavril Clique Trees (`primitives/chordal` + `primitives/solver`)**: Computes Lexicographic Breadth-First Search and Perfect Elimination Orderings (`AnalyzeChordalGraph`, `AnalyzeConstraintGraphChordalityAndColoring`), extracts all maximal cliques and the maximum-weight separator Clique Tree, and verifies exact chordal duality $\chi(G) = \omega(G) = 4$ for zero-spill SSA register allocation.
2. **Robertson-Seymour Treewidth FPT Scratchpad Pinning & Moralized Supernodes (`primitives/treewidth` + `primitives/pgm`)**: Solves exact FPT Maximum-Weight Independent Set (`SolveExactMWISOnTreeDecomposition` saving `1,360.0 GB/s` of HBM bandwidth) and optimizes moralized Cholesky elimination (`OptimizeMoralGraphEliminationOrder`).
3. **Tropical Modulo-Scheduling Initiation Interval (`primitives/tropical`)**: Computes Karp's minimum mean cycle weight (`KarpMinMeanCycle = 1.75 cycles/iter`) on loop-carried dependencies.

## Verification
```bash
GOWORK=off GOPROXY=off CGO_ENABLED=0 go test -race -v ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go run .
```
