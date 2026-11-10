# `primitives/evt` — Zero-Dependency Extreme Value Theory (`EVT`), Peaks-Over-Threshold (`GPD`), Block-Maxima (`GEV`), Hill Tail-Index & Expected Shortfall (`CVaR`) Engine

`primitives/evt` provides a 100% zero-dependency Extreme Value Theory and extreme tail-risk estimation engine for RawGo:

1. **Peaks-Over-Threshold (`POT`) & Generalized Pareto Distribution (`FitPeaksOverThresholdGPD`)**:
   - Implements the Pickands-Balkema-de Haan theorem by fitting the Generalized Pareto Distribution $G_{\xi,\sigma}(y)$ to threshold exceedances $Y = X - u > 0$ via Hosking-Wallis Probability-Weighted Moments (`PWM`), computing extreme quantile Value-at-Risk ($\mathrm{VaR}_p$) and Expected Shortfall ($\mathrm{ES}_p / \mathrm{CVaR}_p$).
2. **Hill Heavy-Tail Index Estimator (`EstimateHillTailIndex`)**:
   - Computes the Hill estimator $\hat{\xi}_{\text{Hill}} = \frac{1}{k} \sum_{i=1}^k \ln(X_{(n-i+1)} / X_{(n-k)})$ and Pareto tail exponent $\hat{\alpha} = 1/\hat{\xi}_{\text{Hill}}$.
3. **Fisher-Tippett-Gnedenko Block-Maxima Generalized Extreme Value (`FitGEVBlockMaxima`)**:
   - Fits GEV location $\mu$, scale $\sigma$, and shape $\xi$ via L-moments and evaluates $T$-period return levels $z_T$.
