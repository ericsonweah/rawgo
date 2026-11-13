# github.com/ericsonweah/rawgo/primitives/networksimplex

Zero-dependency standalone Go primitive implementing **George Dantzig, William Cunningham & Ahuja-Magnanti-Orlin's Strongly-Feasible Spanning-Tree Network Simplex Algorithm** for minimum-cost network flow and general circulation problems with signed (possibly negative) arc costs, non-zero arc lower/upper capacity bounds, multi-source/multi-sink supplies, anti-cycling Cunningham pivots, node potentials, and exact primal-dual zero-duality-gap verification.

## Public API

- `Solve(req CirculationRequest) (CirculationResult, error)`
- `BuildGlobalSupplyChainCirculationBenchmark() CirculationRequest`
- `BuildNegativeCycleArbitrageCirculationBenchmark() CirculationRequest`
