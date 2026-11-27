# Sovereign High-Speed Rail & Synchronous Fab Cyclic Timetable Planner, Tropical Min-Plus/Max-Plus Semiring, Karp Spectral Eigenvalue & Timed Automata

`examples/sovereign-tropical-timetable` is a zero-third-party-dependency flagship application uniting **7 standalone RawGo primitives** (`primitives/tropical`, `primitives/workflow`, `primitives/timedauto`, `primitives/matching`, `primitives/copula`, `primitives/router`, `primitives/view`).

## Capabilities Demonstrated
1. **Tropical Min-Plus & Max-Plus Semiring Algebra (`primitives/tropical`)**: Computes multi-hop transfer matrices (`MinPlusMatMul`), Tropical Kleene Star closure $A^* = I \oplus A \oplus A^{\otimes 2} \oplus \dots$ (`MinPlusKleeneStar`), Karp's $O(N^3)$ minimum and maximum mean cycle weights (`AnalyzeTropicalSystem` yielding $\lambda^*_{\min} = 16.0\text{ min}$ and $\lambda^*_{\max} = 20.0\text{ min}$), and Tropical Polynomial piecewise-linear bend roots (`EvalTropicalPolynomial` finding roots `[1, 3, 5]`).
2. **Cyclic Workflow Max-Plus Throughput (`primitives/workflow`)**: Computes the exact Max-Plus spectral radius (`AnalyzeCyclicWorkflowMaxPlusThroughput`, `200.0 ms` period / `5.00 Hz`) of a 5-stage rolling-stock turnaround loop.
3. **Alur-Dill Timed Automata Interlocking (`primitives/timedauto`)**: Verifies symbolic DBM clock-zone reachability (`VerifyTimedReachability`) for ERTMS/ETCS Level 3 moving-block platform dispatch.
4. **Edmonds' Blossom Rolling-Stock Pairing & Weather Copula (`primitives/matching` + `primitives/copula`)**: Pairs 6 bidirectional trainsets into a perfect matching (`SolveEdmondsBlossomMatching`) and quantifies crosswind/voltage-sag tail risk (`FitArchimedeanAndGaussianCopulas`).

## Verification
```bash
GOWORK=off GOPROXY=off CGO_ENABLED=0 go test -race -v ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go run .
```
