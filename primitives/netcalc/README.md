# RawGo `primitives/netcalc` (`v0.2.0`)

Zero-dependency Le Boudec–Thiran `(min, +)` Tropical Network Calculus engine, exact piecewise-linear arrival/service curve algebra, Pay-Burst-Only-Once (`PBOO`) multi-hop latency prover, blind-multiplexing leftover capacity analyzer, and Parekh–Gallager Weighted Fair Queueing (`WFQ`) packet scheduler.

## Capabilities (`v0.2.0`)

- **Le Boudec–Thiran `(min, +)` Piecewise-Linear Tropical Algebra (`PiecewiseLinearCurve`, `MinPlusConvolve`, `MinPlusDeconvolve`)**:
  - Exact multi-bucket concave arrival curves $\alpha(t) = \min_i (b_i + r_i t)$ (`NewConcaveArrivalCurve`, e.g. T-SPEC peak + sustainable dual token buckets), rate-latency curves $\beta_{R,T}(t) = R \cdot [t - T]^+$ (`NewRateLatencyCurve`), and multi-slope convex service curves (`NewConvexServiceCurve`).
  - Exact analytical `(min, +)` convolution $(f \otimes g)(t) = \inf_{0 \le s \le t}\{f(t-s) + g(s)\}$ and `(min, +)` deconvolution $(\alpha \oslash \beta)(t) = \sup_{u \ge 0}\{\alpha(t+u) - \beta(u)\}$.
- **Exact Horizontal & Vertical Deviation Bounds (`MaxHorizontalDeviationDelay`, `MaxVerticalDeviationBacklog`)**:
  - Computes exact worst-case queueing delay $h(\alpha, \beta)$ and buffer backlog $v(\alpha, \beta)$ across all piecewise-linear knees and jump discontinuities.
- **Pay-Burst-Only-Once Tandem Prover (`AnalyzeTandemNetworkPBOO`, `ComparePayBurstsOnlyOnce`)**:
  - Convolves $H$ tandem hop service curves $\beta_{\text{net}} = \beta_1 \otimes \beta_2 \otimes \dots \otimes \beta_H$ and proves strictly tighter end-to-end delay bounds than iterative hop-by-hop burst propagation.
- **Weighted Fair Queueing (`WFQScheduler`) & Blind-Multiplexing Leftover Curves (`LeftoverServiceCurve`)**.
