# `primitives/evt` — Zero-Dependency Extreme Value Theory (`EVT`), Mean-Excess Threshold Diagnostics & Regulatory VaR Backtesting (`v0.2.0`)

`primitives/evt` provides a 100% zero-dependency Extreme Value Theory, automated threshold selection, and Basel/regulatory VaR backtesting engine for RawGo:

1. **Peaks-Over-Threshold (`POT`) & Generalized Pareto Distribution (`FitPeaksOverThresholdGPD`)**:
   - Implements the Pickands–Balkema–de Haan theorem by fitting the Generalized Pareto Distribution $G_{\xi,\sigma}(y)$ to threshold exceedances $Y = X - u > 0$ via Hosking–Wallis Probability-Weighted Moments (`PWM`), computing extreme quantile Value-at-Risk ($\mathrm{VaR}_p$) and Expected Shortfall ($\mathrm{ES}_p / \mathrm{CVaR}_p$).
2. **Davison–Smith Mean Excess Diagnostic & Threshold Selection (`ComputeMeanExcessDiagnostic`)**:
   - Evaluates empirical Mean Excess $\hat{e}(u) = \mathbb{E}[X - u \mid X > u]$, weighted forward affine-linearity $R^2$, implied GPD shape $\hat{\xi} = \frac{\beta}{1+\beta}$, and selects an optimal Pickands–Balkema–de Haan threshold $u^*$.
3. **Regulatory VaR Backtesting (`BacktestVaRExceedances`)**:
   - Implements **Kupiec (1995)** Proportion-of-Failures ($\mathrm{LR}_{\mathrm{uc}} \sim \chi^2_1$), **Christoffersen (1998)** first-order Markov volatility-clustering independence ($\mathrm{LR}_{\mathrm{ind}} \sim \chi^2_1$) and conditional coverage ($\mathrm{LR}_{\mathrm{cc}} \sim \chi^2_2$), and exact **Basel II/III** cumulative binomial traffic-light zones (`green`, `yellow`, `red`).
4. **Hill Tail-Index & Fisher–Tippett–Gnedenko Block-Maxima (`EstimateHillTailIndex`, `FitGEVBlockMaxima`)**:
   - Computes Hill Pareto tail indices and L-moment GEV return levels.
