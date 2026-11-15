# `primitives/auction` — Zero-Dependency Budish–Cramton–Shim Frequent Batch Auctions (`FBA`), Sovereign Single/Multiple-Price Treasury Auctions (`35%` Dealer Cap), Combinatorial `VCG` Clarke-Pivot Solver & `IR`/`DSIC` Verifier (`v0.2.0`)

`github.com/ericsonweah/rawgo/primitives/auction` (`v0.2.0`) provides a 100% zero-dependency market-design and auction-clearing primitive built exclusively on the Go standard library:

## Capabilities

1. **Budish–Cramton–Shim Frequent Batch Auctions (`ClearFrequentBatchAuction` — `v0.2.0`)**:
   - Discrete-time uniform-price double auction matching buy & sell limit and market orders over exact `int64` price ticks and quantities.
   - Evaluates exact aggregate demand $D(p)$ and supply $S(p)$ step curves, selects the equilibrium clearing price $p^*$ maximizing matched volume $\min(D(p), S(p))$ (breaking equilibrium price-interval ties $[p_{\text{low}}, p_{\text{high}}]$ via midpoint ticks), and rations marginal tied orders via deterministic Largest-Remainder (`math/big.Int`) pro-rata conservation ($\sum \text{buy fills} == \sum \text{sell fills}$).
2. **Multi-Unit Sovereign Treasury Auction (`ClearMultiUnitTreasuryAuction` — `v0.2.0`)**:
   - Supports both **Single-Price (`SINGLE_PRICE` / Dutch Uniform Stop-Out Rate)** and **Multiple-Price (`MULTIPLE_PRICE` / Discriminatory)** primary-dealer sovereign debt auctions.
   - Enforces non-competitive tender priority, U.S. Treasury `31 CFR § 356.22` per-bidder `35%` (`3500` bps) award concentration caps, stop-out pro-rata allotment, `BidToCoverRatio` / `BidToCoverBps`, `WeightedAvgAcceptedRateBps`, and `StopOutTailBps`.
3. **Combinatorial VCG Clarke-Pivot Solver & IR/DSIC Verifier (`SolveCombinatorialVCG`, `VerifyVCGProperties` — `v0.1.0` + `v0.2.0`)**:
   - Branch-and-bound Winner Determination Problem (`WDP`) optimizer, Clarke pivot externality payments, Myerson virtual-valuation reserve pricing, and `VerifyVCGProperties(cfg Config)` certifying Individual Rationality (`utility_i >= 0`) and Dominant-Strategy Incentive Compatibility (`DSIC`) across unilateral misreport deviations.

## Standalone Verification

```bash
cd primitives/auction
CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -count=1 ./...
CGO_ENABLED=1 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -race -count=1 ./...
CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -run='^$' -bench=. -benchmem -count=3 ./...
```
