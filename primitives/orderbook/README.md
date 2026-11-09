# `primitives/orderbook` — Zero-Dependency Auction & Matching Market Microstructure, Limit Order Book (`Price-Time Priority` Continuous Double Auction), Kyle's $\lambda$ Market Impact & Almgren-Chriss Optimal Execution Trajectory Engine

`primitives/orderbook` provides a self-contained, zero-dependency implementation of:

1. **Price-Time Priority (FIFO) Continuous Double Auction Limit Order Book (`LimitOrderBook`)**:
   - Supports `LIMIT` (GTC), `IOC` (Immediate-Or-Cancel), `FOK` (atomic Fill-Or-Kill), and `MARKET` orders, `CancelOrder`, L1/L2 depth metrics, order-book imbalance $I = \frac{V_{\text{bid}} - V_{\text{ask}}}{V_{\text{bid}} + V_{\text{ask}}}$, and execution `VWAP`.
2. **Kyle's $\lambda$ Market Impact Estimator (`EstimateKyleLambda`)**:
   - Estimates price-impact slope $\lambda$ and $R^2$ from signed net Order Flow Imbalance ($\Delta P_t = \lambda \, \text{OFI}_t + \varepsilon_t$).
3. **Almgren-Chriss Optimal Liquidation Trajectory (`SolveAlmgrenChrissTrajectory`)**:
   - Solves the mean-variance optimal execution schedule $x_j = X_0 \frac{\sinh(\kappa(T - t_j))}{\sinh(\kappa T)}$ balancing temporary/permanent market impact against inventory price risk.
