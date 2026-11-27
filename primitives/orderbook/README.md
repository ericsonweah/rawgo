# `primitives/orderbook` — Zero-Dependency Institutional L3 Price-Time Limit Order Book, Iceberg & Self-Trade Prevention (`STP`), Microstructure (`Stoikov Microprice`, Multi-Level `OFI`, `VWAP Sweep`), Kyle's $\lambda$, Almgren-Chriss Execution & Combinatorial VCG (`v0.2.0`)

`github.com/ericsonweah/rawgo/primitives/orderbook` (`v0.2.0`) provides a 100% zero-dependency market microstructure, order-book matching, and optimal execution primitive built exclusively on the Go standard library:

## Capabilities

1. **Institutional L3 Price-Time Matching Engine (`L3OrderBook` — `v0.2.0`)**:
   - **Time-In-Force (`TimeInForce`)**: `GTC` (Good-Til-Cancel), `IOC` (Immediate-Or-Cancel), `FOK` (atomic Fill-Or-Kill pre-verified across visible/hidden liquidity and STP), and `PostOnly` (maker-only immediate rejection if locking or crossing the opposite best quote).
   - **Exchange-Grade Iceberg Orders (`DisplayQty` + `HiddenReserveQty`)**: Conceals hidden reserve liquidity from public depth; exhausting a resting iceberg's `DisplayQty` replenishes a new `PeakDisplayQty` slice at the **back** of that price level's FIFO time queue with a fresh sequence timestamp.
   - **Queue-Priority Order Amendments (`ModifyOrder`)**: In-place size reductions at the same price preserve exact FIFO queue priority (`PriorityPreserved == true`); price changes or size increases reset FIFO priority (`PriorityReset == true`).
   - **Self-Trade Prevention (`STPMode`)**: Keyed on `ParticipantID`, supporting `STPCancelNewest`, `STPCancelOldest`, `STPCancelBoth`, and `STPDecrementAndCancel` without wash-trade volume inflation.
2. **L3 Microstructure Analytics (`ComputeL3Microstructure`, `L3OrderBook.VWAPExecutionSweep` — `v0.2.0`)**:
   - Computes volume-weighted Stoikov `MicropriceTicks` ($\frac{P_{\text{bid}} Q_{\text{ask}} + P_{\text{ask}} Q_{\text{bid}}}{Q_{\text{bid}} + Q_{\text{ask}}}$), displayed `BookImbalanceBps` / `L1ImbalanceBps`, Cont–Kukanov–Stoikov multi-level `OrderFlowImbalance` (`LevelOFI` + `OrderFlowImbalance`), and non-mutating pre-trade `VWAPExecutionSweep(side, targetQty)` with touch/mid slippage in bps.
3. **Classic Price-Time Limit Order Book, Kyle's $\lambda$ & Almgren-Chriss Execution (`v0.1.0` preserved)**:
   - `LimitOrderBook` (`LIMIT`, `IOC`, `FOK`, `MARKET`, `CancelOrder`, `SnapshotMetrics`), `EstimateKyleLambda`, `SolveAlmgrenChrissTrajectory`, and `ClearCombinatorialBlockVCG`.

## Standalone Verification

```bash
cd primitives/orderbook
CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -count=1 ./...
CGO_ENABLED=1 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -race -count=1 ./...
CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -run='^$' -bench=. -benchmem -count=3 ./...
```
