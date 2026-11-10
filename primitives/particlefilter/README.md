# `primitives/particlefilter` — Zero-Dependency Sequential Monte Carlo (`SMC`), Systematic Resampling & Log-Marginal Likelihood Estimator

`primitives/particlefilter` provides a 100% zero-dependency Sequential Importance Resampling (`SIR` / `SMC`) particle filter with adaptive effective sample size ($N_{\text{eff}} = 1/\sum w_i^2$) monitoring, low-variance systematic $O(N)$ resampling, posterior credible intervals, and log-marginal evidence estimation.
