# `primitives/netcalc` — Zero-Dependency Datacenter Network Calculus (`Min-Plus` Algebra), Pay-Bursts-Only-Once (`PBOO`) Latency Prover & Weighted Fair Queueing (`WFQ`) Packet Scheduler

`github.com/ericsonweah/rawgo/primitives/netcalc` provides a 100% zero-dependency deterministic network calculus engine and virtual-time Weighted Fair Queueing (`WFQ`) packet scheduler:

- **Affine Token-Bucket Arrival Curves & Rate-Latency Service Curves**:
  - $\alpha(t) = \sigma + \rho t$ (`ArrivalCurve`) and $\beta(t) = R \cdot \max(0, t - T)$ (`ServiceCurve`).
- **Min-Plus Convolution (`ConvolveServiceCurves`) & Pay-Bursts-Only-Once (`ComparePayBurstsOnlyOnce`)**:
  - Computes the end-to-end tandem service curve $\beta_{\text{e2e}} = \beta_1 \otimes \beta_2 \otimes \dots \otimes \beta_k$ with $R_{\text{e2e}} = \min_i R_i$ and $T_{\text{e2e}} = \sum_i T_i$, proving strictly tighter end-to-end delay bounds than additive hop-by-hop analysis.
- **Blind-Multiplexing Leftover Service Curve (`LeftoverServiceCurve`) & Exact Worst-Case Backlog/Delay Bounds (`ComputeBounds`)**.
- **Packet-by-Packet Generalized Processor Sharing / Weighted Fair Queueing (`WFQScheduler`)**:
  - Tracks system virtual time $V(t)$ and assigns Parekh-Gallager virtual finish tags $F_i^k = \max(F_i^{k-1}, V(a_i^k)) + L_i^k / w_i$, guaranteeing flow isolation against misbehaving bursts.
