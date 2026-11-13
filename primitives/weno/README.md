# github.com/ericsonweah/rawgo/primitives/weno

Zero-third-party-dependency standalone **Guang-Shan Jiang & Chi-Wang Shu (1996) 5th-Order Weighted Essentially Non-Oscillatory (`WENO5-JS` & `WENO5-Z`) Hyperbolic Conservation-Law Solver**, **Lax-Friedrichs Flux Splitting**, **Shu-Osher 3rd-Order Strong-Stability-Preserving Runge-Kutta (`SSP-RK3`)**, and **5th-Order Convergence & Shock-Capturing Conservation Verifier** primitive.

## Highlights

- **`WENO5-JS` & `WENO5-Z` Reconstruction**: Implements Jiang-Shu quadratic smoothness indicators $(\beta_0, \beta_1, \beta_2)$ and Borges-Carmona-Costa-Don global smoothness indicator $\tau_5 = |\beta_0 - \beta_2|$ with Lax-Friedrichs positive/negative flux splitting $f^\pm(u) = \frac{1}{2}(f(u) \pm \alpha u)$.
- **Equations & Boundaries**: Supports linear advection ($f(u) = a u$), inviscid Burgers ($f(u) = \frac{1}{2} u^2$), and non-convex Buckley-Leverett ($f(u) = \frac{u^2}{u^2 + m(1-u)^2}$) with periodic or outflow ghost boundaries.
- **Verification**: Certifies nonlinear weight partition of unity ($\sum_k \omega_k = 1$), exact conservative finite-difference mass preservation, non-oscillatory shock capture, and 5th-order spatial convergence ($p \ge 4.8$) under $\Delta t \propto \Delta x^{5/3}$ grid refinement.
