# github.com/ericsonweah/rawgo/primitives/trustregion

Zero-dependency standalone Go primitive implementing **Trond Steihaug & Philippe Toint's Krylov Conjugate-Gradient Trust-Region Newton-CG (`TR-NCG`)** and **Powell Dogleg** second-order nonconvex optimizers, featuring Hessian-free directional products $H v$, negative-curvature boundary saddle-point escape (including exact stationary strict saddles $\nabla f(x) = 0, \lambda_{\min}(\nabla^2 f(x)) < 0$), adaptive $\rho_k$ trust-region radius control, and second-order necessary optimality ($\|\nabla f(x^*)\|_2 \le \varepsilon_g,\; \lambda_{\min}(\nabla^2 f(x^*)) \ge -\varepsilon_H$) verification.

## Public API

- `Minimize(req MinimizeRequest) (MinimizeResult, error)`
- `MinimizeOracle(oracle SmoothOracle, req MinimizeRequest) (MinimizeResult, error)`
- `BuildSaddleRiddenQuarticBenchmark() MinimizeRequest`
- `BuildChainedRosenbrockTrustRegionBenchmark() MinimizeRequest`
