# RawGo Flagship Application — Sovereign Semiconductor EDA, ROBDD LEC & Spectral VLSI Foundry (`examples/sovereign-eda-silicon`)

`examples/sovereign-eda-silicon` is a 100% zero-third-party-dependency flagship reference application uniting **9 standalone RawGo primitives**:

1. **Canonical ROBDD Logic Equivalence Checking (`LEC`) & `#SAT` (`primitives/bdd`)**: Compiles RTL golden specifications and synthesized gate-level netlists into canonical Reduced Ordered Binary Decision Diagrams (`CompileFormula`), proves $O(1)$ functional equivalence (`AreEquivalent`), and counts exact satisfying assignments (`SatCount`).
2. **E-Graph Equality Saturation RTL Datapath Synthesis (`primitives/egraph`)**: Simplifies multi-op RTL datapath expressions (`(+ (/ (* (+ regA 0) 2) 2) (- regB regB))` $\to$ `regA`) without phase-ordering sensitivity via `Saturate` and `ExtractOptimal`.
3. **Cousot-Cousot Abstract Interpretation & Difference-Bound Matrix STA (`primitives/absinterp`)**: Synthesizes inductive loop invariants with widening/narrowing (`AnalyzeLoopFixpoint`) to prove zero out-of-bounds SRAM accesses and computes $O(V^3)$ Floyd-Warshall clock-skew closure (`DBM.CloseFloydWarshall`).
4. **Petri-Net Network-on-Chip (`NoC`) Credit Flow-Control Verification (`primitives/petri`)**: Exhaustively explores the reachable state space of a virtual-channel credit loop (`Explore`) to prove deadlock freedom, $k$-boundedness ($k=2$), and token conservation.
5. **Spectral Graph Laplacian VLSI Die Min-Cut Bisection (`primitives/spectral`)**: Partitions a 6-macro netlist using the Fiedler eigenvector (`ComputeFiedlerBisection`) and verifies Cheeger's conductance inequality.
6. **Kuhn-Munkres Hungarian Standard-Cell Pin Assignment (`primitives/opt`)**: Solves the $O(N^2 M)$ minimum-wirelength bipartite pin-to-track routing assignment (`SolveHungarianAssignment`).
7. **Hilbert R-Tree Macro DRC & Sutherland-Hodgman Lithography Clipping (`primitives/spatial`)**: Queries macro bounding-box overlaps (`SearchIntersect`) and clips wafer polygons to lithography reticle windows (`ClipPolygonSutherlandHodgman`, `PolygonArea`).
8. **Radix HTTP Router & Native ESM Import-Map Console (`primitives/router`, `primitives/view`)**: Serves `/api/eda-silicon/summary` and `/foundry/{dieID}/signoff`.

## Verification

```bash
cd examples/sovereign-eda-silicon
GOWORK=off GOPROXY=off CGO_ENABLED=0 go test -race -v ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go run .
```
