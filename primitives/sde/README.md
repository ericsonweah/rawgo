# `github.com/ericsonweah/rawgo/primitives/sde`

Zero-dependency Stochastic Calculus, Itô SDE (`Euler-Maruyama` & `Milstein`), Ornstein-Uhlenbeck Mean-Reversion, and Black-Scholes Analytical & Antithetic Monte-Carlo Greeks Engine:
- **Itô SDE Integrators (`IntegrateEulerMaruyama`, `IntegrateMilstein`)**: Strong-order $0.5$ Euler-Maruyama and strong-order $1.0$ Milstein scheme with Itô-Taylor correction $\frac{1}{2}\sigma\sigma'((\Delta W)^2 - \Delta t)$.
- **Ornstein-Uhlenbeck Process (`SimulateOrnsteinUhlenbeck`, `OrnsteinUhlenbeckMoments`)**: Exact conditional Gaussian transition and stationary moments $\mathbb{E}[X_t]$, $\text{Var}(X_t)$.
- **Black-Scholes Analytical & Antithetic-Variates Monte-Carlo (`BlackScholesAnalytical`, `BlackScholesMonteCarloAntithetic`)**: Closed-form option pricing, full Greeks ($\Delta, \Gamma, \mathcal{V}, \Theta, \rho$), and variance-reduced $(+Z, -Z)$ Monte-Carlo pricing.
