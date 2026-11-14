# `primitives/sde` (`v0.2.0`) — Stochastic Differential Equations, Heston COS/QE, Merton Jumps, CIR Rates, Sobol QMC & American LSM

Zero-dependency standalone Go quantitative stochastic calculus primitive providing:
- **Itô SDE Integrators**: Euler–Maruyama (strong order $0.5$), Milstein (strong order $1.0$), exact Ornstein–Uhlenbeck transition simulation, and analytical Black–Scholes–Merton Greeks.
- **Heston (1993) Stochastic Volatility (`PriceHestonCOS`, `SimulateHestonQE`)**: Fang–Oosterlee (2008) Fourier–Cosine (`COS`) option pricing with Albrecher's branch-cut-free characteristic function, plus Andersen's (2008) positivity-preserving Quadratic–Exponential (`QE`) path simulator.
- **Merton (1976) Jump-Diffusion & CIR Affine Term Structure**: Exact convergent Poisson-weighted Black–Scholes jump series (`PriceMertonJumpAnalytical`) and exact Riccati Cox–Ingersoll–Ross zero-coupon bond pricing (`CIRZeroCouponBondPrice`).
- **Joe–Kuo Sobol Quasi-Monte Carlo & Longstaff–Schwartz American Options**: Gray-code low-discrepancy Sobol generator up to dimension 8 (`NewSobolGenerator`, `PriceEuropeanOptionSobolQMC`) and Laguerre-basis Least-Squares Monte Carlo (`PriceAmericanOptionLSM`).
