# Sovereign Kidney Paired Donation & National Organ Exchange, Edmonds Blossom General Matching, Hopcroft-Karp Kőnig Cover & Shapley Allocation

`examples/sovereign-organ-exchange` is a zero-third-party-dependency flagship application uniting **7 standalone RawGo primitives** (`primitives/matching`, `primitives/scheduler`, `primitives/treewidth`, `primitives/shapley`, `primitives/provenance`, `primitives/router`, `primitives/view`).

## Capabilities Demonstrated
1. **Jack Edmonds' Blossom Shrinking Algorithm (`primitives/matching` + `primitives/scheduler`)**: Solves maximum-cardinality matching (`SolveEdmondsBlossomMatching`) on an 8-pair incompatible Donor-Recipient Kidney Paired Donation (KPD) graph containing odd 3-cycles and 5-cycles (blossoms) to achieve a perfect matching (`Cardinality = 4`, `IsPerfect = true`), plus active-standby surgical transport team pairing (`PairRedundantWorkersBlossom`).
2. **Hopcroft-Karp Bipartite Matching & Kőnig's Vertex Cover Duality (`primitives/matching`)**: Matches altruistic living donors to high-PRA waitlist recipients (`SolveHopcroftKarpBipartite`) and verifies Kőnig's Theorem (`Cardinality == KonigCoverSize == 4`) to isolate the exact HLA sensitization bottleneck cover.
3. **Robertson-Seymour Tree Decomposition & Exact FPT Operating-Room Scheduling (`primitives/treewidth`)**: Computes an exact conflict-free Maximum-Weight Independent Set (`SolveExactMWISOnTreeDecomposition`) yielding `84.0 QALYs`.
4. **Cooperative Shapley Value Pool Attribution & Semiring Provenance (`primitives/shapley` + `primitives/provenance`)**: Credits regional UNOS transplant coalitions (`ComputeShapleyValues`, `ShapleyInCore = true`) and verifies HLA/ABO/IRB lineage (`EvaluateStratifiedWithProvenance`).

## Verification
```bash
GOWORK=off GOPROXY=off CGO_ENABLED=0 go test -race -v ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go run .
```
